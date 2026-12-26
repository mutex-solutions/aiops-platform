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
	rootful        bool                // the runtime is rootful
	foreign        bool                // the container of the unit name binds another directory, which stop leaves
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

// profileBox is unitBox whose Render answers per profile and aside: full rows for a
// render with no Aside, aside rows for a render that sets aside the profile and site
// layers, and an error for a profile that does not render.
type profileBox struct {
	*unitBox
	full  map[string][]launch.Row
	aside map[string][]launch.Row
	fails map[string]error
}

func (b *profileBox) Render(_ context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	if err := b.fails[q.Profile]; err != nil {
		return launch.Rendered{}, err
	}
	rows := b.full[q.Profile]
	if len(q.Aside) > 0 {
		if a, ok := b.aside[q.Profile]; ok {
			rows = a
		}
	}
	return launch.Rendered{Composition: launch.Composition{Rows: rows}}, nil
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
	r := launch.UnitReport{Target: b.target, Runtime: launch.UnitRuntime{Engine: b.engine, Rootless: !b.rootful}, Kernels: []string{"aiops-kernel"}}
	switch q.Action {
	case "start":
		if b.refusal != nil {
			return r, b.refusal
		}
		b.running, r.Started = true, &b.started
	case "stop":
		b.running = b.running && b.foreign
	}
	if b.running {
		ref, err := unitImage(q.Home, q.ID)
		_, d, _ := strings.Cut(ref, "@")
		src := filepath.Join(q.Home, "remote", "instances", filepath.FromSlash(q.ID))
		if b.foreign {
			src = filepath.Join(filepath.Dir(q.Home), "another-home", "remote", "instances", filepath.FromSlash(q.ID))
		}
		r.Container = &launch.UnitContainer{Running: true, Image: ref, Digest: cmp.Or(b.digest, d), Binds: []launch.Bind{{Source: src, Target: "/aiops/identity", ReadOnly: true}}}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

// unitImage is the image reference that the fragment of id in home gives its instance.
func unitImage(home, id string) (string, error) {
	var f struct {
		Services map[string]struct{ Image string }
	}
	err := readYAML(filepath.Join(home, "remote", "units", id, "compose.yaml"), &f)
	return f.Services["instance"].Image, err
}

// site is a home with acme/echo-remote installed into dev with its row enabled, on a
// Library whose toolbox is b.
func site(t testing.TB, b *unitBox) (Library, string) {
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

func start(t testing.TB, l Library, home string, progress *bytes.Buffer) (def.Started, error) {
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
	if err := errors.Join(os.RemoveAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote")), os.WriteFile(filepath.Join(home, "remote", "sidecars.json"), []byte(`{"tableVersion":1,"endpoints":[]}`), 0o600)); err != nil {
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
}

// A Podman store may report a different repository even for the same digest.
// The refusal must name the unit's reference as well as what the runtime found
// (ADR-047 decision 73; ADR-061 decision 45).
func TestStartImageRefusalNamesBothReferences(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	b.engine = "Podman Engine"
	const id = "acme/echo-remote"
	pinned, err := unitImage(home, id)
	if err != nil {
		t.Fatal(err)
	}
	_, digest, ok := strings.Cut(pinned, "@")
	if !ok || digest == "" {
		t.Fatal("expected a unit image pinned by digest")
	}
	for _, actual := range []string{digest, "sha256:" + strings.Repeat("d", 64)} {
		found := "registry.test/other/image@" + actual
		b.refusal = &launch.UnitRefusal{Point: launch.PointImage, Object: unit.Name(id), Found: []string{actual, found}}
		b.calls = nil
		_, err := start(t, l, home, nil)
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), found) || !strings.Contains(err.Error(), "nothing was started") || slices.Contains(b.calls, "stop "+id) {
			t.Fatalf("image refusal: %v, calls %q; want the observed reference and no stop", err, b.calls)
		}
		if !strings.Contains(err.Error(), pinned) {
			t.Errorf("image refusal: %v; missing pinned reference %s", err, pinned)
		}
	}
}

// Start of a write that fails and is restored reports only the restore and the notes of
// what happened before the write, never that a credential was made or the endpoint line
// was written again (ADR-061 decisions 17, 45 and 70).
func TestStartReportsOnlyTheRestoreOfAFailedWrite(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	instances := filepath.Join(home, "remote", "instances")
	if err := errors.Join(os.RemoveAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote")),
		os.WriteFile(filepath.Join(home, "remote", "sidecars.json"), []byte(`{"tableVersion":1,"endpoints":[]}`), 0o600),
		os.Chmod(instances, 0o755)); err != nil {
		t.Fatal(err)
	}
	l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
		getLabel: func(string) (string, error) { return "u:r:t:s0", nil }, setLabel: func(string, string) error { return errors.New("refused") }}
	before := tree(t, Home{Dir: home})
	s, err := start(t, l, home, nil)
	if err == nil || !strings.Contains(err.Error(), "the label container_file_t") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("Start with a refused label: %+v, %v; want the error of the label", s, err)
	}
	closed := "set " + instances + " to mode 0700"
	if len(s.Change.Written) != 0 || !slices.Contains(s.Change.Notes, "restored the home from its snapshot") ||
		!slices.ContainsFunc(s.Change.Notes, func(n string) bool { return strings.Contains(n, closed) }) ||
		slices.Contains(s.Change.Notes, "a new credential was made for acme/echo-remote") ||
		slices.Contains(s.Change.Notes, "the endpoint of acme/echo-remote was written again") {
		t.Errorf("Start of a restored write = %+v; want Written empty, the restore and closed-dirs notes, and no note of what it dropped", s.Change)
	}
	if after := tree(t, Home{Dir: home}); !equal(after, before) {
		t.Errorf("the home after a restored write is %v; want %v", after, before)
	}
}

