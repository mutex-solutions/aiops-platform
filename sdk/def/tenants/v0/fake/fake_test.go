// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The generated cycle test calls New with no argument and reads Inventory
// (ADR-060 decision 12).
var (
	_ func() (*fake.Fake, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }  = (*fake.Fake)(nil)
)

// As is the only way a test mints a handle.
func TestAsMintsAHandleInContext(t *testing.T) {
	ctx := fake.As(context.Background(), "acme")
	h, ok := tenants.FromContext(ctx)
	if !ok || h.Tenant() != "acme" {
		t.Fatalf("FromContext(As(background, acme)) = %q, %v; want acme, true", h.Tenant(), ok)
	}
	if _, ok := tenants.FromContext(context.Background()); ok {
		t.Fatal("FromContext of a plain context reported a handle")
	}
}

// Beside a plugin that provides keys of the definition the fake provides the others alone.
func TestNewForLeavesOutWhatThePluginProvides(t *testing.T) {
	_, p := fake.NewFor(kernel.Plugin{ID: "test/directory", Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey, tenants.RootsKey}})
	if len(p.Provides) != 1 || p.Provides[0].Name() != tenants.MintKey.Name() {
		t.Fatalf("the fake provides %v, want tenantMint alone", p.Provides)
	}
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	deftest.Active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/directory", Inject: []kernel.Dep{kernel.Need(tenants.MintKey)},
		Provides: []kernel.AnyKey{tenants.Key}, Apply: func(c *kernel.Context, _ any) error { return tenants.Key.Provide(c, nil) }}), nil))
}

// A handle minted through the fake provider works on its root.
func TestFakeProviderMintsAndEndsAtDispose(t *testing.T) {
	root := kerneltest.New(t)
	var got tenants.Mint
	var h tenants.Handle
	consumer := kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			got = tenants.MintKey.Of(c)
			var err error
			h, err = got.Mint("default")
			return err
		}})
	_, p := fake.New()
	kerneltest.Mount(root, p)
	f := root.Plugin(consumer, nil)
	deftest.Active(t, f)
	if h.Tenant() != "default" {
		t.Fatalf("minted handle = %q, want default", h.Tenant())
	}
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = f.Await(t.Context())
}

// The directory form leaves tenantMint to another plugin of the root and knows the tenants
// that it is given.
func TestNewDirectoryLeavesTheMint(t *testing.T) {
	root := kerneltest.New(t)
	_, p := fake.NewDirectory("initech")
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/mint", Provides: []kernel.AnyKey{tenants.MintKey},
		Apply: func(c *kernel.Context, _ any) error { return tenants.ProvideMint(c) }}), p)
	_, _, dir := deftest.Consume(t, root, tenants.Key)
	for _, id := range []string{"default", "acme", "globex", "initech"} {
		if r, err := dir.Record(fake.As(t.Context(), id)); err != nil || r.ID != id || r.Plan != "standard" || r.Status != tenants.StatusActive {
			t.Errorf("the record of %s: %+v, %v", id, r, err)
		}
	}
	if _, err := dir.Record(fake.As(t.Context(), "umbrella")); !errors.Is(err, tenants.ErrNotFound) {
		t.Errorf("a tenant that is not there: %v, want ErrNotFound", err)
	}
}

