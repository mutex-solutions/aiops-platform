// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/tar"
	"bytes"
	"cmp"
	"crypto/sha256"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// password is the password of every key the exit makes, in AIOPS_KEY_PASSWORD.
const password = "a throwaway key of the exit"

// Machine is one environment of the exit (ADR-060 decision 30; the owner's answer of
// 2026-11-26): containers of an image that holds the environment's programs, one per
// command, run as the test's user in the network namespace of a container on a network
// of its own (Networks), with, where the environment has one, a container runtime of
// its own in that namespace (StartRuntime). Its directory, outside the repository, with a home, a
// temporary directory and caches of its own, is bound into them read-write at its own
// path, and each other path it reads is bound read-only at its own path, so that a path
// names the same file inside and outside them. It has the Go environment of ADR-060
// decision 21: no variable names the repository, its module cache or a replace line,
// GOPROXY names only the exit's module proxy, at http://proxy unless extra sets it, and
// the go command runs no version control.
type Machine struct {
	T            *testing.T
	owned        *objects
	Name, Root   string
	Work         string // its working directory
	Runtime      bool   // its containers have a container runtime of its own
	daemon       string // the full id of the labelled outer runtime container
	checkOutput  func(*testing.T, []byte)
	image, netns string   // the image of its containers, and the container whose network namespace they join
	netd         string   // the image of exitnet
	opts, env    []string // the options of docker run of its containers, and their variables
}

