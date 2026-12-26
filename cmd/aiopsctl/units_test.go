// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The unit of a remote plugin on the container runtime of make remote-runtime (ADR-063
// decisions 24, 27 and 28; ADR-047 decisions 30 to 33, 36, 37, 41, 45, 50 to 53; ADR-041
// decisions 26, 37 and 43; ADR-061 decisions 45, 49, 52, 66, 70 and 73): the artifact of
// examples/echoer-remote, packed by Image and pushed to a registry of the case, installed
// by aiopsctl of the test distribution into a home whose kernel is aiops-test in the
// container form of ADR-047 decision 15, beside test stores of the case, as an image of the case
// (G3-D21). A probe image of the case dials, looks names up and opens files from the
// places that the cases name.

// probeMain is the probe: a static binary with no module but the standard library.
//   - dial <addr>...: "<addr>: open" or "<addr>: <error>" for a TCP connection within 3 s;
//   - lookup <name>...: "<name>: <addresses>" or "<name>: <error>";
//   - tls <addr> <dir>: a TLS 1.3 client, with the pair cert.pem and key.pem of dir, or
//     none where dir is "-", that verifies nothing of the server: "accepted" where the
//     handshake ends and the server sends no alert within 3 s, as one that keeps the
//     connection open or that holds a session already and closes it, "refused: <error>"
//     otherwise;
//   - plain <addr>: a connection that writes a line in plaintext: "closed" where the server
//     ends it within 3 s, "open" where it does not;
//   - open <path>...: "<path>: ok" or "<path>: <error>";
//   - listen <port> [<cert> <key>]: a listener on port, in TLS with the pair or in
//     plaintext, which answers each connection as an HTTP server does, and keeps it open.
const probeMain = `package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

func main() {
	a := os.Args[2:]
	switch os.Args[1] {
	case "dial":
		for _, x := range a {
			c, err := net.DialTimeout("tcp", x, 3*time.Second)
			if err == nil {
				c.Close()
				fmt.Println(x + ": open")
			} else {
				fmt.Println(x+":", err)
			}
		}
	case "lookup":
		for _, x := range a {
			as, err := net.LookupHost(x)
			if err == nil {
				fmt.Println(x+":", strings.Join(as, " "))
			} else {
				fmt.Println(x+":", err)
			}
		}
	case "tls":
		cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}
		if a[1] != "-" {
			p, err := tls.LoadX509KeyPair(a[1]+"/cert.pem", a[1]+"/key.pem")
			if err != nil {
				fmt.Println("refused:", err)
				return
			}
			cfg.Certificates = []tls.Certificate{p}
		}
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", a[0], cfg)
		if err != nil {
			fmt.Println("refused:", err)
			return
		}
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err = c.Read(make([]byte, 1))
		if ne, ok := err.(net.Error); ok && ne.Timeout() || err == io.EOF {
			fmt.Println("accepted")
		} else {
			fmt.Println("refused:", err)
		}
	case "plain":
		c, err := net.DialTimeout("tcp", a[0], 3*time.Second)
		if err != nil {
			fmt.Println("closed:", err)
			return
		}
		c.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		b := make([]byte, 512)
		for {
			if _, err := c.Read(b); err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					fmt.Println("open")
				} else {
					fmt.Println("closed")
				}
				return
			}
		}
	case "open":
		for _, x := range a {
			f, err := os.Open(x)
			if err == nil {
				_, err = f.Readdirnames(1)
				if err != nil && !strings.Contains(err.Error(), "not a directory") {
					fmt.Println(x+":", err)
					continue
				}
				f.Close()
				fmt.Println(x + ": ok")
			} else {
				fmt.Println(x+":", err)
			}
		}
	case "listen":
		ln, err := net.Listen("tcp", ":"+a[0])
		if err != nil {
			panic(err)
		}
		if len(a) == 3 {
			p, err := tls.LoadX509KeyPair(a[1], a[2])
			if err != nil {
				panic(err)
			}
			ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{p}, ClientAuth: tls.RequireAnyClientCert})
		}
		var held []net.Conn
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if tc, ok := c.(*tls.Conn); ok {
				go tc.Handshake()
			} else {
				c.Write([]byte("HTTP/1.0 400 Bad Request\r\n\r\n"))
			}
			held = append(held, c)
		}
	}
}
`

// caseImage builds an image of the case FROM scratch, whose entrypoint is the static
// binary that go build makes of the package main.go in dir (or the module pkg), tagged
// with a name of its own that the case removes when it ends, and returns that name.
func caseImage(t *testing.T, name, dir, pkg string) string {
	t.Helper()
	ctx := t.TempDir()
	build := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-trimpath", "-o", filepath.Join(ctx, name), pkg})...)
	build.Dir, build.Env = dir, append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build of %s: %v\n%s", name, err, out)
	}
	file := "FROM scratch\nCOPY " + name + " /" + name + "\nENTRYPOINT [\"/" + name + "\"]\n"
	if err := os.WriteFile(filepath.Join(ctx, "Containerfile"), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	tag := "aiops-case-" + name + ":" + strings.TrimPrefix(unitName(t), "remote-plugin-guard-")
	docker(t, "build", "-q", "-t", tag, "-f", filepath.Join(ctx, "Containerfile"), ctx)
	t.Cleanup(func() { _, _ = runtimeCmd(t, "docker", "image", "rm", "-f", tag) })
	return tag
}

// unitWorld is the site of the cases: its home, the kernel container that runs its
// profile u, the remote plugin that it installs and the images of the case.
type unitWorld struct {
	t                         testing.TB
	podman                    bool // the units run on the rootless Podman of the site user
	repo, home, kernel, probe string
	admin                     string // the port of the internal listener of the kernel
	id, row, unit, spec       string
	env                       map[string]string
	reg                       *ocitest.Registry
}