// The view of a tree answers for the tenant of the tree whatever handle a call carries, its
// Ctx carries that tenant and ends with the caller, and it ends with its provider.
func TestBoundTakesNoTenant(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	f.Put(tenants.Record{ID: "acme", Plan: "gold", Status: tenants.StatusActive}, tenants.Limits{Version: 7, JobRates: map[string]tenants.Rate{"ingest": {PerMinute: 60, Burst: 5}}, ModelBudget: map[string]int64{"runs": 9}})
	kerneltest.Mount(root, p)
	acme, _ := tenants.FromContext(fake.As(t.Context(), "acme"))
	trees := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/trees", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Provides: []kernel.AnyKey{tenants.Bound},
		Apply: func(c *kernel.Context, _ any) error {
			return tenants.Bound.ProvideFor(c, func(caller *kernel.Context) tenants.BoundTenant {
				return tenants.Bind(c, caller, tenants.Key.Of(c), acme)
			})
		}}), nil)
	deftest.Active(t, trees)
	consumer, _, view := deftest.Consume(t, root, tenants.Bound)
	if h, ok := tenants.FromContext(view.Ctx()); !ok || h != acme || view.Ctx().Err() != nil {
		t.Errorf("Ctx carries %q, %v, %v", h.Tenant(), ok, view.Ctx().Err())
	}
	for _, ctx := range []context.Context{t.Context(), fake.As(t.Context(), "globex")} {
		if r, err := view.Record(ctx); err != nil || r.ID != "acme" || r.Plan != "gold" {
			t.Errorf("Record = %+v, %v", r, err)
		}
		l, err := view.Limits(ctx)
		if err != nil || l.Version != 7 || l.JobRates["ingest"] != (tenants.Rate{PerMinute: 60, Burst: 5}) || l.ModelBudget["runs"] != 9 {
			t.Fatalf("Limits = %+v, %v", l, err)
		}
		l.JobRates["ingest"], l.ModelBudget["runs"] = tenants.Rate{}, 0 // the caller's own copy
	}
	if doors := deftest.SideDoors[tenants.BoundTenant](view); len(doors) > 0 {
		t.Errorf("the view has methods outside its interface: %v", doors)
	}
	deftest.Dispose(t, root, trees)
	if _, err := view.Record(t.Context()); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Record after release = %v, want ErrInactive", err)
	}
	if _, err := view.Limits(t.Context()); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Limits after release = %v, want ErrInactive", err)
	}
	deftest.Dispose(t, root, consumer)
	if view.Ctx().Err() == nil {
		t.Error("Ctx outlives the activation of its caller")
	}
}

// A table files a name once per tree, lists every registration, gives the lease of the
// contribution and ends with the activation of its owner.
func TestTable(t *testing.T) {
	root := kerneltest.New(t)
	_, p := fake.NewWithComposition()
	_, comp := compositionfake.New()
	kerneltest.Mount(root, comp, p)
	var table *tenants.Table[int]
	owner := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/registry", Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(composition.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			table = tenants.NewTable[int](c, tenants.Key, tenants.Key.Of(c), composition.Key.Of(c))
			return nil
		}}), nil)
	deftest.Active(t, owner)
	add := func(id string, value int, names ...string) (*kernel.Fiber, error) {
		f := root.Context().Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(kernel.Define(kernel.Plugin{ID: "test/row",
			Apply: func(c *kernel.Context, _ any) error {
				for _, n := range names {
					if err := c.Effect("n:"+n, func() (kernel.Disposer, error) { return table.Add(c, n, value) }); err != nil {
						return err
					}
				}
				return nil
			}}), nil)
		return f, f.Await(t.Context())
	}
	a, err := add("a", 1, "one", "two")
	if err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"b": "one", "c": ""} {
		if _, err := add(id, 2, name); !errors.Is(err, tenants.ErrName) {
			t.Errorf("a registration of %q = %v, want ErrName", name, err)
		}
	}
	acme := fake.As(t.Context(), "acme")
	e, err := table.Lookup(acme, "one")
	if err != nil || e.Row != "a" || e.Value != 1 {
		t.Fatalf("Lookup = %+v, %v", e, err)
	}
	leave, ok := e.Enter()
	if !ok {
		t.Fatal("no lease on an ACTIVE contribution")
	}
	leave()
	if got := table.Inventory(); !slices.Equal(got, []tenants.Registration{{Row: "a", Name: "one"}, {Row: "a", Name: "two"}}) {
		t.Errorf("Inventory = %+v", got)
	}
	if got := table.All(acme); len(got) != 2 || got[0].Name != "one" || got[1].Name != "two" {
		t.Errorf("All = %+v", got)
	}
	if got := table.All(t.Context()); got != nil {
		t.Errorf("All with no handle = %+v", got)
	}
	deftest.Dispose(t, root, a)
	if _, ok := e.Enter(); ok {
		t.Error("a lease on a contribution whose fiber is gone")
	}
	if got := table.Inventory(); len(got) != 0 {
		t.Errorf("Inventory after the dispose = %+v", got)
	}
	// Before the first commit the table knows the row that it saw.
	if _, err := table.Lookup(acme, "one"); !errors.Is(err, tenants.ErrNotMounted) {
		t.Errorf("Lookup after the dispose = %v, want ErrNotMounted", err)
	}
	if _, err := add("a", 3, "one"); err != nil {
		t.Fatalf("the row again: %v", err)
	}
	deftest.Dispose(t, root, owner)
	if _, err := table.Lookup(acme, "one"); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Lookup after release = %v, want ErrInactive", err)
	}
	if _, err := table.Add(root.Context(), "x", 1); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Add after release = %v, want ErrInactive", err)
	}
	if table.All(acme) != nil || table.Inventory() != nil {
		t.Error("a table lists contributions after its release")
	}
}