// NewMachine returns the environment name under the exit root, whose containers run image in the
// network namespace of netns, with the options opts, path as their PATH and the
// variables extra over the others.
func (x *Exit) NewMachine(name, image, netns, path string, opts []string, extra ...string) *Machine {
	t := x.t
	t.Helper()
	m := &Machine{T: t, owned: x.objects(), Name: name, Root: filepath.Join(x.Root, name), image: image, netns: netns, netd: x.netd, checkOutput: x.CheckOutput}
	m.Work = filepath.Join(m.Root, "work")
	for _, d := range []string{"home", "tmp", "cache", "config", "gopath", "work"} {
		if err := os.MkdirAll(filepath.Join(m.Root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { Writable(filepath.Join(m.Root, "gopath")) })
	m.opts = append([]string{"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--mount", "type=bind,src=" + m.Root + ",dst=" + m.Root}, opts...)
	m.env = append([]string{"PATH=" + path, "HOME=" + filepath.Join(m.Root, "home"), "TMPDIR=" + filepath.Join(m.Root, "tmp"),
		"XDG_CACHE_HOME=" + filepath.Join(m.Root, "cache"), "XDG_CONFIG_HOME=" + filepath.Join(m.Root, "config"),
		"GOPATH=" + filepath.Join(m.Root, "gopath"), "GOCACHE=" + filepath.Join(m.Root, "cache", "go-build"),
		// The Go environment of ADR-060 decision 21: GOPRIVATE and GONOPROXY are unset.
		"GOPROXY=http://proxy", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly",
		"DOCKER_CONFIG=" + filepath.Join(m.Root, "config", "docker"), "AIOPS_KEY_PASSWORD=" + password}, extra...)
	return m
}

// Bound returns the options of docker run that bind each of paths of the host,
// read-only, at its own path.
func Bound(paths ...string) []string {
	var opts []string
	for _, p := range paths {
		opts = append(opts, "--mount", "type=bind,readonly,src="+p+",dst="+p)
	}
	return opts
}

// RuntimePrograms are the programs of the job's container runtime that the daemon of an
// environment runs.
var RuntimePrograms = []string{"dockerd", "containerd", "containerd-shim-runc-v2", "runc"}

// Programs adds each named program at bin/<name> of the image. A name
// may be an absolute path into the runtime that runtime-files fetched.
func Programs(t *testing.T, files map[string]string, names ...string) map[string]string {
	t.Helper()
	for _, n := range names {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Fatal(err)
		}
		files["bin/"+filepath.Base(n)] = p
	}
	return files
}

// libraries adds the dependencies of each ELF file in the input, including
// extension modules that an interpreter loads later. ldd reports the whole
// closure. Do not add a host library to a static runtime image.
func libraries(t *testing.T, files map[string]string) map[string]string {
	t.Helper()
	all := maps.Clone(files)
	for _, p := range files {
		f, err := elf.Open(p)
		if err != nil {
			continue // a script or data; Image still requires a readable file
		}
		deps, err := f.ImportedLibraries()
		f.Close()
		if err != nil {
			t.Fatalf("ELF dependencies of %s: %v", p, err)
		}
		if len(deps) == 0 {
			continue
		}
		cmd := exec.CommandContext(t.Context(), "ldd", p)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if err != nil || bytes.Contains(out, []byte("=> not found")) {
			t.Fatalf("ldd %s: %v\n%s", p, err, out)
		}
		for _, path := range strings.Fields(string(out)) {
			if filepath.IsAbs(path) {
				all[strings.TrimPrefix(filepath.Clean(path), "/")] = path
			}
		}
	}
	return all
}

// InterpreterBinds makes the standalone interpreter available from its
// cache, not from a layer of the test image. Bind only its system library
// dependencies, not the host's program directories (G5-D12). The two
// pinned extension modules also need libstdc++, which Python alone does
// not load. Read their ELF dependencies from python-env, but do not bind
// the development venv or its packages into the test.
func InterpreterBinds(t *testing.T, root, python string) []string {
	t.Helper()
	paths := []string{root}
	inputs := map[string]string{"python": filepath.Join(root, "bin", "python3.12")}
	site := filepath.Join(filepath.Dir(filepath.Dir(python)), "lib", "python3.12", "site-packages")
	for _, pattern := range []string{"grpc/_cython/cygrpc.*.so", "google/_upb/_message.*.so"} {
		matches, err := fs.Glob(os.DirFS(site), pattern)
		if err != nil || len(matches) != 1 {
			t.Fatalf("expected one %s in the pinned environment: %v, %v", pattern, matches, err)
		}
		inputs[pattern] = filepath.Join(site, filepath.FromSlash(matches[0]))
	}
	deps := libraries(t, inputs)
	for key := range inputs {
		delete(deps, key)
	}
	for _, path := range deps {
		if strings.HasPrefix(path, site+"/") {
			t.Fatalf("a dependency of the pinned wheels is private to the development venv: %s", path)
		}
		if !strings.HasPrefix(filepath.Clean(path), root+"/") {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return Bound(paths...)
}

// Engine describes one disposable runtime. At S2a Image contains the host
// programs. At S2b PinnedEngine supplies the registered programs and the
// resolver mounts; only the author builds on the job's registry mirror.
type Engine struct {
	Image, Mirror string
	Resolver      []string
	Binds         []string
}

// PinnedEngine runs the same four static programs as the probe of ADR-047
// decision 39. The daemon stages private files from the four read-only
// inputs. The resolver files stay mounted in place (ADR-054 decision 34).
func (x *Exit) PinnedEngine(runtimeDir, exitnet string) Engine {
	t := x.t
	engine := Engine{Image: exitnet, Resolver: ResolverFiles(t, filepath.Join(runtimeDir, "resolver"))}
	for _, name := range RuntimePrograms {
		prog := filepath.Join(runtimeDir, "bin", name)
		engine.Binds = append(engine.Binds, "--mount", "type=bind,readonly,src="+prog+",dst=/pinned/"+name)
	}
	return engine
}

// StartRuntime starts the private daemon in the environment's namespace.
// Both sides see the environment's working tree at the same path. Nothing
// here changes the engine of the job (ADR-063 decision 27).
func (m *Machine) StartRuntime(engine Engine) {
	t := m.T
	t.Helper()
	sock := filepath.Join(m.Root, "runtime", "docker.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	store := m.owned.volume(m.Name+"-store", "/var/lib/docker")
	args := []string{"--privileged", "--network", "container:" + m.netns, "-e", "PATH=/bin",
		"--mount", store, "--mount", "type=bind,src=" + m.Root + ",dst=" + m.Root}
	mode := "daemon"
	if len(engine.Resolver) != 0 {
		mode = "pinned-daemon"
		args = append(args, "--cgroupns=private", "--workdir", "/")
		args = append(args, engine.Resolver...)
	}
	args = append(args, engine.Binds...)
	flags := []string{"--iptables=false", "--ip6tables=false", "--userland-proxy=false"}
	if engine.Mirror == "" {
		flags = append([]string{"--bridge", "none"}, flags...)
	} else {
		flags = append(flags, "--registry-mirror=http://"+engine.Mirror, "--insecure-registry="+engine.Mirror)
	}
	args = append(args, engine.Image, "/exitnet", mode, "dockerd", "--host", "unix://"+sock, "--group", strconv.Itoa(os.Getgid()))
	id := m.owned.run(m.Name+"-runtime", append(args, flags...)...)
	for deadline := time.Now().Add(time.Minute); exec.Command("docker", "--host", "unix://"+sock, "version").Run() != nil; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			out, _ := exec.Command("docker", "logs", id).CombinedOutput()
			checkOutput(t, m.checkOutput, out)
			t.Fatalf("the container runtime of the %s did not answer within a minute:\n%s", m.Name, out)
		}
	}
	m.env, m.Runtime, m.daemon = append(m.env, "DOCKER_HOST=unix://"+sock), true, id
	if len(engine.Resolver) != 0 {
		// The pinned engine reports pids in its own namespace. Give its
		// operator that view of /proc, never the job's (G5-D40).
		if !m.owned.owns("container", id) {
			t.Fatal("cannot identify the pinned runtime of this machine")
		}
		m.opts = append(m.opts, "--pid", "container:"+id)
		version := strings.TrimSpace(m.Must("", "docker", "version", "--format", "{{.Client.Version}} {{.Server.Version}}").Out)
		t.Logf("%s: client and engine %s; daemon flags %q", m.Name, version, flags)
		if version != "29.10.0 29.10.0" {
			t.Fatalf("%s does not use the pinned runtime", m.Name)
		}
	}
}

// RunID distinguishes resources of this exit from every other run.
func (m *Machine) RunID() string { return m.owned.token }

// RuntimeSocket is the socket of the machine's own container runtime.
func (m *Machine) RuntimeSocket() string { return filepath.Join(m.Root, "runtime", "docker.sock") }

// RuntimePIDs lists only the processes of this machine's own outer
// container. The inner runtime has no ps (ADR-047 decision 39, row 8).
func (m *Machine) RuntimePIDs() []string {
	m.T.Helper()
	if !m.Runtime || !m.owned.owns("container", m.daemon) {
		m.T.Fatal("cannot identify the runtime container of this exit")
	}
	pids := strings.Fields(Docker(m.T, "top", m.daemon, "-eo", "pid"))
	if len(pids) < 2 || pids[0] != "PID" {
		m.T.Fatal("the runtime did not report its processes")
	}
	for _, pid := range pids[1:] {
		if n, err := strconv.Atoi(pid); err != nil || n <= 0 || strconv.Itoa(n) != pid {
			m.T.Fatalf("invalid process id %q", pid)
		}
	}
	return pids[1:]
}

// Dial dials each of addrs from the environment.
func (m *Machine) Dial(addrs ...string) map[string]string {
	m.T.Helper()
	return dial(m.T, m.netns, addrs...)
}

// Copies serves a read-only fixture in the clean machine's namespace. The
// client and its private runtime see the same loopback listener. Neither
// the directory nor another network is added to the client's environment.
func (m *Machine) Copies(netd, name, dir string) (addr string, requests func() string) {
	m.T.Helper()
	args := append([]string{"--network", "container:" + m.netns}, Bound(dir)...)
	id := m.owned.run("copy-"+name, append(args, netd, "/exitnet", "copies", dir)...)
	logs := func() string { return dockerOutput(m.T, m.checkOutput, "logs", id) }
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		addr, _, _ = strings.Cut(logs(), "\n")
		if host, port, err := net.SplitHostPort(addr); err == nil && host == "127.0.0.1" && port != "" {
			return addr, logs
		}
	}
	m.T.Fatalf("no loopback listener for %s: %s", name, logs())
	return "", nil
}

// Publish has port of the loopback of m lead to the address target, in place of what led there before,
// as the published port of a container does. The engine of a machine publishes none: it runs with no
// iptables and no proxy (ADR-047 decision 39).
func (m *Machine) Publish(port, target string) {
	m.T.Helper()
	const listen = "127.0.0.1:"
	m.owned.replace(m.Name+"-published", m.checkOutput, "--network", "container:"+m.netns, m.netd, "/exitnet", "forward", listen+port, target)
	for end := time.Now().Add(30 * time.Second); dial(m.T, m.netns, listen+port)[listen+port] != "connected"; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			m.T.Fatalf("the %s has no listener on port %s of its loopback", m.Name, port)
		}
	}
}

