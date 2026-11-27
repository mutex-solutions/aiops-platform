// SPDX-License-Identifier: Apache-2.0

package plugin_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// Tests of FromManifest (ADR-063 decisions 10, 28, 41 and 49; ADR-034 decision 21;
// ADR-048 decisions 39 and 46): the plugin value of a remote plugin's manifest, built
// on the defined value of the plugin whose code runs it. The apply of each test is a
// function of the test: no protocol and no network.

// The keys and hooks of the tests. fixed is the fixed need of the code, consumer-bound
// to its entry; registry, of the manifest tests, is a registry marked contrib; called and wanted are keys of a
// definition marked callback; guarded is a consumer-bound key of such a definition; told
// is a hook marked remote, and shut a sealed hook.
var (
	fixed   = kernel.NewKey[string]("test.fixed", 0, kernel.ConsumerBound())
	called  = kernel.NewKey[string]("test.called", 0)
	wanted  = kernel.NewKey[string]("test.wanted", 0)
	guarded = kernel.NewKey[string]("test.guarded", 0, kernel.ConsumerBound())
	signed  = kernel.NewKey[string]("test.signed", 0, kernel.Signed())
	told    = kernel.NewEvent[int]("test/told", kernel.OwnedBy(called), kernel.Stages("early", "late"))
	shut    = kernel.NewEvent[int]("test/shut", kernel.OwnedBy(called), kernel.Sealed())
)

// set is the contribution set of the tests.
func set() plugin.ContributionSet {
	return plugin.ContributionSet{
		Registries: []kernel.AnyKey{registry},
		Callbacks:  []kernel.Dep{kernel.Need(called), kernel.Want(called), kernel.Need(wanted), kernel.Want(wanted)},
		Hooks:      []kernel.HookUse{told.Use("early"), told.Use("late")},
	}
}

// remoteManifest is the manifest of a remote plugin that contributes to registry,
// repeats it in uses as a remote Go manifest does, calls called, wants wanted and
// listens on told.
func remoteManifest() plugin.Manifest {
	m := plugin.Manifest{ManifestVersion: "1.0", ID: "acme/echo", Version: "0.1.0", Runtimes: []string{"remote"}}
	m.Registers = []plugin.KeyRef{{Key: "test.registry", Major: 0}}
	m.Uses = []plugin.Use{{Key: "test.called", Major: 0, As: "need"}, {Key: "test.registry", Major: 0, As: "need"}, {Key: "test.wanted", Major: 0, As: "want"}}
	m.Hooks = []plugin.HookRef{{Hook: "test/told", Stage: "late"}}
	m.ConfigSchema = map[string]any{"type": "object", "additionalProperties": false,
		"properties": map[string]any{"reply": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer", "minimum": int64(1)}}}
	return m
}

// proxy is the defined value of the code that runs a manifest: it needs fixed.
func proxy() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops/remote", Inject: []kernel.Dep{kernel.Need(fixed)}})
}

// provider provides k with the value v.
func provider(k kernel.Key[string], v string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/provides-" + k.Name(), Provides: []kernel.AnyKey{k},
		Apply: func(c *kernel.Context, _ any) error { return k.Provide(c, v) }})
}

