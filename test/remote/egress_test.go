// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

// The network allow-list of a unit on a container runtime (ADR-047, addition of
// 2026-12-23): the files that install renders for a manifest that lists network entries,
// read from the reviewed fixtures of the renderer with the names, the images and the
// entries of the case in them, run as Compose and as the service manager run them, with
// aiops egress of this tree in the proxy and a probe in the place of the plugin.

// egressProbe is the plugin, its target and its client, a static binary with no module but
// the standard library: wait; serve <port>..., which answers hello; dial <address>... and
// lookup <name>..., one line each; and ask <proxy> <method> <target>, which prints the
// status of the proxy and, through a tunnel, the answer of the target.
const egressProbe = `package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	a := os.Args[2:]
	switch os.Args[1] {
	case "serve":
		for _, p := range a {
			l, err := net.Listen("tcp", ":"+p)
			if err != nil {
				panic(err)
			}
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						panic(err)
					}
					fmt.Fprintln(c, "hello")
					c.Close()
				}
			}()
		}
		fallthrough
	case "wait":
		s := make(chan os.Signal, 1)
		signal.Notify(s, syscall.SIGTERM, os.Interrupt)
		<-s
	case "dial":
		for _, x := range a {
			c, err := net.DialTimeout("tcp", x, 5*time.Second)
			if err == nil {
				c.Close()
			}
			fmt.Println(x, err)
		}
	case "lookup":
		for _, x := range a {
			as, err := net.LookupHost(x)
			fmt.Println(x, as, err != nil)
		}
	case "ask":
		c, err := net.DialTimeout("tcp", a[0], 5*time.Second)
		if err != nil {
			fmt.Println("no proxy:", err)
			return
		}
		c.SetDeadline(time.Now().Add(30 * time.Second))
		target := a[2]
		if a[1] != "CONNECT" {
			target = "http://" + target + "/"
		}
		fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: %s\r\n\r\n", a[1], target, a[2])
		r := bufio.NewReader(c)
		res, err := http.ReadResponse(r, &http.Request{Method: a[1]})
		if err != nil {
			panic(err)
		}
		fmt.Print(res.StatusCode)
		if a[1] == "CONNECT" && res.StatusCode == 200 {
			line, _ := r.ReadString('\n')
			fmt.Print(" ", line)
		}
		fmt.Println()
	}
}
`

// The instance reaches the listed host and port through the proxy and nothing else: the
// proxy refuses another host, another port, a plain GET and a listed host whose address
// lies in a refused range, and without the proxy the instance has no route and no name,
// under Docker with Compose and with the unit files and under the rootless Podman of the
// user with the unit files. AIOPS_REMOTE_RUNTIME names the runtime, docker or podman, as
// make remote-runtime and make systemd-units set it.
func TestRemoteEgress(t *testing.T) {
	prog := os.Getenv("AIOPS_REMOTE_RUNTIME")
	if testing.Short() || prog == "" {
		t.Skip("needs a container runtime; make remote-runtime runs it on Docker and make systemd-units on Podman")
	}
	if prog != "docker" && prog != "podman" {
		t.Fatalf("AIOPS_REMOTE_RUNTIME is %q; the case runs on docker or podman", prog)
	}
	images := egressImages(t, prog)
	forms := []string{"the unit files"}
	if prog == "docker" {
		forms = append(forms, "compose")
	}
	for _, form := range forms {
		t.Run(form, func(t *testing.T) { newEgressUnit(t, prog, images, form == "compose").check() })
	}
}

// try runs a program and returns its output, both streams.
func try(t testing.TB, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func must(t testing.TB, name string, args ...string) string {
	t.Helper()
	out, err := try(t, name, args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

// egressImages imports two images, each with one static program of its own name and nothing else:
// aiops of this tree, that of the site, for the proxy, and the probe, that of the plugin, for the
// instance. The runtime drops them when t ends. They are two as on a site, since the instance has
// its identity below /aiops, where the image of the site has the program.
func egressImages(t *testing.T, prog string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"main.go": egressProbe, "go.mod": "module probe\n\ngo 1.26\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	images := map[string]string{}
	for name, from := range map[string]string{"aiops": filepath.Join("..", "..", "cmd", "aiops"), "probe": dir} {
		bin := filepath.Join(dir, name)
		build := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-trimpath", "-o", bin, "."})...)
		build.Dir, build.Env = from, append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOFLAGS=", "GOWORK=off")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build of %s: %v\n%s", name, err, out)
		}
		data, err := os.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		file := bin + ".tar"
		if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		tag := "localhost/aiops-case-egress-" + name + ":" + random(t)
		must(t, prog, "import", file, tag)
		t.Cleanup(func() { _, _ = try(t, prog, "image", "rm", "-f", tag) })
		images[name] = tag
	}
	return images
}

func random(t testing.TB) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// egressUnit is one unit of the case on the runtime prog.
type egressUnit struct {
	t             testing.TB
	prog, unit    string
	images        map[string]string // of egressImages
	identity, dir string            // the directory that the instance binds, and that of the files of the case
	compose       bool
}

func newEgressUnit(t *testing.T, prog string, images map[string]string, compose bool) *egressUnit {
	u := &egressUnit{t: t, prog: prog, images: images, unit: "remote-plugin-guard-" + random(t), identity: t.TempDir(), dir: t.TempDir(), compose: compose}
	if err := os.Chmod(u.identity, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, c := range []string{u.unit, u.unit + "-egress", u.unit + "-target"} {
			_, _ = try(t, prog, "rm", "-f", c)
		}
		for _, n := range []string{u.unit, u.unit + "-egress"} {
			_, _ = try(t, prog, "network", "rm", n)
		}
	})
	return u
}

