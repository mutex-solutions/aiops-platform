// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The leader needs the entry of a row that has not yet obtained its sql
// view. Only the bound moduleSchemas reader may enumerate these tokens.
func TestModuleSchemasIdentifiesOnlyMountedRowsBeforeApply(t *testing.T) {
	var schemas launch.ModuleSchemas
	var table launch.ModuleTable
	leader := toy(toySpec{id: "t/leader", needs: []kernel.AnyKey{launch.ModuleSchemasKey, launch.ModuleTableKey}, apply: func(c *kernel.Context, _ any) error {
		schemas, table = launch.ModuleSchemasKey.Of(c), launch.ModuleTableKey.Of(c)
		return nil
	}})
	key := kernel.NewKey[string]("needed", 0)
	keyed := toy(toySpec{id: "t/needed", provides: []kernel.AnyKey{key}, apply: func(c *kernel.Context, _ any) error { return key.Provide(c, "here") }})
	f := newFixture(t, rows("id: leader, plugin: t/leader, roles: [api]", "id: waiting, plugin: t/user, roles: [api]", "id: needed, plugin: t/plain, roles: [api], required: true", "id: keyed, plugin: t/needed, roles: [api]", "id: disabled, plugin: t/store, roles: [api], enabled: false"), leader, keyed, toy(toySpec{id: "t/plain"}))
	f.dist.RequiredKeys = append(f.dist.RequiredKeys, key.Name())
	for _, k := range []kernel.AnyKey{launch.ModuleSchemasKey, launch.ModuleTableKey} {
		f.dist.Consumers = append(f.dist.Consumers, Binding{Key: k.Name(), Plugins: []string{leader.ID}})
	}
	done := f.start(t.Context())
	f.waitReady(t, done)
	defer stopAndWait(t, f, done)
	if rowsByID(f.lastStatus().Rows)["waiting"].State != StatePending || schemas == nil {
		t.Fatalf("want a pending consumer and an active leader: %v", f.lastStatus().Rows)
	}
	mounted := schemas.Mounted()
	if _, has := mounted["disabled"]; len(mounted) != 4 || has {
		t.Fatal("unmounted module in schema inventory")
	}
	ref := mounted["waiting"]
	if info, ok := table.Lookup(ref.Entry, ref.Origin); !ok || info.ID != "t/user" || info.Scope != "t/user" {
		t.Fatalf("wrong module for pending row: %+v", info)
	}
	for id, want := range map[string]bool{"leader": false, "waiting": false, "needed": true, "keyed": true} {
		if mounted[id].Required != want {
			t.Errorf("Required of the row %s = %t", id, mounted[id].Required)
		}
	}
}

// A schema-bound view can never admit its first consumer if the module table
// learns the entry only inside that consumer's Apply (ADR-064 decisions 3 and 8).
func TestModuleEntryIsKnownAtFirstAvailabilityCheck(t *testing.T) {
	key := kernel.NewKey[string]("firstView", 0)
	var applied atomic.Int32
	var checked atomic.Bool
	provider := toy(toySpec{id: "t/gate", needs: []kernel.AnyKey{launch.ModuleTableKey}, provides: []kernel.AnyKey{key},
		apply: func(c *kernel.Context, _ any) error {
			table := launch.ModuleTableKey.Of(c)
			return key.ProvideFor(c, func(*kernel.Context) string { return "ready" }, kernel.Available(func(caller *kernel.Context) bool {
				entry, ok := kernel.EntryOf(caller)
				info, found := table.Lookup(entry, "")
				checked.Store(true)
				return ok && found && info.ID == "t/consumer" && info.Scope == info.ID && slices.Contains(info.Inject, key.Name())
			}))
		}})
	consumer := toy(toySpec{id: "t/consumer", needs: []kernel.AnyKey{key}, apply: func(c *kernel.Context, _ any) error {
		if key.Of(c) != "ready" {
			t.Error("wrong bound view")
		}
		applied.Add(1)
		return nil
	}})
	f := newFixture(t, rows("id: gate, plugin: t/gate, roles: [api]", "id: consumer, plugin: t/consumer, roles: [api]"), provider, consumer)
	f.dist.Consumers = append(f.dist.Consumers, Binding{Key: launch.ModuleTableKey.Name(), Plugins: []string{provider.ID}})
	var root *kernel.Root
	f.opt.Kernel = func(k *kernel.Root) { root = k }
	done := f.start(t.Context())
	f.waitReady(t, done)
	defer stopAndWait(t, f, done)
	if !checked.Load() || applied.Load() != 1 || rowsByID(f.lastStatus().Rows)["consumer"].State != StateActive {
		t.Fatalf("initial check=%v Apply calls=%d rows=%v", checked.Load(), applied.Load(), f.lastStatus().Rows)
	}
	// Copying a registered name is not a way to resolve the registered module.
	other := kernel.Define(consumer.Plugin.(kernel.Plugin))
	fiber := root.Plugin(other, nil)
	if err := fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state, err := fiber.State(t.Context()); err != nil || state != kernel.Pending || applied.Load() != 1 {
		t.Fatalf("new entry with the same ID: state=%s, err=%v, Apply calls=%d", state, err, applied.Load())
	}
}

