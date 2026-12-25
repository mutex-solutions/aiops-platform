// SPDX-License-Identifier: Apache-2.0

package contrib

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// engine is the container runtime that has the servers of a test, Docker or the rootless Podman of
// this user, and the two stores of the test on a network with no route out.
type engine struct {
	prog    string            // docker or podman
	keep    []string          // the options by which a container has the files of this user
	network string            // of the stores
	inside  *strings.Replacer // the address of a store on this host, by that on network
	tools   string            // the directory of the two programs of buildTools
}

// newEngine starts the stores and names them to the test as AIOPS_TEST_DSN and AIOPS_TEST_S3.
func newEngine(t *testing.T, prog, tools string) *engine {
	t.Helper()
	e := &engine{prog: prog, tools: tools}
	if prog == "podman" {
		// The kernel container reads and writes the home of this user (ADR-047 decision 69).
		e.keep = []string{"--userns=keep-id", "--security-opt", "label=disable", "--http-proxy=false"}
	}
	r, owner := container.Runtime{}, container.NewStoreOwner()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := r.CleanStores(ctx, owner); err != nil {
			t.Errorf("the stores of the test, labelled %s.owner=%s: %v", container.StoreLabel, owner, err)
		}
	})
	var addresses []string
	for _, kind := range [][2]string{{launch.StoreDatabase, "AIOPS_TEST_DSN"}, {launch.StoreObject, builder.S3Var}} {
		st, err := r.StartStore(t.Context(), container.StoreRequest{Engine: kind[0], Owner: owner, Network: e.network,
			RelayBinary: func() (string, error) { return filepath.Join(tools, "teststores"), nil }})
		if err != nil {
			t.Fatalf("start the %s: %v", kind[0], err)
		}
		in, err := url.Parse(st.NetworkDSN)
		if err != nil {
			t.Fatalf("the URL of the %s does not parse", kind[0]) // without its text, which holds a key
		}
		e.network, addresses = st.Network, append(addresses, net.JoinHostPort(st.Host, st.Port), in.Host)
		t.Setenv(kind[1], st.DSN)
	}
	e.inside = strings.NewReplacer(addresses...)
	return e
}