// A call with no tenant, which the definition of a registry may admit, finds what is of the
// process, and nothing after the release of the registry.
func TestATableFindsWhatIsOfTheProcess(t *testing.T) {
	root := kerneltest.New(t)
	_, p := fake.NewWithComposition()
	_, comp := compositionfake.New()
	kerneltest.Mount(root, comp, p)
	var table *tenants.Table[int]
	owner := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/registry", Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(composition.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			table = tenants.NewTable[int](c, tenants.Key, tenants.Key.Of(c), composition.Key.Of(c))
			return c.Effect("one", func() (kernel.Disposer, error) { return table.Add(c, "one", 1) })
		}}), nil)
	deftest.Active(t, owner)
	if e, err := table.LookupProcess("one"); err != nil || e.Name != "one" || e.Value != 1 || e.Enter == nil {
		t.Errorf("LookupProcess = %+v, %v", e, err)
	}
	if _, err := table.LookupProcess("two"); !errors.Is(err, tenants.ErrUnknown) {
		t.Errorf("LookupProcess of a name that nobody has = %v, want ErrUnknown", err)
	}
	deftest.Dispose(t, root, owner)
	if _, err := table.LookupProcess("one"); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("LookupProcess after release = %v, want ErrInactive", err)
	}
}

// The fake records the tenant of each call, and refuses at once what no provider would have.
func TestFakeRecordsItsCallsAndRefusesBadFixtures(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p)
	_, _, dir := deftest.Consume(t, root, tenants.Key)
	_, _, authz := deftest.Consume(t, root, tenants.AuthzKey)
	f.Bind("acme", "ann", tenants.Approver)
	if err := authz.Check(fake.As(t.Context(), "acme"), "ann", tenants.ApprovalsDecide); err != nil {
		t.Errorf("Check after Bind: %v", err)
	}
	if _, err := dir.List(t.Context()); err != nil {
		t.Error(err)
	}
	if got := f.Calls(); !slices.Equal(got, []fake.Call{{Tenant: "acme", Method: "Check"}, {Method: "List"}}) {
		t.Errorf("Calls = %+v", got)
	}
	f.Config("row", "acme", `{"n": 1, "f": 1.5, "l": [2, {"m": 3}]}`)
	tree, err := dir.Overlay(fake.As(t.Context(), "acme"), "row")
	if l, _ := tree["l"].([]any); err != nil || tree["n"] != int64(1) || tree["f"] != 1.5 || len(l) != 2 || l[0] != int64(2) || l[1].(map[string]any)["m"] != int64(3) {
		t.Errorf("Overlay = %#v, %v", tree, err)
	}
	for name, bad := range map[string]func(){
		"a config that is no object": func() { f.Config("row", "acme", `[]`) },
		"two objects":                func() { f.Config("row", "acme", `{} {}`) },
		"an unknown tenant":          func() { f.Bind("nobody", "ann", tenants.Viewer) },
		"an unknown role":            func() { f.Bind("acme", "ann", "owner") },
	} {
		if err := deftest.ReadError(bad); err == nil {
			t.Errorf("%s is no panic", name)
		}
	}
}

// With no composition the audience of an artifact's rows reaches nobody, so a dispatch over
// every audience asks a row of process scope once.
func TestAudienceWithNoComposition(t *testing.T) {
	root := kerneltest.New(t)
	_, p := fake.New()
	kerneltest.Mount(root, p)
	_, _, dir := deftest.Consume(t, root, tenants.Key)
	_, _, roots := deftest.Consume(t, root, tenants.RootsKey)
	auds, err := dir.Audience(fake.As(t.Context(), "acme"))
	if err != nil {
		t.Fatal(err)
	}
	acme, _ := tenants.FromContext(fake.As(t.Context(), "acme"))
	tree, err := roots.Tree(acme)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*kernel.Context{"process": root.Context(), "tree": tree} {
		n := 0
		for _, a := range auds {
			if a.Matches(c) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d of the %d audiences reach the %s, want 1", n, len(auds), name)
		}
	}
}