// Load loads the image of the container runtime of the job into the container runtime
// of the environment, through a file in its directory, and returns its id there.
func (m *Machine) Load(image string) string {
	m.T.Helper()
	f := filepath.Join(m.Root, "tmp", "load.tar")
	Docker(m.T, "save", "-o", f, image)
	id, ok := strings.CutPrefix(strings.TrimSpace(m.Must("", "docker", "load", "-i", f).Out), "Loaded image ID: ")
	if !ok {
		m.T.Fatalf("docker load of the %s names no image id", m.Name)
	}
	return id
}

// DialFrom dials each of addrs from a container of image that the environment's
// container runtime runs on network, or on its default network when network is "".
func (m *Machine) DialFrom(image, network string, addrs ...string) map[string]string {
	m.T.Helper()
	args := []string{"docker", "run", "--rm"}
	if network != "" {
		args = append(args, "--network", network)
	}
	return dialed(m.Must("", append(append(args, image, "/exitnet", "dial"), addrs...)...).Out)
}

// Holds returns the paths of the files of a container of the environment's image that
// hold a byte, and of its links but those into /proc that the container runtime makes.
func (m *Machine) Holds() []string {
	m.T.Helper()
	id := m.owned.make("container", "create", "--label", m.owned.label(), "--network", "none", m.image, "aiopsctl")
	cmd := exec.Command("docker", "export", id)
	pipe, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		m.T.Fatal(err)
	}
	var out []string
	for r := tar.NewReader(pipe); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			m.T.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg && h.Size > 0 || h.Typeflag == tar.TypeSymlink && !strings.HasPrefix(h.Linkname, "/proc/") {
			out = append(out, h.Name)
		}
	}
	if err := cmd.Wait(); err != nil {
		m.T.Fatal(err)
	}
	return out
}