// file is the fixture name of the renderer with the unit, the image, the bind and the
// entries of the case, and with refuse in the place of its first refused range.
func (u *egressUnit) file(name, refuse string) string {
	u.t.Helper()
	const example = "remote-plugin-acme--echo-remote-1076b3611030feea"
	b, err := os.ReadFile(filepath.Join("..", "..", "plugins", "operations", "internal", "unit", "testdata", "an-allow-list", strings.ReplaceAll(name, u.unit, example)))
	if err != nil {
		u.t.Fatal(err)
	}
	return strings.NewReplacer(example, u.unit, "/site/aiops/remote/instances/acme/echo-remote", u.identity,
		"registry.test/acme/echo-remote@sha256:"+strings.Repeat("ab", 32), u.images["probe"],
		"registry.test/site/aiops@sha256:"+strings.Repeat("cd", 32), u.images["aiops"],
		"entrypoint: [./echo-remote]", "entrypoint: [/probe]\n    command: [wait]", "./echo-remote", "/probe",
		"[2001:db8::1]:8443", "target.example:8443", "api.example:443", "target.example:8445", "169.254.0.0/16", refuse).Replace(string(b))
}

// up runs the unit with refuse as a refused range, as its target does, and returns once
// both containers run.
func (u *egressUnit) up(refuse string) {
	u.t.Helper()
	if u.compose {
		f := filepath.Join(u.dir, "compose.yaml")
		if err := os.WriteFile(f, []byte(u.file("compose.yaml", refuse)), 0o600); err != nil {
			u.t.Fatal(err)
		}
		must(u.t, "docker", "compose", "-f", f, "up", "-d")
	} else {
		for _, name := range []string{u.unit + "-egress", u.unit} { // the order of After=
			if out, err := try(u.t, u.prog, "container", "inspect", "-f", "{{.State.Running}}", name); err == nil && out == "true" {
				continue
			}
			for _, l := range strings.Split(u.file(map[string]string{"podman": "podman/"}[u.prog]+name+".service", refuse), "\n") {
				key, value, _ := strings.Cut(l, "=")
				words := serviceWords(strings.TrimPrefix(value, "-"))
				switch key {
				case "ExecStartPre":
					if out, err := try(u.t, words[0], words[1:]...); err != nil && value[0] != '-' {
						u.t.Fatalf("%s: %v\n%s", value, err, out)
					}
				case "ExecStart":
					if name == u.unit {
						words = append(words, "wait")
					}
					var log bytes.Buffer
					cmd := exec.Command(words[0], words[1:]...)
					cmd.Stdout, cmd.Stderr = &log, &log
					if err := cmd.Start(); err != nil {
						u.t.Fatal(err)
					}
					ended := make(chan struct{})
					go func() { _ = cmd.Wait(); close(ended) }()
					u.t.Cleanup(func() {
						_, _ = try(u.t, u.prog, "rm", "-f", name)
						<-ended
						u.t.Logf("%s: %s", name, log.String())
					})
				}
			}
		}
	}
	for _, name := range []string{u.unit + "-egress", u.unit} {
		for end := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
			out, err := try(u.t, u.prog, "container", "inspect", "-f", "{{.State.Running}}", name)
			if err == nil && out == "true" {
				break
			}
			if time.Now().After(end) {
				u.t.Fatalf("%s does not run: %s, %v", name, out, err)
			}
		}
	}
}

// serviceWords are the words of a command line that the renderer wrote in the syntax of
// systemd.
func serviceWords(l string) []string {
	var out []string
	var w strings.Builder
	quoted := false
	for i := 0; i < len(l); i++ {
		switch c := l[i]; {
		case c == '"':
			quoted = !quoted
		case c == '\\' && quoted:
			i++
			w.WriteByte(l[i])
		case (c == '$' || c == '%') && i+1 < len(l) && l[i+1] == c:
			i++
			w.WriteByte(c)
		case c == ' ' && !quoted:
			out = append(out, w.String())
			w.Reset()
		default:
			w.WriteByte(c)
		}
	}
	return append(out, w.String())
}

