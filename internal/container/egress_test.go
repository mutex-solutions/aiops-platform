// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The network allow-list of a unit whose manifest lists network entries (ADR-047, addition
// of 2026-12-23): Unit runs the second service of the fragment, aiops egress, beside the
// instance, holds it and its routed network to the fragment, and stops both.

const (
	caseProxy       = caseUnit + "-egress"
	caseProxyDigest = "sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	caseProxyRef    = "registry.test/site/aiops@" + caseProxyDigest
)

func (b *box) entrypoint() []string {
	if b.command == nil {
		return nil
	}
	return []string{"/aiops"}
}

// runProxy runs the second service of the fragment, where it has one, as Compose or the
// unit file does: a container that agrees is left, and another is replaced where Compose
// made it, and fails the run of the service manager on its name.
func (w *world) runProxy(project string, autoRemove bool) {
	if w.egress == nil {
		return
	}
	if w.nets[caseProxy] == nil {
		w.nets[caseProxy] = &fnet{dns: true, driver: "bridge", subnet: "198.18.7.0/24"}
	}
	if b := w.box(caseProxy); b != nil {
		if b.project != project || project == "" || b.running && slices.Equal(b.command, w.egress) {
			return
		}
		w.boxes = slices.DeleteFunc(w.boxes, func(x *box) bool { return x == b })
	}
	b := &box{name: caseProxy, image: caseProxyRef, digest: caseProxyDigest, user: "65532:65532", project: project, autoRemove: autoRemove, running: w.proxyExit == 0,
		exitCode: w.proxyExit, pid: 43, networks: []string{caseUnit, caseProxy}, command: slices.Clone(w.egress)}
	if w.proxyBad != nil {
		w.proxyBad(b)
	}
	w.boxes = append(w.boxes, b)
}

