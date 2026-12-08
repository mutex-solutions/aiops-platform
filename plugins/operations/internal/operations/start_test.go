// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unit"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The unit of remote code (ADR-061 decisions 45, 46, 48, 49, 52, 66, 70 and 73; ADR-047
// decisions 30, 33, 36, 37, 44, 51, 56 and 69; ADR-020 decision 46; G3-D12, G3-D13,
// G3-D39): what plugin start writes under the lock and what it asks of Unit with no lock,
// the words of each refusal of Unit, the refusals of plugin enable of a remote row and its
// attempt, the stop of plugin disable and plugin remove after the change is kept, and
// plugin renew-kernel, file by file.

// unitBox answers Unit as a container runtime would, from its fields, and records each
// call with whether write.lock of the home was held then.
type unitBox struct {
	*remoteBox
	none           bool                // no container runtime
	running        bool                // the container of the unit runs
	target, engine string              // the target and the server component
	digest         string              // the digest that the running container reports, the pinned one where ""
	refusal        *launch.UnitRefusal // what start refuses
	fails          map[string]error    // what an action fails with
	started        launch.UnitStarted  // what start reports
	calls          []string            // "<action> <id>", and " locked" where write.lock was held
	carried        bool                // Unit is carried; false answers ErrNotCarried
	rows           []launch.Row        // the rows that every profile renders
}

// Render renders every profile with the rows of b, and the bundle layers alone with the
// row of the bundle of remote code disabled, as its bundle inserts it.
func (b *unitBox) Render(_ context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	rows := slices.Clone(b.rows)
	for i := range rows {
		rows[i].Enabled = rows[i].Enabled && len(q.Aside) == 0
	}
	return launch.Rendered{Composition: launch.Composition{Rows: rows}}, nil
}

func newUnitBox() *unitBox {
	return &unitBox{remoteBox: newRemoteBox(), carried: true, target: "compose", engine: "Engine", started: launch.UnitStarted{Instance: "started", Kernel: "attached", FromNone: true}}
}

