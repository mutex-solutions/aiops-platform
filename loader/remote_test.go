// SPDX-License-Identifier: Apache-2.0

package loader

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The loader resolves a row whose plugin the module table does not hold through the
// function that the launcher hands it, Config.Remote, which builds the plugin value of
// a locked remote plugin from the manifest that install kept (ADR-063 decision 12).
// The tests give it a function of their own, with no manifest, no protocol and no
// network: what it returns is a value like any other.

// A report can arrive after its row was replaced. Only the new mount's
// report belongs to Locate, even for the same row and the same plugin.
func TestRemoteReasonFollowsTheMount(t *testing.T) {
	missing := kernel.NewKey[int]("waiting", 0)
	reports := make(chan func(string), 2)
	far := row("far", "acme/far")
	x := newFx(t, fxOpt{rows: []def.EntrySpec{far}, remote: func(id string, report func(string)) (kernel.Plugin, error) {
		reports <- report
		return kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(missing)},
			Apply: func(*kernel.Context, any) error { return nil }}), nil
	}})
	want := func(text string) {
		t.Helper()
		if e, ok := x.ld.Locate(far.ID); !ok || e.State != kernel.Pending || e.RemoteReason != text {
			t.Fatalf("Locate gave %+v, want PENDING with %q", e, text)
		}
	}
	take := func() func(string) {
		t.Helper()
		select {
		case report := <-reports:
			return report
		default:
			t.Fatal("no report function for the settled mount")
			return nil
		}
	}
	first := take()
	want("")
	first("first")
	want("first")
	x.apply(remove(far.ID), create(far))
	second := take()
	want("")
	second("second")
	first("late")
	want("second")
	second("")
	want("")
}

// Locate reports the reason for a pending proxy, never for an active
// observation of the same mount, even if the reporter leaves its old text
// in place (ADR-063 decision 12, G5-D38).
func TestRemoteReasonAfterActivation(t *testing.T) {
	gate := kernel.NewKey[int]("gate", 0)
	far := row("far", "acme/far")
	x := newFx(t, fxOpt{
		plugins: plugins(provider(newProbe(), "t/provider", gate)),
		rows:    []def.EntrySpec{far},
		remote: func(id string, report func(string)) (kernel.Plugin, error) {
			report("waiting for gate")
			return kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(gate)},
				Apply: func(*kernel.Context, any) error { return nil }}), nil
		},
	})
	if e, ok := x.ld.Locate(far.ID); !ok || e.State != kernel.Pending || e.RemoteReason != "waiting for gate" {
		t.Fatalf("before provider: %+v, want PENDING with a reason", e)
	}
	x.apply(create(row("provider", "t/provider")))
	x.want(far.ID, kernel.Active)
	if e, ok := x.ld.Locate(far.ID); !ok || e.State != kernel.Active || e.RemoteReason != "" {
		t.Fatalf("after provider: %+v, want ACTIVE without a reason", e)
	}
}

// builder is the function of a test: the values it builds by plugin id, which a test
// may add to while the loader runs, and the ids it was asked for.
type builder struct {
	mu     sync.Mutex
	values map[string]kernel.Plugin
	asked  []string
}

func (b *builder) remote(id string, _ func(string)) (kernel.Plugin, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, id)
	p, ok := b.values[id]
	if !ok {
		return kernel.Plugin{}, fmt.Errorf("%w: plugins.lock locks no artifact of %s", def.ErrUnknownPlugin, id)
	}
	return p, nil
}

func (b *builder) set(p kernel.Plugin) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.values[p.ID] = p
}

func (b *builder) calls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.asked)
}

// A row of an id that the module table does not hold mounts at boot from the value the
// function builds, with the row's config, and an id that the module table holds is
// never asked of the function.
func TestLoaderMountsARowOfAPluginTheTableDoesNotHold(t *testing.T) {
	p := newProbe()
	b := &builder{values: map[string]kernel.Plugin{"acme/far": p.plugin("acme/far", nil)}}
	far := row("far", "acme/far")
	far.Config = map[string]any{"reply": "hi"}
	x := newFx(t, fxOpt{plugins: plugins(p.plugin("t/near", nil)), remote: b.remote, rows: []def.EntrySpec{row("near", "t/near"), far}})
	x.want("near", kernel.Active)
	x.want("far", kernel.Active)
	if got := b.calls(); !slices.Equal(got, []string{"acme/far"}) {
		t.Errorf("the function was asked for %q, want the one id that the module table does not hold", got)
	}
	if cfg, _ := p.lastConfig("acme/far").(map[string]any); cfg["reply"] != "hi" {
		t.Errorf("the row's config reached the value as %v", p.lastConfig("acme/far"))
	}
}

