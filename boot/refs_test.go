// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// refsReadyKey is the configRefsReady of the fake, as config-refs declares its own.
var refsReadyKey = kernel.NewKey[struct{}](configRefsReady, 0, kernel.ProviderBound())

// refsCheckKey is the dry run of the fake, declared as sdk/def/configrefs/v0 declares
// its key: boot reads it by its name and its method, as it reads the real one.
var refsCheckKey = kernel.NewKey[interface {
	Check(context.Context, any, func(any) error) error
}](configRefsDryRun, 0, kernel.ProviderBound())

// errRefsUnresolved stands in for the definition's ErrUnresolved.
var errRefsUnresolved = errors.New("reference does not resolve")

// refsResolversKey is the registry of the fake, declared as the definition declares its
// key; the resolver is the fake's own, so a registration only says that there is one.
var refsResolversKey = kernel.NewKey[func()]("configRefsResolvers", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// fakeCheck is the dry run of the fake; seen, when set, gets each config that it checks.
type fakeCheck struct {
	up   *atomic.Bool
	seen func(any)
}

func (f fakeCheck) Check(_ context.Context, cfg any, decode func(any) error) error {
	if f.seen != nil {
		f.seen(cfg)
	}
	v, err := resolveRefs(cfg, f.up.Load())
	if err != nil || decode == nil {
		return err
	}
	return decode(v)
}

// fakeRefs stands in for the config-refs row: it signals that it entered Apply, waits
// for gate, resolves a ${env:X} reference to "resolved-X", and ${secret:held} too once a
// row registered through refsResolversKey, fails any other secret one, and provides
// configRefsReady and the dry run of the same resolution.
func fakeRefs(entered chan<- struct{}, gate <-chan struct{}) ModuleEntry {
	return fakeRefsSeen(entered, gate, nil)
}

func fakeRefsSeen(entered chan<- struct{}, gate <-chan struct{}, seen func(any)) ModuleEntry {
	p := kernel.Define(kernel.Plugin{
		ID:       ConfigRefsID,
		Inject:   []kernel.Dep{kernel.Need(launch.AvailabilityRecheckKey)},
		Provides: []kernel.AnyKey{refsReadyKey, refsCheckKey, refsResolversKey},
		Hooks:    []kernel.HookUse{kernel.InternalConfig.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			var up atomic.Bool
			entered <- struct{}{}
			select {
			case <-gate:
			case <-c.Std().Done():
				return c.Std().Err()
			}
			kernel.InternalConfig.On(c, kernel.DefaultStage, func(_ context.Context, raw any, _ kernel.Next[any]) (any, error) {
				return resolveRefs(raw, up.Load())
			})
			recheck := launch.AvailabilityRecheckKey.Of(c)
			register := func() {
				up.Store(true)
				if err := recheck.Recheck(refsReadyKey); err != nil {
					panic(err)
				}
			}
			// The intercept that the launcher gives a waiting row, as the key table holds the key.
			ready := func(caller *kernel.Context) bool {
				waits := slices.ContainsFunc(kernel.Intercepts[any](caller, refsReadyKey), func(v any) bool { return mapsEqual(v, map[string]any{"secret": true}) })
				return !waits || up.Load()
			}
			return errors.Join(refsCheckKey.Provide(c, fakeCheck{&up, seen}), refsResolversKey.Provide(c, register),
				refsReadyKey.Provide(c, struct{}{}, kernel.Available(ready)))
		},
	})
	return ModuleEntry{ID: ConfigRefsID, Module: "example.test/refs", Version: "v0.1.0", Plugin: p, Needs: []string{launch.AvailabilityRecheckKey.Name()},
		Provides: []string{configRefsReady, configRefsDryRun, refsResolversKey.Name()}, Hooks: []HookDecl{{Hook: "internal/config", StageName: "default"}}}
}

func resolveRefs(v any, resolver bool) (any, error) {
	switch x := v.(type) {
	case launch.Ref:
		if x.Scheme != "env" && (x.Refused != "" || !resolver || x.Entry == (kernel.Entry{}) || x.Name != "held") {
			return nil, fmt.Errorf("reference %s:%s (%s): %w", x.Scheme, x.Name, x.Refused, errRefsUnresolved)
		}
		return "resolved-" + x.Name, nil
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			r, err := resolveRefs(e, resolver)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	}
	return v, nil
}

// recorder is a plugin that sends the config it was applied with.
func recorder(id string, got chan<- any) ModuleEntry {
	return toy(toySpec{id: id, apply: func(_ *kernel.Context, cfg any) error { got <- cfg; return nil }})
}

func refsFixture(t *testing.T, bundle string, extra ...ModuleEntry) *fixture {
	t.Helper()
	f := newFixture(t, bundle, extra...)
	f.dist.SealedHooks = []HookListeners{{Hook: "internal/config", Plugins: []string{ConfigRefsID}}}
	f.dist.Providers = []Binding{{Key: configRefsDryRun, Plugins: []string{ConfigRefsID}}, {Key: configRefsReady, Plugins: []string{ConfigRefsID}},
		{Key: refsResolversKey.Name(), Plugins: []string{ConfigRefsID}}}
	f.dist.Consumers = append(f.dist.Consumers, Binding{Key: launch.AvailabilityRecheckKey.Name(), Plugins: []string{ConfigRefsID}})
	return f
}

// A row whose config holds a reference is not applied before config-refs is ACTIVE,
// and then sees the resolved string.
func TestRowWithAReferenceWaitsForConfigRefs(t *testing.T) {
	entered, gate := make(chan struct{}, 1), make(chan struct{})
	plain, withRef := make(chan any, 1), make(chan any, 1)
	f := refsFixture(t, `
- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: plain, plugin: t/plain, roles: [api]}
    - {id: user, plugin: t/rec, roles: [api], config: {note: "${env:AIOPS_REF_NOTE}", n: 1}}
`, fakeRefs(entered, gate), recorder("t/plain", plain), recorder("t/rec", withRef))
	done := f.start(t.Context())
	<-entered
	<-plain // a row with no reference applied; the row with one has had the same chance
	select {
	case cfg := <-withRef:
		t.Fatalf("the row with a reference was applied before config-refs was ACTIVE, with %v", cfg)
	default:
	}
	close(gate)
	cfg := <-withRef
	if want := map[string]any{"note": "resolved-AIOPS_REF_NOTE", "n": int64(1)}; !mapsEqual(cfg, want) {
		t.Fatalf("config %v", cfg)
	}
	f.waitReady(t, done)
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, f.errb.String())
	}
	// The observer of the root sees the events of the shutdown with the context of the
	// shutdown: config-refs unloading is not a failure of the observer.
	if strings.Contains(f.errb.String(), "warning: observer") {
		t.Errorf("the shutdown made the observer fail:\n%s", f.errb.String())
	}
}