// Writable makes the directories under dir writable: the go command writes its module
// cache read-only, and the cleanup of the test removes it after this.
func Writable(dir string) {
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			err = os.Chmod(p, 0o755)
		}
		return err
	})
}

// Result is what a program printed and its exit code.
type Result struct {
	Code        int
	Out, ErrOut string
}

// Run runs args in dir, the working directory when it is "", in a container of m:
// args[0] is a program on its PATH or an absolute path.
func (m *Machine) Run(dir string, args ...string) Result {
	m.T.Helper()
	return m.run("container:"+m.netns, dir, args...)
}

func (m *Machine) run(network, dir string, args ...string) Result {
	m.T.Helper()
	a := append([]string{"run", "--rm", "--label", m.owned.label(), "--network", network, "-w", cmp.Or(dir, m.Work)}, m.opts...)
	for _, e := range m.env {
		a = append(a, "-e", e)
	}
	cmd := exec.Command("docker", append(append(a, m.image), args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	checkOutput(m.T, m.checkOutput, out.Bytes(), errOut.Bytes())
	r := Result{Out: out.String(), ErrOut: errOut.String()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() < 125:
		r.Code = exit.ExitCode()
	case err != nil: // docker run did not start the program: the image holds none of that name, or the runtime failed
		m.T.Fatalf("the %s: %s: %v\n%s", m.Name, strings.Join(args, " "), err, r.ErrOut)
	}
	m.T.Logf("%s$ %s: exit %d\n%s%s", m.Name, strings.Join(args, " "), r.Code, r.Out, r.ErrOut)
	return r
}

// With returns m with the variables env set over its own.
func (m *Machine) With(env ...string) *Machine {
	c := *m
	c.env = append(slices.Clone(m.env), env...) // docker run takes the last value of a variable
	return &c
}

// RequireAbsent checks the actual command environment, including its
// binds, without adding a shell or a tool to the machine. A failed start
// for any reason other than a missing executable is not evidence.
func (m *Machine) RequireAbsent(names ...string) {
	m.T.Helper()
	for _, name := range names {
		args := append([]string{"run", "--rm", "--label", m.owned.label(), "--network", "none"}, m.opts...)
		for _, e := range m.env {
			args = append(args, "-e", e)
		}
		out, err := exec.Command("docker", append(args, m.image, name, "--version")...).CombinedOutput()
		checkOutput(m.T, m.checkOutput, out)
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 127 || !strings.Contains(string(out), "executable file not found in $PATH") {
			m.T.Errorf("%s: expected %s absent from PATH, got %v: %s", m.Name, name, err, out)
		}
	}
}

// Must runs args and fails unless they exit 0.
func (m *Machine) Must(dir string, args ...string) Result {
	m.T.Helper()
	r := m.Run(dir, args...)
	if r.Code != 0 {
		m.T.Fatalf("%s: %s: exit %d\n%s%s", m.Name, strings.Join(args, " "), r.Code, r.Out, r.ErrOut)
	}
	return r
}

// PrivateHeader recognizes a PEM private-key header even in a larger
// diagnostic. It never returns or prints the bytes that matched.
func PrivateHeader(b []byte) bool {
	return bytes.Contains(b, []byte("-----BEGIN ")) && privateHeader.Match(b)
}

var privateHeader = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9-]+ )*PRIVATE KEY-----`)

func checkOutput(t *testing.T, extra func(*testing.T, []byte), streams ...[]byte) {
	t.Helper()
	for _, b := range streams {
		if PrivateHeader(b) {
			t.Fatal("private key in command output; output withheld")
		}
		if extra != nil {
			extra(t, b)
		}
	}
}

// Docker runs the container runtime of the job and returns its standard output.
func Docker(t *testing.T, args ...string) string {
	t.Helper()
	return dockerOutput(t, nil, args...)
}

func dockerOutput(t *testing.T, extra func(*testing.T, []byte), args ...string) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	checkOutput(t, extra, out, stderr.Bytes())
	if err != nil {
		t.Fatalf("docker %s: %v\n%s%s", strings.Join(args, " "), err, out, stderr.Bytes())
	}
	return strings.TrimSpace(string(out))
}

// CopyDir copies the regular files under from into to.
func CopyDir(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, e fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(from, p)
		switch {
		case err != nil:
			return err
		case e.IsDir():
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err == nil {
			err = os.WriteFile(filepath.Join(to, rel), b, 0o644)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Tree returns the SHA-256 and the mode of each file under each of dirs, by path, but
// under the directories of skip: what a step must leave unchanged. A socket is
// recorded as "socket <mode>", without content. What goes between the listing and the
// reading, as the temporary file of an atomic write does, is not there.
func Tree(t testing.TB, skip []string, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case slices.Contains(skip, p) && e.IsDir():
				return filepath.SkipDir
			case slices.Contains(skip, p):
				return nil
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			switch {
			case e.IsDir():
				out[p] = info.Mode().String()
			case e.Type()&fs.ModeSocket != 0:
				out[p] = "socket " + info.Mode().String()
			default:
				b, err := os.ReadFile(p)
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				if err != nil {
					return err
				}
				out[p] = fmt.Sprintf("%s %x", info.Mode(), sha256.Sum256(b))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// Contents returns the SHA-256 of each regular file under dir, by its slash path
// relative to dir.
func Contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Changed returns the paths whose entry differs between two trees.
func Changed(before, after map[string]string) []string {
	var out []string
	for p, v := range after {
		if before[p] != v {
			out = append(out, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}