// Start refuses, writing and starting nothing, an id that the home holds no unit of, an
// installed artifact that check 5 denies, and a unit one byte off what install renders,
// naming what differs; a refusal of Unit start is worded with the texts of ADR-061
// decision 45 and keeps what the write phase wrote (G3-D13).
func TestStartRefusals(t *testing.T) {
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

// Enable of a remote row refuses, before any write and any submission, a row whose
// plugin the endpoint table lacks and one whose pin is absent, each with the exact
// command; otherwise it replaces the attempt value of the line with the other changes
// and, with no process on the profile, keeps it and says that the instance is not
// checked (ADR-061 decisions 52 and 66; ADR-047 decision 53).
func TestEnableOfARemoteRow(t *testing.T) {
	b := newUnitBox()
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	l, home := site(t, b)
	_, lines := endpointTable(t, home)
	enable := func() (def.Change, error) {
		return l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
	}
	ch, err := enable()
	_, now := endpointTable(t, home)
	note := `the instance of acme/echo-remote is not checked until a process runs dev: start it with "aiopsctl plugin start acme/echo-remote"`
	if err != nil || ch.Outcome != def.NotRunning || !slices.Contains(ch.Notes, note) || len(now) != 1 || now[0]["attempt"] == lines[0]["attempt"] || now[0]["address"] != lines[0]["address"] {
		t.Fatalf("Enable = %+v, %v, the line %v was %v; want not-running with the note, and another attempt", ch, err, now, lines)
	}
	for why, c := range map[string]struct {
		rm   string
		want string
	}{
		"no endpoint": {"remote/sidecars.json", "operations: refused: the endpoint table of " + home + " holds no endpoint of acme/echo-remote, the plugin of the row echo-remote:echo: run \"aiopsctl plugin start acme/echo-remote\""},
		"no pin":      {"remote/pins", "operations: refused: " + home + " holds no pin of acme/echo-remote, the plugin of the row echo-remote:echo: its credential was revoked: run \"aiopsctl plugin start acme/echo-remote\""},
	} {
		snapshot := tree(t, Home{Dir: home})
		if err := os.RemoveAll(filepath.Join(home, filepath.FromSlash(c.rm))); err != nil {
			t.Fatal(err)
		}
		edited := tree(t, Home{Dir: home})
		if ch, err := enable(); err == nil || err.Error() != c.want || ch.Result != nil || !equal(tree(t, Home{Dir: home}), edited) {
			t.Errorf("%s: %+v, %v; want %q and nothing written", why, ch, err, c.want)
		}
		_ = os.MkdirAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote"), 0o700)
		restoreTree(t, home, snapshot)
	}
}

// Disable of the last enabled row of a remote plugin deletes the pin with its change,
// keeps it, releases the lock and only then stops the unit; a stop that fails keeps the
// change, the pin deleted, with ErrNotStopped and the stop of the target; on the systemd
// target a note says that root's copy stays enabled; in a server process, which carries no
// Unit, a note says that the command run on the host stops it. Remove stops the unit
// before the files of the unit go, and keeps them where the stop failed (ADR-061 decision
// 49; ADR-047 decisions 35 and 37).
func TestDisableAndRemoveStopTheUnit(t *testing.T) {
	t.Parallel()
	enabled := []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	disabled := []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}}
	b := newUnitBox()
	b.rows = enabled
	l, home := site(t, b)
	pin := filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem")
	enable := func(l Library, home string) {
		t.Helper()
		if _, err := l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil {
			t.Fatal(err)
		}
	}
	enable(l, home)
	disable := func() (def.Change, error) {
		b.rows = disabled
		return l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
	}
	b.running, b.calls = true, nil
	ch, err := disable()
	if _, serr := os.Stat(pin); err != nil || ch.Unit != (def.UnitDone{ID: "acme/echo-remote", Outcome: def.UnitStopped, Target: "compose"}) || serr == nil ||
		!slices.Equal(b.calls, []string{"state acme/echo-remote", "stop acme/echo-remote"}) {
		t.Fatalf("Disable = %+v, %v, calls %q; want the pin deleted and the unit stopped with no lock", ch, err, b.calls)
	}

	b2 := newUnitBox()
	b2.rows, b2.target = enabled, "systemd"
	l2, home2 := site(t, b2)
	l2.attach = time.Millisecond
	enable(l2, home2)
	b2.running, b2.fails = true, map[string]error{"stop": errors.New("systemctl stop x.service: Access denied")}
	b2.rows = disabled
	ch, err = l2.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home2, Profile: "dev", Row: "echo-remote:echo"})
	name := unit.Name("acme/echo-remote")
	want := "operations: the row echo-remote:echo is disabled and the credential of acme/echo-remote is revoked; its unit was not stopped: systemctl stop x.service: Access denied: run \"systemctl stop " + name + "\""
	if !errors.Is(err, def.ErrNotStopped) || err.Error() != want || ch.Unit.Outcome != def.UnitNotStopped || ch.Unit.Command != "systemctl stop "+name {
		t.Errorf("a stop that fails: %+v, %v; want %q", ch.Unit, err, want)
	}
	if _, err := os.Stat(filepath.Join(home2, "remote", "pins", "acme", "echo-remote")); err == nil {
		t.Error("a stop that failed restored the pin")
	}
	b2.fails = nil
	b2.rows = enabled
	if _, err := l2.Start(t.Context(), def.StartRequest{Caller: caller(), Home: home2, ID: "acme/echo-remote"}); err != nil {
		t.Fatal(err)
	}
	enable(l2, home2)
	b2.rows = disabled
	if ch, err = l2.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home2, Profile: "dev", Row: "echo-remote:echo"}); err != nil ||
		!slices.Contains(ch.Notes, "the copy of "+name+".service that root installed stays enabled in the service manager") {
		t.Errorf("a stop on the systemd target: %+v, %v; want the note of root's copy", ch, err)
	}

	b3 := newUnitBox()
	b3.rows = enabled
	l3, home3 := site(t, b3)
	enable(l3, home3)
	b3.carried, b3.rows = false, disabled
	if ch, err = l3.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home3, Profile: "dev", Row: "echo-remote:echo"}); err != nil || ch.Unit != (def.UnitDone{}) ||
		!slices.Contains(ch.Notes, "the unit of acme/echo-remote is stopped only by the command run on the host") {
		t.Errorf("a server process: %+v, %v", ch, err)
	}

	// Remove: a stop that fails keeps the files of the unit; one that stops removes them,
	// after the stop.
	b4 := newUnitBox()
	l4, home4 := site(t, b4)
	b4.running, b4.fails = true, map[string]error{"stop": errors.New("the stop fails")}
	units := filepath.Join(home4, "remote", "units", "acme", "echo-remote")
	ch, err = l4.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home4, Profile: "dev", ID: "acme/echo-remote"})
	if _, serr := os.Stat(units); !errors.Is(err, def.ErrNotStopped) || serr != nil || !strings.HasPrefix(err.Error(), "operations: acme/echo-remote is removed from dev and its credential is revoked; its unit was not stopped: the stop fails: run \"docker stop "+name+"\"") {
		t.Errorf("Remove with a stop that fails: %v, the unit files %v; want ErrNotStopped and the files kept", err, serr)
	}
	b5 := newUnitBox()
	l5, home5 := site(t, b5)
	b5.running, b5.calls = true, nil
	stopped := false
	ch, err = l5.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home5, Profile: "dev", ID: "acme/echo-remote"})
	for _, c := range b5.calls {
		stopped = stopped || c == "stop acme/echo-remote"
	}
	if r, rerr := remoteOf(Home{Dir: home5}); err != nil || !stopped || rerr != nil || len(r.IDs) != 0 || r.Kernel != "" || ch.Unit.Outcome != def.UnitStopped {
		t.Errorf("Remove = %+v, %v, calls %q, the home %+v; want the unit stopped with no lock, then its files gone", ch, err, b5.calls, r)
	}

	// A host with no container runtime ends Disable and Remove each with ErrNotStopped and
	// the words "no container runtime" (ADR-061 decision 49).
	b7 := newUnitBox()
	b7.rows = enabled
	l7, home7 := site(t, b7)
	enable(l7, home7)
	b7.none, b7.rows = true, disabled
	if ch, err = l7.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home7, Profile: "dev", Row: "echo-remote:echo"}); !errors.Is(err, def.ErrNotStopped) || ch.Unit.Outcome != def.UnitNotStopped || !strings.Contains(err.Error(), "no container runtime") {
		t.Errorf("Disable on a host with no container runtime: %+v, %v; want ErrNotStopped and the words of the runtime", ch, err)
	}
	b8 := newUnitBox()
	l8, home8 := site(t, b8)
	b8.none = true
	if ch, err = l8.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home8, Profile: "dev", ID: "acme/echo-remote"}); !errors.Is(err, def.ErrNotStopped) || ch.Unit.Outcome != def.UnitNotStopped || !strings.Contains(err.Error(), "no container runtime") {
		t.Errorf("Remove on a host with no container runtime: %+v, %v; want ErrNotStopped and the words of the runtime", ch, err)
	}

	// A remove from dev while ops installs the plugin, and no enabled row of either names
	// it, revokes the credential and keeps the rest, which ops names.
	l6 := Library{Box: newUnitBox(), LockWait: time.Second}
	p := newPublisher(t, l6, "remote")
	home6 := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home6)
	spec, _ := p.publish(t, remotePlugin, true)
	for _, profile := range []string{"dev", "ops"} {
		if _, err := p.install(t, home6, profile, spec); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, Home{Dir: filepath.Join(home6, "remote")})
	if _, err := l6.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home6, Profile: "dev", ID: "acme/echo-remote"}); err != nil {
		t.Fatal(err)
	}
	delete(before, "pins/acme/echo-remote/cert.pem")
	if after := tree(t, Home{Dir: filepath.Join(home6, "remote")}); !equal(before, after) {
		t.Errorf("remove from dev while ops installs the plugin left remote/ %v; want %v, the pin revoked alone", after, before)
	}
}

