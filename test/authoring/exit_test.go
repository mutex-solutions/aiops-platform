// SPDX-License-Identifier: Apache-2.0

// Package authoring is the S2a exit test (ADR-060 decisions 30 and 31), which make
// s2a-exit and the CI jobs s2a-exit and s2a-exit-local run.
//
// It first builds what a release pipeline would build, with throwaway keys: the module
// proxy of the exit, a directory that serves the root and SDK modules of this repository
// at one pre-release version that no tag carries, with their served go.mod copies, and
// the modules of their build list (ADR-060 decisions 21 and 40); the test release of
// test/release/dist.yaml, built in two phases by the builder from those modules, its
// manifest signed with a throwaway release key (ADR-060 decisions 28 and 38; ADR-020
// decision 13); and the registry of the exit, the pinned distribution image run inside
// the job, which receives the release image, the builder image and the release
// artifact (ADR-047 decision 4). Nothing is published outside the test, and every key,
// container, volume, network and image it makes is removed with it (ADR-057 decision 5).
//
// The environments, the pipeline and the OCI helpers are the shared harness of
// test/internal/exitenv (G5-D5; ADR-063 decision 27); this file holds the steps, which
// call it with the S2a flags and the host's programs.
//
// It then drives three environments, each run as containers on a network of its own
// (exitenv.Exit.Networks; the owner's answer of 2026-11-26) that reaches the registry
// and, from the author's repository, the module proxy, which a container serves
// from its directory, and nothing else: the author's repository, with a Go toolchain and
// the aiopsctl of the test release; the pack author's machine, with that aiopsctl alone;
// and the clean machine, with that aiopsctl and a container runtime, whose builds read
// the module proxy's directory and run on the builder image, or with
// AIOPS_EXIT_BUILDER=local on the pinned toolchain module that the module proxy serves
// (the second job). The container runtime of an environment, the clean machine's and,
// on the image path, the author's, is a daemon of its own on the environment's network
// (exitenv.Machine.StartRuntime), so what it pulls and the containers it runs reach
// no more than the environment does. The case networks holds each network to that. Every step A1 to
// A3, P1, C1 to C6, D1 and D2 passes only as decision 30 states it, and the kernel of
// steps C3 to C6 runs in the container form of ADR-047 decision 15. The cases of
// decision 31 that the exit reaches run beside them: plugin smoke of A2's plugin, plugin
// verify of A3's artifact, of P1's pack and of a copy of the pack whose fixture changed,
// and a site build that departs from the release bindings and accepts a licence outside
// the allow-list. So do the built-binary cases of ADR-061 and ADR-062 that need these
// environments: the help of the built aiopsctl, the release aiopsctl on a home after
// dist use, in-process code installed into the profile cli, and the refusals of plugin
// disable of a row of aiops-cli in cli, of reload-socket and of reload.
//
// It needs the pinned toolchain module in the module cache and a container runtime, so
// -short skips it, and make s2a-exit fails when it skips.
package authoring

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/templates"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

// version is the version at which the exit serves the modules of the repository: a
// pre-release that no tag of the repository carries (ADR-060 decision 40).
const version = "v0.2.0-s2a.exit"

// The fixture names of the exit: the module of the echoer of A3 and D1, the id of the
// pack of P1, and the note that names the builder image.
const (
	builderPinned = "the builder image"
	echoModule    = "example.com/acme/echo"
	packID        = "globex/connector-echo"
)

// exit holds the S2a fixtures beside the shared release pipeline.
type exit struct {
	*exitenv.Exit
	t        *testing.T
	Shipped  fs.FS  // bundles and profiles of the release
	GPL      string // licence text for the departing build
	PackSpec string // pack that P1 pushed, by digest
}