// boundRoot is a kernel whose binding map admits the entry of defined, and no other,
// to fixed, with a provider of fixed, registry and called mounted. wanted has none.
func boundRoot(t *testing.T, defined kernel.Plugin) *kernel.Root {
	t.Helper()
	r, err := kernel.New(kernel.Config{LoadDeadline: 10 * time.Second, DrainDeadline: 10 * time.Second, DisposeDeadline: 10 * time.Second,
		ArchiveLimit: 64, EventWindow: 64, ObserverQueue: 64, OwnerInbox: 64, TerminalLimit: 64,
		Consumers: kernel.Bindings{fixed: {defined}, guarded: {defined}, signed: {defined}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	for _, p := range []kernel.Plugin{provider(fixed, "fixed"), provider(registry, "registry"), provider(called, "called")} {
		if err := r.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func names(deps []kernel.Dep) []string {
	var out []string
	for _, d := range deps {
		as := "need "
		if d.Optional() {
			as = "want "
		}
		out = append(out, as+d.Key().Name())
	}
	return out
}

// The value is a copy of the defined value under the manifest's id: its Inject is the
// fixed needs of the code, the registries of registers and the callbacks of uses, each
// as the manifest names it, its Hooks those of the manifest, and its entry that of the
// defined value, so it resolves the consumer-bound key that the binding map gives that
// entry. A value built on another entry is refused that key.
func TestFromManifestBuildsTheValueOfAManifest(t *testing.T) {
	defined, m := proxy(), remoteManifest()
	type seen struct {
		id, fixed, registry, called string
		tree                        any
	}
	got := make(chan seen, 2)
	apply := func(c *kernel.Context, m plugin.Manifest, cfg *plugin.ManifestConfig) error {
		told.On(c, "late", func(context.Context, int) (any, error) { return nil, nil })
		got <- seen{m.ID, fixed.Of(c), registry.Of(c), called.Of(c), cfg.Tree()}
		return nil
	}
	p, err := plugin.FromManifest(defined, m, set(), apply)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "acme/echo" {
		t.Errorf("the value has the id %q, want the manifest's", p.ID)
	}
	if got, want := names(p.Inject), []string{"need test.fixed", "need test.registry", "need test.called", "want test.wanted"}; !slices.Equal(got, want) {
		t.Errorf("Inject is %q, want %q", got, want)
	}
	if len(p.Provides) != 0 || len(p.Hooks) != 1 || p.Hooks[0].Hook() != "test/told" || p.Hooks[0].Stage() != "late" {
		t.Errorf("Provides %v, Hooks %v", p.Provides, p.Hooks)
	}
	if len(defined.Inject) != 1 || len(defined.Hooks) != 0 || defined.ID != "aiops/remote" {
		t.Errorf("FromManifest changed the defined value: %+v", defined)
	}

	r := boundRoot(t, defined)
	f := r.Plugin(p, map[string]any{"reply": "hi"})
	if s, err := await(t, f); s != kernel.Active {
		t.Fatalf("the value is %s: %v", s, err)
	}
	want := seen{"acme/echo", "fixed", "registry", "called", map[string]any{"reply": "hi"}}
	if g := <-got; g.id != want.id || g.fixed != want.fixed || g.registry != want.registry || g.called != want.called ||
		len(g.tree.(map[string]any)) != 1 || g.tree.(map[string]any)["reply"] != "hi" {
		t.Errorf("apply saw %+v, want %+v", g, want)
	}

	// The same manifest on a value that is not a copy of the entry the bindings name.
	other, err := plugin.FromManifest(kernel.Define(kernel.Plugin{ID: "acme/own", Inject: defined.Inject}), m, set(), apply)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := await(t, r.Plugin(other, nil)); s != kernel.Failed || !errors.Is(err, kernel.ErrBinding) {
		t.Errorf("a value of another entry is %s: %v", s, err)
	}
}

// FromManifest builds no value from a manifest that declares what is outside the
// contribution set: a provides entry, a registry that is not marked contrib, a uses
// entry of a key that is not marked callback, a bound key included even where the set
// lists it, a hook that is not marked remote or is sealed, and a manifest of no remote
// runtime (ADR-063 decisions 10 and 28; ADR-048 decision 39).
func TestFromManifestRefusesWhatIsOutsideTheContributionSet(t *testing.T) {
	apply := func(*kernel.Context, plugin.Manifest, *plugin.ManifestConfig) error { return nil }
	wide := set()
	wide.Registries = append(wide.Registries, guarded)
	wide.Callbacks = append(wide.Callbacks, kernel.Need(guarded), kernel.Need(signed), kernel.Need(fixed))
	wide.Hooks = append(wide.Hooks, shut.Use(kernel.DefaultStage))
	for name, c := range map[string]struct {
		edit func(m *plugin.Manifest)
		want string
	}{
		"a provides entry": {func(m *plugin.Manifest) { m.Provides = []plugin.KeyRef{{Key: "test.called"}} }, "provides test.called major 0: a remote plugin provides no key"},
		"an unmarked registry": {func(m *plugin.Manifest) { m.Registers = append(m.Registers, plugin.KeyRef{Key: "test.called"}) },
			"registers test.called major 0: no registry marked contrib"},
		"another major of a registry": {func(m *plugin.Manifest) { m.Registers[0].Major = 1 }, "registers test.registry major 1: no registry marked contrib"},
		"a bound registry": {func(m *plugin.Manifest) { m.Registers = append(m.Registers, plugin.KeyRef{Key: "test.guarded"}) },
			"registers test.guarded major 0: the key is consumer-bound or signed"},
		"a key that is no callback": {func(m *plugin.Manifest) { m.Uses = append(m.Uses, plugin.Use{Key: "logger", As: "need"}) },
			"uses logger major 0 as need: no key of a definition marked callback"},
		"the fixed need of the code": {func(m *plugin.Manifest) { m.Uses = append(m.Uses, plugin.Use{Key: "test.fixed", As: "need"}) },
			"uses test.fixed major 0: the key is consumer-bound or signed, and a manifest takes no key through the bindings of aiops/remote"},
		"a bound key of a callback definition": {func(m *plugin.Manifest) { m.Uses = append(m.Uses, plugin.Use{Key: "test.guarded", As: "need"}) },
			"uses test.guarded major 0: the key is consumer-bound or signed"},
		"a signed key": {func(m *plugin.Manifest) { m.Uses = append(m.Uses, plugin.Use{Key: "test.signed", As: "need"}) },
			"uses test.signed major 0: the key is consumer-bound or signed"},
		"an as that is neither": {func(m *plugin.Manifest) { m.Uses[0].As = "wish" }, "uses test.called major 0 as wish"},
		"a hook that is not marked remote": {func(m *plugin.Manifest) {
			m.Hooks = append(m.Hooks, plugin.HookRef{Hook: "loader/volatile-update", Stage: "default"})
		},
			"hooks loader/volatile-update at stage default: no hook marked remote"},
		"a stage the hook does not have": {func(m *plugin.Manifest) { m.Hooks[0].Stage = "never" }, "hooks test/told at stage never"},
		"a sealed hook": {func(m *plugin.Manifest) {
			m.Hooks = append(m.Hooks, plugin.HookRef{Hook: "test/shut", Stage: "default"})
		},
			"hooks test/shut: the hook is sealed"},
		"an in-process manifest":       {func(m *plugin.Manifest) { m.Runtimes = []string{"inproc"} }, "runtimes [inproc] does not hold remote"},
		"a keyword no validator reads": {func(m *plugin.Manifest) { m.ConfigSchema["oneOf"] = []any{} }, `configSchema: keyword "oneOf"`},
		"a schema that is no JSON":     {func(m *plugin.Manifest) { m.ConfigSchema["minimum"] = math.NaN() }, "configSchema: "},
	} {
		m := remoteManifest()
		c.edit(&m)
		p, err := plugin.FromManifest(proxy(), m, wide, apply)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), "plugin.FromManifest acme/echo: ") {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if p.ID != "" || p.Apply != nil || p.Decode != nil || len(p.Inject) != 0 {
			t.Errorf("%s: a refused manifest gave the value %+v", name, p)
		}
	}
	if _, err := plugin.FromManifest(proxy(), remoteManifest(), set(), nil); err == nil || !strings.Contains(err.Error(), "no apply") {
		t.Errorf("no apply: %v", err)
	}
	// Every refusal is reported at once.
	m := remoteManifest()
	m.Provides, m.Runtimes = []plugin.KeyRef{{Key: "k"}}, nil
	if _, err := plugin.FromManifest(proxy(), m, set(), apply); err == nil || !strings.Contains(err.Error(), "provides k") || !strings.Contains(err.Error(), "does not hold remote") {
		t.Errorf("two refusals: %v", err)
	}
}

// A manifest with no configSchema, no uses and no hooks is the least one: the value
// has the fixed needs alone, and any config tree is valid.
func TestFromManifestOfTheLeastManifest(t *testing.T) {
	trees := make(chan any, 1)
	p, err := plugin.FromManifest(proxy(), plugin.Manifest{ID: "acme/least", Runtimes: []string{"inproc", "remote"}}, plugin.ContributionSet{},
		func(_ *kernel.Context, _ plugin.Manifest, cfg *plugin.ManifestConfig) error {
			trees <- cfg.Tree()
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(p.Inject); !slices.Equal(got, []string{"need test.fixed"}) || len(p.Hooks) != 0 {
		t.Errorf("Inject %q, Hooks %v", got, p.Hooks)
	}
	// The test kernel has no binding map, so the fixed need resolves for any entry.
	r := kerneltest.New(t)
	kerneltest.Mount(r, provider(fixed, "fixed"))
	if s, err := await(t, r.Plugin(p, nil)); s != kernel.Active {
		t.Fatalf("the value is %s: %v", s, err)
	}
	if tree, ok := (<-trees).(map[string]any); !ok || len(tree) != 0 {
		t.Errorf("an absent config is not an empty map")
	}
	var zero plugin.ManifestConfig
	if zero.Tree() != nil || zero.Changed() != nil {
		t.Error("the zero ManifestConfig holds a tree or a wake")
	}
}

// The row's config is checked against the configSchema of the manifest: a tree that
// breaks it fails the row before apply runs.
func TestFromManifestChecksTheConfigAgainstTheSchema(t *testing.T) {
	defined := proxy()
	applied := 0
	p, err := plugin.FromManifest(defined, remoteManifest(), set(), func(*kernel.Context, plugin.Manifest, *plugin.ManifestConfig) error { applied++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	r := boundRoot(t, defined)
	for _, tree := range []map[string]any{{"reply": int64(1)}, {"limit": int64(0)}, {"unknown": "x"}} {
		s, err := await(t, r.Plugin(p, tree))
		if s != kernel.Failed || err == nil || !strings.Contains(err.Error(), "invalid config: config.") {
			t.Errorf("%v: the row is %s: %v", tree, s, err)
		}
	}
	if applied != 0 {
		t.Errorf("apply ran %d times on an invalid config", applied)
	}
}

// running mounts the value of remoteManifest with tree and returns its fiber, the
// config its apply received and the number of applies.
func runningManifest(t *testing.T, tree map[string]any) (*kernel.Fiber, *plugin.ManifestConfig, func() int) {
	t.Helper()
	defined := proxy()
	var mu sync.Mutex
	applies := 0
	got := make(chan *plugin.ManifestConfig, 1)
	p, err := plugin.FromManifest(defined, remoteManifest(), set(), func(_ *kernel.Context, _ plugin.Manifest, cfg *plugin.ManifestConfig) error {
		mu.Lock()
		applies++
		mu.Unlock()
		got <- cfg
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f := boundRoot(t, defined).Plugin(p, tree)
	if s, err := await(t, f); s != kernel.Active {
		t.Fatalf("the value is %s: %v", s, err)
	}
	return f, <-got, func() int { mu.Lock(); defer mu.Unlock(); return applies }
}

func woken(c *plugin.ManifestConfig) bool {
	select {
	case <-c.Changed():
		return true
	default:
		return false
	}
}

// A commit in place hands the committed config to the running activation and restarts
// nothing: Tree returns the committed tree, whole, and Changed holds one wake. The
// hand-off never waits for a reader, so commits that no goroutine reads the wake of
// return, and leave one wake. A config that the schema refuses commits nothing (ADR-034
// decision 21 and case 13 of its S2b part).
func TestFromManifestHandsACommitToTheRunningActivation(t *testing.T) {
	f, cfg, applies := runningManifest(t, map[string]any{"reply": "one"})
	if woken(cfg) {
		t.Fatal("a wake before any commit")
	}
	for _, reply := range []string{"two", "three", "four"} {
		if err := f.Commit(t.Context(), map[string]any{"reply": reply, "limit": int64(7)}); err != nil {
			t.Fatal(err)
		}
	}
	tree := cfg.Tree().(map[string]any)
	if tree["reply"] != "four" || tree["limit"] != int64(7) || len(tree) != 2 {
		t.Errorf("after the commits the activation reads %v", tree)
	}
	if !woken(cfg) || woken(cfg) {
		t.Error("three commits with no reader leave one wake, and one only")
	}
	if err := f.Commit(t.Context(), map[string]any{"reply": int64(5)}); err == nil || !strings.Contains(err.Error(), "invalid config") {
		t.Errorf("a commit of an invalid config: %v", err)
	}
	if cfg.Tree().(map[string]any)["reply"] != "four" || woken(cfg) {
		t.Errorf("a refused commit changed the config to %v or left a wake", cfg.Tree())
	}
	if n := applies(); n != 1 {
		t.Errorf("apply ran %d times: a commit in place restarts nothing", n)
	}
	if s, _ := f.State(t.Context()); s != kernel.Active {
		t.Errorf("the row is %s", s)
	}
}

// The hand-off runs beside the goroutine that forwards the config: each read returns
// the tree of one commit, none goes back to an older one, and the reader ends on the
// last (run under -race).
func TestFromManifestHandOffRunsBesideReads(t *testing.T) {
	const commits = 200
	f, cfg, _ := runningManifest(t, map[string]any{"limit": int64(1)})
	stop, last := make(chan struct{}), make(chan int64, 1)
	go func() {
		var seen int64
		for {
			if n := cfg.Tree().(map[string]any)["limit"].(int64); n < seen {
				t.Errorf("a read returned %d after %d", n, seen)
			} else {
				seen = n
			}
			select {
			case <-cfg.Changed():
			case <-stop:
				last <- cfg.Tree().(map[string]any)["limit"].(int64)
				return
			}
		}
	}()
	for i := int64(2); i <= commits; i++ {
		if err := f.Commit(t.Context(), map[string]any{"limit": i}); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if n := <-last; n != commits {
		t.Fatalf("the reader ends on %d after %d commits", n, commits)
	}
}

// Generate reads the declarations of a FromManifest value as it reads any value, so
// what reads a plugin's declarations as data reads those of a manifest's row.
func TestGenerateReadsAFromManifestValue(t *testing.T) {
	p, err := plugin.FromManifest(proxy(), remoteManifest(), set(), func(*kernel.Context, plugin.Manifest, *plugin.ManifestConfig) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	g, err := plugin.Generate(p)
	if err != nil {
		t.Fatal(err)
	}
	var uses []string
	for _, u := range g.Uses {
		uses = append(uses, u.As+" "+u.Key)
	}
	if want := []string{"need test.called", "need test.fixed", "need test.registry", "want test.wanted"}; !slices.Equal(uses, want) {
		t.Errorf("uses %q, want %q", uses, want)
	}
	if len(g.Hooks) != 1 || g.Hooks[0] != (plugin.HookRef{Hook: "test/told", Stage: "late"}) || len(g.Provides) != 0 {
		t.Errorf("hooks %v, provides %v", g.Hooks, g.Provides)
	}
}

// The declarations of a manifest stand beside those of the code that runs it, and where
// the two name the same thing the value holds it once, in the stricter form. A key that
// the code wants and the manifest needs is a Need of the value: the row waits for it,
// and is not ACTIVE where nothing provides it. A hook and stage that both list is one
// hook use, since the kernel refuses a value that declares one twice, at mount.
func TestFromManifestKeepsTheStricterOfTwoDeclarations(t *testing.T) {
	expectfail.Run(t, "FromManifest keeps the Want of the code and appends a hook that the code lists", func(t testing.TB) {
		apply := func(*kernel.Context, plugin.Manifest, *plugin.ManifestConfig) error { return nil }
		defined := kernel.Define(kernel.Plugin{ID: "aiops/remote",
			Inject: []kernel.Dep{kernel.Want(called), kernel.Need(wanted)}, Hooks: []kernel.HookUse{told.Use("late")}})
		m := plugin.Manifest{ManifestVersion: "1.0", ID: "acme/echo", Version: "0.1.0", Runtimes: []string{"remote"}}
		m.Uses = []plugin.Use{{Key: "test.called", Major: 0, As: "need"}, {Key: "test.wanted", Major: 0, As: "want"}}
		m.Hooks = []plugin.HookRef{{Hook: "test/told", Stage: "late"}, {Hook: "test/told", Stage: "early"}}
		p, err := plugin.FromManifest(defined, m, set(), apply)
		if err != nil {
			t.Fatal(err)
		}
		// The need of the manifest takes the place of the want of the code; the need of the
		// code stays a need where the manifest wants the key.
		if got, want := names(p.Inject), []string{"need test.called", "need test.wanted"}; !slices.Equal(got, want) {
			t.Errorf("Inject is %q, want %q", got, want)
		}
		var hooks []string
		for _, h := range p.Hooks {
			hooks = append(hooks, h.Hook()+"/"+h.Stage())
		}
		if want := []string{"test/told/late", "test/told/early"}; !slices.Equal(hooks, want) {
			t.Errorf("Hooks are %q, want %q", hooks, want)
		}
		if got := names(defined.Inject); !slices.Equal(got, []string{"want test.called", "need test.wanted"}) || len(defined.Hooks) != 1 {
			t.Errorf("FromManifest changed the defined value: Inject %q, %d hooks", got, len(defined.Hooks))
		}
	})
}

// A value has the id of its manifest, and the entry of the code that runs it. A manifest
// with no id, or with the id of that code, names no remote plugin of its own: no value.
func TestFromManifestRefusesAManifestWithNoIDOfItsOwn(t *testing.T) {
	expectfail.Run(t, "FromManifest takes any id", func(t testing.TB) {
		apply := func(*kernel.Context, plugin.Manifest, *plugin.ManifestConfig) error { return nil }
		for _, id := range []string{"", "aiops/remote"} {
			m := remoteManifest()
			m.ID = id
			if p, err := plugin.FromManifest(proxy(), m, set(), apply); err == nil || !strings.Contains(err.Error(), "id") || p.Apply != nil {
				t.Errorf("the id %q: %v", id, err)
			}
		}
	})
}