func mapsEqual(got any, want map[string]any) bool {
	m, ok := got.(map[string]any)
	if !ok || len(m) != len(want) {
		return false
	}
	for k, v := range want {
		if m[k] != v {
			return false
		}
	}
	return true
}

// A reference that does not resolve fails the row: an optional row is one grouped
// warning and boot goes on, a required row stops boot (08-profiles-roadmap-adrs.md:468).
func TestUnresolvedReference(t *testing.T) {
	for _, tc := range []struct {
		name     string
		required string
		code     int
	}{{"optional", "", -1}, {"required", ", required: true", ExitRequired}} {
		t.Run(tc.name, func(t *testing.T) {
			entered, gate := make(chan struct{}, 1), make(chan struct{})
			close(gate)
			got := make(chan any, 1)
			f := refsFixture(t, `
- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: user, plugin: t/rec, roles: [api], config: {token: "${secret:x}"}`+tc.required+`}
`, fakeRefs(entered, gate), recorder("t/rec", got))
			// A required row that holds a reference pulls config-refs into the required set
			// (ADR-059 decision 18): the distribution does not list it.
			if tc.code < 0 {
				done := f.start(t.Context())
				f.waitReady(t, done)
				if code := stopAndWait(t, f, done); code != ExitOK {
					t.Fatalf("exit %d", code)
				}
			} else if code := f.run(t.Context()); code != tc.code {
				t.Fatalf("exit %d, stderr:\n%s", code, f.errb.String())
			}
			if !strings.Contains(f.errb.String(), `"user" is FAILED`) && !strings.Contains(f.errb.String(), `required row "user" is FAILED`) {
				t.Fatalf("stderr:\n%s", f.errb.String())
			}
			select {
			case cfg := <-got:
				t.Fatalf("the plugin was applied with %v", cfg)
			default:
			}
		})
	}
}

// With no config-refs row at all, a row with a reference stays PENDING: it is never
// applied with an unresolved reference in its config.
func TestReferenceWithoutConfigRefsStaysPending(t *testing.T) {
	got := make(chan any, 1)
	f := newFixture(t, "- insert:\n    - {id: user, plugin: t/rec, roles: [api], config: {note: \"${env:AIOPS_REF_X}\"}}\n", recorder("t/rec", got))
	done := f.start(t.Context())
	f.waitReady(t, done)
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(f.errb.String(), `"user" is PENDING`) {
		t.Fatalf("stderr:\n%s", f.errb.String())
	}
	select {
	case cfg := <-got:
		t.Fatalf("applied with %v", cfg)
	default:
	}
}

func TestRefsInject(t *testing.T) {
	c := comp(t, `
- insert:
    - {id: plain, plugin: t/store, roles: [api], inject: [b]}
    - {id: ref, plugin: t/store, roles: [api], inject: [b, a], config: {x: "${env:AIOPS_REF_X}"}}
    - {id: again, plugin: t/store, roles: [api], inject: [configRefsReady], config: {x: "${env:AIOPS_REF_X}"}}
    - {id: refs, plugin: aiops/config-refs, roles: [api], config: {x: "${env:AIOPS_REF_X}"}}
`)
	got := map[string][]string{}
	for _, r := range c.Rows {
		got[r.ID] = refsInject(r)
	}
	want := map[string][]string{"plain": {"b"}, "ref": {"a", "b", "configRefsReady"}, "again": {"configRefsReady"}, "refs": nil}
	for id, w := range want {
		if !slices.Equal(got[id], w) && !(len(w) == 0 && len(got[id]) == 0) {
			t.Errorf("%s: got %v, want %v", id, got[id], w)
		}
	}
	// The loader gets it through the entry, reload through the launch row.
	for _, e := range entrySpecs(c) {
		if e.ID == "ref" && !slices.Contains(e.Inject, "configRefsReady") {
			t.Errorf("entry %+v", e)
		}
	}
	for _, r := range launchComposition(c).Rows {
		if r.ID == "ref" && !slices.Contains(r.Inject, "configRefsReady") {
			t.Errorf("launch row %+v", r)
		}
	}
}