func TestEntryIndexRejectsUnknownAndAmbiguousIdentities(t *testing.T) {
	if err := (&catalog{}).indexEntries(t.Context(), kernel.Config{}); err == nil {
		t.Fatal("accepted invalid probe limits")
	}
	for _, tc := range []struct{ name, reason string }{{"undefined", "was never defined"}, {"duplicate", "share an entry"}} {
		t.Run(tc.name, func(t *testing.T) {
			p := kernel.Plugin{ID: "t/unused", Decode: func(any) (any, error) { panic("unexpected decode") }, Apply: func(*kernel.Context, any) error { panic("unexpected apply") }}
			if tc.name == "duplicate" {
				p = kernel.Define(p)
			}
			f := newFixture(t, happyBundle, ModuleEntry{ID: p.ID, Plugin: p, Module: "example.test/unused", Version: "v0.1.0"})
			if tc.name == "duplicate" {
				p.ID = "t/other"
				f.reg.Modules[p.ID] = ModuleEntry{ID: p.ID, Plugin: p, Module: "example.test/other", Version: "v0.1.0"}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if code := f.run(ctx); code != ExitInternal || !strings.Contains(f.errb.String(), tc.reason) {
				t.Fatalf("exit %d, want kernel identity refusal %q; %s", code, tc.reason, f.errb.String())
			}
		})
	}
}

// The drained service of launch 0.7 registers Drained() as an effect of the caller's
// fiber, one per key and provider, and Inventory reports it until that fiber leaves
// (ADR-064 decision 30).
func TestDrainedRegistrationIsTiedToTheCallerFiber(t *testing.T) {
	key := kernel.NewKey[string]("bootDrained", 0)
	got := make(chan launch.Drained, 1)
	p := kernel.Define(kernel.Plugin{ID: "t/drainer", Provides: []kernel.AnyKey{key},
		Inject: []kernel.Dep{kernel.Need(launch.DrainedKey)},
		Apply: func(c *kernel.Context, _ any) error {
			dr := launch.DrainedKey.Of(c)
			fn := func(context.Context) (bool, error) { return true, nil }
			if err := dr.Register(c, key, fn); err != nil {
				return err
			}
			if inv := dr.Inventory(); !slices.Equal(inv, []string{key.Name()}) {
				t.Errorf("Inventory after Register = %v, want %q", inv, key.Name())
			}
			if err := dr.Register(c.Extend(), key, fn); err == nil {
				t.Error("a second Register of one key by one provider = nil")
			}
			got <- dr
			return nil
		}})
	r := newFixture(t, rows("id: drainer, plugin: t/drainer, roles: [api]"),
		ModuleEntry{ID: "t/drainer", Module: "example.test/drainer", Version: "v0.1.0", Plugin: p,
			Provides: []string{key.Name()}, Needs: []string{launch.DrainedKey.Name()}})
	r.durable = map[string]string{"boot-drained": key.Name()}
	r.dist.Consumers = append(r.dist.Consumers, Binding{Key: launch.DrainedKey.Name(), Plugins: []string{"t/drainer"}})
	done := r.start(t.Context())
	r.waitReady(t, done)
	var dr launch.Drained
	select {
	case dr = <-got:
	case <-time.After(10 * time.Second):
		t.Fatalf("t/drainer did not register Drained(); stderr:\n%s", r.errb.String())
	}
	if inv := dr.Inventory(); !slices.Equal(inv, []string{key.Name()}) {
		t.Errorf("Inventory while active = %v, want %q", inv, key.Name())
	}
	if code := stopAndWait(t, r, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, r.errb.String())
	}
	if inv := dr.Inventory(); len(inv) != 0 {
		t.Errorf("Inventory after the provider fiber left = %v, want empty", inv)
	}
}