// A plugin that is locked while the process runs mounts with no restart: the loader
// takes the value of an id that neither the module table nor the function held when
// the loader mounted (08-profiles-roadmap-adrs.md:194; ADR-063 decision 12). Each
// mount asks the function again, so a plugin that is removed and installed again
// mounts the value of the manifest that is kept then.
func TestLoaderMountsLiveAPluginItDidNotHold(t *testing.T) {
	p := newProbe()
	b := &builder{values: map[string]kernel.Plugin{}}
	x := newFx(t, fxOpt{plugins: plugins(p.plugin("t/near", nil)), remote: b.remote, rows: []def.EntrySpec{row("near", "t/near")}})
	b.set(p.plugin("acme/late", nil))
	x.apply(create(row("late", "acme/late")))
	x.want("late", kernel.Active)
	if p.count("t/near") != 1 || p.count("acme/late") != 1 {
		t.Errorf("near applied %d times and late %d: the row mounts once and restarts nothing", p.count("t/near"), p.count("acme/late"))
	}
	if st, _ := x.fiber.State(t.Context()); st != kernel.Active {
		t.Errorf("the loader is %s", st)
	}
	x.consistent()

	x.apply(remove("late"))
	q := newProbe()
	b.set(q.plugin("acme/late", nil))
	x.apply(create(row("late", "acme/late")))
	x.want("late", kernel.Active)
	if p.count("acme/late") != 1 || q.count("acme/late") != 1 {
		t.Errorf("the first value applied %d times and the second %d", p.count("acme/late"), q.count("acme/late"))
	}
	if got := b.calls(); !slices.Equal(got, []string{"acme/late", "acme/late"}) {
		t.Errorf("the function was asked for %q, want once per mount", got)
	}
}

// A row whose value the function cannot build is FAILED with the function's reason,
// under the row and the plugin: an id that is not locked with ErrUnknownPlugin, as an
// id is with no function, and a manifest that is refused with that refusal and not as
// an unknown plugin. The loader and the other rows run.
func TestLoaderFailsARowWhoseValueCannotBeBuilt(t *testing.T) {
	p := newProbe()
	refused := errors.New("the kept manifest declares a provides entry")
	b := &builder{values: map[string]kernel.Plugin{}}
	fn := func(id string, report func(string)) (kernel.Plugin, error) {
		if id == "acme/refused" {
			return kernel.Plugin{}, refused
		}
		return b.remote(id, report)
	}
	x := newFx(t, fxOpt{plugins: plugins(p.plugin("t/near", nil)), remote: fn,
		rows: []def.EntrySpec{row("near", "t/near"), row("gone", "acme/gone"), row("bad", "acme/refused")}})
	x.want("near", kernel.Active)
	x.want("gone", kernel.Failed)
	x.want("bad", kernel.Failed)
	if err := x.failure("gone"); !contains(err, `row "gone": plugin "acme/gone"`) || !contains(err, "unknown plugin") || !contains(err, "plugins.lock locks no artifact of acme/gone") {
		t.Errorf("gone fails with %q", err)
	}
	if err := x.failure("bad"); !contains(err, `row "bad": plugin "acme/refused"`) || !contains(err, refused.Error()) || contains(err, "unknown plugin") {
		t.Errorf("bad fails with %q", err)
	}
	if _, _, _, _, err := x.tree.resolve(t.Context(), x.tree.lc, row("gone", "acme/gone")); !errors.Is(err, def.ErrUnknownPlugin) {
		t.Errorf("resolve of an id that is not locked: %v", err)
	}
	if _, _, _, _, err := x.tree.resolve(t.Context(), x.tree.lc, row("bad", "acme/refused")); !errors.Is(err, refused) || errors.Is(err, def.ErrUnknownPlugin) {
		t.Errorf("resolve of a value that cannot be built: %v", err)
	}
	if st, _ := x.fiber.State(t.Context()); st != kernel.Active {
		t.Errorf("the loader is %s", st)
	}
}