// The tenants key, which any plugin may inject, hands out no context, and a plugin that the
// binding of tenantRoots does not name gets none: on that of a tree its holder writes the
// scope of every tenant and mints as the directory does.
func TestTheContextOfATreeIsForItsConsumer(t *testing.T) {
	for i, typ := 0, reflect.TypeFor[tenants.Tenants](); i < typ.NumMethod(); i++ {
		for m, j := typ.Method(i), 0; j < m.Type.NumOut(); j++ {
			if m.Type.Out(j) == reflect.TypeFor[*kernel.Context]() {
				t.Errorf("tenants.%s returns a context", m.Name)
			}
		}
	}
	_, p := fake.New()
	consumer := func() kernel.Plugin {
		return deftest.Plugin("test/trees", []kernel.Dep{kernel.Need(tenants.RootsKey)}, nil, nil, func(c *kernel.Context) error {
			h, _ := tenants.FromContext(fake.As(c.Std(), "acme"))
			_, err := tenants.RootsKey.Of(c).Tree(h)
			return err
		})
	}
	listed, other := consumer(), consumer() // one id: the binding is of the value
	bound := kernel.Bindings{}
	for _, k := range p.Provides {
		bound[k] = []kernel.Plugin{p}
	}
	root := deftest.Bound(t, deftest.Config(bound, kernel.Bindings{tenants.RootsKey: {listed}}))
	deftest.Active(t, root.Plugin(p, nil))
	deftest.Active(t, root.Plugin(listed, nil))
	if err := deftest.Failure(t, root.Plugin(other, nil)); !errors.Is(err, kernel.ErrBinding) {
		t.Errorf("a consumer that the binding does not name: %v, want ErrBinding", err)
	}
}

// leaving is a composition that is read just when something happens to the directory.
type leaving struct {
	composition.Reader
	then func()
}

func (l leaving) Committed(s composition.Scope) (composition.Generation, bool) {
	l.then()
	return l.Reader.Committed(s)
}

// The kernel stops a directory before the owner of a Table that needs it, and a lookup that is under
// way then has the lease of that owner already. The answer that Enabled has for a gate, that a row
// which nobody could read is on, would hand out what the tenant turned off.
func TestALookupWithNoWordOfTheDirectoryIsRefused(t *testing.T) {
	for name, x := range map[string]struct {
		leaves bool
		want   string
	}{"it has stopped": {true, kernel.ErrInactive.Error()}, "it cannot read": {false, "the store does not answer"}} {
		root := kerneltest.New(t)
		f, dir := fake.New()
		provider := root.Plugin(dir, nil)
		deftest.Active(t, provider)
		rows, _ := compositionfake.New()
		rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "slack"}}})
		then := func() {}
		var table *tenants.Table[string]
		deftest.Active(t, root.Plugin(kernel.Define(kernel.Plugin{ID: "test/registry", Inject: []kernel.Dep{kernel.Need(tenants.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				table = tenants.NewTable[string](c, kernel.NewKey[int]("registry", 0), tenants.Key.Of(c), leaving{rows, func() { then() }})
				return nil
			}}), nil))
		deftest.Active(t, root.Context().Intercept(composition.Key, composition.RowInfo{ID: "slack"}).Plugin(kernel.Define(kernel.Plugin{ID: "test/slack",
			Apply: func(c *kernel.Context, _ any) error {
				return c.Effect("slack", func() (kernel.Disposer, error) { return table.Add(c, "slack", "of the process") })
			}}), nil))
		acme := fake.As(t.Context(), "acme")
		if e, err := table.Lookup(acme, "slack"); err != nil || e.Value != "of the process" {
			t.Fatalf("Lookup = %+v, %v", e, err)
		}
		// All lists what it cannot read, for a caller that would else go on without it, and nobody enters it.
		then = f.Break
		for _, e := range table.All(acme) {
			if leave, ok := e.Enter(); ok {
				leave()
				t.Errorf("%s: All gives %q to be called", name, e.Name)
			}
		}
		if x.leaves {
			then = func() {
				if err := provider.Dispose(t.Context()); err != nil {
					t.Error(err)
				}
			}
		}
		if e, err := table.Lookup(acme, "slack"); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s during a lookup: %+v, %v; want an error that says %q", name, e, err, x.want)
		}
	}
}
