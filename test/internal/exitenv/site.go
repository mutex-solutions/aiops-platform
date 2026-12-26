// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// SiteContainer is the name of the kernel container of a Site, and siteNetwork that of its routed
// network. A machine of an exit has no route out, so this one has none either.
const (
	SiteContainer = "exit-kernel"
	siteNetwork   = "exit-routed"
)

// Site is a site on the private runtime of a clean machine: a home, both stores, and the
// kernel container on their network, with one profile (ADR-064 decisions 36 and 42). The
// embedded Process is the kernel that runs.
type Site struct {
	Process
	Machine       *Machine
	Home, Profile string
	Stores        Stores
}

// StartSite makes the test release current on m with dist use, writes AdminLayer and patch as
// the layer of the profile in home, starts the stores and starts the kernel. The bundles and the profile
// that the release does not ship are files of home, which the caller writes before.
func (x *Exit) StartSite(t *testing.T, m *Machine, home, profile, patch string) *Site {
	t.Helper()
	s := &Site{Machine: m, Home: home, Profile: profile}
	m = s.machine(t)
	// The released image is the subject of the distribution artifact. Only
	// dist use writes image.yaml and the record of the signed manifest.
	if r := m.Must("", "aiopsctl", "dist", "use", x.ServerImage); !strings.Contains(r.ErrOut, "restart-required: image") {
		t.Fatalf("dist use did not require a restart for the image: %s", r.ErrOut)
	}
	ref, ok := strings.CutPrefix(strings.TrimSpace(Read(t, filepath.Join(home, "image.yaml"))), "image: ")
	if !ok || ref != x.ServerImage {
		t.Fatalf("dist use selected %q, want %s", ref, x.ServerImage)
	}
	want := fmt.Sprintf("sha256:%x", sha256.Sum256(x.Manifest))
	if cur, err := boot.ReadCurrent(os.DirFS(home)); err != nil || cur != want {
		t.Fatalf("verified/current: %q, %v; want %s", cur, err, want)
	}
	Write(t, filepath.Join(home, "profiles", profile, "aiops.patch.yml"), AdminLayer+patch)
	s.Stores = x.StartStoreSet(t, RefsDirForHome(home), StoreRuntimeAt(m.RuntimeSocket()), StoreSet{Objects: true, Memory: x.DatabaseInMemory})
	m.Must("", "docker", "network", "create", "--internal", siteNetwork)
	t.Cleanup(func() { _ = m.Run("", "docker", "network", "rm", siteNetwork) }) // after the container
	t.Cleanup(func() { _ = m.Run("", "docker", "rm", "-f", SiteContainer) })
	t.Cleanup(func() {
		if t.Failed() {
			s.logs(m)
		}
	})
	s.Start(t, ref)
	return s
}

// logs prints what the kernel and the stores of the site have written, one after the other,
// so that a kernel which never became ready says why. Run logs what it runs, and withholds a
// private key.
func (s *Site) logs(m *Machine) {
	for _, name := range []string{SiteContainer, s.Stores.Store.Container, s.Stores.ObjectStore.Container} {
		_ = m.Run("", "docker", "logs", name)
	}
}