// What the durable leader says of a row that it did not serve is what the row waits for in
// the status, while the row is PENDING. The leader serves a row with no commit, so the
// status follows the reason and the row until it is ACTIVE.
func TestStatusNamesWhyARowWaitsForTheLeader(t *testing.T) {
	key := kernel.NewKey[string]("leaderView", 0)
	var schemas launch.ModuleSchemas
	var profile launch.ProfileContext
	var recheck launch.AvailabilityRecheck
	var open atomic.Bool
	leader := toy(toySpec{id: "t/leader", needs: []kernel.AnyKey{launch.ModuleSchemasKey, launch.ProfileContextKey, launch.AvailabilityRecheckKey}, provides: []kernel.AnyKey{key},
		apply: func(c *kernel.Context, _ any) error {
			schemas, profile, recheck = launch.ModuleSchemasKey.Of(c), launch.ProfileContextKey.Of(c), launch.AvailabilityRecheckKey.Of(c)
			if err := schemas.Waits(map[string]string{"waiting": "no schema", "store": "no schema", "gone": "no row"}); err != nil {
				return err
			}
			return key.Provide(c, "ready", kernel.Available(func(*kernel.Context) bool { return open.Load() }))
		}})
	consumer := toy(toySpec{id: "t/consumer", needs: []kernel.AnyKey{key}})
	f := newFixture(t, rows("id: leader, plugin: t/leader, roles: [api]", "id: waiting, plugin: t/consumer, roles: [api]", "id: store, plugin: t/store, roles: [api]"), leader, consumer)
	bindLaunch(f, leader.ID)
	f.dist.Consumers = append(f.dist.Consumers, Binding{Key: launch.ModuleSchemasKey.Name(), Plugins: []string{leader.ID}},
		Binding{Key: launch.AvailabilityRecheckKey.Name(), Plugins: []string{leader.ID}})
	var root *kernel.Root
	f.opt.Kernel = func(k *kernel.Root) { root = k }
	done := f.start(t.Context())
	f.waitReady(t, done)
	row := func(s ProcessStatus) RowStatus { return rowsByID(s.Rows)["waiting"] }
	if got := row(f.lastStatus()); got.State != StatePending || !slices.Equal(got.WaitsFor, []string{"no schema"}) {
		t.Errorf("the row is %s and waits for %q, want PENDING for the reason of the leader", got.State, got.WaitsFor)
	}
	if got := rowsByID(f.lastStatus().Rows)["store"]; got.State != StateActive || len(got.WaitsFor) != 0 {
		t.Errorf("an ACTIVE row waits for %q", got.WaitsFor)
	}
	if err := schemas.Waits(map[string]string{"waiting": "another reason"}); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, done, func(s ProcessStatus) bool { return slices.Equal(row(s).WaitsFor, []string{"another reason"}) })
	// The reason of a provider that withholds its key stands where the leader has none.
	if err := errors.Join(recheck.Withheld(map[string]string{"t/consumer": "no role", "t/store": "no role"}), schemas.Waits(nil)); err != nil || len(profile.Waits()) != 0 {
		t.Fatalf("Withheld and Waits = %v and leave %v", err, profile.Waits())
	}
	f.waitFor(t, done, func(s ProcessStatus) bool { return slices.Equal(row(s).WaitsFor, []string{"no role"}) })
	if err := recheck.Withheld(nil); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, done, func(s ProcessStatus) bool { return row(s).State == StatePending && len(row(s).WaitsFor) == 0 })
	// A state that changes while the row waits publishes the status again. Three statuses at
	// most may still come from what is above: one under way, a reason and a commit.
	published := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.statuses) }
	for first := published(); published() < first+4; {
		had := published()
		if err := root.Plugin(toy(toySpec{id: "t/passing"}).Plugin.(kernel.Plugin), nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.waitFor(t, done, func(ProcessStatus) bool { return len(f.statuses) > had })
	}
	open.Store(true)
	if err := root.Notify(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, done, func(s ProcessStatus) bool { return row(s).State == StateActive })
	stopAndWait(t, f, done)
	if err := schemas.Waits(nil); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Waits after the end of the process = %v, want ErrInactive", err)
	}
}