func (e *engine) try(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, e.prog, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (e *engine) must(t *testing.T, args ...string) string {
	t.Helper()
	out, err := e.try(args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", e.prog, strings.Join(args, " "), err, out)
	}
	return out
}

// pull has the runtime take the image of img from a registry of the test, by its digest, and
// returns the reference.
func (e *engine) pull(t *testing.T, img image) string {
	t.Helper()
	// That image alone: the layout has the one of the builder too, with a toolchain, and what the
	// registry holds is in the memory of the test.
	repo := ocitest.New(t, ocitest.Options{}).Host + "/site/aiops"
	ref := repo + "@" + exitenv.PushLayout(t, img.layout, repo, "latest")[0].Digest.String()
	args := []string{"pull", "--quiet", ref}
	if e.prog == "podman" {
		args = slices.Insert(args, 1, "--tls-verify=false")
	}
	e.must(t, args...)
	t.Cleanup(func() { _, _ = e.try("image", "rm", "-f", ref) })
	return ref
}

// program writes a program that runs the image ref as its server on the network of this host, with
// the directory dir, for a test that starts a server by its path.
func (e *engine) program(t *testing.T, ref, dir string) string {
	t.Helper()
	quoted := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	text := "#!/bin/sh\nhome=$HOME\n"
	for _, k := range []string{"HOME", "PATH", "DOCKER_HOST", "DOCKER_CONFIG", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v, ok := os.LookupEnv(k); ok { // the client reads its own, and not those of the server
			text += "export " + k + "=" + quoted(v) + "\n"
		}
	}
	args := append([]string{e.prog, "run", "--rm", "--pull=never", "--network", "host", "--user", user(), "-v", dir + ":" + dir}, e.keep...)
	for i, a := range args {
		args[i] = quoted(a)
	}
	file := filepath.Join(t.TempDir(), "aiops")
	text += "exec " + strings.Join(args, " ") + ` -e "HOME=$home" ` + quoted(ref) + ` "$@"` + "\n"
	if err := os.WriteFile(file, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return file
}

func user() string { return fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()) }

// box is what the container of a site has of its own.
type box struct {
	name, routed     string // the container and its routed network
	public, internal string // the ports of the two listeners, the same on the loopback of this host
}

// alias is the name of the kernel container on its routed network, on which alone it has its
// internal listener on Docker (ADR-047 decision 32; ADR-067 decision 10).
const alias = "kernel-admin"

// boxed makes the routed network of the site and the paths of the home that its container writes,
// and returns the layer of its listeners.
func (s *site) boxed(t *testing.T) string {
	t.Helper()
	name := "aiops-s6a-" + strings.ToLower(rand.Text())
	s.box = box{name: name, routed: name + "-routed", public: freePort(t), internal: freePort(t)}
	s.on.must(t, "network", "create", s.box.routed)
	t.Cleanup(func() { _, _ = s.on.try("network", "rm", "-f", s.box.routed) })
	for _, dir := range append([]string{"run"}, operations.Mounts...) {
		if err := os.MkdirAll(filepath.Join(s.home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(s.home, "write.lock"), nil)
	internal := alias
	if s.on.prog == "podman" { // whose forwarder dials an address of any network of the container
		internal = "%self"
	}
	return fmt.Sprintf("- {id: http-server, config: {listen: {public: \"0.0.0.0:%s\", internal: \"%s:%s\", edge: \"127.0.0.1:8082\"}}}\n", s.box.public, internal, s.box.internal)
}

// runs are the arguments that run a server on the site in the container form of ADR-047 decision
// 15 and ADR-067 decisions 2 and 10, up to the image: attached, so that the client ends with the
// server and hands it the signals. The home is read-only but for run/ and what the plugin manager
// writes.
func (s *site) runs() []string {
	on := "name=" + s.box.routed + ",alias=" + alias
	if s.on.prog == "podman" {
		on = s.box.routed
	}
	args := []string{"run", "--rm", "--name", s.box.name, "--pull=never", "--network", s.on.network, "--network", on,
		"-p", "127.0.0.1:" + s.box.internal + ":" + s.box.internal, "-p", "127.0.0.1:" + s.box.public + ":" + s.box.public,
		"--user", user(), "-e", "AIOPS_HOME=" + s.home, "-v", s.home + ":" + s.home + ":ro", "-v", s.refs + ":" + s.refs + ":ro", "-v", s.blobs + ":" + s.blobs}
	for _, rel := range append([]string{"run", "write.lock"}, operations.Mounts...) {
		p := filepath.Join(s.home, rel)
		args = append(args, "-v", p+":"+p)
	}
	return append(args, s.on.keep...)
}

// serves has the server of the site reach what a server of this host serves of the directory dir
// at address, a port of the loopback: in a container that is another loopback, so a second
// container in its network serves dir there.
func (s *site) serves(t *testing.T, address, dir, ref string) {
	t.Helper()
	if s.on == nil {
		return
	}
	name, bin := s.box.name+"-web", filepath.Join(s.on.tools, "exitnet")
	s.on.must(t, append(append([]string{"run", "-d", "--name", name, "--pull=never", "--network", "container:" + s.box.name, "--user", user(),
		"-v", dir + ":" + dir + ":ro", "-v", bin + ":/exitnet:ro", "--entrypoint", "/exitnet"}, s.on.keep...), ref, "serve", address, dir)...)
	t.Cleanup(func() { _, _ = s.on.try("rm", "-f", name) })
}

// pid is the process id of the server, as this host has it.
func (s *site) pid(t *testing.T) string {
	t.Helper()
	if s.on != nil {
		return s.on.must(t, "container", "inspect", "-f", "{{.State.Pid}}", s.box.name)
	}
	return fmt.Sprint(s.kernel.Cmd.Process.Pid)
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}