// Start runs the kernel from the image ref, by digest, of the registry of the exit, in place
// of the one that runs, on the same home and the same stores, and waits until it is ready.
// It is how a site takes the distribution that its dist build wrote.
func (s *Site) Start(t *testing.T, ref string) {
	t.Helper()
	m := s.machine(t)
	if s.ID != "" {
		m.Must("", "docker", "stop", "-t", "60", s.ID)
		_ = m.Run("", "docker", "logs", s.ID) // it goes with the container
		m.Must("", "docker", "rm", s.ID)
		// The state of the kernel before it says nothing of this one.
		if err := os.Remove(filepath.Join(s.Home, "run", teststate.File)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := container.Pull(t.Context(), container.Transient, func() error {
		if r := m.Run("", "docker", "pull", ref); r.Code != 0 {
			return fmt.Errorf("%s: docker pull %s: exit %d\n%s%s", m.Name, ref, r.Code, r.Out, r.ErrOut)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(m.Must("", append([]string{"docker", "run", "-d", "--name", SiteContainer},
		KernelArgsFor(s.Profile, s.Home, s.Stores.RefsDir, s.Stores.Store.Network, siteNetwork, ref)...)...).Out)
	s.Stores.CheckStoreNetwork(t, id)
	if s.Process = m.InspectProcess(t, id); s.ID != id || s.Image != ref {
		t.Fatalf("the clean machine started %+v, want %s from %s", s.Process, id, ref)
	}
	m.Publish(AdminPort, net.JoinHostPort(strings.TrimSpace(m.Must("", "docker", "inspect", "-f", addressOn(siteNetwork), id).Out), AdminPort))
	WaitState(t, s.Home, Reachable)
}

// Unchanged fails t unless the kernel is the process that Start left.
func (s *Site) Unchanged(t *testing.T) {
	t.Helper()
	s.Process.Unchanged(t, s.Machine)
}

// machine is the clean machine for the test t.
func (s *Site) machine(t *testing.T) *Machine {
	m := s.Machine.With()
	m.T = t
	return m
}

// Process is one container of a machine's runtime and the process in it.
type Process struct {
	ID, Image, Started string
	PID                int
}

// InspectProcess returns the container name of m, which runs and has never restarted, from
// the image of its reference.
func (m *Machine) InspectProcess(t *testing.T, name string) Process {
	t.Helper()
	// Read only the facts needed here. In particular do not dump the
	// environment. Config.Image is the requested reference, not proof of
	// the image that the runtime actually used.
	const fields = `{{.Id}} {{.Config.Image}} {{.State.StartedAt}} {{.State.Pid}} {{.State.Running}} {{.RestartCount}} {{.Image}}`
	out := m.Must("", "docker", "container", "inspect", "-f", fields, name).Out
	var p Process
	var imageID string
	var running bool
	var restarts int
	if _, err := fmt.Sscan(out, &p.ID, &p.Image, &p.Started, &p.PID, &running, &restarts, &imageID); err != nil ||
		len(p.ID) != 64 || !running || p.PID <= 0 || restarts != 0 || !strings.HasPrefix(imageID, "sha256:") {
		t.Fatalf("%s: expected one running process without a restart: %q, %v", name, out, err)
	}
	// The classic store returns the config id instead of the manifest digest.
	if _, digest, ok := strings.Cut(p.Image, "@"); ok && imageID == digest {
		return p
	}
	refs := m.Must("", "docker", "image", "inspect", "-f", "{{json .RepoDigests}}", imageID).Out
	var digests []string
	if err := json.Unmarshal([]byte(refs), &digests); err != nil || !slices.Contains(digests, p.Image) {
		t.Fatalf("%s: image %s does not hold %s: %q, %v", name, imageID, p.Image, refs, err)
	}
	return p
}

// Unchanged fails t unless the container of p on m is still that process.
func (p Process) Unchanged(t *testing.T, m *Machine) {
	t.Helper()
	m = m.With()
	m.T = t
	if got := m.InspectProcess(t, p.ID); got != p {
		t.Fatalf("the process changed from %+v to %+v", p, got)
	}
}

// NoFollower is the part of the layer of a site on dev that turns the follower of the layer files off. Beside a
// command that takes longer than two of its looks it submits a generation of its own (ADR-062 decision 32), and
// an exit reads the verdict on the last one.
const NoFollower = "- {id: reload-watch-files, enabled: false}\n"

// Dev returns what the shipped profile dev composes: the plugin of each row, groups among them, and of more,
// which the caller adds to it, sorted, and the ids of the rows that are disabled, as shipped or by NoFollower.
func Dev(t *testing.T, more ...string) (plugins, disabled []string) {
	t.Helper()
	c, _, err := boot.Compose(boot.Sources{Profile: "dev", Home: dist.Shipped(), Bundles: dist.Shipped()}, boot.Options{Server: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range c.Rows {
		more = append(more, r.Plugin)
		if !r.Enabled {
			disabled = append(disabled, r.ID)
		}
	}
	slices.Sort(more)
	return more, append(disabled, "reload-watch-files")
}

// Reachable reports whether aiopsctl on the host reaches the process of s: it is ready, and the rows
// that take a plugin operation are ACTIVE (ADR-067 decisions 2, 9 and 10).
func Reachable(s teststate.State) bool {
	return s.Ready && !slices.ContainsFunc([]string{"http-server", "identity-site-operator", "admin-api", "plugin-manager"}, func(id string) bool { return !Active(s, id) })
}

// Active reports whether the row id of s is ACTIVE.
func Active(s teststate.State, id string) bool {
	return slices.ContainsFunc(s.Rows, func(r teststate.Row) bool { return r.ID == id && r.State == "ACTIVE" })
}

// WaitState returns the state that the row of test-state wrote in home once ready accepts it.
func WaitState(t *testing.T, home string, ready func(teststate.State) bool) teststate.State {
	t.Helper()
	var s teststate.State
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(home, "run", teststate.File))
		var next teststate.State
		if err == nil && json.Unmarshal(b, &next) == nil {
			s = next
			if ready(s) {
				return s
			}
		}
	}
	t.Fatalf("the kernel never reached the expected state: %+v", s)
	return s
}
