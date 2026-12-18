// SPDX-License-Identifier: Apache-2.0

// Package remote drives the S2b exit against a test release, with no
// checkout in any of its three environments (ADR-063 decision 27).
package remote

import (
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/templates"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

const version = "v0.0.0-rc.1"

func TestS2bExit(t *testing.T) {
	if testing.Short() {
		t.Skip("make s2b-exit builds the test release and drives its three environments")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Fatal("the S2b exit requires linux/amd64")
	}
	input := func(key string) string {
		p := os.Getenv(key)
		if !filepath.IsAbs(p) {
			t.Fatalf("%s must be an absolute path; run make s2b-exit", key)
		}
		return p
	}
	rt, pyDir, python := input("AIOPS_RUNTIME_DIR"), input("AIOPS_PYDIR"), input("AIOPS_PYTHON")
	cache, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(strings.TrimSpace(string(cache)), "cache", "download", builder.Toolchain, "@v", builder.ToolchainVersion+".zip")); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	x := exitenv.NewExit(t, repo, "image")
	guard := newOutputGuard(x.Root)
	x.CheckOutput = guard.command
	x.OnSigned = func(contains func([]byte) bool) { guard.release = contains }
	registry := x.StartRegistry()
	forms := append(exitenv.InProcess(templates.Registries...), exitenv.Form{Registry: "echoers", Remote: true})
	x.BuildRelease([]byte(exitenv.Read(t, filepath.Join(repo, "test", "release", "dist.yaml"))), version, forms)
	trusted.SignImage(t, x.ServerImage)
	secondServing(t, x)
	packages := x.Packages(t, python, pyDir, version)
	basePaths := seedPython(t, x)
	netd := x.Image(map[string]string{"exitnet": x.Exitnet()})
	engine := x.PinnedEngine(rt, netd)
	ctl := x.Image(map[string]string{"bin/aiopsctl": x.AIOPSctl})
	nets := x.Networks(registry, netd,
		exitenv.Access{Name: "author", Registry: true, Proxy: true, Packages: packages},
		exitenv.Access{Name: "python", Packages: packages},
		exitenv.Access{Name: "clean", Registry: true})

	// The shared working directory is a child of the author's bind, so a
	// build on that machine's runtime sees the very files the other wrote.
	shared := filepath.Join(x.Root, "author", "work", "python")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	pyRoot := filepath.Join(pyDir, "python")
	venvPath := func(name string) string { return filepath.Join(x.Root, name, "venv", "bin") + ":/bin" }
	binds := exitenv.InterpreterBinds(t, pyRoot, python)
	binds = append(binds, "--mount", "type=bind,src="+shared+",dst="+shared)
	py := x.NewMachine("python", ctl, nets["python"], venvPath("python"), binds, "PYTHONDONTWRITEBYTECODE=1")
	py.Work = shared

	// The pinned client and plugins are tools, mounted from the cache. A
	// separate DOCKER_CONFIG for each machine holds its own client state.
	client := func(name string) []string {
		dir := filepath.Join(x.Root, name, "config", "docker", "cli-plugins")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return []string{"--mount", "type=bind,readonly,src=" + filepath.Join(rt, "bin", "docker") + ",dst=/bin/docker",
			"--mount", "type=bind,readonly,src=" + filepath.Join(rt, "config", "cli-plugins") + ",dst=" + dir}
	}
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	goRoot := strings.TrimSpace(string(root))
	system := []string{"/usr", goRoot, x.Proxy, pyRoot}
	for _, p := range []string{"/lib", "/lib32", "/lib64", "/libx32"} {
		if _, err := os.Stat(p); err == nil {
			system = append(system, p)
		}
	}
	author := x.NewMachine("author", ctl, nets["author"], venvPath("author")+":"+goRoot+"/bin:/usr/local/bin:/usr/bin",
		append(client("author"), exitenv.Bound(system...)...), "PYTHONDONTWRITEBYTECODE=1")
	home := filepath.Join(x.Root, "clean", "site", "home")
	if err := os.MkdirAll(filepath.Dir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	clean := x.NewMachine("clean", ctl, nets["clean"], "/bin", append(client("clean"), exitenv.Bound(x.Signed)...), "AIOPS_HOME="+home)
	clean.StartRuntime(engine)
	engine.Mirror = x.Reg
	engine.Binds = append(engine.Binds, exitenv.Bound(x.Proxy)...)
	author.StartRuntime(engine)
	var helper string
	if !t.Run("networks", func(t *testing.T) { helper = networks(t, x.Reg, netd, author, py, clean) }) {
		return
	}
	if !t.Run("holds", func(t *testing.T) { holds(t, pyRoot, author, py, clean) }) {
		return
	}
	var goDir string
	var echo, stamper artifact
	if !t.Run("G1", func(t *testing.T) { goDir = goAuthor(t, x, author) }) {
		return
	}
	if !t.Run("G2", func(t *testing.T) {
		echo = packRemote(t, x, author, goDir, "acme/echo", "echoers")
	}) {
		return
	}
	var pyDirPlugin string
	if !t.Run("P1", func(t *testing.T) {
		pyDirPlugin = pythonSkeleton(t, py)
		checkRunnerObligations(t, x, py, pyDirPlugin)
	}) {
		return
	}
	if !t.Run("P2", func(t *testing.T) {
		before := registryLog(t, registry)
		fillStamper(t, x, py, author, pyDirPlugin)
		stamper = packRemote(t, x, author, pyDirPlugin, "acme/stamper-remote", "stampers")
		checkRegistryReads(t, registry, before, basePaths)
	}) {
		return
	}
	artifacts := []artifact{echo, stamper}
	if !t.Run("smoke", func(t *testing.T) {
		smoke(t, x, author, registry, goDir, echo, "echoers")
		smoke(t, x, author, registry, pyDirPlugin, stamper, "stampers")
	}) {
		return
	}
	if !t.Run("C1", func(t *testing.T) {
		inspectArtifacts(t, clean, home, registry, artifacts)
	}) {
		return
	}
	server := startServer(t, x, clean, home)
	if !t.Run("C2", func(t *testing.T) {
		installArtifacts(t, clean, home, registry, artifacts)
		server.unchanged(t, clean)
	}) {
		return
	}
	if !t.Run("verify", func(t *testing.T) {
		m := clean.With()
		m.T = t
		before := snapshotCleanRuntime(t, m, artifacts)
		// The changed image must reach a cold store. A previous pull
		// could answer by digest without fetching the changed bytes.
		verifyCopies(t, x, clean, home, netd, echo)
		verifyArtifacts(t, x, clean, home, artifacts)
		server.unchanged(t, clean)
		checkCleanRuntime(t, m, before, artifacts)
	}) {
		return
	}
	if !t.Run("C3", func(t *testing.T) {
		m := clean.With()
		m.T = t
		instances := startInstances(t, m, home, server, artifacts)
		checkIsolation(t, m, home, helper, registry, nets["clean"], server, artifacts, instances)
		checkCompose(t, m, home, helper, echo)
		for _, a := range artifacts {
			instances[a.id].unchanged(t, m)
			checkMembers(t, m, checkUnit(t, home, a), instances[a.id], server)
		}
		server.unchanged(t, clean)
	}) {
		return
	}
	t.Run("C4", func(t *testing.T) {
		checkReplies(t, home)
		server.unchanged(t, clean)
	})
	if !t.Run("C5", func(t *testing.T) { checkComposition(t, x, home) }) {
		return
	}
	var src, image string
	var declared artifact
	if !t.Run("D1", func(t *testing.T) {
		src, image = majorImage(t, author, goDir)
		declared = publishMajor(t, x, author, echo, src, image, 7)
		denyMajor(t, x, clean, home, declared)
		server.unchanged(t, clean)
	}) {
		return
	}
	var other artifact
	if !t.Run("D2", func(t *testing.T) {
		other = publishMajor(t, x, author, echo, src, image, 0)
		if other.image != declared.image || other.spec == declared.spec {
			t.Fatal("D2 must use the image of D1 under a different signed manifest")
		}
		denyHandshake(t, clean, home, server, other)
	}) {
		return
	}
	t.Run("keys", func(t *testing.T) {
		guard.outputs(t, x, clean, home, server, append(artifacts, declared, other))
	})
}

func holds(t *testing.T, pyRoot string, author, py, clean *exitenv.Machine) {
	for _, m := range []*exitenv.Machine{author, py, clean} {
		old := m.T
		m.T = t
		defer func() { m.T = old }()
		// No unaccounted program in the underlying layer. Every other
		// executable is supplied by the explicit binds above.
		if got := m.Holds(); !slices.Equal(got, []string{"bin/aiopsctl"}) {
			t.Errorf("%s: unexpected image files: %v", m.Name, got)
		}
		if m == author {
			got := strings.TrimSpace(m.Must("", "go", "env", "GOVERSION").Out)
			if "v0.0.1-"+got+".linux-amd64" != builder.ToolchainVersion {
				t.Fatalf("author toolchain %s, want %s", got, builder.ToolchainVersion)
			}
		}
		if m == clean {
			m.RequireAbsent("go", "gofmt", "python", "python3", "python3.12", "pip", "pip3")
		}
		if m != clean {
			venv := filepath.Join(m.Root, "venv")
			m.Must("", filepath.Join(pyRoot, "bin", "python3.12"), "-I", "-m", "venv", venv)
			const check = `import os, sys, shutil
assert sys.version_info[:3] == (3, 12, 16), sys.version
assert sys.prefix == sys.argv[1] and sys.base_prefix == sys.argv[2], (sys.prefix, sys.base_prefix)
assert os.path.dirname(sys.executable) == os.path.join(sys.prefix, 'bin'), sys.executable
assert os.environ['PATH'].split(':')[0] == os.path.dirname(sys.executable)
assert shutil.which('aiopsctl') == '/bin/aiopsctl'
for cmd in sys.argv[3:]:
    assert not shutil.which(cmd), cmd
print(sys.version, sys.executable, sys.base_prefix)`
			args := []string{"python", "-I", "-c", check, venv, pyRoot}
			if m == py {
				args = append(args, "go", "gofmt", "docker", "dockerd", "containerd", "runc", "podman")
			}
			m.Must("", args...)
			m.Must("", "pip", "--version")
		}
		if m != py {
			if got := strings.TrimSpace(m.Must("", "docker", "version", "--format", "{{.Client.Version}} {{.Server.Version}}").Out); got != "29.10.0 29.10.0" {
				t.Errorf("%s: Docker client and engine %q, want 29.10.0", m.Name, got)
			}
			for cmd, want := range map[string]string{"buildx": "v0.39.1", "compose": "v5.8.1"} {
				out := m.Must("", "docker", cmd, "version").Out
				if !slices.Contains(strings.Fields(out), want) {
					t.Errorf("%s: %s version %q, want %s", m.Name, cmd, out, want)
				}
			}
		}
	}
}

// Check the three service sets directly and from the two nested runtimes.
// The local listener is a negative control outside the test networks.
func networks(t *testing.T, reg, netd string, author, py, clean *exitenv.Machine) string {
	var helper string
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
	for _, m := range []*exitenv.Machine{author, py, clean} {
		old := m.T
		m.T = t
		defer func() { m.T = old }()
		want := map[string]bool{reg: m != py, "registry:5000": m != py, "proxy:80": m == author, "packages:80": m != clean}
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() {
				want[net.JoinHostPort(n.IP.String(), port)] = false
			}
		}
		targets := slices.Sorted(maps.Keys(want))
		check := func(from string, got map[string]string, isolated bool) {
			for _, a := range targets {
				if got[a] == "" || (got[a] == "connected") != (want[a] && !isolated) {
					t.Errorf("%s %s to %s: %q, expected connected=%v", m.Name, from, a, got[a], want[a] && !isolated)
				}
			}
		}
		check("machine", m.Dial(targets...), false)
		if m.Runtime {
			img := m.Load(netd)
			if m == clean {
				helper = img
			}
			check("runtime host", m.DialFrom(img, "host", targets...), false)
			check("runtime default", m.DialFrom(img, "", targets...), true)
		}
	}
	return helper
}