// newEgressWorld is newWorld with an allow-list in the fragment and its unit files.
func newEgressWorld(t testing.TB) *world {
	w := newWorld(t)
	w.egress = []string{"egress", "--listen", "0.0.0.0:3128", "--allow", "api.example:443"}
	dir := filepath.Join(w.home, "remote", "units", "acme", "echo-remote")
	for _, f := range []string{caseProxy + ".service", "podman/" + caseProxy + ".service"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(f)), []byte("[Unit]\n# "+f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *world) ups() int {
	n := 0
	for _, c := range w.calls {
		if strings.HasSuffix(c, " up -d") {
			n++
		}
	}
	return n
}

// Start runs the instance and its proxy, leaves both on a second start, has Compose
// replace the proxy alone once the fragment gives it another command, and runs one that
// ended again; stop leaves neither a container nor a network of the unit.
func TestUnitRunsTheAllowList(t *testing.T) {
	for _, podman := range []bool{false, true} {
		w := newEgressWorld(t)
		w.podman = podman
		w.kernel("aiops-kernel")
		r, err := w.unit("start")
		if err != nil || *r.Started != (launch.UnitStarted{Instance: "started", Kernel: "attached"}) || w.box(caseProxy) == nil {
			t.Fatalf("podman %t: start = %+v, %v; want the instance and its proxy started", podman, r.Started, err)
		}
		instance := w.box(caseUnit)
		w.calls = nil
		if r, err = w.unit("start"); err != nil || r.Started.Instance != "running" || w.ups() != 0 {
			t.Errorf("podman %t: a second start = %+v, %v, ran %q; want both left", podman, r.Started, err, w.calls)
		}
		for what, change := range map[string]func(){
			"another command":    func() { w.egress = append(w.egress, "--allow", "other.example:443") },
			"a proxy that ended": func() { w.box(caseProxy).running = false },
		} {
			change()
			w.calls = nil
			r, err = w.unit("start")
			if p := w.box(caseProxy); err != nil || r.Started.Instance != "running" || w.ups() != 1 || w.box(caseUnit) != instance || p == nil || !p.running || !slices.Equal(p.command, w.egress) {
				t.Errorf("podman %t, %s: start = %+v, %v, ran %q; want the proxy alone replaced", podman, what, r.Started, err, w.calls)
			}
		}
		if _, err := w.unit("stop"); err != nil || w.box(caseUnit) != nil || w.box(caseProxy) != nil || len(w.nets) != 0 || slices.Contains(w.box("aiops-kernel").networks, caseUnit) {
			t.Errorf("podman %t: stop: %v, left %v and the networks %v", podman, err, w.boxes, w.nets)
		}
	}
}

// On the systemd target the service manager runs both, from two files that are those of
// install; a proxy that ended or that runs another command is restarted with the instance,
// and an instance whose proxy does not come up is refused.
func TestUnitRunsTheAllowListOnTheSystemdTarget(t *testing.T) {
	w := newEgressWorld(t)
	w.systemd = true
	if r, err := w.unit("start"); err != nil || r.Started.Instance != "started" || !w.ran("systemctl start "+caseUnit+".service") || w.ups() != 0 || w.box(caseProxy) == nil {
		t.Fatalf("start = %+v, %v, ran %q; want the service manager to start both", r.Started, err, w.calls)
	}
	w.calls, w.egress = nil, append(w.egress, "--allow", "other.example:443")
	r, err := w.unit("start")
	if err != nil || r.Started.Instance != "started" || !w.ran("systemctl restart "+caseUnit+".service") || !slices.Equal(w.box(caseProxy).command, w.egress) {
		t.Errorf("start with another command = %+v, %v, ran %q; want both restarted", r.Started, err, w.calls)
	}
	// The file of the proxy that root installed is a former one.
	if err := os.WriteFile(filepath.Join(w.home, "remote", "units", "acme", "echo-remote", caseProxy+".service"), []byte("[Unit]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.unit("stop"); err != nil || w.box(caseUnit) != nil || w.box(caseProxy) != nil || len(w.nets) != 0 {
		t.Errorf("stop: %v, left %v and the networks %v", err, w.boxes, w.nets)
	}
	w = newEgressWorld(t)
	w.systemd, w.elsewhere = true, true
	if _, err := w.unit("start"); err == nil || !strings.Contains(err.Error(), "is not the unit that install rendered") || w.ran("systemctl start") {
		t.Errorf("start with a file of another: %v, ran %q", err, w.calls)
	}
	w = newEgressWorld(t)
	w.systemd, w.noProxy = true, true
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	w.ctx = ctx
	if _, err := w.unit("start"); err == nil || !strings.Contains(err.Error(), caseProxy) || w.box(caseUnit) != nil {
		t.Errorf("start whose proxy does not come up: %v, left %v; want it named and the instance stopped", err, w.boxes)
	}
}

// Each check of the proxy and of its routed network refuses with its point and object, and
// the containers that the run started are stopped: another user, a mount, a published or
// another network, another command, an end at once, a uid of root, and a routed network
// that is internal or has another member, which starts nothing.
func TestUnitRefusesAnotherAllowList(t *testing.T) {
	for name, c := range map[string]struct {
		setup   func(w *world)
		point   string
		found   string
		stopped bool
	}{
		"another user":    {func(w *world) { w.proxyBad = func(b *box) { b.user = "0:0" } }, launch.PointUser, "0:0", true},
		"a mount":         {func(w *world) { w.proxyBad = func(b *box) { b.mounts = []mount{{"bind", "/etc", "/etc", false}} } }, launch.PointBinds, "/etc", true},
		"another network": {func(w *world) { w.proxyBad = func(b *box) { b.networks = append(b.networks, "bridge") } }, launch.PointNotUnit, "bridge", true},
		"another command": {func(w *world) {
			w.proxyBad = func(b *box) { b.command = []string{"egress", "--allow", "any.example:443"} }
		}, launch.PointNotUnit, "any.example:443", true},
		"another image":       {func(w *world) { w.proxyBad = func(b *box) { b.digest = caseDigest } }, launch.PointImage, caseDigest, true},
		"an end at once":      {func(w *world) { w.proxyExit = 2 }, launch.PointNotUnit, "exit status 2", true},
		"an internal network": {func(w *world) { w.nets[caseProxy] = w.unitNet() }, "routed network", "internal true", false},
		"another member of the routed network": {func(w *world) {
			w.nets[caseProxy] = &fnet{driver: "bridge", subnet: "198.18.7.0/24"}
			w.boxes = append(w.boxes, &box{name: "web", running: true, networks: []string{caseProxy}})
		}, launch.PointMember, "web", false},
		"a proxy that the fragment did not make": {func(w *world) {
			w.nets[caseProxy] = &fnet{driver: "bridge", subnet: "198.18.7.0/24"}
			w.boxes = append(w.boxes, &box{name: caseProxy, running: true, pid: 5, user: "0:0", networks: []string{caseProxy}})
		}, launch.PointImage, "", false},
	} {
		w := newEgressWorld(t)
		w.kernel("aiops-kernel")
		c.setup(w)
		_, err := w.unit("start")
		var x *launch.UnitRefusal
		if !errors.As(err, &x) || x.Point != c.point || x.Object != caseProxy || !strings.Contains(strings.Join(x.Found, " "), c.found) || x.Stopped != c.stopped {
			t.Errorf("%s: %v; want the refusal %s of %s with %q, stopped %t", name, err, c.point, caseProxy, c.found, c.stopped)
		}
		if (w.ups() == 1) != c.stopped || w.box(caseUnit) != nil || c.stopped && w.box(caseProxy) != nil || w.ran("docker network connect") {
			t.Errorf("%s: ran %q and left %v; want nothing of the run left and the kernel container unattached", name, w.calls, w.boxes)
		}
	}
	// A run that replaces the proxy alone and is refused stops the proxy and leaves the
	// instance, which then has no route.
	w := newEgressWorld(t)
	if _, err := w.unit("start"); err != nil {
		t.Fatal(err)
	}
	w.egress, w.proxyExit = append(w.egress, "--allow", "other.example:443"), 2
	if _, err := w.unit("start"); err == nil || w.box(caseUnit) == nil || w.box(caseProxy) != nil {
		t.Errorf("a proxy that ends at once beside a running instance: %v, left %v", err, w.boxes)
	}
}

// A second service that is not the one that install renders makes the fragment another's.
func TestUnitRefusesAFragmentWithAnotherSecondService(t *testing.T) {
	for name, edit := range map[string]func(s map[string]any){
		"a volume": func(s map[string]any) {
			s["volumes"] = []any{map[string]any{"type": "bind", "source": "/etc", "target": "/etc"}}
		},
		"a port":                 func(s map[string]any) { s["ports"] = []any{map[string]any{"target": 3128}} },
		"another user":           func(s map[string]any) { s["user"] = "0:0" },
		"another container name": func(s map[string]any) { s["container_name"] = "web" },
		"no routed network":      func(s map[string]any) { s["networks"] = map[string]any{"unit": nil} },
	} {
		w := newEgressWorld(t)
		w.fragProxy = edit
		for _, action := range []string{"start", "stop", "pull"} {
			w.calls = nil
			if _, err := w.unit(action); err == nil || !strings.Contains(err.Error(), "is not the fragment that install renders") || !onlyComposeConfig(w.calls) {
				t.Errorf("%s of a second service with %s: %v, ran %q; want it refused with nothing run", action, name, err, w.calls)
			}
		}
	}
}