func TestS2aExit(t *testing.T) {
	if testing.Short() {
		t.Skip("the S2a exit builds the test release and drives three environments; make s2a-exit runs it")
	}
	b := cmp.Or(os.Getenv("AIOPS_EXIT_BUILDER"), "image")
	if b != "image" && b != "local" {
		t.Fatalf("AIOPS_EXIT_BUILDER is %q: image, the s2a-exit job, or local, the s2a-exit-local job", b)
	}
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skipf("no container runtime answers docker version (%v): the clean machine has one and the registry runs in one; the CI jobs s2a-exit and s2a-exit-local have one", err)
	}
	for _, p := range exitenv.RuntimePrograms {
		if _, err := exec.LookPath(p); err != nil {
			t.Skipf("no %s on PATH (%v): the container runtime of an environment is a daemon of the job's container runtime of its own; the CI jobs s2a-exit and s2a-exit-local have one", p, err)
		}
	}
	gomodcache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(strings.TrimSpace(string(gomodcache)), "cache", "download", builder.Toolchain, "@v", builder.ToolchainVersion+".zip")); err != nil {
		t.Skipf("the module cache holds no %s@%s: go mod download it to run the exit (make s2a-exit does)", builder.Toolchain, builder.ToolchainVersion)
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	x := &exit{Exit: exitenv.NewExit(t, repo, b), t: t}
	x.Shipped = dist.Shipped()
	x.GPL = filepath.Join(strings.TrimSpace(string(gomodcache)), "github.com", "google", "licenseclassifier", "v2@v2.0.0", "assets", "License", "GPL-2.0", "license.txt")
	input, err := os.ReadFile(filepath.Join(repo, "test", "release", "dist.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	registry := x.StartRegistry()
	x.BuildRelease(input, version, exitenv.InProcess(templates.Registries...))
	exitnet := x.Exitnet()
	netd := x.Image(map[string]string{"exitnet": exitnet})
	netns := x.Networks(registry, netd, exitenv.Access{Name: "author", Registry: true, Proxy: true},
		exitenv.Access{Name: "packer", Registry: true}, exitenv.Access{Name: "clean", Registry: true})
	daemon := exitenv.Engine{Image: x.Image(exitenv.Programs(t, map[string]string{"exitnet": exitnet}, exitenv.RuntimePrograms...)),
		Binds: exitenv.Bound(x.Proxy)}

	// The image of the author's repository and of the pack author's machine holds the
	// test release's aiopsctl alone. The author's containers also have, read-only, the
	// host's Go toolchain and the system directories that hold the host's programs, a C
	// compiler for -race among them, as on an author's computer, with the module proxy's
	// directory, the module source that plugin smoke builds from, and, on the image path,
	// a container runtime of their own, which plugin smoke runs the builder image on. Its
	// go command resolves modules through the module proxy at http://proxy.
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	goroot := strings.TrimSpace(string(out))
	ctl := x.Image(map[string]string{"bin/aiopsctl": x.AIOPSctl})
	system := []string{"/usr"}
	for _, d := range []string{"/lib", "/lib32", "/lib64", "/libx32"} {
		if _, err := os.Stat(d); err == nil {
			system = append(system, d)
		}
	}
	author := x.NewMachine("author", ctl, netns["author"], "/bin:"+goroot+"/bin:/usr/local/bin:/usr/bin", exitenv.Bound(append(system, goroot, x.Proxy)...))
	if x.Builder == "image" {
		author.StartRuntime(daemon)
	}
	packer := x.NewMachine("packer", ctl, netns["packer"], "/bin", nil)
	// The clean machine's image holds that aiopsctl and the host's docker client, with
	// the shared libraries it loads; its containers have a container runtime of their
	// own, the module proxy's directory and the release's signed manifest. Its only
	// module reader is the builder, which takes that directory and refuses a GOPROXY that
	// names a URL until L14 clears (ADR-044 decision 7), so its GOPROXY names the
	// directory.
	home := filepath.Join(x.Root, "clean", "site", "home")
	clean := x.NewMachine("clean", x.Image(exitenv.Programs(t, map[string]string{"bin/aiopsctl": x.AIOPSctl}, "docker")), netns["clean"], "/bin",
		exitenv.Bound(x.Proxy, x.Signed), "GOPROXY=file://"+x.Proxy, "AIOPS_HOME="+home)
	clean.StartRuntime(daemon)
	if err := os.MkdirAll(filepath.Dir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	x.isolated(netd, author, packer, clean)

	a := x.author(author)
	x.pack(packer)
	x.cleanMachine(clean, author, packer, a, home)
}

// isolated is the case of the owner's answer of 2026-11-26 on the environments: each
// reaches the registry by its host and port, the author's repository reaches the module
// proxy at http://proxy, and none reaches anything else: not the module proxy from the
// pack author's machine (ADR-060 decision 30) or from the clean machine, whose builder
// reads the module proxy's directory (ADR-060 decision 21), not a public address, and
// not a port that the host listens on, at each of its addresses or on the loopback
// interface. Nor does a container that the container runtime of an environment runs,
// the clean machine's and, on the image path, the author's: on the network of the
// runtime's own host it reaches what the environment reaches, and on its default
// network nothing. The pack author's machine holds aiopsctl alone. netd is the image
// of exitnet.
func (x *exit) isolated(netd string, author, packer, clean *exitenv.Machine) {
	x.t.Run("networks", func(t *testing.T) {
		l, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
		addrs, err := net.InterfaceAddrs()
		if err != nil {
			t.Fatal(err)
		}
		host := []string{net.JoinHostPort("127.0.0.1", port)}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				host = append(host, net.JoinHostPort(n.IP.String(), port))
			}
		}
		for _, m := range []*exitenv.Machine{author, packer, clean} {
			m.T = t
			defer func() { m.T = x.t }()
			want := map[string]bool{x.Reg: true, "proxy:80": m.Name == "author", "1.1.1.1:443": false}
			for _, a := range host {
				want[a] = false
			}
			addrs := slices.Sorted(maps.Keys(want))
			check := func(from string, got map[string]string, want func(string) bool) {
				for _, a := range addrs {
					if g := got[a]; g == "" || (g == "connected") != want(a) {
						t.Errorf("%s dials %s: %q; want it %s", from, a, g, map[bool]string{true: "connected", false: "not connected"}[want(a)])
					}
				}
			}
			check("the "+m.Name, m.Dial(addrs...), func(a string) bool { return want[a] })
			if m.Runtime {
				img := m.Load(netd)
				check("a container of the "+m.Name+" on its runtime's host network", m.DialFrom(img, "host", addrs...), func(a string) bool { return want[a] })
				check("a container of the "+m.Name+" on its runtime's default network", m.DialFrom(img, "", addrs...), func(string) bool { return false })
			}
		}
		if got := packer.Holds(); !slices.Equal(got, []string{"bin/aiopsctl"}) {
			t.Errorf("the pack author's machine holds %v; want aiopsctl alone", got)
		}
	})
}

// authored is what the author's repository made.
type authored struct {
	dir      string // the plugin's directory
	key      string // the author's public key file
	spec     string // the artifact of A3 in the registry
	digest   string
	sum      string // the module's h1 sum
	unserved string // the copy of D1
	copySum  string // the sum of the copy's module
	foreign  string // the copy of D2
	watchSum string // the sum of the module of the departing plugin acme/watch
}

// author runs steps A1 to A3, and makes the copies of D1 and D2 and runs plugin smoke
// on the plugin of A2 (ADR-060 decision 31).
func (x *exit) author(m *exitenv.Machine) authored {
	t := x.t
	var a authored
	a.dir = filepath.Join(m.Work, "echo")
	t.Run("A1", func(t *testing.T) {
		m.T = t
		r := m.Must("", "aiopsctl", "plugin", "new", "echoers", "acme/echo", "--lang", "go")
		if !strings.Contains(r.ErrOut, "wrote "+filepath.Join(a.dir, "plugin.go")) {
			t.Errorf("plugin new names no plugin.go it wrote:\n%s", r.ErrOut)
		}
		gomod := exitenv.Read(t, filepath.Join(a.dir, "go.mod"))
		if strings.Contains(gomod, "replace") || !strings.Contains(gomod, "github.com/mutex-solutions/aiops-platform/sdk "+version) {
			t.Errorf("the skeleton's go.mod holds a replace line or no require of the SDK at %s:\n%s", version, gomod)
		}
		m.Run(a.dir, "aiopsctl", "plugin", "check", "--write")
		if !strings.Contains(exitenv.Read(t, filepath.Join(a.dir, "plugin.yaml")), "# --- generated by plugingen") {
			t.Errorf("plugin check --write wrote no generated half:\n%s", exitenv.Read(t, filepath.Join(a.dir, "plugin.yaml")))
		}
		m.Must(a.dir, "go", "mod", "tidy")
		r = m.Run(a.dir, "aiopsctl", "plugin", "check")
		var failed []string
		for _, l := range strings.Split(r.ErrOut, "\n") {
			if id, ok := strings.CutSuffix(strings.TrimSpace(l), ": the obligation failed"); ok {
				failed = append(failed, id)
			}
		}
		if r.Code != 1 || !strings.Contains(r.ErrOut, "step 5 conformance: fail\n") || !slices.Equal(failed, echoers.Obligations) {
			t.Errorf("plugin check of the skeleton: exit %d, the failed obligations %v; want step 5 failing each of %v once", r.Code, failed, echoers.Obligations)
		}
	})
	t.Run("A2", func(t *testing.T) {
		m.T = t
		exitenv.Write(t, filepath.Join(a.dir, "internal", "echo", "echo.go"), exitenv.Read(t, filepath.Join("testdata", "echo.go")))
		r := m.Must(a.dir, "aiopsctl", "plugin", "check", "--json")
		var rep operations.CheckReport
		if err := json.Unmarshal([]byte(r.Out), &rep); err != nil {
			t.Fatalf("plugin check --json: %v\n%s", err, r.Out)
		}
		exitenv.Write(t, filepath.Join(m.Root, "check.json"), r.Out) // the report is kept
		want := []string{"pass", "pass", "pass", "pass", "pass", "not applicable", "pass", "not applicable"}
		var got []string
		for _, s := range rep.Steps {
			got = append(got, s.Outcome)
		}
		if !slices.Equal(got, want) || len(rep.Attestation) == 0 {
			t.Errorf("plugin check of the filled-in echoer: steps %v, want %v, with an attestation", got, want)
		}
		if len(rep.Steps) == 8 && !slices.ContainsFunc(rep.Steps[3].Diagnostics, func(d launch.Diagnostic) bool {
			return d.Warning && strings.Contains(d.Text, "TestTwoTenants skipped and did not run")
		}) {
			t.Errorf("step 4 reports no case of question Q7 that did not run: %+v", rep.Steps[3])
		}
	})
	t.Run("A3", func(t *testing.T) {
		m.T = t
		m.Must("", "aiopsctl", "key", "generate", "author")
		a.key = filepath.Join(m.Work, "author.pub")
		out, unsigned := filepath.Join(m.Work, "artifact"), filepath.Join(m.Work, "unsigned")
		m.Must(a.dir, "aiopsctl", "plugin", "pack", "--out", out)
		exitenv.CopyDir(t, out, unsigned)
		m.Must(a.dir, "aiopsctl", "plugin", "sign", "--key", filepath.Join(m.Work, "author.key"), "--out", out)
		art, layers := exitenv.ArtifactOf(t, out)
		a.digest = art.Digest.String()
		man := string(layers[exitenv.LayerManifest])
		if !strings.Contains(man, "requires:\n  pluginApi: ") || !strings.Contains(man, "  definitions:\n    echoers: [\"0.2\"]") {
			t.Errorf("the artifact's manifest carries no generated requires of echoers 0.2:\n%s", man)
		}
		if rows := exitenv.BundleRows(t, layers[exitenv.LayerBundle]); len(rows) != 1 || rows[0]["enabled"] != false {
			t.Errorf("the artifact's bundle holds %v; want one disabled row", rows)
		}
		var mod struct{ Path, Version, Sum string }
		if err := json.Unmarshal(layers[exitenv.LayerModule], &mod); err != nil || mod.Path != echoModule || mod.Version != "v0.1.0" {
			t.Errorf("module.json %s: %v", layers[exitenv.LayerModule], err)
		}
		// The author publishes the module, at the version its artifact names, through the
		// exit's module proxy (ADR-060 decision 40).
		if a.sum = modsrc.Zip(t, x.Proxy, echoModule, "v0.1.0", a.dir); a.sum != mod.Sum {
			t.Errorf("module.json names the sum %s, and the module zip of the author's directory is %s", mod.Sum, a.sum)
		}
		st := exitenv.AttestationOf(t, out, art)
		if want := map[string]any{"version": "0.2", "suite": 5.0, "halves": []any{"obligations"}}; !exitenv.JSONEqual(st.Predicate.Definitions["echoers"], want) ||
			st.Subject != art.Digest.Encoded() || st.Name != "acme/echo@0.1.0" || !slices.Contains(st.Predicate.NotRun, "TestTwoTenants") {
			t.Errorf("the attestation %+v; want acme/echo@0.1.0 at %s, echoers at 0.2 with suite revision 5 and the obligations half, and TestTwoTenants not run",
				st, art.Digest.Encoded())
		}
		a.spec = strings.TrimSpace(m.Must(a.dir, "aiopsctl", "plugin", "push", x.Reg+"/acme/echo", "--out", out).Out)
		if a.spec != "oci://"+x.Reg+"/acme/echo@"+a.digest {
			t.Errorf("plugin push printed %q; want the spec by digest of %s", a.spec, a.digest)
		}

		// D1's copy: the echoer whose requires names echoers 0.3, which the release does
		// not serve, made without plugin check: its module and its artifact, attested by
		// the author so that only the version differs, signed by plugin sign.
		cp := filepath.Join(m.Work, "copy")
		exitenv.CopyDir(t, a.dir, cp)
		exitenv.Write(t, filepath.Join(cp, "plugin.yaml"), strings.Replace(exitenv.Read(t, filepath.Join(cp, "plugin.yaml")), `echoers: ["0.2"]`, `echoers: ["0.3"]`, 1))
		// The module source that serves the copy's module, which the clean machine copies.
		src := filepath.Join(m.Work, "copy-source")
		modsrc.LinkTree(t, x.Proxy, src)
		esc := filepath.Join(src, "example.com", "acme", "echo", "@v")
		for _, ext := range []string{".zip", ".mod", ".info"} {
			if err := os.Remove(filepath.Join(esc, "v0.1.0"+ext)); err != nil {
				t.Fatal(err)
			}
		}
		a.copySum = modsrc.Zip(t, src, echoModule, "v0.1.0", cp)
		d1 := filepath.Join(m.Work, "unserved")
		exitenv.Rewrite(t, unsigned, d1, map[string]func([]byte) []byte{
			exitenv.LayerManifest: func([]byte) []byte { return []byte(exitenv.Read(t, filepath.Join(cp, "plugin.yaml"))) },
			exitenv.LayerModule:   func(b []byte) []byte { return bytes.Replace(b, []byte(a.sum), []byte(a.copySum), 1) },
			exitenv.LayerSBOM:     func(b []byte) []byte { return bytes.Replace(b, []byte(a.sum), []byte(a.copySum), 1) },
		}, func(defs map[string]any) { defs["echoers"].(map[string]any)["version"] = "0.3" })
		m.Must(a.dir, "aiopsctl", "plugin", "sign", "--key", filepath.Join(m.Work, "author.key"), "--out", d1)
		a.unserved = strings.TrimSpace(m.Must(a.dir, "aiopsctl", "plugin", "push", x.Reg+"/acme/echo-unserved", "--out", d1).Out)

		// D2's copy: the artifact of A3 and its signature, with the attestation, signed by
		// the author, of another artifact: one whose SBOM differs, so that its statement
		// differs from A3's in the subject digest alone.
		other := filepath.Join(m.Work, "other")
		exitenv.Rewrite(t, unsigned, other, map[string]func([]byte) []byte{exitenv.LayerSBOM: func(b []byte) []byte { return append(b, '\n') }}, nil)
		m.Must(a.dir, "aiopsctl", "plugin", "sign", "--key", filepath.Join(m.Work, "author.key"), "--out", other)
		d2 := filepath.Join(m.Work, "foreign")
		exitenv.CopyDir(t, out, d2)
		exitenv.SwapAttestation(t, d2, other)
		a.foreign = strings.TrimSpace(m.Must(a.dir, "aiopsctl", "plugin", "push", x.Reg+"/acme/echo-foreign", "--out", d2).Out)
		if a.foreign != "oci://"+x.Reg+"/acme/echo-foreign@"+a.digest {
			t.Errorf("the copy of D2 is %s; want the artifact of A3, %s", a.foreign, a.digest)
		}
	})
	// plugin smoke on the plugin of A2 against the test release (ADR-060 decisions 31 and
	// 58, reading 1): the test-only profile boots with every row of aiops-core ACTIVE
	// but reload-socket, which the patch of smoke disables, and the echo row waiting for
	// echoers, which no row of the profile provides.
	// The builder reads the module proxy's directory that --modcache names and refuses a
	// GOPROXY that names a URL until L14 clears (ADR-044 decision 7; ADR-060 decision 21),
	// so plugin smoke runs with GOPROXY naming that directory. The profile holds aiops-base
	// too, whose rows need both test stores (ADR-064 decisions 34 and 37).
	t.Run("smoke", func(t *testing.T) {
		m.T = t
		r := m.With("GOPROXY=file://"+x.Proxy).Must(a.dir, append([]string{"aiopsctl", "plugin", "smoke", ".", "--against", x.Release, "--modcache", x.Proxy, "--builder", x.Builder},
			x.SmokeStores(t, m)...)...)
		for _, want := range []string{"row clock: ACTIVE\n", "row config-refs: ACTIVE\n", "row loader: ACTIVE\n", "row readiness: ACTIVE\n",
			"row reload: ACTIVE\n", "row restart-policy: ACTIVE\n", "row secrets: ACTIVE\n", "row blob-s3: ACTIVE\n", "row echo: PENDING and waits for echoers\n"} {
			if !strings.Contains(r.Out, want) {
				t.Errorf("plugin smoke --builder %s printed no %q", x.Builder, want)
			}
		}
	})
	// The module of a site's plugin that departs from the release (ADR-060 decision 31):
	// an echoer that also wants reload, a key that the release binds to its own
	// consumers, under GPL-2.0-only, a licence outside the allow-list, so that a site
	// lists it in bindings and acceptLicenses. Its generated half is written as plugin
	// check --write writes it, and its module is published through the module proxy. It
	// wants the key rather than needs it, so that its tests mount it with the echoers
	// fake alone, as the template's tests do.
	t.Run("departing", func(t *testing.T) {
		m.T = t
		m.Must("", "aiopsctl", "plugin", "new", "echoers", "acme/watch", "--lang", "go")
		dir := filepath.Join(m.Work, "watch")
		exitenv.Write(t, filepath.Join(dir, "internal", "echo", "echo.go"), exitenv.Read(t, filepath.Join("testdata", "echo.go")))
		exitenv.Write(t, filepath.Join(dir, "plugin.go"), strings.NewReplacer(
			"Inject:    []kernel.Dep{kernel.Need(echoers.Key)},", "Inject:    []kernel.Dep{kernel.Need(echoers.Key), kernel.Want(reload.Key)},",
			"\t\"github.com/mutex-solutions/aiops-platform/sdk/kernel\"", "\treload \"github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0\"\n\t\"github.com/mutex-solutions/aiops-platform/sdk/kernel\"",
		).Replace(exitenv.Read(t, filepath.Join(dir, "plugin.go"))))
		exitenv.Write(t, filepath.Join(dir, "plugin.yaml"), strings.Replace(exitenv.Read(t, filepath.Join(dir, "plugin.yaml")), "license: Apache-2.0", "license: GPL-2.0-only", 1))
		exitenv.Write(t, filepath.Join(dir, "LICENSE"), exitenv.Read(t, x.GPL))
		m.Run(dir, "aiopsctl", "plugin", "check", "--write")
		m.Must(dir, "go", "mod", "tidy")
		if man := exitenv.Read(t, filepath.Join(dir, "plugin.yaml")); !strings.Contains(man, "{key: reload, major: 0, as: want}") {
			t.Fatalf("the generated half of acme/watch uses no reload:\n%s", man)
		}
		a.watchSum = modsrc.Zip(t, x.Proxy, "example.com/acme/watch", "v0.1.0", dir)
	})
	m.T = t
	return a
}

// pack runs step P1 on the pack author's machine, and the help of the cli row on the
// built aiopsctl (ADR-061 decision 31, T3).
func (x *exit) pack(m *exitenv.Machine) {
	t := x.t
	t.Run("help", func(t *testing.T) {
		m.T = t
		r := m.Must("", "aiopsctl", "help")
		for _, c := range []string{"dist build", "dist sign", "dist use", "key generate", "plugin new", "plugin check", "plugin smoke", "plugin pack",
			"plugin sign", "plugin push", "plugin inspect", "plugin verify", "plugin gate", "plugin install", "plugin enable", "plugin disable",
			"plugin remove", "profile init", "profile render", "profile sanitize", "profile verify", "trust add"} {
			if !strings.Contains(r.Out, c) {
				t.Errorf("aiopsctl help lists no %s", c)
			}
		}
	})
	t.Run("P1", func(t *testing.T) {
		m.T = t
		m.Must("", "aiopsctl", "plugin", "new", "connector", packID, "--plugin", "aiops/example-echoer")
		dir := filepath.Join(m.Work, "connector-echo")
		if b := exitenv.Read(t, filepath.Join(dir, "bundle.yaml")); !strings.Contains(b, `{id: example-echoer, plugin: aiops/example-echoer, roles: [api, worker], enabled: false, config: {"name":"loud","prefix":"LOUD "}}`) {
			t.Errorf("plugin new connector wrote no disabled row of the instantiable echoer with its first example:\n%s", b)
		}
		r := m.Run(dir, "aiopsctl", "plugin", "check")
		var failed []string
		for _, l := range strings.Split(r.ErrOut, "\n") {
			if id, ok := strings.CutSuffix(strings.TrimSpace(l), ": the obligation failed"); ok {
				failed = append(failed, id)
			}
		}
		if r.Code != 1 || !slices.Equal(failed, echoers.Obligations) {
			t.Errorf("plugin check of the fresh pack: exit %d, the failed obligations %v; want each of %v once", r.Code, failed, echoers.Obligations)
		}
		exitenv.CopyDir(t, filepath.Join("testdata", "pack"), dir)
		m.Must(dir, "aiopsctl", "plugin", "check")
		m.Must("", "aiopsctl", "key", "generate", "packer")
		out := filepath.Join(m.Work, "artifact")
		m.Must(dir, "aiopsctl", "plugin", "pack", "--out", out)
		m.Must(dir, "aiopsctl", "plugin", "sign", "--key", filepath.Join(m.Work, "packer.key"), "--out", out)
		x.PackSpec = strings.TrimSpace(m.Must(dir, "aiopsctl", "plugin", "push", x.Reg+"/"+packID, "--out", out).Out)
		if !strings.HasPrefix(x.PackSpec, "oci://"+x.Reg+"/"+packID+"@sha256:") {
			t.Errorf("plugin push printed %q", x.PackSpec)
		}
	})
	m.T = t
}

// cleanMachine runs steps C1 to C6, D1 and D2 on the clean machine, with the cases of
// decision 31 that need it.
func (x *exit) cleanMachine(m *exitenv.Machine, author, packer *exitenv.Machine, a authored, home string) {
	t := x.t
	site := filepath.Join(m.Root, "site")
	run := filepath.Join(home, "run")
	siteCtl := filepath.Join(site, "build", "aiopsctl", "aiopsctl")
	// What the author and the pack author hand to the clean machine is copied into its
	// directory: the author's, with the author's public key and the module source of
	// D1's copy, and the pack author's public key.
	fromAuthor := filepath.Join(m.Work, "from-author")
	ok := t.Run("C1", func(t *testing.T) {
		m.T = t
		exitenv.CopyDir(t, author.Work, fromAuthor)
		exitenv.Write(t, filepath.Join(m.Work, "from-packer", "packer.pub"), exitenv.Read(t, filepath.Join(packer.Work, "packer.pub")))
		m.Must("", "aiopsctl", "key", "generate", "site")
		m.Must("", "aiopsctl", "trust", "add", filepath.Join(fromAuthor, "author.pub"), "--ids", "acme/*", "--runtimes", "inproc")
		m.Must("", "aiopsctl", "trust", "add", filepath.Join(m.Work, "from-packer", "packer.pub"), "--ids", "globex/*")
		m.Must("", "aiopsctl", "trust", "add", "site.pub", "--distribution")
		tr := exitenv.Read(t, filepath.Join(home, "trust.yaml"))
		pemLines := strings.Split(exitenv.Read(t, filepath.Join(m.Work, "site.pub")), "\n")
		for _, want := range []string{"ids: [acme/*]\n    runtimes: [inproc]\n", "ids: [globex/*]\n", "distributions:\n  - key: release\n", pemLines[1]} {
			if !strings.Contains(tr, want) {
				t.Errorf("trust.yaml lacks %q:\n%s", want, tr)
			}
		}
		if st, err := os.Stat(run); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("the home's run/ is %v, %v; aiopsctl creates it with mode 0700 (ADR-047 decision 14)", st, err)
		}
		r := m.Must("", "aiopsctl", "plugin", "inspect", a.spec)
		if !strings.Contains(r.Out, "id: acme/echo\n") || !strings.Contains(r.Out, "row echo: plugin acme/echo, config ") || !strings.Contains(r.Out, "runtimes: [inproc]\n") {
			t.Errorf("plugin inspect of the echoer printed no row of acme/echo:\n%s", r.Out)
		}
		r = m.Must("", "aiopsctl", "plugin", "inspect", x.PackSpec)
		if !strings.Contains(r.Out, `row example-echoer: plugin aiops/example-echoer, config {"name":"loud","prefix":"LOUD "}`) || !strings.Contains(r.Out, "content: README.md\n") {
			t.Errorf("plugin inspect of the pack printed no row, config and content path:\n%s", r.Out)
		}
	})
	if !ok {
		return
	}
	// D1 and D2 at plugin gate --against and at plugin install, before dist use, where
	// install evaluates every clause of decision 17 but the module clause of check 5, and
	// D1 at dist build: each denial names one check, and no site file changes.
	denies := func(t *testing.T, check int, dir string, args ...string) {
		t.Helper()
		before := exitenv.HomeAndDirs(t, home, dir)
		r := m.Run(dir, args...)
		got := exitenv.DeniedChecks(r.Out + r.ErrOut)
		if r.Code != 1 || !slices.Equal(got, []int{check}) {
			t.Errorf("%s: exit %d, denied by checks %v; want exit 1 and check %d alone", strings.Join(args, " "), r.Code, got, check)
		}
		if c := exitenv.Changed(before, exitenv.HomeAndDirs(t, home, dir)); len(c) > 0 {
			t.Errorf("%s changed %v", strings.Join(args, " "), c)
		}
	}
	t.Run("D1", func(t *testing.T) {
		m.T = t
		denies(t, 2, m.Work, "aiopsctl", "plugin", "gate", a.unserved, "--against", x.Signed)
		denies(t, 2, m.Work, "aiopsctl", "plugin", "install", a.unserved, "--profile", "dev")
		dir := filepath.Join(m.Root, "unserved")
		exitenv.Write(t, filepath.Join(dir, "dist.yaml"), fmt.Sprintf("release: %s\nplugins:\n  - {module: %s, version: v0.1.0, sum: %s}\n", x.Release, echoModule, a.copySum))
		denies(t, 2, dir, "aiopsctl", "dist", "build", "dist.yaml", "--modcache", filepath.Join(fromAuthor, "copy-source"), "--builder", x.Builder)
	})
	t.Run("D2", func(t *testing.T) {
		m.T = t
		denies(t, 10, m.Work, "aiopsctl", "plugin", "gate", a.foreign, "--against", x.Signed)
		denies(t, 10, m.Work, "aiopsctl", "plugin", "install", a.foreign, "--profile", "dev")
	})
	// plugin verify on the artifact of A3 and on the pack of P1, and on a copy of the
	// pack whose fixture changed after signing (ADR-060 decision 31). Verify of
	// in-process code builds with the local toolchain until the builder image takes a
	// request of verify (ADR-060 decision 46, second note of 2026-11-25).
	t.Run("verify", func(t *testing.T) {
		m.T = t
		r := m.Must("", "aiopsctl", "plugin", "verify", a.spec, "--against", x.Release, "--modcache", x.Proxy, "--builder", "local")
		if !strings.Contains(r.Out, "step suites: pass: ") {
			t.Errorf("plugin verify of the echoer passed no step suites:\n%s", r.Out)
		}
		r = m.Must("", "aiopsctl", "plugin", "verify", x.PackSpec)
		if !strings.Contains(r.Out, "step suites: pass: ") {
			t.Errorf("plugin verify of the pack passed no step suites:\n%s", r.Out)
		}
		changedPack := filepath.Join(m.Work, "changed")
		exitenv.CopyDir(t, filepath.Join(packer.Work, "artifact"), changedPack)
		art, _ := exitenv.ArtifactOf(t, changedPack)
		var fixtures ocispec.Descriptor
		for _, l := range exitenv.ManifestOf(t, changedPack, art).Layers {
			if l.MediaType == exitenv.LayerFixtures {
				fixtures = l
			}
		}
		file := filepath.Join(changedPack, "blobs", "sha256", fixtures.Digest.Encoded())
		b := []byte(exitenv.Read(t, file))
		b[len(b)/2] ^= 1
		exitenv.Write(t, file, string(b))
		r = m.Run("", "aiopsctl", "plugin", "verify", changedPack)
		if r.Code != 1 || !strings.Contains(r.Out+r.ErrOut, fixtures.Digest.String()) {
			t.Errorf("plugin verify of a pack whose fixture changed after signing: exit %d; want exit 1 naming the fixtures layer %s", r.Code, fixtures.Digest)
		}
	})
	// C2: install of in-process code answers rebuild-required with the dist.yaml lines
	// and changes no file; dist build passes every check of decision 22 on the path of
	// the job, and builds the same bytes on the other path (ADR-044 decision 3); dist
	// sign and dist use record the site as the signer; install, run again with the
	// site's aiopsctl, appends the bundle with the row disabled.
	ok = t.Run("C2", func(t *testing.T) {
		m.T = t
		before := exitenv.HomeAndDirs(t, home, m.Work)
		r := m.Run("", "aiopsctl", "plugin", "install", a.spec, "--profile", "dev")
		lines := "plugins:\n  - {module: " + echoModule + ", version: v0.1.0, sum: " + a.sum + "}\n"
		if r.Code != 1 || r.Out != lines || !strings.Contains(r.ErrOut, "rebuild-required") || len(exitenv.DeniedChecks(r.Out+r.ErrOut)) > 0 {
			t.Errorf("plugin install of in-process code: exit %d, stdout %q; want exit 1, rebuild-required and the lines %q", r.Code, r.Out, lines)
		}
		// Install before dist use evaluates every clause of decision 17 but the module
		// clause of check 5 and the licence check, which reads a build list, and of the
		// checks of S2b the clauses that need a connection or a profile with tenants
		// (ADR-063 decision 16), and each clause it evaluates passes.
		if got, want := exitenv.Clauses(r.ErrOut), []string{"1: pass", "2: pass", "3: pass", "3 digest: not-evaluated", "3 registrations: not-evaluated",
			"4: pass", "5: pass", "5 module: not-evaluated", "6: not-evaluated", "7: pass", "8: pass", "9: pass", "9 profile: not-evaluated",
			"10: pass"}; !slices.Equal(got, want) {
			t.Errorf("plugin install of in-process code printed the clauses %v; want %v", got, want)
		}
		if c := exitenv.Changed(before, exitenv.HomeAndDirs(t, home, m.Work)); len(c) > 0 {
			t.Errorf("plugin install answering rebuild-required changed %v", c)
		}
		exitenv.Write(t, filepath.Join(site, "dist.yaml"), "release: "+x.Release+"\n"+r.Out)
		r = m.Must(site, "aiopsctl", "dist", "build", "dist.yaml", "--modcache", x.Proxy, "--builder", x.Builder)
		exitenv.Passed(t, r, echoModule)
		for _, f := range []string{"aiops/aiops", "aiops/NOTICE", "aiops/aiops.spdx.json", "aiops/THIRD_PARTY_LICENSES/golang.org/toolchain/LICENSE",
			"aiops/THIRD_PARTY_LICENSES/" + echoModule + "/LICENSE", "aiopsctl/aiopsctl", "aiopsctl/bootstrap.sql", "image/index.json", "distribution.yaml"} {
			if _, err := os.Stat(filepath.Join(site, "build", filepath.FromSlash(f))); err != nil {
				t.Errorf("dist build wrote no %s: %v", f, err)
			}
		}
		names := exitenv.ImageFiles(t, filepath.Join(site, "build", "image"))
		for _, f := range []string{"aiops", "NOTICE", "aiops.spdx.json", "THIRD_PARTY_LICENSES/" + echoModule + "/LICENSE"} {
			if !names[f] {
				t.Errorf("the image that dist build wrote holds no %s", f)
			}
		}
		d, err := boot.ReadDistribution("distribution.yaml", []byte(exitenv.Read(t, filepath.Join(site, "build", "distribution.yaml"))))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := d.Plugins["acme/echo"]; !ok || !slices.ContainsFunc(d.Serves.Definitions["echoers"], func(s boot.ServedDefinition) bool { return s.Version == "0.2" }) {
			t.Errorf("the signed manifest holds no acme/echo or serves no echoers 0.2: %v", d.Serves.Definitions)
		}
		// The path comparison of ADR-044 decision 3: the same inputs on the other path
		// write the same files, the licence reports, the SBOMs and the binaries among them.
		other := map[string]string{"image": "local", "local": "image"}[x.Builder]
		again := filepath.Join(m.Root, "again")
		exitenv.Write(t, filepath.Join(again, "dist.yaml"), exitenv.Read(t, filepath.Join(site, "dist.yaml")))
		exitenv.Passed(t, m.Must(again, "aiopsctl", "dist", "build", "dist.yaml", "--modcache", x.Proxy, "--builder", other), echoModule)
		l, o := exitenv.Contents(t, filepath.Join(site, "build")), exitenv.Contents(t, filepath.Join(again, "build"))
		for p, sum := range l {
			if o[p] != sum {
				t.Errorf("%s differs between the %s path and the %s path", p, x.Builder, other)
			}
		}
		if len(l) != len(o) {
			t.Errorf("the %s path wrote %d files and the %s path %d", x.Builder, len(l), other, len(o))
		}
		m.Must(site, "aiopsctl", "dist", "sign", filepath.Join(site, "build", "image"), "--key", filepath.Join(m.Work, "site.key"))
		r = m.Must(site, "aiopsctl", "dist", "use", filepath.Join(site, "build", "image"))
		if !strings.Contains(r.ErrOut, "restart-required: image") {
			t.Errorf("dist use answered no restart-required for the image:\n%s", r.ErrOut)
		}
		if cur := strings.TrimSpace(exitenv.Read(t, filepath.Join(home, "verified", "current"))); cur != d.Digest {
			t.Errorf("verified/current is %q; dist use recorded no %s", cur, d.Digest)
		}
		rec := exitenv.Read(t, filepath.Join(home, "verified", "sha256-"+strings.TrimPrefix(d.Digest, "sha256:"), "record.yaml"))
		if !strings.Contains(rec, exitenv.KeyID(t, filepath.Join(m.Work, "site.pub"))) {
			t.Errorf("the record of dist use names no site key as the signer:\n%s", rec)
		}
		// The rows of the toy dispatcher, the toy caller and teststate of the test release
		// enter dev through the profile layer of the home (ADR-060 decision 38).
		exitenv.Write(t, filepath.Join(home, "profiles", "dev", "aiops.patch.yml"), "- insert:\n"+
			"    - {id: state, plugin: aiops-test/test-state, roles: [api]}\n"+
			"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api, worker]}\n"+
			"    - {id: caller, plugin: aiops/example-caller, roles: [api, worker]}\n")
		r = m.Must("", siteCtl, "plugin", "install", a.spec, "--profile", "dev")
		if !strings.Contains(r.ErrOut, "copied the shipped profile dev to profiles/dev/profile.yaml") {
			t.Errorf("install into a home with no dev did not say it copied the shipped one:\n%s", r.ErrOut)
		}
		dev, err := fs.ReadFile(x.Shipped, "profiles/dev/profile.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := exitenv.Read(t, filepath.Join(home, "profiles", "dev", "profile.yaml")), strings.Replace(string(dev), "bundles: [aiops-core, aiops-base, aiops-selfhost]\n", "bundles: [aiops-core, aiops-base, aiops-selfhost, acme/echo]\n", 1); got != want {
			t.Errorf("profiles/dev/profile.yaml of the home is %q; want %q", got, want)
		}
		if b := exitenv.Read(t, filepath.Join(home, "bundles", "acme", "echo", "bundle.yaml")); !strings.Contains(b, "enabled: false") {
			t.Errorf("the bundle install kept holds no disabled row:\n%s", b)
		}
		x.afterDistUse(t, m, home, a)
	})
	if !ok {
		return
	}
	// A site whose dist.yaml adds a consumer of reload, a key that the release binds, and
	// accepts GPL-2.0-only, outside the allow-list, for the departing plugin acme/watch
	// (ADR-060 decision 31): dist build passes, the signed manifest records both, and the
	// site's aiopsctl, on a home that trusts the site key and uses that build, prints both
	// at its boot and profile verify reports the departure.
	t.Run("departures", func(t *testing.T) {
		m.T = t
		dir := filepath.Join(m.Root, "departing")
		exitenv.Write(t, filepath.Join(dir, "dist.yaml"), exitenv.Read(t, filepath.Join(site, "dist.yaml"))+
			"  - {module: example.com/acme/watch, version: v0.1.0, sum: "+a.watchSum+"}\n"+
			"bindings:\n  consumers:\n    reload: [acme/watch]\nacceptLicenses: [GPL-2.0-only]\n")
		exitenv.Passed(t, m.Must(dir, "aiopsctl", "dist", "build", "dist.yaml", "--modcache", x.Proxy, "--builder", x.Builder), echoModule, "example.com/acme/watch")
		d, err := boot.ReadDistribution("distribution.yaml", []byte(exitenv.Read(t, filepath.Join(dir, "build", "distribution.yaml"))))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(d.AcceptLicenses, "GPL-2.0-only") || !slices.ContainsFunc(d.Site.Consumers, func(b boot.Binding) bool { return b.Key == "reload" && slices.Contains(b.Plugins, "acme/watch") }) {
			t.Errorf("the signed manifest records acceptLicenses %v and the site's consumers %+v", d.AcceptLicenses, d.Site.Consumers)
		}
		h := m.With("AIOPS_HOME=" + filepath.Join(m.Root, "departing-home"))
		h.Must("", "aiopsctl", "trust", "add", filepath.Join(m.Work, "site.pub"), "--distribution")
		h.Must(dir, "aiopsctl", "dist", "sign", filepath.Join(dir, "build", "image"), "--key", filepath.Join(m.Work, "site.key"))
		h.Must(dir, "aiopsctl", "dist", "use", filepath.Join(dir, "build", "image"))
		// Each stream on its own: the report of profile verify on stdout, and what boot
		// prints at the boot of the site's aiopsctl on stderr.
		r := h.Must("", filepath.Join(dir, "build", "aiopsctl", "aiopsctl"), "profile", "verify")
		if want := "the site adds consumers of reload: acme/watch"; !slices.Contains(strings.Split(r.Out, "\n"), want) {
			t.Errorf("profile verify of the departing site reported no line %q on stdout:\n%s", want, r.Out)
		}
		for _, want := range []string{"bindings: the site adds consumers of reload: acme/watch", "licence: the distribution accepts GPL-2.0-only"} {
			if !slices.Contains(strings.Split(r.ErrOut, "\n"), want) {
				t.Errorf("the boot of the departing site's aiopsctl printed no line %q on stderr:\n%s", want, r.ErrOut)
			}
		}
	})
	// The kernel in the container form of ADR-047 decision 15: the image that image.yaml
	// names, run by the host with the home bound read-only at its path, run/ bound
	// read-write over it, the user of the home and AIOPS_HOME.
	kernel := x.StartKernel(t, home)
	state := func(t *testing.T, ok func(teststate.State) bool) teststate.State {
		t.Helper()
		var s teststate.State
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			b, err := os.ReadFile(filepath.Join(run, teststate.File))
			if err == nil && json.Unmarshal(b, &s) == nil && ok(s) {
				return s
			}
		}
		t.Fatalf("the state of the kernel never met the step: %+v\n%s", s, kernel.Logs(t))
		return s
	}
	state(t, func(s teststate.State) bool { return s.Ready && rowState(s, "reload-socket") == "ACTIVE" })
	if st, err := os.Stat(filepath.Join(run, "status.json")); err != nil || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		t.Errorf("run/status.json, written by the kernel in its container, is %v, %v; want it owned by the home's owner (ADR-047 decision 15)", st, err)
	}
	t.Run("C3", func(t *testing.T) {
		m.T = t
		r := m.Must("", siteCtl, "plugin", "install", x.PackSpec, "--profile", "dev")
		if r.Out != "" || !strings.Contains(r.ErrOut, "result passed, generation ") {
			t.Errorf("install of the pack into the running process answered %q", r.Out)
		}
		_, digest, _ := strings.Cut(x.PackSpec, "@")
		if b := exitenv.Read(t, filepath.Join(home, "profiles", "dev", "plugins.lock")); !strings.Contains(b, "{id: "+packID+", digest: "+digest+", content: sha256:") {
			t.Errorf("plugins.lock of dev holds no %s at %s with its content:\n%s", packID, digest, b)
		}
		if got := exitenv.Read(t, filepath.Join(home, "content", "globex", "connector-echo", "README.md")); got != exitenv.Read(t, filepath.Join("testdata", "pack", "content", "README.md")) {
			t.Errorf("the content install unpacked is %q", got)
		}
		if got := exitenv.Read(t, filepath.Join(home, "profiles", "dev", "profile.yaml")); !strings.Contains(got, "bundles: [aiops-core, aiops-base, aiops-selfhost, acme/echo, "+packID+"]\n") {
			t.Errorf("profiles/dev/profile.yaml is %q; want the pack's bundle appended", got)
		}
		if b := exitenv.Read(t, filepath.Join(home, "bundles", "globex", "connector-echo", "bundle.yaml")); strings.Contains(b, "enabled: true") || !strings.Contains(b, "enabled: false") {
			t.Errorf("the pack's bundle holds a row that is not disabled:\n%s", b)
		}
		if id := kernel.Running(t); id != kernel.ID {
			t.Errorf("the kernel container is %s, not %s: an install with no rebuild restarts nothing", id, kernel.ID)
		}
	})
	t.Run("C4", func(t *testing.T) {
		m.T = t
		for _, row := range []string{"echo:echo", "connector-echo:example-echoer"} {
			r := m.Must("", siteCtl, "plugin", "enable", row, "--profile", "dev")
			var gen uint64
			var dg string
			_, line, ok := strings.Cut(r.ErrOut, "result passed, generation ")
			if _, err := fmt.Sscanf(line, "%d, digest %s\n", &gen, &dg); r.Out != "" || !ok || err != nil {
				t.Fatalf("plugin enable %s printed stdout %q, stderr %q, not the final result passed on stderr: %v", row, r.Out, r.ErrOut, err)
			}
			s := state(t, func(s teststate.State) bool {
				return s.Reload != nil && s.Reload.Generation >= gen && rowState(s, row) == "ACTIVE"
			})
			if s.Reload.Generation != gen || s.Reload.Status != "passed" || s.Reload.Digest != dg {
				t.Errorf("plugin enable %s names generation %d and digest %s; test-state reports %+v", row, gen, dg, s.Reload)
			}
		}
		s := state(t, func(s teststate.State) bool { return true })
		for _, r := range s.Rows {
			if r.State != "ACTIVE" {
				t.Errorf("the row %s of the composition is %s %s, not ACTIVE", r.ID, r.Mount, r.State)
			}
		}
	})
	t.Run("C5", func(t *testing.T) {
		m.T = t
		msg := []byte("hello from the exit")
		tmp := filepath.Join(run, ".call.json")
		exitenv.Write(t, tmp, string(msg))
		if err := os.Rename(tmp, filepath.Join(run, "call.json")); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("%x", sha256.Sum256(msg))
		var o struct {
			Request string
			Echoers map[string]struct{ Reply, Error string }
		}
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline) && o.Request != want; time.Sleep(25 * time.Millisecond) {
			if b, err := os.ReadFile(filepath.Join(run, "call.result.json")); err == nil {
				_ = json.Unmarshal(b, &o)
			}
		}
		got := map[string]string{}
		for name, r := range o.Echoers {
			got[name] = r.Reply + r.Error
		}
		if w := map[string]string{"echo": "echo: " + string(msg), "loud": "LOUD " + string(msg)}; o.Request != want || !maps.Equal(got, w) {
			t.Errorf("the caller's round %s answered %v; want %v", o.Request, got, w)
		}
	})
	// C6: the composition holds no policy row and no tenant row: its rows are those of
	// aiops-core, aiops-base and aiops-selfhost, of the site's profile layer and of the two
	// artifacts, none of a policy definition, and each plugin's manifest in the signed
	// manifest of the site has the scope process alone.
	t.Run("C6", func(t *testing.T) {
		m.T = t
		s := state(t, func(s teststate.State) bool { return true })
		d, err := boot.ReadDistribution("distribution.yaml", []byte(exitenv.Read(t, filepath.Join(site, "build", "distribution.yaml"))))
		if err != nil {
			t.Fatal(err)
		}
		var plugins []string
		for _, r := range s.Rows {
			if r.Plugin == "core:group" {
				continue
			}
			plugins = append(plugins, r.Plugin)
			if man, err := boot.ReadManifest(r.Plugin, d.Plugins[r.Plugin].Manifest, boot.ManifestLenient); err != nil || !slices.Equal(man.Scope, []string{"process"}) {
				t.Errorf("the row %s of %s has the scope %v, %v; want process alone", r.ID, r.Plugin, man.Scope, err)
			}
		}
		slices.Sort(plugins)
		want := []string{"acme/echo", "aiops-test/test-state", "aiops/blob-s3", "aiops/clock", "aiops/config-refs", "aiops/durable", "aiops/events-outbox",
			"aiops/example-caller", "aiops/example-dispatch", "aiops/example-echoer", "aiops/http-server", "aiops/jobs-queue",
			"aiops/kek-local-file", "aiops/kv-postgres", "aiops/limiter", "aiops/readiness", "aiops/reload", "aiops/reload-socket",
			"aiops/restart-policy", "aiops/secrets", "aiops/sidecars-static", "aiops/sql-platform", "aiops/sql-postgres", "aiops/telemetry",
			"aiops/tenant-handle"}
		if !slices.Equal(plugins, want) {
			t.Errorf("the composition's rows are of %v; want %v", plugins, want)
		}
	})
	// What the manager cannot disable (ADR-061 decision 17; ADR-062 decision 12): a row
	// of aiops-cli in the profile cli, reload-socket and reload; each writes nothing and
	// exits 1.
	t.Run("cannot-disable", func(t *testing.T) {
		m.T = t
		for _, args := range [][]string{{"command-plugin", "--profile", "cli"}, {"reload-socket", "--profile", "dev"}, {"reload", "--profile", "dev"}} {
			before := exitenv.HomeAndDirs(t, home)
			r := m.Run("", append([]string{siteCtl, "plugin", "disable"}, args...)...)
			if r.Code != 1 {
				t.Errorf("plugin disable %s: exit %d; want 1", strings.Join(args, " "), r.Code)
			}
			if c := exitenv.Changed(before, exitenv.HomeAndDirs(t, home)); len(c) > 0 {
				t.Errorf("plugin disable %s changed %v", strings.Join(args, " "), c)
			}
		}
	})
	// The site's aiopsctl disables and removes, on the running process, what it enabled
	// and installed (ADR-061 decisions 17 and 26; ADR-062 decision 11): disable of the
	// pack's row and remove of the pack each answer passed, and remove takes the pack's
	// bundle and lock entry out of dev and deletes the files that install kept.
	t.Run("disable-remove", func(t *testing.T) {
		m.T = t
		row := "connector-echo:example-echoer"
		if r := m.Must("", siteCtl, "plugin", "disable", row, "--profile", "dev"); r.Out != "" || !strings.Contains(r.ErrOut, "result passed, generation ") {
			t.Errorf("plugin disable %s answered %q", row, r.Out)
		}
		state(t, func(s teststate.State) bool { return rowState(s, row) == "" })
		if r := m.Must("", siteCtl, "plugin", "remove", packID, "--profile", "dev"); r.Out != "" || !strings.Contains(r.ErrOut, "result passed, generation ") {
			t.Errorf("plugin remove %s answered %q", packID, r.Out)
		}
		if p := exitenv.Read(t, filepath.Join(home, "profiles", "dev", "profile.yaml")) + exitenv.Read(t, filepath.Join(home, "profiles", "dev", "plugins.lock")); strings.Contains(p, packID) {
			t.Errorf("dev still names %s after remove:\n%s", packID, p)
		}
		for _, d := range []string{"bundles", "content"} {
			if _, err := os.Stat(filepath.Join(home, d, "globex", "connector-echo")); err == nil {
				t.Errorf("remove left %s/%s", d, packID)
			}
		}
		state(t, func(s teststate.State) bool {
			return !slices.ContainsFunc(s.Rows, func(r teststate.Row) bool { return strings.HasPrefix(r.ID, "connector-echo") })
		})
	})
}