// lockHeld reports whether another holder could take write.lock of home now.
func lockHeld(home string) bool {
	f, err := os.OpenFile(filepath.Join(home, lockFile), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func (b *unitBox) Unit(_ context.Context, q launch.UnitRequest) (launch.UnitReport, error) {
	call := q.Action + " " + q.ID
	if lockHeld(q.Home) {
		call += " locked"
	}
	b.calls = append(b.calls, call)
	switch {
	case !b.carried:
		return launch.UnitReport{}, launch.ErrNotCarried
	case b.none:
		return launch.UnitReport{}, fmt.Errorf("%w: docker: exec: \"docker\": executable file not found in $PATH", launch.ErrNoRuntime)
	case b.fails[q.Action] != nil:
		return launch.UnitReport{}, b.fails[q.Action]
	}
	r := launch.UnitReport{Target: b.target, Runtime: launch.UnitRuntime{Engine: b.engine}, Kernels: []string{"aiops-kernel"}}
	switch q.Action {
	case "start":
		if b.refusal != nil {
			return r, b.refusal
		}
		b.running, r.Started = true, &b.started
	case "stop":
		b.running = false
	}
	if b.running {
		ref, err := unitImage(q.Home, q.ID)
		_, d, _ := strings.Cut(ref, "@")
		r.Container = &launch.UnitContainer{Running: true, Image: ref, Digest: cmp.Or(b.digest, d)}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

// unitImage is the image reference that the fragment of id in home names.
func unitImage(home, id string) (string, error) {
	b, err := os.ReadFile(filepath.Join(home, "remote", "units", id, "compose.yaml"))
	for _, l := range strings.Split(string(b), "\n") {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(l), "image: "); ok {
			return ref, nil
		}
	}
	return "", err
}

// site is a home with acme/echo-remote installed into dev with its row enabled, on a
// Library whose toolbox is b.
func site(t *testing.T, b *unitBox) (Library, string) {
	t.Helper()
	l := Library{Box: b, LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	spec, _ := p.publish(t, remotePlugin, true)
	if _, err := p.install(t, home, "dev", spec); err != nil {
		t.Fatal(err)
	}
	return l, home
}

func start(t *testing.T, l Library, home string, progress *bytes.Buffer) (def.Started, error) {
	c := caller()
	if progress != nil {
		c.Progress = progress
	}
	return l.Start(t.Context(), def.StartRequest{Caller: c, Home: home, ID: "acme/echo-remote"})
}

// Start reads the state first, and with no container runtime writes nothing; under the
// lock it writes what the home lacks, the pair and pin, the line of the endpoint table and
// the label, and says so; with no lock it starts the unit, after a stop where it made a
// new pair while the instance ran; it waits after an attach that left the no-network mode
// on Docker alone, and on Podman with no kernel container prints the step that makes its
// network; and it reads the digest back (ADR-061 decision 45, its notes of 2026-11-28,
// 2026-12-07 and 2026-12-08).
func TestStartWritesThenRuns(t *testing.T) {
	expectfail.Test(t, "lane U3: plugin start is not built", func(t *testing.T) {
		b := newUnitBox()
		l, home := site(t, b)
		l.attach = time.Millisecond
		before := tree(t, Home{Dir: home})
		b.none = true
		if _, err := start(t, l, home, nil); !errors.Is(err, launch.ErrNoRuntime) || !equal(tree(t, Home{Dir: home}), before) || !slices.Equal(b.calls, []string{"state acme/echo-remote"}) {
			t.Fatalf("Start with no runtime: %v, calls %q; want ErrNoRuntime after the state read alone, and nothing written", err, b.calls)
		}
		b.none = false

		// The pin and the line are absent, and the instance runs: a new pair, a new line, the
		// label, then a stop and a start, each with no lock.
		if err := errors.Join(os.RemoveAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote")), os.WriteFile(filepath.Join(home, "sidecars.json"), []byte(`{"tableVersion":1,"endpoints":[]}`), 0o600)); err != nil {
			t.Fatal(err)
		}
		labels := map[string]string{}
		l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
			getLabel: func(p string) (string, error) { return cmp.Or(labels[p], "unconfined_u:object_r:user_home_t:s0"), nil },
			setLabel: func(p, v string) error { labels[p] = v; return nil }}
		b.running, b.calls = true, nil
		var progress bytes.Buffer
		s, err := start(t, l, home, &progress)
		instance := filepath.Join(home, "remote", "instances", "acme", "echo-remote")
		ref, _ := unitImage(home, "acme/echo-remote")
		if err != nil || s.Outcome != "restarted" || s.Image != ref || s.Kernel != "attached" || s.KernelContainer != "aiops-kernel" || s.Target != "compose" {
			t.Fatalf("Start = %+v, %v", s, err)
		}
		if want := []string{"state acme/echo-remote", "stop acme/echo-remote", "start acme/echo-remote", "state acme/echo-remote"}; !slices.Equal(b.calls, want) {
			t.Errorf("Unit was asked %q; want %q, none under the lock", b.calls, want)
		}
		if !slices.Contains(s.Change.Notes, "a new credential was made for acme/echo-remote") || !slices.Contains(s.Change.Notes, "the endpoint of acme/echo-remote was written again") ||
			!slices.Contains(s.Change.Notes, instance+": labelled container_file_t") || len(s.Change.Written) != 3 {
			t.Errorf("the write phase: %+v; want the pair, the line, their notes and the label", s.Change)
		}
		if fingerprint(t, filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem")) == "" || labels[instance] != "unconfined_u:object_r:container_file_t:s0" {
			t.Errorf("no pin, or the label %q", labels[instance])
		}
		if want := "waiting 5 s after the first attach of the kernel container aiops-kernel: its resolver reads the new network within that time\n"; progress.String() != want {
			t.Errorf("progress %q; want %q", progress.String(), want)
		}

		// A second start writes nothing but the label, and on Podman makes no wait; with no
		// kernel container there it prints the step that makes the network of the kernel.
		b.calls, b.engine, b.started = nil, "Podman Engine", launch.UnitStarted{Instance: "running", Kernel: "none"}
		progress.Reset()
		s, err = start(t, l, home, &progress)
		step := fmt.Sprintf("the kernel container of %s joins the network %s on Podman: make it with \"podman network create --internal %s\"\n", home, kernelNetwork(home), kernelNetwork(home))
		if err != nil || s.Outcome != "running" || len(s.Change.Written) != 0 || progress.String() != step || !strings.HasPrefix(kernelNetwork(home), "aiops-kernel-") || len(kernelNetwork(home)) != 29 {
			t.Errorf("a second Start on Podman = %+v, %v, progress %q; want running, nothing written and the step %q", s, err, progress.String(), step)
		}

		// The digest read back is held to the pinned one; another stops the container.
		b.digest, b.calls = "sha256:"+strings.Repeat("d", 64), nil
		if _, err := start(t, l, home, nil); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "has the image sha256:dddd") || b.calls[len(b.calls)-1] != "stop acme/echo-remote" {
			t.Errorf("a container of another digest: %v, calls %q; want a refusal naming both digests and a stop", err, b.calls)
		}
	})
}

// Start refuses, writing and starting nothing, an id that the home holds no unit of, an
// installed artifact that check 5 denies, and a unit one byte off what install renders,
// naming what differs; a refusal of Unit start is worded with the texts of ADR-061
// decision 45 and keeps what the write phase wrote (G3-D13).
func TestStartRefusals(t *testing.T) {
	expectfail.Test(t, "lane U3: plugin start is not built", func(t *testing.T) {
		b := newUnitBox()
		l, home := site(t, b)
		before := tree(t, Home{Dir: home})
		if _, err := l.Start(t.Context(), def.StartRequest{Caller: caller(), Home: home, ID: "acme/none"}); !errors.Is(err, def.ErrRefused) ||
			err.Error() != "operations: refused: "+home+" holds no unit of acme/none: no remote artifact of that id is installed" {
			t.Errorf("an id with no unit: %v", err)
		}
		digest := strings.TrimPrefix(lockDigest(t, home), "sha256:")
		rec := filepath.Join(home, "verified", "sha256-"+digest, "record.yaml")
		good, _ := os.ReadFile(rec)
		for why, c := range map[string]struct {
			edit func()
			want string
		}{
			"an unknown signer": {func() { _ = os.WriteFile(rec, bytes.Replace(good, []byte("signer: "), []byte("signer: x"), 1), 0o600) },
				"operations: refused: acme/echo-remote is denied with check 5: the record names the signer x"},
			"an unsigned record": {func() { _ = os.WriteFile(rec, regexpSigner(good, "unsigned"), 0o600) },
				"operations: refused: acme/echo-remote is denied with check 5: the record names no signer, and allowUnsigned covers no remote code: nothing was started"},
			"a kept file off the lock": {func() {
				_ = os.WriteFile(filepath.Join(home, "bundles", "acme", "echo-remote", "artifact.json"), []byte("{}"), 0o600)
			}, "operations: refused: acme/echo-remote is denied with check 5: the kept artifact.json of acme/echo-remote is not the locked digest"},
			"a unit file one byte off": {func() {
				f, _ := os.OpenFile(filepath.Join(home, "remote", "units", "acme", "echo-remote", unit.Name("acme/echo-remote")+".service"), os.O_APPEND|os.O_WRONLY, 0)
				_, _ = f.WriteString("#")
				_ = f.Close()
			}, "operations: refused: the unit of acme/echo-remote in " + home + " is not what install renders for the locked artifact: " + unit.Name("acme/echo-remote") +
				".service differs at byte "},
		} {
			_, l2 := l, home
			snapshot := tree(t, Home{Dir: l2})
			c.edit()
			edited := tree(t, Home{Dir: l2})
			b.calls = nil
			_, err := start(t, l, home, nil)
			if !errors.Is(err, def.ErrRefused) || !strings.HasPrefix(err.Error(), c.want) || !equal(tree(t, Home{Dir: home}), edited) || slices.Contains(b.calls, "start acme/echo-remote") {
				t.Errorf("%s: %v, calls %q; want %q, nothing written and nothing started", why, err, b.calls, c.want)
			}
			restoreTree(t, home, snapshot)
		}
		_ = before

		of := "a network named " + unit.Name("acme/echo-remote") + " exists and is not the network of the unit of acme/echo-remote of " + home + ": "
		for _, c := range []struct {
			x    launch.UnitRefusal
			want string
		}{
			{launch.UnitRefusal{Point: launch.PointInternal, Object: unit.Name("acme/echo-remote")}, of + "it is not internal: nothing was started"},
			{launch.UnitRefusal{Point: launch.PointHostAddress, Object: unit.Name("acme/echo-remote"), Found: []string{"192.0.2.1"}, Stopped: true},
				of + "the host holds the address 192.0.2.1 in it: the instance that this run started was stopped"},
			{launch.UnitRefusal{Point: launch.PointMember, Object: unit.Name("acme/echo-remote"), Found: []string{"web"}},
				of + "web is a member and is neither the instance nor the kernel container of " + home + ": nothing was started"},
			{launch.UnitRefusal{Point: launch.PointUID, Object: "x", Found: []string{"0"}, Stopped: true},
				"the instance of acme/echo-remote runs as the uid 0 on the host, which is root: the instance that this run started was stopped"},
			{launch.UnitRefusal{Point: launch.PointUID, Object: "x", Found: []string{"1000"}, Stopped: true},
				"the instance of acme/echo-remote runs as the uid 1000 on the host, which is the site user's: the instance that this run started was stopped"},
			{launch.UnitRefusal{Point: launch.PointKernels, Object: home + "/run", Found: []string{"aiops-a", "aiops-b"}},
				"two running containers bind " + home + "/run: aiops-a, aiops-b: nothing was started"},
			{launch.UnitRefusal{Point: launch.PointUser, Object: "remote-plugin-x", Unreported: true, Stopped: true},
				"the container runtime does not report user of remote-plugin-x: the instance that this run started was stopped"},
			{launch.UnitRefusal{Point: launch.PointNotUnit, Object: "remote-plugin-x", Found: []string{"another bind"}},
				"a container named remote-plugin-x runs and is not the unit of acme/echo-remote of " + home + ": another bind: nothing was started"},
			{launch.UnitRefusal{Point: launch.PointDriver, Object: unit.Name("acme/echo-remote"), Found: []string{"macvlan"}}, of + "its driver is macvlan, not bridge: nothing was started"},
		} {
			b.refusal = &c.x
			if _, err := start(t, l, home, nil); !errors.Is(err, def.ErrRefused) || err.Error() != "operations: refused: "+c.want {
				t.Errorf("the refusal %+v: %v; want %q", c.x, err, c.want)
			}
		}
	})
}

// lockDigest is the digest of acme/echo-remote in plugins.lock of dev.
func lockDigest(t *testing.T, home string) string {
	t.Helper()
	locked, err := readLock(Home{Dir: home}, "dev")
	if err != nil || len(locked) != 1 {
		t.Fatalf("plugins.lock of dev: %+v, %v", locked, err)
	}
	return locked[0].Digest
}

// regexpSigner is the record b with its signer replaced by s.
func regexpSigner(b []byte, s string) []byte {
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "signer: ") {
			l = "signer: " + s
		}
		out = append(out, l)
	}
	return []byte(strings.Join(out, "\n"))
}

// restoreTree writes the files of snapshot back into home.
func restoreTree(t *testing.T, home string, snapshot map[string]string) {
	t.Helper()
	for rel, data := range snapshot {
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(rel)), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chmod(filepath.Join(home, "remote", "instances", "acme", "echo-remote"), 0o755)
}