// probe runs the probe in the instance.
func (u *egressUnit) probe(args ...string) string {
	u.t.Helper()
	return must(u.t, u.prog, append([]string{"exec", u.unit, "/probe"}, args...)...)
}

// ask is the answer of the proxy to one request of the instance, once it listens.
func (u *egressUnit) ask(method, target string) string {
	u.t.Helper()
	for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if out := u.probe("ask", "egress:3128", method, target); !strings.HasPrefix(out, "no proxy") || time.Now().After(end) {
			return out
		}
	}
}

// noRoute says whether the line l of a dial of the instance failed, on Docker for want of a
// route.
func (u *egressUnit) noRoute(l string) bool {
	return !strings.HasSuffix(l, "<nil>") && (u.prog == "podman" || strings.Contains(l, "network is unreachable"))
}

func (u *egressUnit) check() {
	t := u.t
	u.up("169.254.0.0/16")
	target := u.unit + "-target"
	must(t, u.prog, "run", "-d", "--name", target, "--network", u.unit+"-egress", "--network-alias", "target.example", "--network-alias", "other.example",
		"--user", "65532:65532", "--cap-drop", "ALL", "--entrypoint", "/probe", u.images["probe"], "serve", "8443", "8444")
	address := func(name string) string {
		return must(t, u.prog, "container", "inspect", "-f", fmt.Sprintf("{{(index .NetworkSettings.Networks %q).IPAddress}}", u.unit+"-egress"), name)
	}
	ip, proxy := address(target), address(u.unit+"-egress")
	if ip == "" || proxy == "" {
		t.Fatalf("no address of the target %q or of the proxy %q", ip, proxy)
	}
	for end := time.Now().Add(time.Minute); u.ask("CONNECT", "target.example:8443") != "200 hello" && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
	}
	for _, c := range []struct{ method, target, want string }{
		{"CONNECT", "target.example:8443", "200 hello"},
		{"CONNECT", "other.example:8443", "403"},
		{"CONNECT", "target.example:8444", "403"},
		{"CONNECT", ip + ":8443", "403"},
		{"GET", "target.example:8443", "405"},
	} {
		if got := u.ask(c.method, c.target); got != c.want {
			t.Errorf("%s %s = %q; want %q", c.method, c.target, got, c.want)
		}
	}
	// No route and no name without the proxy, on the target, on the other side of the proxy
	// and on the internet.
	direct := []string{ip + ":8443", proxy + ":3128", "192.0.2.1:443"}
	for i, l := range strings.Split(u.probe(append([]string{"dial"}, direct...)...), "\n") {
		if !strings.HasPrefix(l, direct[i]+" ") || !u.noRoute(l) {
			t.Errorf("the instance dials %s: %q; want no route", direct[i], l)
		}
	}
	names := []string{"target.example", "other.example", "outside.invalid"}
	for i, l := range strings.Split(u.probe(append([]string{"lookup"}, names...)...), "\n") {
		if l != names[i]+" [] true" {
			t.Errorf("the instance looks %s up: %q; want no answer", names[i], l)
		}
	}
	instance := must(t, u.prog, "container", "inspect", "-f", "{{.Id}}", u.unit)

	// A listed host in a refused range, with the proxy alone replaced.
	if !u.compose {
		must(t, u.prog, "rm", "-f", u.unit+"-egress")
	}
	u.up(ip + "/32")
	if got := u.ask("CONNECT", "target.example:8443"); got != "403" {
		t.Errorf("CONNECT of a listed host in a refused range = %q; want 403", got)
	}
	if got := must(t, u.prog, "container", "inspect", "-f", "{{.Id}}", u.unit); got != instance {
		t.Errorf("another proxy replaced the instance")
	}

	// With the proxy gone the instance has no way out.
	must(t, u.prog, "rm", "-f", u.unit+"-egress")
	if got := u.probe("ask", "egress:3128", "CONNECT", "target.example:8443"); !strings.HasPrefix(got, "no proxy") {
		t.Errorf("without the proxy: %q; want no way out", got)
	}
	if got := u.probe("dial", ip+":8443"); !u.noRoute(got) {
		t.Errorf("without the proxy the instance dials the target: %q", got)
	}
}

// The words of the fixtures are those that the renderer wrote: a command line of the shell
// with its quotes, and a word in quotes.
func TestExitHelperServiceWords(t *testing.T) {
	got := serviceWords(`sh -c "r=$$(x '{{.A}}'); [ \"$$r\" = \"a%%b\" ]" --allow "[2001:db8::1]:8443"`)
	if want := []string{"sh", "-c", `r=$(x '{{.A}}'); [ "$r" = "a%b" ]`, "--allow", "[2001:db8::1]:8443"}; !slices.Equal(got, want) {
		t.Errorf("serviceWords = %q; want %q", got, want)
	}
}