// newUnitWorld makes the site: a home that trusts the test distribution, with the
// profile u of the server bundles that a self-host lists and the row dispatch;
// the kernel container of the home, booted before any line of the endpoint table exists:
// on Docker and, where podman is true, on the rootless Podman of the site user with the
// user of the home kept, on its store network, an internal network that the operator
// makes, with test stores of the case (ADR-064 decision 36 addition; ADR-047 decision 15), and on
// a routed one, on which alone it has its internal listener on Docker, published on the loopback of the
// host at the same port (ADR-067 decision 10); and the artifact of
// examples/echoer-remote,
// packed on Docker, which alone builds an image (G3-D40), signed by a key that trust.yaml
// lists for example/* and the runtime remote, pushed and installed into u. On Podman the
// images of the case are loaded into it, and docker of the cases, of aiopsctl among them,
// reaches its socket.
func newUnitWorld(t *testing.T, podman bool) *unitWorld {
	t.Helper()
	repo := abs(t, filepath.Join("..", ".."))
	w := &unitWorld{t: t, podman: podman, repo: repo, id: "example/echoer-remote", row: "echoer-remote:echoer-remote", reg: ocitest.New(t, ocitest.Options{})}
	sum := sha256.Sum256([]byte(w.id))
	w.unit = fmt.Sprintf("remote-plugin-example--echoer-remote-%x", sum[:8])
	w.probe = caseImage(t, "probe", writeProbe(t), ".")
	kernelImage := caseImage(t, "aiops-test", filepath.Join(repo, "test", "dist", "cmd", "aiops-test"), ".")
	w.admin = freePort(t)
	internal := adminAlias
	if podman { // whose forwarder dials an address of any network of the container (ADR-047 decision 32)
		internal = "%self"
	}
	home := siteHome(t, internal+":"+w.admin)
	w.home = home
	w.kernel = "aiops-case-kernel-" + strings.TrimPrefix(unitName(t), "remote-plugin-guard-")
	homeSum := sha256.Sum256([]byte(home))
	prog, network := "docker", fmt.Sprintf("aiops-kernel-%x", homeSum[:8])
	routed, on := network+"-routed", "name=%s,alias="+adminAlias
	var keep []string
	if podman {
		for _, img := range []string{w.probe, kernelImage} {
			f := filepath.Join(t.TempDir(), "image.tar")
			docker(t, "save", "-o", f, img)
			must(t, "podman", "load", "-q", "-i", f)
			t.Cleanup(func() { _, _ = runtimeCmd(t, "podman", "image", "rm", "-f", img) })
		}
		// The kernel container of the case reads the home and writes run/ as the site user
		// under SELinux with no label on its binds, the operator's setup of the kernel
		// container and no file of a unit.
		prog, on, keep = "podman", "%s", []string{"--userns=keep-id", "--security-opt", "label=disable"}
	}
	for _, args := range [][]string{{"--internal", network}, {routed}} {
		must(t, prog, append([]string{"network", "create"}, args...)...)
		t.Cleanup(func() { _, _ = runtimeCmd(t, prog, "network", "rm", "-f", args[len(args)-1]) })
	}
	refs := caseStores(t, podman, network)
	// The unit name is a function of the id alone, so an engine that holds a container or
	// a network of it holds an instance of the example that another home runs, which the
	// case leaves untouched (ADR-047 decision 46; G3-D38).
	for _, obj := range []string{"container", "network"} {
		if _, err := runtimeCmd(t, prog, obj, "inspect", w.unit); err == nil {
			t.Fatalf("the container runtime holds a %s named %s, the unit name of %s, which the case does not touch: run it on an engine that holds no unit of the example", obj, w.unit, w.id)
		}
	}
	args := append([]string{"run", "-d", "--name", w.kernel, "--network", network, "--network", fmt.Sprintf(on, routed), "-p", "127.0.0.1:" + w.admin + ":" + w.admin,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "-v", home + ":" + home + ":ro", "-v", refs + ":" + refs + ":ro"}, keep...)
	for _, rel := range kernelWrites {
		args = append(args, "-v", filepath.Join(home, rel)+":"+filepath.Join(home, rel))
	}
	must(t, prog, append(args, "-e", "AIOPS_HOME="+home, kernelImage, "--profile", "u", "--role", "all", "--home", home, "--limits", filepath.Join(home, "limits.yaml"), "--refs-dir", refs)...)
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := runtimeCmd(t, prog, "logs", "--tail", "200", w.kernel)
			t.Logf("the kernel container:\n%s", out)
		}
		_, _ = runtimeCmd(t, prog, "rm", "-f", w.kernel)
		_ = w.removeUnit(prog)
		if out, err := runtimeCmd(t, prog, "ps", "-aq", "--filter", "network="+w.unit); err == nil && out == "" {
			_, _ = runtimeCmd(t, prog, "network", "rm", w.unit)
		}
	})
	w.until(2*time.Minute, "the kernel runs u and takes plugin operations", reachable)
	work := t.TempDir()
	w.env = map[string]string{"PWD": work, "AIOPS_HOME": home, "AIOPS_KEY_PASSWORD": "test"}
	out := filepath.Join(work, "out")
	if packed := os.Getenv(packedVar); packed != "" {
		must(t, "cp", "-R", filepath.Join(packed, "out"), filepath.Join(packed, "author.pub"), work)
	} else {
		w.packExample()
	}
	w.ctl("trust", "add", "author.pub", "--ids", "example/*", "--runtimes", "remote")
	w.spec = strings.TrimSpace(w.ctl("plugin", "push", w.reg.Host+"/example/echoer-remote", "--out", out).out)
	w.ctl("plugin", "install", w.spec, "--profile", "u")
	ref := w.imageRef()
	t.Cleanup(func() { _, _ = runtimeCmd(t, prog, "image", "rm", "-f", ref) })
	if podman {
		t.Setenv("DOCKER_HOST", fmt.Sprintf("unix:///run/user/%d/podman/podman.sock", os.Getuid()))
	}
	return w
}

// packedVar names a directory that holds the artifact of examples/echoer-remote, packed
// and signed by the aiopsctl of the job on the host, out, with the public key author.pub:
// the machine of make systemd-units has no C toolchain, so step 4 of the pack, the
// plugin's own tests under -race, runs on the host (S2b report §4 (am) 11).
const packedVar = "AIOPS_CASE_PACKED"

// adminAlias is the name of the kernel container on its routed network, on Docker.
const adminAlias = "kernel-admin"

// kernelWrites are the paths of the home that a kernel container writes: run/, write.lock and what
// Mounts of operations names, which no package under cmd/ imports (ADR-061 decision 28; ADR-067
// decision 2).
var kernelWrites = []string{"run", "write.lock", "profiles", "bundles", "content", "verified", "remote", "snapshot", "index"}