// The leader is ACTIVE while it cannot lead, and the status says so on its own row.
func TestStatusNamesWhyTheLeaderDoesNotLead(t *testing.T) {
	var schemas launch.ModuleSchemas
	leader := toy(toySpec{id: "t/leader", needs: []kernel.AnyKey{launch.ModuleSchemasKey}, apply: func(c *kernel.Context, _ any) error {
		schemas = launch.ModuleSchemasKey.Of(c)
		return schemas.Waits(map[string]string{"leader": "no database"})
	}})
	f := newFixture(t, rows("id: leader, plugin: t/leader, roles: [api]"), leader)
	f.dist.Consumers = append(f.dist.Consumers, Binding{Key: launch.ModuleSchemasKey.Name(), Plugins: []string{leader.ID}})
	done := f.start(t.Context())
	f.waitReady(t, done)
	defer stopAndWait(t, f, done)
	if got := rowsByID(f.lastStatus().Rows)["leader"]; got.State != StateActive || !slices.Equal(got.WaitsFor, []string{"no database"}) {
		t.Errorf("the leader is %s and waits for %q, want ACTIVE with its reason", got.State, got.WaitsFor)
	}
	if err := schemas.Waits(nil); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, done, func(s ProcessStatus) bool { return len(rowsByID(s.Rows)["leader"].WaitsFor) == 0 })
}

// proxyRun is a remoteRun whose leader and probe hold what the launcher serves. entry is
// that of the proxy plugin, under which the value of the remote plugin acme/echo runs.
type proxyRun struct {
	*remoteRun
	l       launched
	table   launch.ModuleTable
	schemas launch.ModuleSchemas
	entry   kernel.Entry
	done    chan int
}

const threeKinds = "durable: [{kind: kv}, {kind: blob}, {kind: secretScope}]"