// Remove of a remote plugin from dev leaves the pin and the unit while an enabled row
// of the cli profile names the plugin: cli is another profile of the home, which boot
// admits with an enabled remote row of a locked artifact (§4 (cb); ADR-061 decision 49;
// ADR-063 decision 68; ADR-047 decision 7).
func TestRemoveLeavesTheUnitWhenCliEnablesTheRemoteRow(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	lock, err := os.ReadFile(filepath.Join(home, "profiles", "dev", "plugins.lock"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, Home{Dir: home}, "profiles/cli/profile.yaml", "bundles: [acme/echo-remote]\n")
	put(t, Home{Dir: home}, "profiles/cli/plugins.lock", string(lock))
	row := launch.Row{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}
	enabled := row
	enabled.Enabled = true
	l.Box = &profileBox{unitBox: b, full: map[string][]launch.Row{"dev": {row}, "cli": {enabled}}}
	b.running, b.calls = true, nil
	pin := filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem")
	before, berr := os.ReadFile(pin)
	ch, err := l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote"})
	after, aerr := os.ReadFile(pin)
	if berr != nil || aerr != nil || !bytes.Equal(before, after) || err != nil ||
		ch.Unit != (def.UnitDone{ID: "acme/echo-remote", Outcome: def.UnitLeft}) || len(b.calls) != 0 || !b.running {
		t.Errorf("Remove with an enabled remote row in cli = %+v, %v, calls %q; want left, the pin kept and no stop", ch, err, b.calls)
	}
}

// lostUnit renders dev as enabling the remote row, whose bundle does not read, until the
// profile layer disables it, and ops as it says.
type lostUnit struct {
	*unitBox
	ops []string
}

func (b *lostUnit) Render(_ context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	layer, _ := os.ReadFile(filepath.Join(q.Home, "profiles", q.Profile, "aiops.patch.yml"))
	switch {
	case q.Profile == "ops":
		return launch.Rendered{Composition: launch.Composition{Lost: b.ops}}, nil
	case len(q.Aside) > 0 || strings.Contains(string(layer), "enabled: false"):
		return launch.Rendered{}, nil
	}
	return launch.Rendered{Composition: launch.Composition{Lost: []string{"echo-remote:echo"}}}, nil
}

// A disable of a remote row whose bundle does not read revokes the credential and stops the
// unit, as that of a composed row does, unless another profile enables such a row (ADR-061
// decision 49; ADR-066 decision 6).
func TestDisableOfALostRemoteRowStopsTheUnit(t *testing.T) {
	t.Parallel()
	for want, ops := range map[string][]string{def.UnitStopped: nil, def.UnitLeft: {"echo-remote:echo"}} {
		b := newUnitBox()
		l, home := site(t, b)
		put(t, Home{Dir: home}, "profiles/ops/profile.yaml", "bundles: [acme/echo-remote]\n")
		if err := os.Remove(filepath.Join(home, "bundles", "acme", "echo-remote", "bundle.yaml")); err != nil {
			t.Fatal(err)
		}
		l.Box, b.running, b.calls = &lostUnit{b, ops}, true, nil
		ch, err := l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
		_, pin := os.Stat(filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem"))
		if err != nil || ch.Unit.Outcome != want || (pin == nil) != (want == def.UnitLeft) || b.running != (want == def.UnitLeft) {
			t.Errorf("Disable = %+v, %v, calls %q, pin %v; want the unit %s", ch, err, b.calls, pin, want)
		}
	}
}

// A Disable of a remote row that the bundle layers already disable writes nothing, and
// still leaves the unit while another profile or the site layer keeps the plugin
// enabled; the render error of another profile is named as well (§4 (cb); ADR-061
// decision 49; ADR-063 decision 68).
func TestDisableWithoutAWriteLeavesTheUnit(t *testing.T) {
	t.Parallel()
	disabled := []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}}
	enabled := []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	cases := []struct {
		name     string
		full     map[string][]launch.Row
		aside    map[string][]launch.Row
		fails    map[string]error
		profiles []string
		wantUnit string
		wantNote string
	}{
		{
			name:     "another profile enables the remote row",
			full:     map[string][]launch.Row{"dev": disabled, "ops": enabled},
			aside:    map[string][]launch.Row{"dev": disabled},
			profiles: []string{"ops"},
			wantUnit: def.UnitLeft,
		},
		{
			name:     "the site layer enables the remote row",
			full:     map[string][]launch.Row{"dev": enabled},
			aside:    map[string][]launch.Row{"dev": disabled},
			wantUnit: def.UnitLeft,
			wantNote: "overrides the change",
		},
		{
			name:     "a profile that does not render is named",
			full:     map[string][]launch.Row{"dev": disabled},
			aside:    map[string][]launch.Row{"dev": disabled},
			fails:    map[string]error{"ops": errors.New("ops does not compose")},
			profiles: []string{"ops"},
			wantNote: "ops does not render, so no row of it is read as naming acme/echo-remote: ops does not compose",
		},
	}
	for _, tc := range cases {
		b := newUnitBox()
		l, home := site(t, b)
		for _, p := range tc.profiles {
			put(t, Home{Dir: home}, "profiles/"+p+"/profile.yaml", "bundles: []\n")
		}
		l.Box = &profileBox{unitBox: b, full: tc.full, aside: tc.aside, fails: tc.fails}
		b.running, b.calls = true, nil
		before := tree(t, Home{Dir: home})
		ch, err := l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
		after := tree(t, Home{Dir: home})
		wantUnit := def.UnitDone{}
		if tc.wantUnit != "" {
			wantUnit = def.UnitDone{ID: "acme/echo-remote", Outcome: tc.wantUnit}
		}
		if err != nil || ch.Unit != wantUnit || len(b.calls) != 0 || !b.running ||
			!equal(after, before) || len(ch.Written) != 0 {
			t.Errorf("%s: %+v, %v, calls %q; want unit %+v, nothing written, the pin kept and no stop", tc.name, ch, err, b.calls, wantUnit)
		}
		if _, serr := os.Stat(filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem")); serr != nil {
			t.Errorf("%s removed the pin: %v", tc.name, serr)
		}
		if tc.wantNote != "" && !slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, tc.wantNote) }) {
			t.Errorf("%s: notes %q; want a note with %q", tc.name, ch.Notes, tc.wantNote)
		}
	}
}