// afterDistUse runs, on a home after dist use of the site's image, the release aiopsctl
// and the site's (ADR-061 decisions 26 and 40): the release aiopsctl refuses profile
// render, profile verify, plugin install, enable, disable and remove, and still runs
// the other commands; the site's aiopsctl runs them, and installs in-process code into
// the profile cli with its rows disabled.
func (x *exit) afterDistUse(t *testing.T, m *exitenv.Machine, home string, a authored) {
	siteCtl := filepath.Join(m.Root, "site", "build", "aiopsctl", "aiopsctl")
	for _, args := range [][]string{{"profile", "render", "--profile", "dev"}, {"profile", "verify"}, {"plugin", "install", x.PackSpec, "--profile", "dev"},
		{"plugin", "enable", "echo:echo", "--profile", "dev"}, {"plugin", "disable", "echo:echo", "--profile", "dev"}, {"plugin", "remove", "acme/echo", "--profile", "dev"}} {
		before := exitenv.HomeAndDirs(t, home)
		r := m.Run("", append([]string{"aiopsctl"}, args...)...)
		if r.Code != 1 || !strings.Contains(r.ErrOut, "which dist use made current") || !strings.Contains(r.ErrOut, "run the aiopsctl that dist build wrote") {
			t.Errorf("the release aiopsctl, %s, on a home after dist use: exit %d; want 1 and a refusal that names the site's aiopsctl", strings.Join(args, " "), r.Code)
		}
		if c := exitenv.Changed(before, exitenv.HomeAndDirs(t, home)); len(c) > 0 {
			t.Errorf("the release aiopsctl, %s, changed %v", strings.Join(args, " "), c)
		}
	}
	m.Must("", "aiopsctl", "plugin", "inspect", a.spec)
	m.Must("", siteCtl, "profile", "verify")
	m.Must("", siteCtl, "profile", "render", "--profile", "cli")
	r := m.Must("", siteCtl, "plugin", "install", a.spec, "--profile", "cli")
	if got := exitenv.Read(t, filepath.Join(home, "profiles", "cli", "profile.yaml")); !strings.Contains(got, "acme/echo]") {
		t.Errorf("install of in-process code into cli: %q\n%s", got, r.ErrOut)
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