// newProxyRun has the manifests of put declare what this signed manifest serves: toy.reg of
// a definition marked contrib, and probe and probe.opt of one marked callback.
func newProxyRun(t *testing.T) *proxyRun {
	r := &proxyRun{done: make(chan int, 1)}
	leader := toy(toySpec{id: "t/leader", needs: []kernel.AnyKey{launch.ModuleSchemasKey, launch.ModuleTableKey}, apply: func(c *kernel.Context, _ any) error {
		r.schemas, r.table = launch.ModuleSchemasKey.Of(c), launch.ModuleTableKey.Of(c)
		return nil
	}})
	r.remoteRun = newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n    - {id: leader, plugin: t/leader, roles: [api]}\n", probe(&r.l), leader)
	bindLaunch(r.fixture, "t/probe")
	for _, k := range []kernel.AnyKey{launch.ModuleSchemasKey, launch.ModuleTableKey} {
		r.dist.Consumers = append(r.dist.Consumers, Binding{Key: k.Name(), Plugins: []string{leader.ID}})
	}
	// Every value of the plugin defined once has its entry, in any root.
	p := r.reg.Modules[RemoteID].Plugin.(kernel.Plugin)
	p.Inject, p.Apply = nil, func(c *kernel.Context, _ any) error { r.entry, _ = kernel.EntryOf(c); return nil }
	if err := kerneltest.New(t).Plugin(p, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

// put installs the manifest of acme/echo with the fields set, beside what it registers and
// uses, and enables its row.
func (r *proxyRun) put(t *testing.T, set ...string) {
	t.Helper()
	m := remoteText("acme/echo", append([]string{remoteSchema, remoteToy, "registers: [{key: toy.reg, major: 0}]",
		"uses: [{key: probe, major: 0, as: need}, {key: probe.opt, major: 0, as: want}, {key: toy.reg, major: 0, as: need}]"}, set...)...)
	if _, err := ReadManifest("plugin.yaml", []byte(m), ManifestStrict); err != nil {
		t.Fatal(err)
	}
	d := installRemote(r.files, m, remoteBundle)
	r.files["verified/"+strings.Replace(d, ":", "-", 1)+"/attestation.json"] = &fstest.MapFile{Data: []byte(statementOf("acme/echo@0.1.0",
		strings.TrimPrefix(d, "sha256:"), `{"toy": {"version": "0.1", "suite": 1}}`, remoteRan))}
	r.files["profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b, acme/echo]")}
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte(enableRemote)}
}

func (r *proxyRun) boot(t *testing.T) {
	t.Helper()
	r.sign()
	const open = "{provider: open, consumer: open}"
	r.opt.Signed = []byte(strings.Replace(string(r.opt.Signed), "definitions: {}}\n", `definitions: {toy: [{version: "0.1", suite: 1, remote: contrib, classes: {toy.reg: `+open+
		`}}], probe: [{version: "0.1", suite: 0, remote: callback, classes: {probe: `+open+`, probe.opt: `+open+"}}]}}\n", 1))
	home, _ := trustedHome(r.opt.Signed)
	maps.Copy(r.files, home)
	trustRemote(r.files, "remote")
	go func() { r.done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, r.done)
	t.Cleanup(func() { stopAndWait(t, r.fixture, r.done) })
}

// admit has the launcher admit the home as it is.
func (r *proxyRun) admit(t *testing.T) {
	t.Helper()
	next, err := r.l.profile.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if adm, err := r.l.profile.Admit(t.Context(), next); err != nil || len(adm.Denied) != 0 {
		t.Fatalf("admit: %+v, %v", adm, err)
	}
}

// kinds returns the kinds that moduleTable answers for a proxy row of the origin, or "none".
func (r *proxyRun) kinds(origin string) string {
	info, ok := r.table.Lookup(r.entry, origin)
	if !ok {
		return "none"
	}
	var out []string
	for _, e := range info.Durable.Entries {
		out = append(out, e.(map[string]any)["kind"].(string))
	}
	return info.ID + " " + info.Scope + " " + strings.Join(out, ",")
}