// A Disable or a Remove whose submission keeps the change with no confirmed result, here
// a process that runs the profile and does not answer, and whose stop then fails, returns
// both errors: the one of the submission, and the not-stopped one in the words of ADR-061
// decision 49, which matches ErrNotStopped and names the stop to run.
func TestDisableAndRemoveWithNoAnswerAndAStopThatFails(t *testing.T) {
	t.Parallel()
	enabled := []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	name := unit.Name("acme/echo-remote")
	for _, method := range []string{"Disable", "Remove"} {
		b := newUnitBox()
		b.rows = enabled
		l, home := site(t, b)
		if _, err := l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "run", "status.json"), []byte(`{"phase":"running","profile":"dev"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		b.rows, b.running, b.fails = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}}, true, map[string]error{"stop": errors.New("the stop fails")}
		var ch def.Change
		var err error
		if method == "Disable" {
			ch, err = l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo", ConnectWait: time.Millisecond})
		} else {
			ch, err = l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote", ConnectWait: time.Millisecond})
		}
		if !errors.Is(err, def.ErrSubmission) || !errors.Is(err, def.ErrNotStopped) || ch.Outcome != def.RestartRequired || ch.Unit.Outcome != def.UnitNotStopped ||
			!strings.Contains(err.Error(), "its unit was not stopped: the stop fails: run \"docker stop "+name+"\"") {
			t.Errorf("%s with no answer and a stop that fails: %+v, %v; want ErrSubmission and ErrNotStopped with the stop to run", method, ch, err)
		}
	}
}

// RenewKernel refuses a home with no remote/kernel/ and a host with no container runtime,
// writing nothing; under the lock it makes the new pair, writes kernel.pem into every
// instance and replaces remote/kernel/, so that the old key is in no file and no pin and
// no pair of an instance changes in a byte; a write that fails leaves the old pair whole;
// with no lock it restarts each unit that ran, and one that it cannot restart is
// not-restarted with its command (ADR-061 decisions 70 and 73).
func TestRenewKernel(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	l.attach = time.Millisecond
	renew := func() (def.Renewed, error) {
		return l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
	}
	before := tree(t, Home{Dir: home})
	b.none = true
	if _, err := renew(); !errors.Is(err, launch.ErrNoRuntime) || !equal(tree(t, Home{Dir: home}), before) {
		t.Errorf("no runtime: %v", err)
	}
	b.none = false
	l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
		getLabel: func(string) (string, error) { return "u:r:t:s0", nil }, setLabel: func(string, string) error { return errors.New("refused") }}
	if _, err := renew(); err == nil || !equal(tree(t, Home{Dir: home}), before) {
		t.Errorf("a label that is refused: %v; want the old pair whole", err)
	}
	l.host = nil
	oldKey := before["remote/kernel/key.pem"]
	b.running, b.calls = true, nil
	r, err := renew()
	after := tree(t, Home{Dir: home})
	name := unit.Name("acme/echo-remote")
	if err != nil || r.Fingerprint == "" || r.Fingerprint != fingerprint(t, filepath.Join(home, "remote", "kernel", "cert.pem")) || len(r.Units) != 1 ||
		r.Units[0].Outcome != def.UnitRestarted || !strings.Contains(r.Units[0].Image, "@sha256:") {
		t.Fatalf("RenewKernel = %+v, %v", r, err)
	}
	for rel, data := range after {
		if strings.Contains(data, oldKey) {
			t.Errorf("%s holds the old key", rel)
		}
	}
	for _, rel := range []string{"remote/instances/acme/echo-remote/key.pem", "remote/instances/acme/echo-remote/cert.pem", "remote/pins/acme/echo-remote/cert.pem"} {
		if after[rel] != before[rel] {
			t.Errorf("%s changed", rel)
		}
	}
	if after["remote/instances/acme/echo-remote/kernel.pem"] != after["remote/kernel/cert.pem"] || after["remote/kernel/cert.pem"] == before["remote/kernel/cert.pem"] {
		t.Error("kernel.pem of the instance is not the new certificate")
	}
	if want := []string{"state acme/echo-remote", "stop acme/echo-remote", "start acme/echo-remote", "state acme/echo-remote"}; !slices.Equal(b.calls, want) {
		t.Errorf("Unit was asked %q; want %q, none under the lock", b.calls, want)
	}
	for _, c := range []struct {
		fails   map[string]error
		command string
	}{
		{map[string]error{"stop": errors.New("the stop fails")}, "docker restart " + name},
		{map[string]error{"start": errors.New("the start fails")}, "aiopsctl plugin start acme/echo-remote"},
	} {
		b.running, b.fails = true, c.fails
		r, err := renew()
		if !errors.Is(err, def.ErrNotRestarted) || len(r.Units) != 1 || r.Units[0].Outcome != def.UnitNotRestarted || r.Units[0].Command != c.command || r.Units[0].Reason == "" {
			t.Errorf("%v: %+v, %v; want not-restarted with %q", c.fails, r.Units, err, c.command)
		}
		b.fails = nil
	}
	b.running = false
	if r, err := renew(); err != nil || r.Units[0].Outcome != def.UnitNotRunning {
		t.Errorf("a unit that does not run: %+v, %v", r.Units, err)
	}
	if err := os.RemoveAll(filepath.Join(home, "remote", "kernel")); err != nil {
		t.Fatal(err)
	}
	if _, err := renew(); err == nil || err.Error() != "operations: refused: "+home+" holds no kernel pair: no remote artifact is installed" {
		t.Errorf("no kernel pair: %v", err)
	}
}

// On rootful Podman, which the state of step 1 reports, RenewKernel refuses with the text
// of ErrNoRuntime before the write phase: no pair, instance kernel.pem or label is written,
// nothing is restarted, and no fingerprint is reported (ADR-061 decision 70; ADR-047
// decision 68).
func TestRenewKernelRefusesRootfulPodmanFirst(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	before := tree(t, Home{Dir: home})
	b.engine, b.rootful, b.calls = "Podman Engine", true, nil
	r, err := l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
	if !errors.Is(err, launch.ErrNoRuntime) || err.Error() != "no container runtime: podman: rootful Podman runs no unit of remote code" ||
		!equal(tree(t, Home{Dir: home}), before) || !slices.Equal(b.calls, []string{"state acme/echo-remote"}) || r.Fingerprint != "" {
		t.Errorf("RenewKernel on rootful Podman = %+v, %v, calls %q; want the refusal after the state read alone, with nothing written", r, err, b.calls)
	}
}

// RenewKernel of a write that fails and is restored keeps no fingerprint and says no new
// kernel pair was made, since the old pair stands (ADR-061 decision 70).
func TestRenewKernelReportsNoFingerprintOfARestoredWrite(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	if err := os.RemoveAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote")); err != nil {
		t.Fatal(err)
	}
	l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
		getLabel: func(string) (string, error) { return "u:r:t:s0", nil }, setLabel: func(string, string) error { return errors.New("refused") }}
	before := tree(t, Home{Dir: home})
	r, err := l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
	if err == nil || !strings.Contains(err.Error(), "the label container_file_t") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("RenewKernel with a refused label: %+v, %v; want the error of the label", r, err)
	}
	if r.Fingerprint != "" || len(r.Change.Written) != 0 || !slices.Contains(r.Change.Notes, "restored the home from its snapshot") ||
		slices.ContainsFunc(r.Change.Notes, func(n string) bool { return strings.HasPrefix(n, "a new kernel pair was made") }) {
		t.Errorf("RenewKernel of a restored write = %+v; want no fingerprint, Written empty, the restore note and no note of a new pair", r)
	}
	if after := tree(t, Home{Dir: home}); !equal(after, before) {
		t.Errorf("the home after a restored write is %v; want %v", after, before)
	}
}

// On rootful Podman, which the state of step 1 reports, Start refuses with the text of
// ErrNoRuntime before the write phase: no pair, pin, line or label is written and nothing
// starts (ADR-061 decision 45, its note of 2026-12-07).
func TestStartRefusesRootfulPodmanFirst(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	if err := os.RemoveAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, Home{Dir: home})
	b.engine, b.rootful, b.calls = "Podman Engine", true, nil
	b.fails = map[string]error{"start": fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)}
	_, err := start(t, l, home, nil)
	if !errors.Is(err, launch.ErrNoRuntime) || err.Error() != "no container runtime: podman: rootful Podman runs no unit of remote code" ||
		!equal(tree(t, Home{Dir: home}), before) || !slices.Equal(b.calls, []string{"state acme/echo-remote"}) {
		t.Errorf("Start on rootful Podman: %v, calls %q; want the refusal after the state read alone, and nothing written", err, b.calls)
	}
}

// A container of the unit name that binds another directory is the instance of another
// home on the engine, since the unit name is a function of the id alone, and no unit of
// this home: Disable and Remove give not-running with no command, Remove deletes the
// files of the unit, and RenewKernel gives not-running (ADR-047 decisions 33, 37 and 46;
// ADR-061 decisions 49 and 73).
func TestTheInstanceOfAnotherHomeIsNoUnitOfThisHome(t *testing.T) {
	t.Parallel()
	enabled := []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	for _, method := range []string{"Disable", "Remove", "RenewKernel"} {
		b := newUnitBox()
		b.rows = enabled
		l, home := site(t, b)
		l.attach = time.Millisecond
		if _, err := l.Enable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil {
			t.Fatal(err)
		}
		b.running, b.foreign = true, true
		b.refusal = &launch.UnitRefusal{Point: launch.PointNotUnit, Object: unit.Name("acme/echo-remote"), Found: []string{"another bind"}}
		var u def.UnitDone
		var err error
		switch method {
		case "Disable":
			b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}}
			var ch def.Change
			ch, err = l.Disable(t.Context(), def.RowRequest{Caller: caller(), Home: home, Profile: "dev", Row: "echo-remote:echo"})
			u = ch.Unit
		case "Remove":
			var ch def.Change
			ch, err = l.Remove(t.Context(), def.RemoveRequest{Caller: caller(), Home: home, Profile: "dev", ID: "acme/echo-remote"})
			u = ch.Unit
			if _, serr := os.Stat(filepath.Join(home, "remote", "units", "acme", "echo-remote")); serr == nil {
				t.Errorf("Remove kept the files of the unit beside the instance of another home")
			}
		case "RenewKernel":
			var r def.Renewed
			r, err = l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
			if len(r.Units) == 1 {
				u = r.Units[0]
			}
		}
		if err != nil || u.Outcome != def.UnitNotRunning || u.Command != "" || !b.running {
			t.Errorf("%s beside the instance of another home: %+v, %v; want not-running, no command and that instance left", method, u, err)
		}
	}
}

// A stopped container is worded as not the unit, with its exit status, and not as one
// that runs (s2b-report §4 (aq) 7; ADR-061 decision 45).
func TestWordedStoppedInstanceNamesItsExitStatus(t *testing.T) {
	x := launch.UnitRefusal{Point: launch.PointNotUnit, Object: "remote-plugin-x", Found: []string{"not running", "exit status 7"}, Stopped: true}
	want := "operations: refused: a container named remote-plugin-x is not the unit of acme/echo-remote of /site: not running, exit status 7: the instance that this run started was stopped"
	if got := worded(&x, "acme/echo-remote", "/site", "").Error(); got != want {
		t.Errorf("worded = %q; want %q", got, want)
	}
}

// A state read of one unit that fails with another error than ErrNoRuntime ends no step of
// RenewKernel: the pair is renewed, and that unit is not-restarted with the reason and the
// command to run (ADR-061 decisions 70 and 73).
func TestRenewKernelPastAStateThatFails(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	before := tree(t, Home{Dir: home})
	b.fails = map[string]error{"state": errors.New("docker compose config of compose.yaml: exit status 15")}
	r, err := l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
	name := unit.Name("acme/echo-remote")
	if !errors.Is(err, def.ErrNotRestarted) || len(r.Units) != 1 || r.Units[0].Outcome != def.UnitNotRestarted || r.Units[0].Command != "docker restart "+name ||
		!strings.Contains(r.Units[0].Reason, "exit status 15") || tree(t, Home{Dir: home})["remote/kernel/cert.pem"] == before["remote/kernel/cert.pem"] {
		t.Errorf("RenewKernel past a state that fails: %+v, %v; want the pair renewed and the unit not-restarted with its reason and command", r.Units, err)
	}
}

// The unit files of a registry named by an IPv6 literal hold to what install renders: the
// encoder of compose.yaml quotes an image that begins with "[", and the repository is read
// back as the value that it wrote (ADR-061 decision 45).
func TestHeldReadsTheImageOfAnIPv6Registry(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	h := Home{Dir: home}
	in, why := l.check5(t.Context(), h, "acme/echo-remote")
	if why != "" {
		t.Fatal(why)
	}
	uid, gid := l.system().ids()
	for _, repo := range []string{"[::1]:5000/acme/echo-remote", "[2001:db8::1]:5000/acme/echo-remote"} {
		files, err := unit.Render(unit.Input{ID: in.id, Image: repo + "@" + in.image, Entrypoint: in.entrypoint, Instance: h.path("remote/instances/" + in.id), UID: uid, GID: gid})
		if err != nil {
			t.Fatal(err)
		}
		for f, data := range files {
			if err := os.WriteFile(filepath.Join(home, "remote", "units", "acme", "echo-remote", filepath.FromSlash(f)), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, d := l.held(h, &in); d != "" || in.repo != repo {
			t.Errorf("the unit of the registry %s: %q, the repository %q; want no difference", repo, d, in.repo)
		}
	}
}

// RenewKernel stops a running unit and then makes the checks of Start on it: a check 5
// that denies leaves it stopped, not-restarted with the reason and aiopsctl plugin start,
// which makes the checks again, and never the restart of the target (ADR-061 decisions
// 70 and 73; ADR-020 decision 46).
func TestRenewKernelStopsAUnitThatCheck5Denies(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	if err := os.WriteFile(filepath.Join(home, "trust.yaml"), []byte("signers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.running, b.calls = true, nil
	r, err := l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
	if !errors.Is(err, def.ErrNotRestarted) || len(r.Units) != 1 || r.Units[0].Outcome != def.UnitNotRestarted || r.Units[0].Command != "aiopsctl plugin start acme/echo-remote" ||
		!strings.Contains(r.Units[0].Reason, "which trust.yaml does not list") || !slices.Contains(b.calls, "stop acme/echo-remote") || slices.Contains(b.calls, "start acme/echo-remote") || b.running {
		t.Errorf("RenewKernel of a unit that check 5 denies: %+v, %v, calls %q; want it stopped, not-restarted with aiopsctl plugin start", r.Units, err, b.calls)
	}
}

// On rootful Podman, which the state of step 1 reports, Start refuses with the text of
// ErrNoRuntime before the refusal of an id with no unit, as it does with no container
// runtime (ADR-061 decision 45, its notes of 2026-11-28 and 2026-12-07; ADR-047 decision 68).
func TestStartRefusesRootfulPodmanBeforeNoUnit(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	before := tree(t, Home{Dir: home})
	b.engine, b.rootful, b.calls = "Podman Engine", true, nil
	_, err := l.Start(t.Context(), def.StartRequest{Caller: caller(), Home: home, ID: "acme/none"})
	if !errors.Is(err, launch.ErrNoRuntime) || err.Error() != "no container runtime: podman: rootful Podman runs no unit of remote code" ||
		!equal(tree(t, Home{Dir: home}), before) || !slices.Equal(b.calls, []string{"state acme/none"}) {
		t.Errorf("Start of no unit on rootful Podman: %v, calls %q; want the rootful Podman refusal after the state read alone, and nothing written", err, b.calls)
	}
}

// With no container runtime, Start of an id with no unit ends at the state read of step 1
// with ErrNoRuntime, as the fake does (ADR-061 decision 45, its note of 2026-12-07).
func TestStartWithNoRuntimeEndsBeforeTheNoUnitRefusal(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	b.none = true
	if _, err := l.Start(t.Context(), def.StartRequest{Caller: caller(), Home: home, ID: "acme/none"}); !errors.Is(err, launch.ErrNoRuntime) {
		t.Errorf("Start of an id with no unit and no runtime: %v; want ErrNoRuntime", err)
	}
}

// A state read that fails on a fragment that docker compose config does not read meets
// a unit that is not what install renders: Start refuses it with the words of ADR-061
// decision 45 that name what differs, and writes nothing. Where the unit files are what
// install renders, the error of the state read stays the error of Start.
func TestStartRefusesAFragmentThatDoesNotRead(t *testing.T) {
	b := newUnitBox()
	l, home := site(t, b)
	f := filepath.Join(home, "remote", "units", "acme", "echo-remote", "compose.yaml")
	b.fails = map[string]error{"state": errors.New("docker compose config of " + f + ": exit status 15: validating " + f + ": services.instance.usr false schema")}
	if _, err := start(t, l, home, nil); err == nil || !strings.Contains(err.Error(), "false schema") || errors.Is(err, def.ErrRefused) {
		t.Errorf("Start where the state read fails on the rendered unit: %v; want the error of the read", err)
	}
	data, err := os.ReadFile(f)
	if err != nil || !bytes.Contains(data, []byte("    user:")) {
		t.Fatalf("compose.yaml: %q, %v", data, err)
	}
	if err := os.WriteFile(f, bytes.Replace(data, []byte("    user:"), []byte("    usr: x\n    user:"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, Home{Dir: home})
	if _, err := start(t, l, home, nil); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "is not what install renders for the locked artifact") || !equal(tree(t, Home{Dir: home}), before) {
		t.Errorf("Start of a fragment that Compose refuses: %v; want the refusal of a unit that is not what install renders, and nothing written", err)
	}
}

// A stop that fails after Start made a new pair while the instance ran leaves the
// instance on the old key: the error says that the new credential is kept and that the
// instance holds the old key until it restarts, and names the restart of its target, as
// plugin renew-kernel does (ADR-061 decisions 45 and 73).
func TestStartWhoseStopFailsAfterANewPair(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"compose", "systemd"} {
		b := newUnitBox()
		b.target = target
		l, home := site(t, b)
		if err := os.RemoveAll(filepath.Join(home, "remote", "pins", "acme", "echo-remote")); err != nil {
			t.Fatal(err)
		}
		b.running = true
		b.fails = map[string]error{"stop": errors.New("docker: Error response from daemon: cannot stop container: context deadline exceeded")}
		again := "docker restart " + unit.Name("acme/echo-remote")
		if target == "systemd" {
			again = "systemctl restart " + unit.Name("acme/echo-remote")
		}
		_, err := start(t, l, home, nil)
		if err == nil || !strings.Contains(err.Error(), "the new credential of acme/echo-remote is kept") || !strings.Contains(err.Error(), "cannot stop container") ||
			!strings.Contains(err.Error(), "the instance holds the old key until it restarts: run \""+again+"\"") {
			t.Errorf("Start whose stop fails after a new pair, on the %s target: %v; want the kept credential, the old key and %q", target, err, again)
		}
	}
}

// RenewKernel of a write that fails and is restored keeps no label note of an instance
// whose new kernel.pem the restore replaced, since only the closed directories and the
// restore stand (§4 (bw) N3; ADR-061 decision 17; ADR-061 decision 70).
func TestRenewKernelDropsAppliedLabelNotesOfARestoredWrite(t *testing.T) {
	t.Parallel()
	l := Library{Box: newUnitBox(), LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	for _, id := range []string{"acme/echo-remote", "acme/other-remote"} {
		spec, _ := p.publish(t, remoteFiles(id, nil), true)
		if _, err := p.install(t, home, "dev", spec); err != nil {
			t.Fatal(err)
		}
	}
	labels := map[string]string{}
	l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
		getLabel: func(p string) (string, error) { return cmp.Or(labels[p], "unconfined_u:object_r:user_home_t:s0"), nil },
		setLabel: func(p string, v string) error {
			if filepath.Base(p) == "other-remote" {
				return errors.New("refused")
			}
			labels[p] = v
			return nil
		}}
	before := tree(t, Home{Dir: home})
	r, err := l.RenewKernel(t.Context(), def.RenewKernelRequest{Caller: caller(), Home: home})
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("RenewKernel with a refused label: %+v, %v; want the refusal of the label", r, err)
	}
	if slices.ContainsFunc(r.Change.Notes, func(n string) bool { return strings.Contains(n, "labelled container_file_t") }) {
		t.Errorf("notes %q; want no label note of an instance once the write is restored", r.Change.Notes)
	}
	if !slices.Contains(r.Change.Notes, "restored the home from its snapshot") {
		t.Errorf("notes %q; want the note that says the snapshot was restored", r.Change.Notes)
	}
	if after := tree(t, Home{Dir: home}); !equal(before, after) {
		t.Errorf("the refused label left %v; the home held %v, which the snapshot restores", after, before)
	}
}