// A row whose plugin the module table does not hold, and whose value the function did
// not build at its mount, runs a stand-in that returns the refusal (build). The refusals
// of the launcher's function go away as the home and the generations change: an id that
// plugins.lock does not lock yet, an artifact that no generation has admitted yet (boot
// profileContext.remote). So a restart of such a row, and an update that changes its
// config, mount it again, which asks the function again; an update that changes nothing
// leaves the row as it is (def.Loader.Update), and a restart of a row whose value was
// built reuses that value, which asks nothing.
func TestLoaderAsksTheFunctionAgainForARowWithNoValue(t *testing.T) {
	p := newProbe()
	b := &builder{values: map[string]kernel.Plugin{}}
	x := newFx(t, fxOpt{plugins: plugins(p.plugin("t/near", nil)), remote: b.remote,
		rows: []def.EntrySpec{row("near", "t/near"), row("far", "acme/far"), row("late", "acme/late")}})
	x.want("far", kernel.Failed)
	x.want("late", kernel.Failed)
	b.set(p.plugin("acme/far", nil))
	b.set(p.plugin("acme/late", nil))
	if res := x.apply(update(row("late", "acme/late"))); res[0].Outcome != def.Unchanged || x.state("late") != kernel.Failed {
		t.Errorf("an update that changes nothing: %+v, the row is %s; want it left as it is", res, x.state("late"))
	}
	if res := x.apply(restart("far")); res[0].Outcome != def.Restarted || x.state("far") != kernel.Active || p.count("acme/far") != 1 {
		t.Errorf("a restart of the row: %+v, the row is %s and its value applied %d times; want it mounted again with the value", res, x.state("far"), p.count("acme/far"))
	}
	late := row("late", "acme/late")
	late.Config = map[string]any{"reply": "again"}
	if res := x.apply(update(late)); res[0].Outcome != def.Restarted || x.state("late") != kernel.Active || p.count("acme/late") != 1 {
		t.Errorf("an update of the config: %+v, the row is %s and its value applied %d times; want it mounted again with the value", res, x.state("late"), p.count("acme/late"))
	}
	x.consistent()
	asked := len(b.calls())
	x.apply(restart("far"))
	if got := b.calls(); len(got) != asked {
		t.Errorf("a restart of the row asked the function for %q", got[asked:])
	}
	if st, _ := x.fiber.State(t.Context()); st != kernel.Active {
		t.Errorf("the loader is %s", st)
	}
}

// The value that the function builds is mounted as it is. It keeps the entry of the
// plugin whose code it runs, so it resolves the key that the binding map gives that
// entry (ADR-063 decision 41), and a value of another entry does not. The composition
// reads its hooks as it reads those of a plugin of the module table.
func TestLoaderMountsTheValueWithItsEntryAndItsHooks(t *testing.T) {
	bound := kernel.NewKey[string]("handshake", 0, kernel.ConsumerBound())
	prov := kernel.Define(kernel.Plugin{ID: "t/prov", Provides: []kernel.AnyKey{bound},
		Apply: func(c *kernel.Context, _ any) error { return bound.Provide(c, "gate") }})
	var mu sync.Mutex
	got := map[string]string{}
	proxy := kernel.Define(kernel.Plugin{ID: "aiops/remote", Inject: []kernel.Dep{kernel.Need(bound)},
		Apply: func(c *kernel.Context, cfg any) error {
			mu.Lock()
			defer mu.Unlock()
			got[cfg.(string)] = bound.Of(c)
			return nil
		}})
	// Two values of the one entry, each a copy of the defined value under the id of its
	// own plugin, as plugin.FromManifest builds them, and one that is no copy of it.
	echo, stamp := proxy, proxy
	echo.ID, stamp.ID = "acme/echo", "acme/stamp"
	stamp.Hooks = []kernel.HookUse{def.EntryInit.Use(kernel.DefaultStage)}
	forged := kernel.Define(kernel.Plugin{ID: "acme/forged", Inject: proxy.Inject, Apply: proxy.Apply})
	b := &builder{values: map[string]kernel.Plugin{"acme/echo": echo, "acme/stamp": stamp, "acme/forged": forged}}
	var specs []def.EntrySpec
	for _, id := range []string{"echo", "stamp", "forged"} {
		r := row(id, "acme/"+id)
		r.Config = id
		specs = append(specs, r)
	}
	x := newFx(t, fxOpt{bound: true, pre: []kernel.Plugin{prov}, bindings: kernel.Bindings{bound: {proxy}}, remote: b.remote, rows: specs})
	x.want("echo", kernel.Active)
	x.want("stamp", kernel.Active)
	x.want("forged", kernel.Failed)
	mu.Lock()
	if got["echo"] != "gate" || got["stamp"] != "gate" || len(got) != 2 {
		t.Errorf("the rows resolved the bound key as %v", got)
	}
	mu.Unlock()
	if err := x.failure("acme/forged"); !contains(err, "binding") {
		t.Errorf("a value of another entry fails with %q", err)
	}
	g, _ := x.rd.Committed(composition.ScopeProcess)
	hooks := map[string][]string{}
	for _, r := range g.Rows {
		hooks[r.ID] = r.Hooks
	}
	if len(hooks["echo"]) != 0 || !slices.Equal(hooks["stamp"], []string{def.EntryInit.Name()}) {
		t.Errorf("the composition lists the hooks %v", hooks)
	}
	if d := x.rd.Declaring(composition.ScopeProcess, def.EntryInit.Name()); len(d) != 1 || d[0].ID != "stamp" {
		t.Errorf("Declaring: %v", d)
	}
}
