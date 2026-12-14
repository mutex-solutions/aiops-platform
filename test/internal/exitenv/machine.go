// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/tar"
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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
	Name, Root   string
	Work         string   // its working directory
	Runtime      bool     // its containers have a container runtime of its own
	image, netns string   // the image of its containers, and the container whose network namespace they join
	opts, env    []string // the options of docker run of its containers, and their variables
}

// NewMachine returns the environment name under root, whose containers run image in the
// network namespace of netns, with the options opts, path as their PATH and the
// variables extra over the others.
func NewMachine(t *testing.T, root, name, image, netns, path string, opts []string, extra ...string) *Machine {
	t.Helper()
	m := &Machine{T: t, Name: name, Root: filepath.Join(root, name), image: image, netns: netns}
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

// Programs adds to files, at bin/<name> of an image, each program of the host named,
// and each shared library it loads at its own path, and returns files.
func Programs(t *testing.T, files map[string]string, names ...string) map[string]string {
	t.Helper()
	for _, n := range names {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Fatal(err)
		}
		files["bin/"+n] = p
		libs, _ := exec.Command("ldd", p).Output() // a static program loads none
		for _, f := range strings.Fields(string(libs)) {
			if filepath.IsAbs(f) {
				files[f[1:]] = f
			}
		}
	}
	return files
}

// StartRuntime gives the environment a container runtime of its own (the owner's answer
// of 2026-11-26): the daemon of the job's container runtime, run from the image daemon,
// which holds its programs and exitnet, in a privileged container in the environment's
// network namespace, so that what it pulls and the containers it runs reach what the
// environment reaches and nothing else. It keeps its images in a volume that is removed
// with it. The environment's directory is bound into it read-write and each of paths
// read-only, each at its own path, so that a path that a command of the environment
// binds into a container names the same file. It runs no bridge, so a container on its
// default network has no network. It listens on a socket in the environment's directory
// that the test's group owns, which DOCKER_HOST names in the environment's containers.
func (m *Machine) StartRuntime(daemon string, paths ...string) {
	t := m.T
	t.Helper()
	sock := filepath.Join(m.Root, "runtime", "docker.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", "-d", "--privileged", "--network", "container:" + m.netns, "-e", "PATH=/bin",
		"--mount", "type=volume,dst=/var/lib/docker", "--mount", "type=bind,src=" + m.Root + ",dst=" + m.Root}, Bound(paths...)...)
	id := Docker(t, append(args, daemon, "/exitnet", "daemon", "dockerd", "--host", "unix://"+sock, "--group", strconv.Itoa(os.Getgid()),
		"--bridge", "none", "--iptables=false", "--ip6tables=false", "--userland-proxy=false")...)
	Removed(t, id)
	for deadline := time.Now().Add(time.Minute); exec.Command("docker", "--host", "unix://"+sock, "version").Run() != nil; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			out, _ := exec.Command("docker", "logs", id).CombinedOutput()
			t.Fatalf("the container runtime of the %s did not answer within a minute:\n%s", m.Name, out)
		}
	}
	m.env, m.Runtime = append(m.env, "DOCKER_HOST=unix://"+sock), true
}

// Removed removes the container id with its volumes when the test ends, and returns
// the names of its volumes; a volume left behind fails the test, which then removes it.
func Removed(t *testing.T, id string) []string {
	t.Helper()
	var volumes []string
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", "-v", id).Run()
		for _, v := range volumes {
			if exec.Command("docker", "volume", "inspect", v).Run() == nil {
				t.Errorf("the container %s left its volume %s", id, v)
				_ = exec.Command("docker", "volume", "rm", "-f", v).Run()
			}
		}
	})
	volumes = strings.Fields(Docker(t, "inspect", "-f", "{{range .Mounts}}{{.Name}} {{end}}", id))
	return volumes
}

// Dial dials each of addrs from the environment.
func (m *Machine) Dial(addrs ...string) map[string]string {
	m.T.Helper()
	return dial(m.T, m.netns, addrs...)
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
	id := Docker(m.T, "create", m.image, "aiopsctl")
	defer exec.Command("docker", "rm", id).Run()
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
	a := append([]string{"run", "--rm", "--network", "container:" + m.netns, "-w", cmp.Or(dir, m.Work)}, m.opts...)
	for _, e := range m.env {
		a = append(a, "-e", e)
	}
	cmd := exec.Command("docker", append(append(a, m.image), args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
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

// Must runs args and fails unless they exit 0.
func (m *Machine) Must(dir string, args ...string) Result {
	m.T.Helper()
	r := m.Run(dir, args...)
	if r.Code != 0 {
		m.T.Fatalf("%s: %s: exit %d\n%s%s", m.Name, strings.Join(args, " "), r.Code, r.Out, r.ErrOut)
	}
	return r
}

// Docker runs the container runtime of the job and returns its standard output.
func Docker(t *testing.T, args ...string) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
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
// under the directories of skip: what a step must leave unchanged.
func Tree(t *testing.T, skip []string, dirs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist) && p == dir:
				return nil
			case err != nil:
				return err
			case slices.Contains(skip, p) && e.IsDir():
				return filepath.SkipDir
			case slices.Contains(skip, p):
				return nil
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			switch {
			case e.IsDir():
				out[p] = info.Mode().String()
			case e.Type()&fs.ModeSocket != 0:
				out[p] = "socket"
			default:
				b, err := os.ReadFile(p)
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

// HomeKeeps are the paths of a home that a step which writes nothing leaves to others:
// write.lock, in which each command that may write the home records itself while it
// holds the lock (ADR-061 decision 19), and run/, which the kernel writes.
func HomeKeeps(home string) []string {
	return []string{filepath.Join(home, "write.lock"), filepath.Join(home, "run")}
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