// reachable reports whether aiopsctl reaches the process of a state for an operation.
func reachable(s teststate.State, phase string) bool {
	return phase == "running" && !slices.ContainsFunc([]string{"http-server", "identity-site-operator", "admin-api", "plugin-manager"},
		func(id string) bool { return rowState(s, id) != "ACTIVE" })
}

// freePort returns a port of the loopback that nothing listens on.
func freePort(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

// caseStores starts the database and the object store of a case on network, on the Podman of the
// site user or on Docker, and returns the directory of the files that the rows of aiops-base name.
func caseStores(t *testing.T, podman bool, network string) string {
	t.Helper()
	const prefix = "aiops_" // that of the rows as the release ships them
	socket := fmt.Sprintf("unix:///run/user/%d/podman/podman.sock", os.Getuid())
	if podman { // for the stores alone: the artifact of the case is pushed and installed from Docker
		t.Setenv("DOCKER_HOST", socket)
	}
	engine, owner, refs := container.Runtime{}, container.NewStoreOwner(), t.TempDir()
	t.Cleanup(func() {
		if podman {
			_ = os.Setenv("DOCKER_HOST", socket)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := engine.CleanStores(ctx, owner); err != nil {
			t.Logf("the stores of the case, labelled %s.owner=%s: %v", container.StoreLabel, owner, err)
		}
	})
	db, err := engine.StartStore(t.Context(), container.StoreRequest{Engine: launch.StoreDatabase, Owner: owner, Network: network, NetworkOnly: true})
	if err == nil {
		err = engine.Psql(t.Context(), db, "-c aiops.bootstrap_role_prefix="+prefix, driver.BootstrapSQL)
	}
	if err != nil {
		t.Fatal(err)
	}
	objects, err := engine.StartStore(t.Context(), container.StoreRequest{Engine: launch.StoreObject, Owner: owner, Network: network, NetworkOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(db.NetworkDSN, prefix, objects.NetworkDSN)
	for name, data := range files {
		err = errors.Join(err, os.WriteFile(filepath.Join(refs, name), data, 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
	if podman {
		_ = os.Unsetenv("DOCKER_HOST")
	}
	return refs
}

// siteHome makes a home that trusts the test distribution, with the profile u of the bundles of a
// self-host, whose internal listener is at internal, and the row dispatch, and the cli
// profile of aiopsctl.
func siteHome(t testing.TB, internal string) string {
	t.Helper()
	home, err := os.MkdirTemp("", "u3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	trusted.Write(t, home, harness.Signed)
	if err := writeFiles(home, map[string]string{"limits.yaml": harness.ReleaseLimits, "profiles/u/profile.yaml": "bundles: [aiops-core, aiops-base, aiops-selfhost, u]\n",
		"profiles/u/aiops.patch.yml": "- {id: http-server, config: {listen: {public: \"127.0.0.1:8080\", internal: \"" + internal + "\", edge: \"127.0.0.1:8082\"}}}\n",
		// The cli profile of the home meets the required set of the test distribution, whose
		// required keys toy.spine and toy.store no row of aiops-core provides.
		"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
		"bundles/toys/bundle.yaml":  "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}}\n    - {id: store, plugin: aiops-test/toy-provider}\n",
		"bundles/u/bundle.yaml": "- insert:\n    - {id: state, plugin: aiops-test/test-state, roles: [api]}\n    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api]}\n" +
			"    - {id: spine, plugin: aiops-test/toy-spine, roles: [api], config: {workers: 2}}\n    - {id: store, plugin: aiops-test/toy-provider, roles: [api]}\n",
		"write.lock": ""}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range kernelWrites {
		if rel == "write.lock" {
			continue
		}
		if err := errors.Join(os.MkdirAll(filepath.Join(home, rel), 0o700), os.Chmod(filepath.Join(home, rel), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// packExample packs examples/echoer-remote into out of the work directory of w, makes the
// key pair author there and signs the artifact with it.
func (w *unitWorld) packExample() {
	w.t.Helper()
	out := filepath.Join(w.env["PWD"], "out")
	w.ctlIn(filepath.Join(w.repo, "examples", "echoer-remote"), "plugin", "pack", "--out", out)
	w.ctl("key", "generate", "author")
	w.ctl("plugin", "sign", "--key", "author.key", "--out", out)
}

// TestPackTheRemoteExample packs and signs the artifact of examples/echoer-remote into the
// directory that AIOPS_CASE_PACK names, on the host, for the machine of make
// systemd-units (packedVar); with none it skips.
func TestPackTheRemoteExample(t *testing.T) {
	dir := os.Getenv("AIOPS_CASE_PACK")
	if dir == "" {
		t.Skip("make systemd-units sets AIOPS_CASE_PACK on the host")
	}
	w := &unitWorld{t: t, repo: abs(t, filepath.Join("..", "..")), home: siteHome(t, adminAlias+":8081"), env: map[string]string{"PWD": dir}}
	w.packExample()
}

// writeProbe writes the probe's package into a directory of its own and returns it.
func writeProbe(t *testing.T) string {
	dir := t.TempDir()
	if err := writeFiles(dir, map[string]string{"main.go": probeMain, "go.mod": "module probe\n\ngo 1.26\n"}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// ctl runs aiopsctl of the test distribution in the work directory and fails the case
// unless it exits 0.
func (w *unitWorld) ctl(args ...string) result {
	w.t.Helper()
	return w.ctlIn(w.env["PWD"], args...)
}

func (w *unitWorld) ctlIn(dir string, args ...string) result {
	w.t.Helper()
	r := w.try(dir, args...)
	if r.code != 0 {
		w.t.Fatalf("aiopsctl %s: exit %d, stdout %q, stderr:\n%s", strings.Join(args, " "), r.code, r.out, r.errOut)
	}
	return r
}

// try runs aiopsctl of the test distribution in dir and returns what it did.
func (w *unitWorld) try(dir string, args ...string) result {
	w.t.Helper()
	var environ []string
	for k, v := range map[string]string{"PWD": dir, "AIOPS_HOME": w.home, "AIOPS_KEY_PASSWORD": "test"} {
		environ = append(environ, k+"="+v)
	}
	d, err := testdist.Distribution()
	if err != nil {
		w.t.Fatal(err)
	}
	var out, errOut syncBuffer
	code := run(w.t.Context(), args, process{In: strings.NewReader(""), Out: &out, Err: &errOut, Environ: environ, Dir: dir, Files: os.DirFS("/")},
		distribution{Registry: d.Registry, Signed: d.Signed, Limits: d.Limits, Shipped: d.Shipped, Tools: authoring.Tools{Suites: standIns.Suites, Signed: d.Signed}})
	r := result{code, out.String(), errOut.String()}
	w.t.Logf("aiopsctl %s: exit %d, stdout %q, stderr:\n%s", strings.Join(args, " "), r.code, r.out, r.errOut)
	return r
}

// until polls the state that test-state writes and the status of the kernel, and fails
// the case unless ok holds within limit.
func (w *unitWorld) until(limit time.Duration, what string, ok func(s teststate.State, phase string) bool) {
	w.t.Helper()
	var s teststate.State
	var st struct{ Phase string }
	for end := time.Now().Add(limit); ; time.Sleep(100 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(w.home, "run", teststate.File))
		s = teststate.State{}
		_ = json.Unmarshal(b, &s)
		b, _ = os.ReadFile(filepath.Join(w.home, "run", "status.json"))
		_ = json.Unmarshal(b, &st)
		if ok(s, st.Phase) {
			return
		}
		if time.Now().After(end) {
			w.t.Fatalf("not within %v: %s; the rows %+v, the phase %q", limit, what, s.Rows, st.Phase)
		}
	}
}

func rowState(s teststate.State, id string) string {
	for _, r := range s.Rows {
		if r.ID == id {
			return r.State
		}
	}
	return ""
}

// imageRef is the reference by digest of the image of the unit, from its fragment.
func (w *unitWorld) imageRef() string {
	b, _ := os.ReadFile(filepath.Join(w.home, "remote", "units", w.id, "compose.yaml"))
	for _, l := range strings.Split(string(b), "\n") {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(l), "image: "); ok {
			return ref
		}
	}
	return ""
}

// attempt is the attempt value of the line of the plugin in the endpoint table.
func (w *unitWorld) attempt() string {
	var table struct {
		Endpoints []struct{ Name, Attempt string }
	}
	b, _ := os.ReadFile(filepath.Join(w.home, "remote", "sidecars.json"))
	_ = json.Unmarshal(b, &table)
	for _, l := range table.Endpoints {
		if l.Name == w.id {
			return l.Attempt
		}
	}
	return ""
}

// file reads a file of the home.
func (w *unitWorld) file(rel string) string {
	b, _ := os.ReadFile(filepath.Join(w.home, filepath.FromSlash(rel)))
	return string(b)
}

// members are the members of the network of the unit, and "" where there is none.
func (w *unitWorld) members() string {
	out, err := runtimeCmd(w.t, "docker", "network", "inspect", "--format", "{{range .Containers}}{{.Name}} {{end}}", w.unit)
	if err != nil {
		return ""
	}
	f := strings.Fields(out)
	slices.Sort(f)
	return strings.Join(f, " ")
}

// running reports whether a container of the unit name runs.
func (w *unitWorld) running() bool {
	out, err := runtimeCmd(w.t, "docker", "inspect", "--format", "{{.State.Running}}", w.unit)
	return err == nil && out == "true"
}

// probeIn runs the probe with args on network, as user, with the mounts, and returns its
// output.
func (w *unitWorld) probeIn(network, user string, mounts []string, args ...string) string {
	w.t.Helper()
	a := []string{"run", "--rm", "--network", network}
	if user != "" {
		a = append(a, "--user", user)
	}
	for _, m := range mounts {
		a = append(a, "--mount", m)
	}
	return docker(w.t, append(append(a, w.probe), args...)...)
}

// caseLabel is the label of each container of the unit name that a case runs itself,
// beside the instance that plugin start runs: its value is the kernel container of the
// site.
const caseLabel = "org.aiops.case"

// removeUnit removes the container of the unit name where the site made it, the
// instance, which binds the home, or a container that a case ran, which carries the label
// of the site, and refuses another: an instance of the example that another home runs
// stays.
func (w *unitWorld) removeUnit(prog string) error {
	out, err := runtimeCmd(w.t, prog, "container", "inspect", "--format", "{{index .Config.Labels \""+caseLabel+"\"}} {{range .Mounts}}{{.Source}} {{end}}", w.unit)
	if err != nil {
		return nil
	}
	if f := strings.Fields(out); !slices.ContainsFunc(f, func(x string) bool { return x == w.kernel || strings.HasPrefix(x, w.home+"/") }) {
		return fmt.Errorf("the container %s carries no label of the site and binds no directory of its home (%q), and the case leaves it", w.unit, out)
	}
	_, err = runtimeCmd(w.t, prog, "rm", "-f", w.unit)
	return err
}

// fake replaces the instance with a container of the unit name on its network that runs
// the probe with args, or the image of the unit on the credentials of dir.
func (w *unitWorld) fake(dir string, args ...string) {
	w.t.Helper()
	if err := w.removeUnit("docker"); err != nil {
		w.t.Fatal(err)
	}
	a := []string{"run", "-d", "--name", w.unit, "--label", caseLabel + "=" + w.kernel, "--network", w.unit}
	if dir != "" {
		a = append(a, "--user", "65532:65532", "--mount", "type=bind,src="+dir+",dst=/aiops/identity,readonly",
			"-e", "AIOPS_REMOTE_LISTEN=0.0.0.0:7443", "-e", "AIOPS_REMOTE_CREDENTIALS=/aiops/identity", "--entrypoint", "./echoer-remote", w.imageRef())
	} else {
		a = append(append(a, "--mount", "type=bind,src="+w.home+"/fake,dst=/fake,readonly", w.probe), args...)
	}
	docker(w.t, a...)
}

// tempDir is a new directory that the case removes when it ends, whose path the value of
// a --mount of docker reads whole: none of its characters is a comma, as the name of a
// subtest in the path of t.TempDir can hold.
func (w *unitWorld) tempDir() string {
	w.t.Helper()
	dir, err := os.MkdirTemp("", "u3-case-")
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// copyDir copies the files of the directory of the home rel into a new directory that the
// user of a unit reads, and returns it.
func (w *unitWorld) copyDir(rel string) string {
	w.t.Helper()
	dir := w.tempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	es, err := os.ReadDir(filepath.Join(w.home, filepath.FromSlash(rel)))
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(w.home, filepath.FromSlash(rel), e.Name()))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644)
		}
		if err != nil {
			w.t.Fatal(err)
		}
	}
	return dir
}

// with is w for the body of a case.
func (w *unitWorld) with(tb testing.TB) *unitWorld {
	c := *w
	c.t = tb
	return &c
}

// start runs plugin start of the plugin, fails the case unless it exits 0, and returns
// its stderr.
func (w *unitWorld) start() string {
	w.t.Helper()
	return w.ctl("plugin", "start", w.id).errOut
}

// active waits for the row of the plugin to be ACTIVE in the kernel.
func (w *unitWorld) active() {
	w.t.Helper()
	w.until(time.Minute, w.row+" ACTIVE", func(s teststate.State, _ string) bool { return rowState(s, w.row) == "ACTIVE" })
}

// refused checks both copies of the first-party reason (ADR-061 decisions
// 52 and 61): the failed row in the final result and the new log entry.
func (w *unitWorld) refused(want string) {
	w.t.Helper()
	logged := strings.ReplaceAll(want, `"`, `\"`)
	before := strings.Count(w.kernelLog(), logged)
	if r := w.try(w.env["PWD"], "plugin", "enable", w.row, "--profile", "u"); r.code != 1 || !strings.Contains(r.errOut, "rolled back") ||
		!strings.Contains(r.errOut, "row "+w.row+" fail: "+want) {
		w.t.Errorf("enable: exit %d, stderr %q; want the row rolled back", r.code, r.errOut)
	}
	if after := strings.Count(w.kernelLog(), logged); after <= before {
		w.t.Errorf("the kernel logs no more %q than it did (%d)", want, before)
	}
}

// kernelLog is what the kernel container wrote.
func (w *unitWorld) kernelLog() string {
	prog := "docker"
	if w.podman {
		prog = "podman"
	}
	out, _ := runtimeCmd(w.t, prog, "logs", w.kernel)
	return out
}

// gone holds that no container and no network of the unit name are left and that the
// kernel container is attached to neither.
func (w *unitWorld) gone(after string) {
	w.t.Helper()
	if _, err := runtimeCmd(w.t, "docker", "container", "inspect", w.unit); err == nil {
		w.t.Errorf("after %s a container %s is left", after, w.unit)
	}
	if _, err := runtimeCmd(w.t, "docker", "network", "inspect", w.unit); err == nil {
		w.t.Errorf("after %s the network %s is left", after, w.unit)
	}
	if nets := docker(w.t, "inspect", "--format", "{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", w.kernel); strings.Contains(nets, w.unit) {
		w.t.Errorf("after %s the kernel container is on %q", after, nets)
	}
}

// unitCases are the cases of the unit, in the order in which they run on one site; each
// starts where the one before ended, with the row enabled and ACTIVE.
var unitCases = []struct {
	name string
	body func(w *unitWorld)
}{
	// Row 3 of ADR-061 decision 52, then step C3 of ADR-063 decision 27; and the three
	// cases of ADR-047 decision 53: the kernel booted before install wrote the line and
	// answers from it, a rolled-back enable leaves the attempt value as it was, and one
	// that passes leaves another.
	{"enable before start, start, then enable", func(w *unitWorld) {
		before := w.attempt()
		w.refused(`the instance of ` + w.id + ` did not answer: run "aiopsctl plugin start ` + w.id + `"`)
		if a := w.attempt(); a != before || a == "" {
			w.t.Errorf("a rolled-back enable left the attempt %q; it was %q", a, before)
		}
		if out := w.start(); !strings.Contains(out, "started "+w.id+": "+w.imageRef()) || !strings.Contains(out, "kernel container "+w.kernel+": attached") ||
			strings.Contains(out, "waiting 5 s after the first attach") {
			w.t.Errorf("plugin start: %q; want started and the kernel container attached with no wait", out)
		}
		if out := w.start(); !strings.Contains(out, "running "+w.id) || !strings.Contains(out, "already attached") {
			w.t.Errorf("a second plugin start: %q; want running and already attached", out)
		}
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
		if a := w.attempt(); a == before || len(a) != 32 {
			w.t.Errorf("enable left the attempt %q; it was %q", a, before)
		}
	}},
	// The running unit: the digest that the artifact pins, the user of the template, as
	// neither root nor the site user on the host, the one bind, and a network that holds
	// the instance and the kernel container alone (step C3; ADR-047 decisions 30 to 32).
	{"the running unit", func(w *unitWorld) {
		_, digest, _ := strings.Cut(w.imageRef(), "@")
		got := docker(w.t, "inspect", "--format", "{{.Image}} {{.Config.User}} {{.State.Pid}} {{len .Mounts}}{{range .Mounts}} {{.Source}} {{.Destination}} {{.RW}}{{end}}", w.unit)
		f := strings.Fields(got)
		if want := filepath.Join(w.home, "remote", "instances", "example", "echoer-remote"); len(f) != 7 || f[0] != digest || f[1] != "65532:65532" || f[3] != "1" ||
			f[4] != want || f[5] != "/aiops/identity" || f[6] != "false" {
			w.t.Fatalf("the container reads %q; want %s, 65532:65532 and the one bind of %s, read-only", got, digest, want)
		}
		status, _ := os.ReadFile("/proc/" + f[2] + "/status")
		for _, l := range strings.Split(string(status), "\n") {
			if v, ok := strings.CutPrefix(l, "Uid:"); ok {
				if uid := strings.Fields(v)[0]; uid == "0" || uid == strconv.Itoa(os.Getuid()) {
					w.t.Errorf("the host sees the instance as the uid %s", uid)
				}
			}
		}
		if got, want := w.members(), strings.Join(slices.Sorted(slices.Values([]string{w.kernel, w.unit})), " "); got != want {
			w.t.Errorf("the members of %s: %q; want %q", w.unit, got, want)
		}
		if got := docker(w.t, "network", "inspect", "--format", "{{.Internal}} {{.EnableIPv6}}", w.unit); got != "true false" {
			w.t.Errorf("the network reads %q; want internal with no IPv6", got)
		}
	}},
	// Points 1 to 4 of ADR-047 decision 32 from inside the instance, in its network
	// namespace: no address outside the network, no listener of the host on the gateway
	// of the network or on another address of the host, no name outside the network, and
	// no listener of the kernel.
	{"the network from inside the instance", func(w *unitWorld) {
		ln, err := net.Listen("tcp", "0.0.0.0:0")
		if err != nil {
			w.t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
		targets := []string{"1.1.1.1:443", "8.8.8.8:53"}
		addrs, _ := net.InterfaceAddrs()
		for _, a := range addrs {
			if p, ok := a.(*net.IPNet); ok && p.IP.To4() != nil && !p.IP.IsLoopback() {
				targets = append(targets, net.JoinHostPort(p.IP.String(), port))
			}
		}
		for _, gw := range strings.Fields(docker(w.t, "network", "inspect", "--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}", w.unit)) {
			targets = append(targets, net.JoinHostPort(gw, port))
		}
		kernel := strings.Split(docker(w.t, "inspect", "--format", "{{with index .NetworkSettings.Networks \""+w.unit+"\"}}{{.IPAddress}}{{end}}", w.kernel), "/")[0]
		for _, p := range []string{"80", "443", "7443", "8080", w.admin} {
			targets = append(targets, net.JoinHostPort(kernel, p))
		}
		if out := w.probeIn("container:"+w.unit, "65532:65532", nil, append([]string{"dial"}, targets...)...); strings.Contains(out, ": open") || strings.Count(out, "\n")+1 != len(targets) {
			w.t.Errorf("from inside the instance, of %d targets:\n%s", len(targets), out)
		}
		if out := w.probeIn("container:"+w.unit, "65532:65532", nil, "lookup", "example.com", "registry-1.docker.io"); !strings.Contains(out, "example.com: lookup") || !strings.Contains(out, "registry-1.docker.io: lookup") {
			w.t.Errorf("the resolver of the network answers a name outside it:\n%s", out)
		}
	}},
	// The user of the instance reads its three files and opens no other path of the
	// home: not remote/kernel/, not another directory and not run/admin.json (ADR-041
	// decision 37).
	{"the files that the user of the instance opens", func(w *unitWorld) {
		inst := filepath.Join(w.home, "remote", "instances", "example", "echoer-remote")
		out := w.probeIn("none", "65532:65532", []string{"type=bind,src=" + inst + ",dst=/aiops/identity,readonly", "type=bind,src=" + w.home + ",dst=" + w.home + ",readonly"},
			"open", "/aiops/identity/key.pem", "/aiops/identity/cert.pem", "/aiops/identity/kernel.pem", filepath.Join(w.home, "remote", "kernel", "key.pem"),
			filepath.Join(w.home, "remote", "kernel"), filepath.Join(w.home, "bundles"), filepath.Join(w.home, "run", "admin.json"), inst)
		if n := strings.Count(out, "\n") + 1; n != 8 {
			w.t.Errorf("the probe answered %d lines of 8:\n%s", n, out)
		}
		for _, l := range strings.Split(out, "\n") {
			if ok := strings.HasSuffix(l, ": ok"); ok != strings.HasPrefix(l, "/aiops/identity/") {
				w.t.Errorf("the user of the instance: %s", l)
			}
		}
	}},
	// The instance refuses, before any Hello, a dial in plaintext and one that holds
	// another key than the kernel's, and accepts the kernel's pair (ADR-041 decision 21).
	{"a dial without the kernel's pair", func(w *unitWorld) {
		other := w.tempDir()
		if err := os.Chmod(other, 0o755); err != nil {
			w.t.Fatal(err)
		}
		mustPair(w.t, other)
		kernel, addr := w.copyDir("remote/kernel"), w.unit+":7443"
		if out := w.probeIn(w.unit, "", nil, "plain", addr); out != "closed" {
			w.t.Errorf("a dial in plaintext: %q; want the instance to close it", out)
		}
		for dir, want := range map[string]string{"-": "refused", other: "refused", kernel: "accepted"} {
			var m []string
			if dir != "-" {
				m = []string{"type=bind,src=" + dir + ",dst=" + dir + ",readonly"}
			}
			if out := w.probeIn(w.unit, "", m, "tls", addr, dir); !strings.HasPrefix(out, want) {
				w.t.Errorf("a TLS dial with %s: %q; want %s", dir, out, want)
			}
		}
	}},
	// plugin disable revokes and stops: no container, no network, the kernel container
	// attached to neither; plugin start makes a new credential and the three again, and
	// enable reaches ACTIVE on it; an instance that still holds the old key opens no
	// stream; and start with no pin on a running unit restarts it on new files (ADR-041
	// decisions 26 and 37; ADR-047 decisions 37 and 41).
	{"disable, start and enable", func(w *unitWorld) {
		old, pin := w.copyDir("remote/instances/example/echoer-remote"), w.file("remote/pins/example/echoer-remote/cert.pem")
		if r := w.ctl("plugin", "disable", w.row, "--profile", "u"); strings.Contains(r.errOut, "not stopped") {
			w.t.Errorf("disable: %q", r.errOut)
		}
		w.gone("plugin disable")
		if w.file("remote/pins/example/echoer-remote/cert.pem") != "" {
			w.t.Error("plugin disable left the pin")
		}
		if out := w.start(); !strings.Contains(out, "a new credential was made for "+w.id) || !strings.Contains(out, "started "+w.id) || !strings.Contains(out, "attached") {
			w.t.Errorf("plugin start after disable: %q", out)
		}
		if p := w.file("remote/pins/example/echoer-remote/cert.pem"); p == "" || p == pin {
			w.t.Error("plugin start made no new pin")
		}
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
		// The proxy refuses an instance that still holds the old key as not the pinned
		// instance, before any stream. The restart policy may give the row up on those
		// refusals, so the row is then disabled and enabled again, which arms it anew.
		refusal := "the peer at the endpoint of " + w.id + " is not the pinned instance"
		seen := strings.Count(w.kernelLog(), refusal)
		w.fake(old)
		for end := time.Now().Add(2 * time.Minute); strings.Count(w.kernelLog(), refusal) <= seen; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				w.t.Fatalf("the kernel logs no refusal %q of the instance of the old key within 2m", refusal)
			}
		}
		docker(w.t, "rm", "-f", w.unit)
		w.ctl("plugin", "disable", w.row, "--profile", "u")
		w.start()
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
		pin = w.file("remote/pins/example/echoer-remote/cert.pem")
		if err := os.Remove(filepath.Join(w.home, "remote", "pins", "example", "echoer-remote", "cert.pem")); err != nil {
			w.t.Fatal(err)
		}
		if out := w.start(); !strings.Contains(out, "restarted "+w.id) || !strings.Contains(out, "a new credential was made") {
			w.t.Errorf("plugin start with no pin on a running unit: %q; want restarted on a new credential", out)
		}
		if p := w.file("remote/pins/example/echoer-remote/cert.pem"); p == "" || p == pin || p != w.file("remote/instances/example/echoer-remote/cert.pem") {
			w.t.Error("plugin start with no pin wrote no new pair")
		}
	}},
	// Row 4 of ADR-061 decision 52: a listener in plaintext at the endpoint, and one of
	// another identity, roll the enable back with the text of each.
	{"the identity at the endpoint", func(w *unitWorld) {
		w.ctl("plugin", "disable", w.row, "--profile", "u")
		w.start()
		fake := filepath.Join(w.home, "fake")
		if err := os.MkdirAll(fake, 0o755); err != nil {
			w.t.Fatal(err)
		}
		defer os.RemoveAll(fake)
		mustPair(w.t, fake)
		pin := certFingerprint(w.t, w.file("remote/pins/example/echoer-remote/cert.pem"))
		saw := certFingerprint(w.t, w.file("fake/cert.pem"))
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"listen", "7443"}, "the peer at the endpoint of " + w.id + " did not complete the TLS handshake"},
			{[]string{"listen", "7443", "/fake/cert.pem", "/fake/key.pem"}, "the peer at the endpoint of " + w.id + " is not the pinned instance: expected " + pin + ", saw " + saw},
		} {
			w.fake("", c.args...)
			w.refused(c.want)
		}
		docker(w.t, "rm", "-f", w.unit)
		w.start()
	}},
	// plugin renew-kernel restarts a running unit on the new pair, which then refuses the
	// old kernel pair and accepts the new; an instance left running on the old kernel.pem
	// refuses the next dial of the proxy with the text of row 4 (ADR-061 decisions 70 and
	// 73).
	{"renew-kernel", func(w *unitWorld) {
		oldKernel, oldInstance := w.copyDir("remote/kernel"), w.copyDir("remote/instances/example/echoer-remote")
		if out := w.ctl("plugin", "renew-kernel").errOut; !strings.Contains(out, "a new kernel pair was made for "+w.home) || !strings.Contains(out, "restarted "+w.id+": "+w.imageRef()) {
			w.t.Errorf("renew-kernel: %q", out)
		}
		newKernel, addr := w.copyDir("remote/kernel"), w.unit+":7443"
		for dir, want := range map[string]string{oldKernel: "refused", newKernel: "accepted"} {
			if out := w.probeIn(w.unit, "", []string{"type=bind,src=" + dir + ",dst=" + dir + ",readonly"}, "tls", addr, dir); !strings.HasPrefix(out, want) {
				w.t.Errorf("a TLS dial with the kernel pair of %s: %q; want %s", dir, out, want)
			}
		}
		w.fake(oldInstance)
		fp := certFingerprint(w.t, w.file("remote/kernel/cert.pem"))
		w.refused("the peer at the endpoint of " + w.id + " refused the kernel's certificate " + fp)
		docker(w.t, "rm", "-f", w.unit)
		w.start()
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
	}},
	// What plugin start refuses, each with the object named, and nothing started where
	// the network was there before it (ADR-047 decisions 36, 41 and 50).
	{"what plugin start refuses", func(w *unitWorld) {
		w.ctl("plugin", "disable", w.row, "--profile", "u")
		// The case starts with no unit, whatever the case before it left: a disable of a
		// row that is disabled already stops nothing.
		for _, args := range [][]string{{"rm", "-f", w.unit}, {"network", "disconnect", w.unit, w.kernel}, {"network", "rm", w.unit}} {
			_, _ = runtimeCmd(w.t, "docker", args...)
		}
		isolated := []string{"--internal", "-o", "com.docker.network.bridge.gateway_mode_ipv4=isolated", "-o", "com.docker.network.bridge.gateway_mode_ipv6=isolated"}
		other := filepath.Join(w.tempDir(), "instance")
		if err := os.MkdirAll(other, 0o755); err != nil {
			w.t.Fatal(err)
		}
		of := "a network named " + w.unit + " exists and is not the network of the unit of " + w.id + " of " + w.home + ": "
		for _, c := range []struct {
			network []string
			name    string
			run     []string
			want    string
		}{
			{nil, "", nil, of + "it is not internal: nothing was started"},
			{[]string{"--internal"}, "", nil, of + "the host holds the address"},
			{isolated, w.unit + "-third", []string{w.probe, "listen", "1"}, of + w.unit + "-third is a member and is neither the instance nor the kernel container of " + w.home + ": nothing was started"},
			{isolated, w.unit, []string{w.probe, "listen", "7443"}, "a container named " + w.unit + " runs and is not the unit of " + w.id + " of " + w.home},
			{isolated, w.unit, []string{"--user", "65532:65532", "--mount", "type=bind,src=" + other + ",dst=/aiops/identity,readonly", "--entrypoint", "./echoer-remote", w.imageRef()},
				"a container named " + w.unit + " runs and is not the unit of " + w.id + " of " + w.home},
		} {
			docker(w.t, append(append([]string{"network", "create"}, c.network...), w.unit)...)
			if c.run != nil {
				docker(w.t, append([]string{"run", "-d", "--name", c.name, "--label", caseLabel + "=" + w.kernel, "--network", w.unit}, c.run...)...)
			}
			r := w.try(w.env["PWD"], "plugin", "start", w.id)
			if r.code != 1 || !strings.Contains(r.errOut, c.want) {
				w.t.Errorf("plugin start on %q %q: exit %d, stderr %q; want %q", c.network, c.run, r.code, r.errOut, c.want)
			}
			if c.name != w.unit && w.running() {
				w.t.Errorf("plugin start on %q started the instance", c.network)
			}
			if c.name != "" {
				docker(w.t, "rm", "-f", c.name)
			}
			docker(w.t, "network", "rm", w.unit)
		}
		compose := filepath.Join(w.home, "remote", "units", "example", "echoer-remote", "compose.yaml")
		b, err := os.ReadFile(compose)
		if err != nil {
			w.t.Fatal(err)
		}
		_, digest, _ := strings.Cut(w.imageRef(), "@")
		if err := os.WriteFile(compose, []byte(strings.Replace(string(b), digest, "sha256:"+strings.Repeat("0", 64), 1)), 0o600); err != nil {
			w.t.Fatal(err)
		}
		if r := w.try(w.env["PWD"], "plugin", "start", w.id); r.code != 1 || !strings.Contains(r.errOut, "is not what install renders for the locked artifact: compose.yaml differs") {
			w.t.Errorf("plugin start of a fragment of another digest: exit %d, stderr %q", r.code, r.errOut)
		}
		if err := os.WriteFile(compose, b, 0o600); err != nil {
			w.t.Fatal(err)
		}
		w.start()
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
	}},
	// plugin disable while the kernel container is stopped, which no process then runs:
	// the outcome not-running keeps the change, the stop detaches the stopped kernel
	// container from the network of the unit before the network goes, and the kernel
	// container starts again (ADR-047 decision 37; ADR-061 decision 49).
	{"disable with the kernel container stopped", func(w *unitWorld) {
		docker(w.t, "stop", w.kernel)
		for _, f := range []string{"status.json", teststate.File} {
			_ = os.Remove(filepath.Join(w.home, "run", f))
		}
		if r := w.ctl("plugin", "disable", w.row, "--profile", "u"); !strings.Contains(r.errOut, "not-running") || strings.Contains(r.errOut, "not stopped") {
			w.t.Errorf("disable with no process: %q; want not-running and the unit stopped", r.errOut)
		}
		if out, err := runtimeCmd(w.t, "docker", "start", w.kernel); err != nil {
			w.t.Errorf("the kernel container does not start after plugin disable: %v: %s", err, out)
			_, _ = runtimeCmd(w.t, "docker", "network", "disconnect", "-f", w.unit, w.kernel)
			docker(w.t, "start", w.kernel)
		}
		w.gone("plugin disable with the kernel container stopped")
		w.until(2*time.Minute, "the kernel runs u again and takes plugin operations", reachable)
		w.start()
		w.ctl("plugin", "enable", w.row, "--profile", "u")
		w.active()
	}},
	{"the instance of another home", anotherHome},
	// plugin remove of the last profile stops the unit before its files go: no container,
	// no network, the kernel container attached to neither, and no file of the unit, the
	// instance, the pin, the line or the kernel's pair (ADR-047 decisions 35 and 37).
	{"remove", func(w *unitWorld) {
		if r := w.ctl("plugin", "remove", w.id, "--profile", "u"); strings.Contains(r.errOut, "not stopped") {
			w.t.Errorf("remove: %q", r.errOut)
		}
		w.gone("plugin remove")
		for _, rel := range []string{"remote/units/example/echoer-remote", "remote/instances/example/echoer-remote", "remote/pins/example/echoer-remote", "remote/kernel"} {
			if _, err := os.Stat(filepath.Join(w.home, filepath.FromSlash(rel))); err == nil {
				w.t.Errorf("plugin remove left %s", rel)
			}
		}
		if w.attempt() != "" {
			w.t.Error("plugin remove left the line of the endpoint table")
		}
	}},
}

// A container of the unit name that binds another directory is the instance of another
// home on the engine, and no unit of this home: plugin disable and plugin renew-kernel
// give not-running, exit 0, print no command, and leave it and its network (ADR-047
// decisions 33, 37 and 46; ADR-061 decisions 49 and 73). The row is enabled, so the
// disable revokes the credential and stops the unit; the instance of this home is
// gone and the container of the other home stands on the network of the unit name.
func anotherHome(w *unitWorld) {
	other := filepath.Join(w.tempDir(), "instance")
	if err := os.MkdirAll(other, 0o755); err != nil {
		w.t.Fatal(err)
	}
	docker(w.t, "rm", "-f", w.unit)
	docker(w.t, "run", "-d", "--name", w.unit, "--label", caseLabel+"="+w.kernel, "--network", w.unit, "--mount", "type=bind,src="+other+",dst=/aiops/identity,readonly", w.probe, "listen", "7443")
	// plugin disable prints no line of a unit that was not running; renew-kernel says so.
	for _, c := range [][2]string{{"plugin disable " + w.row + " --profile u", ""}, {"plugin renew-kernel", "not running " + w.id + ":"}} {
		args, want := c[0], c[1]
		r := w.try(w.env["PWD"], strings.Fields(args)...)
		if r.code != 0 || !strings.Contains(r.errOut, want) || strings.Contains(r.errOut, "docker stop") || strings.Contains(r.errOut, "docker restart") || !w.running() {
			w.t.Errorf("aiopsctl %s beside the instance of another home: exit %d, stderr %q; want exit 0, %q, no command and that instance left running", args, r.code, r.errOut, want)
		}
	}
	docker(w.t, "rm", "-f", w.unit)
	_, _ = runtimeCmd(w.t, "docker", "network", "disconnect", w.unit, w.kernel)
	docker(w.t, "network", "rm", w.unit)
	w.start()
	w.ctl("plugin", "enable", w.row, "--profile", "u")
	w.active()
}

// mustPair writes a key pair on P-256 and its certificate into dir as key.pem and
// cert.pem, readable by the user of a unit: an identity that no pin names.
func mustPair(t testing.TB, dir string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	p8, perr := x509.MarshalPKCS8PrivateKey(k)
	if err = errors.Join(err, perr); err == nil {
		err = errors.Join(os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644),
			os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8}), 0o644))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// certFingerprint is the SHA-256 of the DER form of the certificate of the PEM text, in
// hexadecimal, as a pin names it (ADR-041 decision 21).
func certFingerprint(t testing.TB, text string) string {
	t.Helper()
	blk, _ := pem.Decode([]byte(text))
	if blk == nil {
		t.Fatalf("no certificate in %q", text)
	}
	return fmt.Sprintf("%x", sha256.Sum256(blk.Bytes))
}

// TestRemoteRuntimeUnits runs the cases of the unit, in order, on one site.
func TestRemoteRuntimeUnits(t *testing.T) {
	remoteRuntime(t)
	w := newUnitWorld(t, false)
	for _, c := range unitCases {
		t.Run(c.name, func(t *testing.T) { c.body(w.with(t)) })
	}
}