// refsRun boots config-refs, a row whose config holds a reference and a row that reads the
// registry, with an observer of the test registered ahead of boot's own. hold makes that
// observer stop the event stream at the first event it matches, until release is closed.
type refsRun struct {
	f    *fixture
	r    *run
	root *kernel.Root
	reg  interface {
		Fiber(uint64) (*kernel.Fiber, bool)
	}
	done    chan int
	hold    atomic.Pointer[func(kernel.LedgerEvent) bool]
	held    chan struct{}
	release chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func startRefsRun(t *testing.T, bundle string, extra ...ModuleEntry) *refsRun {
	t.Helper()
	// config-refs applies once per token of gate: the boot's is there, a restart's is not.
	entered, gate := make(chan struct{}, 16), make(chan struct{}, 1)
	gate <- struct{}{}
	regs := make(chan interface {
		Fiber(uint64) (*kernel.Fiber, bool)
	}, 1)
	reader := toy(toySpec{id: "t/registry", needs: []kernel.AnyKey{kernel.RegistryKey}, apply: func(c *kernel.Context, _ any) error {
		regs <- kernel.RegistryKey.Of(c)
		return nil
	}})
	f := refsFixture(t, bundle, append([]ModuleEntry{fakeRefs(entered, gate), reader}, extra...)...)
	f.dist.Consumers = append(f.dist.Consumers, Binding{Key: "registry", Plugins: []string{"t/registry"}})
	f.sign()
	rr := &refsRun{f: f, r: newRun(f.opt), done: make(chan int, 1), held: make(chan struct{}), release: make(chan struct{}), gate: gate}
	t.Cleanup(rr.unhold)
	roots := make(chan *kernel.Root, 1)
	rr.r.o.Kernel = func(root *kernel.Root) {
		_, err := root.Observe("test-hold", func(_ context.Context, e kernel.LedgerEvent) error {
			if h := rr.hold.Load(); h != nil && (*h)(e) {
				rr.hold.Store(nil)
				close(rr.held)
				<-rr.release
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
		roots <- root
	}
	go func() { rr.done <- rr.r.main(t.Context()) }()
	rr.root = <-roots
	f.waitReady(t, rr.done)
	rr.reg = <-regs
	return rr
}

func (rr *refsRun) unhold() { rr.once.Do(func() { close(rr.release) }) }

// fiber returns the live fiber of the plugin id.
func (rr *refsRun) fiber(t *testing.T, plugin string) *kernel.Fiber {
	t.Helper()
	ins, err := rr.root.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ins.Fibers {
		if s.Plugin == plugin && s.Alive {
			if f, ok := rr.reg.Fiber(s.ID); ok {
				return f
			}
		}
	}
	t.Fatalf("no live fiber of %s", plugin)
	return nil
}

func (rr *refsRun) stop(t *testing.T) {
	t.Helper()
	rr.unhold()
	rr.f.signal <- syscall.SIGTERM
	if code := <-rr.done; code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, rr.f.errb.String())
	}
}

const refsBundle = `
- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: reg, plugin: t/registry, roles: [api]}
    - {id: user, plugin: t/rec, roles: [api], config: {note: "${env:AIOPS_REF_NOTE}"}}
`

// Restarting config-refs unloads the rows that hold a reference and brings them back in the
// same settle: once the tree has settled they are ACTIVE, whatever boot's observer has seen.
func TestConfigRefsRestartSettlesWithItsDependants(t *testing.T) {
	rr := startRefsRun(t, refsBundle, recorder("t/rec", make(chan any, 8)))
	refs := rr.fiber(t, ConfigRefsID)
	h := func(e kernel.LedgerEvent) bool {
		return e.Kind == "state" && e.Plugin == ConfigRefsID && e.State == kernel.Active
	}
	rr.hold.Store(&h)
	if err := refs.Update(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	rr.gate <- struct{}{}
	<-rr.held // config-refs is ACTIVE again; boot's observer has not been told yet
	if err := rr.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, _ := rr.fiber(t, "t/rec").State(t.Context()); st != kernel.Active {
		t.Errorf("the row with a reference is %s once the tree settled, want ACTIVE", st)
	}
	rr.stop(t)
}

// A row mounted in the batch that restarts config-refs is not applied before config-refs is
// ACTIVE again: neither Decode nor Apply ever sees an unresolved reference.
func TestRowMountedWhileConfigRefsRestartsSeesNoReference(t *testing.T) {
	rr := startRefsRun(t, refsBundle, recorder("t/rec", make(chan any, 8)))
	refs := rr.fiber(t, ConfigRefsID)
	k, ok := rr.r.cat.Key("configRefsReady")
	if !ok {
		t.Fatal("configRefsReady is not in the key table")
	}
	var mu sync.Mutex
	var seen []any
	keep := func(v any) {
		mu.Lock()
		seen = append(seen, v)
		mu.Unlock()
	}
	extra := kernel.Define(kernel.Plugin{ID: "t/extra", Inject: []kernel.Dep{kernel.NeedKey(k)},
		Decode: func(raw any) (any, error) { keep(raw); return raw, nil },
		Apply:  func(_ *kernel.Context, cfg any) error { keep(cfg); return nil }})
	h := func(e kernel.LedgerEvent) bool {
		return e.Kind == "state" && e.Plugin == ConfigRefsID && e.State == kernel.Unloading
	}
	rr.hold.Store(&h)
	cfg := map[string]any{"note": launch.Ref{Scheme: "env", Name: "AIOPS_REF_X"}}
	fs, err := rr.root.Batch(t.Context(), kernel.UpdateOp(refs), kernel.MountOp(extra, cfg))
	if err != nil {
		t.Fatal(err)
	}
	<-rr.held // config-refs is quiescing; boot's observer has not been told yet
	_ = fs[1].Await(t.Context())
	rr.gate <- struct{}{} // config-refs may become ACTIVE again
	rr.unhold()
	if err := rr.root.AwaitObservers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := rr.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	for _, v := range seen {
		if m, _ := v.(map[string]any); m != nil {
			if _, raw := m["note"].(launch.Ref); raw {
				t.Errorf("the row saw an unresolved reference: %v (all: %v)", v, seen)
				break
			}
		}
	}
	if len(seen) == 0 {
		t.Error("the row was never applied")
	}
	mu.Unlock()
	rr.stop(t)
}

// liveAdmit boots f and returns a function that admits the generation of a bundle.
func liveAdmit(t *testing.T, f *fixture, l *launched) (func(bundle string) error, <-chan int) {
	t.Helper()
	bindLaunch(f, "t/probe")
	done := f.start(t.Context())
	f.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	return func(bundle string) error {
		t.Helper()
		f.files["bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(bundle)}
		c, err := pc.Compose(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, err = pc.Admit(t.Context(), c)
		return err
	}, done
}

// Admit dry-runs on config-refs the references of every row the generation mounts with
// a new row: a created, enabled or changed row whose reference does not resolve rejects
// the generation before anything is applied, so the running rows keep their instances
// (ADR-059 decision 16; 08-profiles-roadmap-adrs.md §1.6). A row the generation leaves
// alone is not judged again, though its reference does not resolve.
func TestAdmitDryRunsTheReferencesOfTheRowsItMounts(t *testing.T) {
	var l launched
	entered, gate := make(chan struct{}, 4), make(chan struct{})
	close(gate)
	const base = `- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: probe, plugin: t/probe, roles: [api]}
    - {id: kept, plugin: t/rec, roles: [api], config: {note: "${env:AIOPS_REF_A}"}}
    - {id: plain, plugin: t/rec, roles: [api], config: {note: hello}}
    - {id: bad, plugin: t/rec, roles: [api], config: {note: "${secret:y}"}}
    - {id: off, plugin: t/rec, roles: [api], enabled: false, config: {note: "${secret:x}"}}
`
	f := refsFixture(t, base, fakeRefs(entered, gate), recorder("t/rec", make(chan any, 16)), probe(&l))
	admit, done := liveAdmit(t, f, &l)
	for _, tc := range []struct{ name, add, want string }{
		{"unchanged", "", ""},
		{"created, resolves", "- insert:\n    - {id: new, plugin: t/rec, roles: [api], config: {note: \"${env:AIOPS_REF_B}\"}}\n", ""},
		{"created", "- insert:\n    - {id: new, plugin: t/rec, roles: [api], config: {note: \"${secret:x}\"}}\n", `row "new": reference secret:x`},
		{"enabled", "- {id: off, enabled: true}\n", `row "off": reference secret:x`},
		// The first reference of a running row (notFixed finding 14).
		{"first reference", "- {id: plain, config: {note: \"${secret:x}\"}}\n", `row "plain": reference secret:x`},
		{"changed", "- {id: kept, config: {note: \"${secret:x}\"}}\n", `row "kept": reference secret:x`},
		// Any change of a row is checked, raising required too, though it mounts nothing
		// again: decision 16 names every row the generation changes.
		{"inject changed", "- {id: bad, inject: [cache]}\n", `row "bad": reference secret:y`},
		{"required raised", "- {id: bad, required: true}\n", `row "bad": reference secret:y`},
	} {
		err := admit(base + tc.add)
		switch {
		case tc.want == "" && err != nil, tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: admit = %v, want %q", tc.name, err, tc.want)
		case strings.HasPrefix(tc.want, "row") && !errors.Is(err, errRefsUnresolved):
			t.Errorf("%s: admit = %v, want the dry run's error wrapped", tc.name, err)
		}
	}
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// A config that holds a reference is decoded too, on the tree the dry run resolves,
// inside config-refs: a created, enabled or changed row whose reference resolves and
// whose config the plugin's Decode refuses rejects the generation, as one with no
// reference does (08-profiles-roadmap-adrs.md §1.6, "Config fails schema or Validate").
func TestAdmitDecodesAConfigThatHoldsAReference(t *testing.T) {
	var l launched
	entered, gate := make(chan struct{}, 4), make(chan struct{})
	close(gate)
	dec := kernel.Define(kernel.Plugin{ID: "t/dec",
		Decode: func(raw any) (any, error) {
			m, _ := raw.(map[string]any)
			if _, ok := m["level"].(string); !ok {
				return nil, errors.New("level must be a string")
			}
			if n, _ := m["note"].(string); strings.HasPrefix(n, "resolved-AIOPS_REF_BAD") {
				return nil, errors.New("note is not accepted")
			}
			return raw, nil
		},
		Apply: func(*kernel.Context, any) error { return nil }})
	const base = `- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: probe, plugin: t/probe, roles: [api]}
    - {id: run, plugin: t/dec, roles: [api], config: {level: x, note: "${env:AIOPS_REF_A}"}}
    - {id: off, plugin: t/dec, roles: [api], enabled: false, config: {level: 5, note: "${env:AIOPS_REF_A}"}}
`
	f := refsFixture(t, base, fakeRefs(entered, gate), probe(&l), ModuleEntry{ID: "t/dec", Module: "example.test/dec", Version: "v0.1.0", Plugin: dec})
	admit, done := liveAdmit(t, f, &l)
	for _, tc := range []struct{ name, add, want string }{
		{"created, decodes", "    - {id: a, plugin: t/dec, roles: [api], config: {level: x, note: \"${env:AIOPS_REF_A}\"}}\n", ""},
		{"created, no reference", "    - {id: a, plugin: t/dec, roles: [api], config: {level: 5, note: hi}}\n", `row "a": config: level must be a string`},
		{"created", "    - {id: a, plugin: t/dec, roles: [api], config: {level: 5, note: \"${env:AIOPS_REF_A}\"}}\n", `row "a": config: level must be a string`},
		{"created, resolved value refused", "    - {id: a, plugin: t/dec, roles: [api], config: {level: x, note: \"${env:AIOPS_REF_BAD}\"}}\n", `row "a": config: note is not accepted`},
		{"enabled", "- {id: off, enabled: true}\n", `row "off": config: level must be a string`},
		{"changed", "- {id: run, config: {level: 7, note: \"${env:AIOPS_REF_A}\"}}\n", `row "run": config: level must be a string`},
	} {
		err := admit(base + tc.add)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: admit = %v, want %q", tc.name, err, tc.want)
		}
	}
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The running config-refs cannot check the references of a generation that also
// disables, removes or changes config-refs: the tree would resolve them with another
// instance, or with none. Such a generation is rejected when a row it creates, enables
// or changes holds a reference (ADR-059 decision 16); one that holds none is admitted.
func TestAdmitRejectsAReferenceWhenTheGenerationChangesConfigRefs(t *testing.T) {
	var l launched
	entered, gate := make(chan struct{}, 4), make(chan struct{})
	close(gate)
	const base = `- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: probe, plugin: t/probe, roles: [api]}
    - {id: kept, plugin: t/rec, roles: [api], config: {note: "${env:AIOPS_REF_A}"}}
`
	const newRef = "- insert:\n    - {id: new, plugin: t/rec, roles: [api], config: {note: \"${env:AIOPS_REF_B}\"}}\n"
	f := refsFixture(t, base, fakeRefs(entered, gate), recorder("t/rec", make(chan any, 16)), probe(&l))
	admit, done := liveAdmit(t, f, &l)
	for _, tc := range []struct{ name, add, want string }{
		{"disabled, created row with a reference", "- {id: refs, enabled: false}\n" + newRef, `row "new": config-refs changes in this generation`},
		{"changed, created row with a reference", "- {id: refs, config: {x: 1}}\n" + newRef, `row "new": config-refs changes in this generation`},
		{"disabled, changed row with a reference", "- {id: refs, enabled: false}\n- {id: kept, config: {note: \"${env:AIOPS_REF_C}\"}}\n", `row "kept": config-refs changes in this generation`},
		{"changed, created row with no reference", "- {id: refs, config: {x: 1}}\n- insert:\n    - {id: new, plugin: t/rec, roles: [api], config: {note: x}}\n", ""},
		{"required raised, created row with a reference", "- {id: refs, required: true}\n" + newRef, ""},
	} {
		err := admit(base + tc.add)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, launch.ErrRefsUnchecked)) {
			t.Errorf("%s: admit = %v, want %q (launch.ErrRefsUnchecked)", tc.name, err, tc.want)
		}
	}
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// With no config-refs ACTIVE, a generation that mounts a row holding a reference is
// rejected with launch.ErrRefsUnchecked: nothing can check the reference (ADR-059
// decision 16). One with no reference is admitted.
func TestAdmitRejectsAReferenceWhileConfigRefsIsNotActive(t *testing.T) {
	var l launched
	const base = "- insert:\n    - {id: probe, plugin: t/probe, roles: [api]}\n"
	f := newFixture(t, base, probe(&l), recorder("t/rec", make(chan any, 4)))
	admit, done := liveAdmit(t, f, &l)
	err := admit(base + "    - {id: new, plugin: t/rec, roles: [api], config: {note: \"${env:AIOPS_REF_X}\"}}\n")
	if err == nil || !strings.Contains(err.Error(), `row "new": config-refs is not ACTIVE`) || !errors.Is(err, launch.ErrRefsUnchecked) {
		t.Errorf("admit = %v, want launch.ErrRefsUnchecked", err)
	}
	if err := admit(base + "    - {id: new, plugin: t/rec, roles: [api], config: {note: x}}\n"); err != nil {
		t.Errorf("admit without a reference = %v", err)
	}
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// A changed group is replaced by the loader with the rows it holds, so they are mounted
// again too; a change of required or roles alone mounts nothing again, and is still a
// change of the row (ADR-059 decision 16).
func TestRemountedHoldsTheChildrenOfAChangedGroup(t *testing.T) {
	const bundle = `- insert:
    - {id: g, plugin: core:group, config: [{id: c, plugin: t/store}, {id: h, plugin: core:group, config: [{id: d, plugin: t/store}]}]}
    - {id: k, plugin: core:group, config: [{id: e, plugin: t/store}]}
    - {id: m, plugin: t/store, roles: [%s]}
    - {id: n, plugin: t/store, enabled: false}
`
	old := comp(t, fmt.Sprintf(bundle, "api"))
	nw := comp(t, fmt.Sprintf(bundle, "api, worker"), "- {id: g, inject: [x]}\n- {id: k, required: true}\n- {id: n, enabled: true}\n")
	changed, got := changedRows(old, nw, nil)
	set := func(m map[string]bool) []string {
		var ids []string
		for id, ok := range m {
			if ok {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return ids
	}
	if ids, want := set(got), []string{"g", "g:c", "g:h", "g:h:d", "n"}; !slices.Equal(ids, want) {
		t.Errorf("remounted %v, want %v", ids, want)
	}
	if ids, want := set(changed), []string{"g", "g:c", "g:h", "g:h:d", "k", "m", "n"}; !slices.Equal(ids, want) {
		t.Errorf("changed %v, want %v", ids, want)
	}
}

// Two config-refs rows are two providers of configRefsReady in one realm: boot stops
// (03-c3-kernel.md:359), instead of following whichever of them changed state last.
func TestTwoConfigRefsRowsStopBoot(t *testing.T) {
	entered, gate := make(chan struct{}, 2), make(chan struct{})
	close(gate)
	f := refsFixture(t, `
- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: refs2, plugin: aiops/config-refs, roles: [api]}
`, fakeRefs(entered, gate))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pub := f.opt.Publish
	f.opt.Publish = func(s ProcessStatus) {
		pub(s)
		if s.Phase == PhaseRunning {
			cancel()
		}
	}
	if code := f.run(ctx); code != ExitRefused || !strings.Contains(f.errb.String(), "two-providers") || !strings.Contains(f.errb.String(), "configRefsReady") {
		t.Fatalf("exit %d, stderr:\n%s", code, f.errb.String())
	}
}

// The static graph knows that a row with a reference needs config-refs: a required one
// with no config-refs row stops boot before any row mounts, and the restart closure of
// config-refs holds it.
func TestStaticGraphHasConfigRefsReady(t *testing.T) {
	f := newFixture(t, "- insert:\n    - {id: user, plugin: t/rec, roles: [api], required: true, config: {note: \"${env:AIOPS_REF_X}\"}}\n", recorder("t/rec", make(chan any, 1)))
	if code := f.run(t.Context()); code != ExitRefused || !strings.Contains(f.errb.String(), `row "user" needs key "configRefsReady"`) {
		t.Fatalf("exit %d, stderr:\n%s", code, f.errb.String())
	}

	var l launched
	entered, gate := make(chan struct{}, 2), make(chan struct{})
	close(gate)
	const bundle = "- insert:\n    - {id: refs, plugin: aiops/config-refs, roles: [api]%s}\n    - {id: user, plugin: t/rec, roles: [api], config: {note: \"${env:AIOPS_REF_X}\"}}\n    - {id: probe, plugin: t/probe, roles: [api]}\n"
	f = refsFixture(t, fmt.Sprintf(bundle, ""), fakeRefs(entered, gate), recorder("t/rec", make(chan any, 4)), probe(&l))
	bindLaunch(f, "t/probe")
	done := f.start(t.Context())
	f.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	f.files["bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(fmt.Sprintf(bundle, ", config: {x: 1}"))}
	next, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pl, err := pc.Plan(t.Context(), pc.Committed(), next)
	if err != nil || !slices.Contains(pl.Closure, "user") {
		t.Errorf("plan: %v, closure %v: a restart of config-refs restarts the row with a reference", err, pl.Closure)
	}
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The rows of the tests on secret references (ADR-064 decision 38): config-refs, the
// probe, and store, whose key the resolver's row needs.
const (
	secretBase = `- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: probe, plugin: t/probe, roles: [api]}
    - {id: store, plugin: t/store, roles: [api]}
`
	secretsRow = "    - {id: secrets, plugin: t/secrets, roles: [api]}\n"
	heldRow    = "    - {id: user, plugin: t/rec, roles: [api], config: {note: \"${secret:held}\"}}\n"
	noResolver = "no resolver of `secret` is composed"
)

// secretRun is a run with a plugin t/secrets, which needs the registry of the resolvers
// and the key store and registers its resolver, unless apply says otherwise. got has the
// config of each apply of t/rec, seen the configs that the dry run checked, and loaded the
// entries that the launcher handed the loader.
type secretRun struct {
	f      *fixture
	l      launched
	got    chan any
	done   <-chan int
	mu     sync.Mutex
	seen   []any
	loaded []loaderdef.EntrySpec
}

func newSecretRun(t *testing.T, bundle string, apply func(c *kernel.Context) error, extra ...ModuleEntry) *secretRun {
	t.Helper()
	s := &secretRun{got: make(chan any, 16)}
	if apply == nil {
		apply = func(c *kernel.Context) error { refsResolversKey.Of(c)(); return nil }
	}
	entered, gate := make(chan struct{}, 4), make(chan struct{})
	close(gate)
	refs := fakeRefsSeen(entered, gate, func(cfg any) { s.mu.Lock(); s.seen = append(s.seen, cfg); s.mu.Unlock() })
	secrets := toy(toySpec{id: "t/secrets", needs: []kernel.AnyKey{refsResolversKey, storeKey}, apply: func(c *kernel.Context, _ any) error { return apply(c) }})
	s.f = refsFixture(t, bundle, append([]ModuleEntry{refs, secrets, recorder("t/rec", s.got), probe(&s.l)}, extra...)...)
	bindLaunch(s.f, "t/probe")
	s.f.dist.Consumers = append(s.f.dist.Consumers, Binding{Key: refsResolversKey.Name(), Plugins: []string{"t/secrets"}})
	mk := s.f.reg.LoaderConfig
	s.f.reg.LoaderConfig = func(rows []loaderdef.EntrySpec, batch BatchFunc, plugins map[string]kernel.Plugin, remote func(id string, report func(string)) (kernel.Plugin, error)) any {
		s.mu.Lock()
		s.loaded = rows
		s.mu.Unlock()
		return mk(rows, batch, plugins, remote)
	}
	return s
}

func (s *secretRun) boot(t *testing.T) *secretRun {
	t.Helper()
	s.done = s.f.start(t.Context())
	s.f.waitReady(t, s.done)
	return s
}

func (s *secretRun) end(t *testing.T) {
	t.Helper()
	if code := stopAndWait(t, s.f, s.done); code != ExitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, s.f.errb.String())
	}
}

func (s *secretRun) pc() launch.ProfileContext {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	return s.l.profile
}

func (s *secretRun) entry(plugin string) kernel.Entry {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	return s.l.cat.(*catalog).entryByID[plugin]
}

// compose returns the generation of bundle.
func (s *secretRun) compose(t *testing.T, bundle string) launch.Composition {
	t.Helper()
	s.f.files["bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(bundle)}
	c, err := s.pc().Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// noteOf is the reference that the config of the row id holds under note, and the
// intercept of the row, as the composition holds them.
func noteOf(t *testing.T, c launch.Composition, id string) (launch.Ref, map[string]any) {
	t.Helper()
	for _, r := range c.Rows {
		if m, _ := r.Config.(map[string]any); r.ID == id && m != nil {
			ref, _ := m["note"].(launch.Ref)
			return ref, r.Intercept
		}
	}
	t.Fatalf("the composition holds no row %q with a config", id)
	return launch.Ref{}, nil
}

// resolverWait is the intercept of a row that waits for the resolver.
var resolverWait = map[string]any{configRefsReady: map[string]any{"secret": true}}

// stamped reports what is wrong with the row id of c, whose note must be want, with the
// intercept of a waiting row where want is not refused.
func stamped(t *testing.T, c launch.Composition, id string, want launch.Ref) string {
	t.Helper()
	ref, icpt := noteOf(t, c, id)
	if ref != want {
		return fmt.Sprintf("row %q holds %#v, want %#v", id, ref, want)
	}
	if got := icpt[configRefsReady] != nil; got != (want.Refused == "") {
		return fmt.Sprintf("row %q has the intercept %v, refused %q", id, icpt, want.Refused)
	}
	return ""
}

// The generation holds an active row that needs the registry of the resolvers, so a row
// with a secret reference waits until that row registers, and is then applied with no
// other event; the launcher names the row of the reference in it. A row whose references
// are of other schemes does not wait.
func TestSecretRefsWaitWhenAResolverIsComposed(t *testing.T) {
	in, gate, plain := make(chan struct{}), make(chan struct{}), make(chan any, 1)
	s := newSecretRun(t, secretBase+secretsRow+heldRow+
		"    - {id: other, plugin: t/plain, roles: [api], config: {note: \"${env:AIOPS_REF_A}\"}}\n",
		func(c *kernel.Context) error {
			close(in)
			<-gate
			refsResolversKey.Of(c)()
			return nil
		}, recorder("t/plain", plain))
	s.done = s.f.start(t.Context())
	<-in
	<-plain // it needs configRefsReady too, and did not wait for the resolver
	select {
	case cfg := <-s.got:
		t.Errorf("applied before the resolver registered, with %v", cfg)
	default:
	}
	close(gate)
	s.f.waitReady(t, s.done)
	select {
	case cfg := <-s.got:
		if !mapsEqual(cfg, map[string]any{"note": "resolved-held"}) {
			t.Errorf("applied with %v", cfg)
		}
	default:
		t.Errorf("not applied once the resolver registered, stderr:\n%s", s.f.errb.String())
	}
	want := launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry("t/rec")}
	if bad := stamped(t, s.pc().Committed(), "user", want); bad != "" {
		t.Error(bad)
	}
	for _, e := range s.loaded { // the loader gets the tree that the dry run gets
		if e.ID == "user" && (!mapsEqual(e.Config, map[string]any{"note": want}) || fmt.Sprint(e.Intercept) != fmt.Sprint(resolverWait)) {
			t.Errorf("the loader got %+v", e)
		}
	}
	s.end(t)
}

// A row that waits for the resolver says so in the status: every key that it needs has a
// provider, so nothing else would tell why it is PENDING.
func TestAWaitingRowNamesTheResolverInTheStatus(t *testing.T) {
	s := newSecretRun(t, secretBase+secretsRow+heldRow, func(*kernel.Context) error { return errors.New("no database") }).boot(t)
	r := rowsByID(s.f.lastStatus().Rows)["user"]
	if r.State != StatePending || !slices.Equal(r.WaitsFor, []string{"the resolver of `secret`"}) {
		t.Errorf("the row is %+v", r)
	}
	if !strings.Contains(s.f.errb.String(), "\"user\" is PENDING and waits for the resolver of `secret`") {
		t.Errorf("stderr:\n%s", s.f.errb.String())
	}
	s.end(t)
}

// With no active row that needs the registry, a secret reference fails at once with the
// reason, by the cells of a reference that does not resolve: a warning and FAILED for an
// optional row, and a stop for a required one (08-profiles-roadmap-adrs.md §1.6).
func TestSecretRefsFailWhenNoResolverIsComposed(t *testing.T) {
	disabled := "    - {id: secrets, plugin: t/secrets, roles: [api], enabled: false}\n"
	s := newSecretRun(t, secretBase+disabled+heldRow, nil).boot(t)
	if bad := stamped(t, s.pc().Committed(), "user", launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry("t/rec"), Refused: noResolver}); bad != "" {
		t.Error(bad)
	}
	if out := s.f.errb.String(); !strings.Contains(out, `"user" is FAILED`) || !strings.Contains(out, noResolver) {
		t.Errorf("stderr:\n%s", out)
	}
	s.end(t)

	s = newSecretRun(t, secretBase+strings.Replace(heldRow, "roles: [api]", "roles: [api], required: true", 1), nil)
	if code := s.f.run(t.Context()); code != ExitRequired || !strings.Contains(s.f.errb.String(), noResolver) {
		t.Errorf("exit %d, stderr:\n%s", code, s.f.errb.String())
	}
}

// A secret reference of the resolver's row, or of a row that it needs at any depth, would
// wait for itself: it fails at once and names the cycle, the row of the resolver first.
func TestSecretRefsOfTheResolversNeedsFailWithTheCycle(t *testing.T) {
	const note = `config: {note: "${secret:held}"}`
	deep := toy(toySpec{id: "t/mid", provides: []kernel.AnyKey{storeKey}, needs: []kernel.AnyKey{cacheKey}})
	s := newSecretRun(t, `- insert:
    - {id: refs, plugin: aiops/config-refs, roles: [api]}
    - {id: probe, plugin: t/probe, roles: [api]}
    - {id: mid, plugin: t/mid, roles: [api], `+note+`}
    - {id: leaf, plugin: t/cache, roles: [api], `+note+`}
    - {id: secrets, plugin: t/secrets, roles: [api], `+note+`}
`+heldRow, nil, deep, toy(toySpec{id: "t/cache", provides: []kernel.AnyKey{cacheKey}})).boot(t)
	for id, tc := range map[string]struct{ plugin, why string }{
		"mid":     {"t/mid", "cycle: secrets needs mid, which the reference would wait for"},
		"leaf":    {"t/cache", "cycle: secrets needs mid, mid needs leaf, which the reference would wait for"},
		"secrets": {"t/secrets", "cycle: secrets registers the resolver that the reference would wait for"},
		"user":    {"t/rec", ""},
	} {
		if bad := stamped(t, s.pc().Committed(), id, launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry(tc.plugin), Refused: tc.why}); bad != "" {
			t.Error(bad)
		}
	}
	if out := s.f.errb.String(); !strings.Contains(out, `"leaf" is FAILED`) || !strings.Contains(out, "mid needs leaf") {
		t.Errorf("stderr:\n%s", out)
	}
	s.end(t)
}

// A row that the resolver needs may wait for the leader to make its schema, which no key
// says. The leader and what it needs are then in the cycle too, also on a site whose schemas
// are all made today. A resolver with no schema in its needs does not wait for the leader.
func TestSecretRefsOfTheLeadersNeedsFailWithTheCycle(t *testing.T) {
	const note = `config: {note: "${secret:held}"}`
	c := comp(t, `
- insert:
    - {id: platform, plugin: t/platform, roles: [api], `+note+`}
    - {id: leader, plugin: t/leader, roles: [api], `+note+`}
    - {id: kv, plugin: t/kv, roles: [api]}
    - {id: secrets, plugin: t/secrets, roles: [api]}
    - {id: user, plugin: t/user, roles: [api], `+note+`}
`)
	mods := ModuleTable{
		"t/platform": {Provides: []string{"grants"}},
		"t/leader":   {Needs: []string{"grants", launch.ModuleSchemasKey.Name()}, Durable: launch.Durable{Entries: []any{map[string]any{"kind": "schema"}}}},
		"t/secrets":  {Needs: []string{configRefsResolvers, "store"}},
		"t/user":     {},
	}
	for kind, want := range map[string]map[string]string{
		"schema": {
			"platform": "cycle: secrets needs kv, kv gets its schema from leader, leader needs platform, which the reference would wait for",
			"leader":   "cycle: secrets needs kv, kv gets its schema from leader, which the reference would wait for",
		},
		"prefix": {},
	} {
		mods["t/kv"] = ModuleEntry{Provides: []string{"store"}, Durable: launch.Durable{Entries: []any{map[string]any{"kind": kind}}}}
		g, _, _ := BuildGraph(c, mods, DistManifest{}, []Role{"api"})
		if got := secretRefusals(c, g); !maps.Equal(got, want) {
			t.Errorf("beside a row that declares a %s: refused %q, want %q", kind, got, want)
		}
	}
}

// A resolver that runs in another role never answers in this process.
func TestAResolverOfAnotherRoleDoesNotCount(t *testing.T) {
	for role, why := range map[string]string{"api": noResolver, "": ""} {
		s := newSecretRun(t, secretBase+strings.Replace(secretsRow, "[api]", "[worker]", 1)+heldRow, nil)
		s.f.opt.Role = role
		s.boot(t)
		if bad := stamped(t, s.pc().Committed(), "user", launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry("t/rec"), Refused: why}); bad != "" {
			t.Errorf("role %q: %s", role, bad)
		}
		s.end(t)
	}
}

// The origin in the reference of a row is the one that the loader writes into the scope
// of its context, from the origin of the row at the top of its groups, so the secret scope
// of a row is the scope of its other keys (sdk/def/loader/v0 OriginScope).
func TestStampIsTheLoadersOrigin(t *testing.T) {
	const note = `config: {note: "${secret:held}"}`
	s := newSecretRun(t, secretBase, nil).boot(t)
	s.f.files["profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b, acme/pack]")}
	s.f.files["bundles/acme/pack/bundle.yaml"] = &fstest.MapFile{Data: []byte(`- insert:
    - {id: e, plugin: t/rec, roles: [api], ` + note + `}
    - {id: g, plugin: core:group, roles: [api], config: [{id: d, plugin: t/rec, roles: [api], ` + note + `}]}
`)}
	c := s.compose(t, secretBase+secretsRow+heldRow+"    - {id: own, plugin: core:group, roles: [api], config: [{id: c, plugin: t/rec, roles: [api], "+note+"}]}\n")
	// The loader's rule: a top-level row's origin is written into its context, which the
	// contexts of the rows it holds come from.
	origins := map[string]string{}
	owner := kernel.Define(kernel.Plugin{ID: "t/loader", Provides: []kernel.AnyKey{loaderdef.Key}, Apply: func(cc *kernel.Context, _ any) error {
		if err := loaderdef.Key.Provide(cc, nil); err != nil {
			return err
		}
		ctxs := map[string]*kernel.Context{"": cc}
		for _, r := range c.Rows {
			mc := ctxs[r.Parent].Extend()
			if r.Parent == "" && r.Origin != "" {
				var err error
				if mc, err = loaderdef.OriginScope.With(mc, r.Origin); err != nil {
					return err
				}
			}
			ctxs[r.ID] = mc
			origins[r.ID], _ = loaderdef.OriginScope.From(mc)
		}
		return nil
	}})
	if err := kerneltest.New(t).Plugin(owner, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"user": "", "own:c": "", "pack:e": "acme/pack", "pack:g:d": "acme/pack"} {
		if origins[id] != want {
			t.Errorf("the loader would give row %q the origin %q, want %q", id, origins[id], want)
		}
		if bad := stamped(t, c, id, launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry("t/rec"), Origin: want}); bad != "" {
			t.Error(bad)
		}
	}
	s.end(t)
}

// The row of a locked remote plugin runs the code of the proxy plugin, whose entry the
// kernel gives its fibers, and its origin is its own artifact.
func TestStampOfARemoteRowNamesTheProxy(t *testing.T) {
	var l launched
	r := newRemoteRun(t, remoteRunBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n", probe(&l))
	bindLaunch(r.fixture, "t/probe")
	r.trust()
	r.install()
	r.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: echo:e1, enabled: true, config: {note: \"${secret:held}\"}}\n")}
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), r.opt) }()
	r.waitReady(t, done)
	l.mu.Lock()
	pc, cat := l.profile, l.cat.(*catalog)
	l.mu.Unlock()
	want := launch.Ref{Scheme: "secret", Name: "held", Entry: cat.entryByID[RemoteID], Origin: "acme/echo", Refused: noResolver}
	if bad := stamped(t, pc.Committed(), "echo:e1", want); bad != "" {
		t.Error(bad)
	}
	if code := stopAndWait(t, r.fixture, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The dry run of admission gets the reference with the row in it, and one that the row's
// scope does not hold, or that no active resolver answers, rejects the generation. The
// render of the toolbox shows the same tree.
func TestAdmitHandsTheStampToTheDryRun(t *testing.T) {
	disk := fstest.MapFS{}
	s := newSecretRun(t, secretBase+secretsRow, nil)
	s.f.opt.Files = disk
	s.boot(t)
	want := launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry("t/rec")}
	next := s.compose(t, secretBase+secretsRow+heldRow)
	if _, err := s.pc().Admit(t.Context(), next); err != nil {
		t.Errorf("Admit of a reference that resolves = %v", err)
	}
	if bad := stamped(t, next, "user", want); bad != "" {
		t.Error(bad)
	}
	s.mu.Lock()
	if len(s.seen) != 1 || !mapsEqual(s.seen[0], map[string]any{"note": want}) {
		t.Errorf("the dry run checked %#v, want the row's config with %#v", s.seen, want)
	}
	s.mu.Unlock()
	for name, f := range s.f.files {
		disk["h/"+name] = f
	}
	out, err := s.pc().Toolbox().Render(t.Context(), launch.RenderRequest{Home: "/h", Profile: "p", Roles: []string{"api"}, Server: true})
	if err != nil {
		t.Fatal(err)
	}
	if bad := stamped(t, out.Composition, "user", want); bad != "" {
		t.Errorf("render: %s", bad)
	}
	absent := s.compose(t, secretBase+secretsRow+strings.Replace(heldRow, "secret:held", "secret:absent", 1))
	if _, err := s.pc().Admit(t.Context(), absent); !errors.Is(err, errRefsUnresolved) || !strings.Contains(err.Error(), `row "user": reference secret:absent`) {
		t.Errorf("Admit of a name that the scope does not hold = %v", err)
	}
	s.end(t)

	down := newSecretRun(t, secretBase+secretsRow, func(*kernel.Context) error { return errors.New("no database") }).boot(t)
	if _, err := down.pc().Admit(t.Context(), down.compose(t, secretBase+secretsRow+heldRow)); !errors.Is(err, errRefsUnresolved) {
		t.Errorf("Admit while no resolver is ACTIVE = %v", err)
	}
	down.end(t)
}

// A generation that first composes a resolver mounts again the rows that failed for the
// lack of one, though nothing in the files of those rows changed, and does not ask the dry
// run about them, which has no resolver yet. One that takes the resolver away changes what
// the reference of a row resolves to, and is rejected.
func TestComposingAResolverRemountsTheRefusedRows(t *testing.T) {
	const other = "    - {id: other, plugin: t/rec, roles: [api], config: {note: \"${env:AIOPS_REF_A}\"}}\n"
	action := func(p launch.Plan, id string) launch.PlanEntry {
		return p.Entries[slices.IndexFunc(p.Entries, func(e launch.PlanEntry) bool { return e.ID == id })]
	}
	s := newSecretRun(t, secretBase+heldRow+other, nil).boot(t)
	was := s.pc().Committed()
	next := s.compose(t, secretBase+heldRow+other+secretsRow)
	if _, err := s.pc().Admit(t.Context(), next); err != nil {
		t.Fatalf("Admit of the generation that composes the resolver = %v", err)
	}
	if bad := stamped(t, next, "user", launch.Ref{Scheme: "secret", Name: "held", Entry: s.entry("t/rec")}); bad != "" {
		t.Error(bad)
	}
	pl, err := s.pc().Plan(t.Context(), was, next)
	if err != nil {
		t.Fatal(err)
	}
	if e := action(pl, "user"); e.Action != launch.ActionUpdate || !slices.Equal(e.Changed, []string{"config"}) || !slices.Contains(pl.Closure, "user") {
		t.Errorf("the plan has %+v, closure %v; want the row updated", e, pl.Closure)
	}
	if e := action(pl, "other"); e.Action != launch.ActionUnchanged {
		t.Errorf("the plan has %+v; want the row with no secret reference left alone", e)
	}
	// A row that the generation changes itself is checked, and no resolver is ACTIVE.
	both := s.compose(t, secretBase+strings.Replace(heldRow, "note:", "level: 1, note:", 1)+other+secretsRow)
	if _, err := s.pc().Admit(t.Context(), both); !errors.Is(err, errRefsUnresolved) {
		t.Errorf("Admit of a changed row while no resolver is ACTIVE = %v", err)
	}
	// Back to the generation without a resolver, as a rollback does.
	s.f.mu.Lock()
	n := len(s.f.statuses)
	s.f.mu.Unlock()
	if err := s.pc().Commit(next); err != nil {
		t.Fatal(err)
	}
	// The run loop reads the home to publish the rows of the commit; the test writes it after.
	s.f.waitFor(t, s.done, func(ProcessStatus) bool { return len(s.f.statuses) > n }) // under the fixture's lock
	if pl, err = s.pc().Plan(t.Context(), next, was); err != nil || action(pl, "user").Action != launch.ActionUpdate {
		t.Errorf("the plan of the rollback: %v, %+v", err, pl)
	}
	if _, err := s.pc().Admit(t.Context(), s.compose(t, secretBase+heldRow+other)); err == nil || !strings.Contains(err.Error(), `row "user"`) || !strings.Contains(err.Error(), noResolver) {
		t.Errorf("Admit of the generation that takes the resolver away = %v", err)
	}
	s.end(t)
}

// A profile may disable config-refs, though it provides the registry of the resolvers too:
// the last-provider rule never refuses that (ADR-059 decision 18). The row of the resolver
// is then PENDING, as is every row with a reference.
func TestConfigRefsWithItsRegistryMayBeDisabled(t *testing.T) {
	s := newSecretRun(t, secretBase+secretsRow+heldRow+"- {id: refs, enabled: false}\n", nil).boot(t)
	for _, id := range []string{"secrets", "user"} {
		if r := rowsByID(s.f.lastStatus().Rows)[id]; r.State != StatePending {
			t.Errorf("row %q is %+v", id, r)
		}
	}
	s.end(t)
}

// The launcher changes nothing of a row that holds no secret reference, and leaves the
// other intercepts of one that does; that of configRefsReady is the launcher's alone there.
func TestRowsWithNoSecretRefAreUnchanged(t *testing.T) {
	const own = "intercept: {store: {a: 1}, configRefsReady: {secret: true}}"
	s := newSecretRun(t, secretBase+`    - {id: env, plugin: t/rec, roles: [api], intercept: {store: {a: 1}}, config: {note: "${env:AIOPS_REF_A}", l: ["${flag:site}"]}}
    - {id: none, plugin: t/rec, roles: [api], config: {l: [1, x]}}
    - {id: user, plugin: t/rec, roles: [api], `+own+`, config: {note: "${secret:held}", l: ["${secret:l}", "${env:AIOPS_REF_A}"], m: {k: "${secret:k}"}}}
`, nil).boot(t)
	env := launch.Ref{Scheme: "env", Name: "AIOPS_REF_A"}
	secret := func(name string) launch.Ref {
		return launch.Ref{Scheme: "secret", Name: name, Entry: s.entry("t/rec"), Refused: noResolver}
	}
	want := map[string]launch.Row{
		"env":  {Config: map[string]any{"note": env, "l": []any{launch.Ref{Scheme: "flag", Name: "site"}}}, Intercept: map[string]any{"store": map[string]any{"a": int64(1)}}},
		"none": {Config: map[string]any{"l": []any{int64(1), "x"}}},
		"user": {Config: map[string]any{"note": secret("held"), "l": []any{secret("l"), env}, "m": map[string]any{"k": secret("k")}},
			Intercept: map[string]any{"store": map[string]any{"a": int64(1)}}},
	}
	for _, r := range s.pc().Committed().Rows {
		if w, ok := want[r.ID]; ok && (!reflect.DeepEqual(r.Config, w.Config) || !reflect.DeepEqual(r.Intercept, w.Intercept)) {
			t.Errorf("row %q: config %#v, intercept %#v; want %#v, %#v", r.ID, r.Config, r.Intercept, w.Config, w.Intercept)
		}
	}
	s.end(t)
}