// Every remote plugin runs under the entry of the proxy, so moduleTable answers a proxy row
// by the entry and the origin together, from the plugin.yaml that install kept of the
// artifact that the origin names: its id, its scope, what it registers and uses, and its
// durable entries (ADR-064 decision 3).
func TestModuleTableAnswersAProxyRow(t *testing.T) {
	r := newProxyRun(t)
	r.put(t, threeKinds)
	r.boot(t)
	const three = "acme/echo acme/echo kv,blob,secretScope"
	if got := r.kinds("acme/echo"); got != three {
		t.Fatalf("the proxy row is answered %q, want %q", got, three)
	}
	info, _ := r.table.Lookup(r.entry, "acme/echo")
	if !slices.Equal(info.Inject, []string{"probe", "probe.opt", "toy.reg"}) || len(info.Provides) != 0 || info.Durable.Migrations != nil || info.Durable.Migrator != nil || info.Durable.Catalog != nil {
		t.Errorf("the proxy row is answered %+v", info)
	}
	info.Inject[0] = "changed"
	if info, _ = r.table.Lookup(r.entry, "acme/echo"); info.Inject[0] != "probe" {
		t.Error("a caller changed what the table holds")
	}
	if s, ok := r.schemas.Lookup(r.entry, "acme/echo"); !ok || s != (launch.Schema{}) {
		t.Errorf("moduleSchemas answers %+v, %v for a proxy row, want a schema with nothing in it", s, ok)
	}

	// With no origin, or the origin of an artifact that is no remote code, there is no answer.
	for _, origin := range []string{"", "acme/none", "aiops/remote"} {
		if got := r.kinds(origin); got != "none" {
			t.Errorf("the origin %q is answered %q", origin, got)
		}
		if _, ok := r.schemas.Lookup(r.entry, origin); ok {
			t.Errorf("moduleSchemas answers the origin %q", origin)
		}
	}

	// A digest that no generation admitted is not read: the row runs what was mounted.
	r.put(t, "durable: [{kind: kv}]")
	if got := r.kinds("acme/echo"); got != three {
		t.Errorf("after an install that no generation admitted: %q, want %q", got, three)
	}
	// Once it is admitted the loader mounts it, before the commit, and the answer follows the
	// value that the loader was given.
	r.admit(t)
	if got := r.kinds("acme/echo"); got != three {
		t.Errorf("while the row still runs the replaced artifact: %q, want %q", got, three)
	}
	r.fixture.mu.Lock()
	build := r.fixture.remote
	r.fixture.mu.Unlock()
	if _, err := build("acme/echo", nil); err != nil {
		t.Fatal(err)
	}
	if got, want := r.kinds("acme/echo"), "acme/echo acme/echo kv"; got != want {
		t.Errorf("after the mount of the candidate: %q, want %q", got, want)
	}

	// A lookup runs at each call of a callback, so it does not read the home.
	maps.DeleteFunc(r.files, func(name string, _ *fstest.MapFile) bool {
		return strings.Contains(name, "acme/echo") || strings.HasSuffix(name, "plugins.lock")
	})
	if got, want := r.kinds("acme/echo"), "acme/echo acme/echo kv"; got != want {
		t.Errorf("with no file of the artifact: %q, want %q", got, want)
	}
}

// A row whose value the loader was not given yet, as one under a group that waits, is
// answered from the home, and only from a digest that a generation admitted.
func TestModuleTableAnswersAProxyRowBeforeItsMount(t *testing.T) {
	r := newProxyRun(t)
	r.boot(t)
	if got := r.kinds("acme/echo"); got != "none" {
		t.Errorf("an artifact that is not installed is answered %q", got)
	}
	r.put(t, threeKinds)
	if got := r.kinds("acme/echo"); got != "none" {
		t.Errorf("an artifact that no generation admitted is answered %q", got)
	}
	r.admit(t)
	if got, want := r.kinds("acme/echo"), "acme/echo acme/echo kv,blob,secretScope"; got != want {
		t.Errorf("an admitted artifact is answered %q, want %q", got, want)
	}
}

// moduleSchemas lists a row of a locked remote plugin under the entry of the proxy with its
// origin, so that the durable leader finds its declarations (ADR-064 decision 3). The group
// of the artifact is no module.
func TestMountedListsARemoteRow(t *testing.T) {
	r := newProxyRun(t)
	r.put(t, threeKinds)
	r.boot(t)
	mounted := r.schemas.Mounted()
	if got, ok := mounted["echo:e1"]; !ok || got != (launch.MountedModule{Entry: r.entry, Origin: "acme/echo"}) {
		t.Fatalf("the remote row is listed as %+v, %v", got, ok)
	}
	if ids := slices.Sorted(maps.Keys(mounted)); !slices.Equal(ids, []string{"cache", "echo:e1", "leader", "probe", "store", "user"}) {
		t.Errorf("Mounted lists %q", ids)
	}
	if got, want := r.kinds(mounted["echo:e1"].Origin), "acme/echo acme/echo kv,blob,secretScope"; got != want {
		t.Errorf("the table answers the listed row with %q, want %q", got, want)
	}
}
