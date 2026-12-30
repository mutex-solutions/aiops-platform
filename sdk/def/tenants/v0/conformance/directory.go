// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The tenants of a Site: the first two are active.
const (
	acme      = "acme"
	globex    = "globex"
	suspended = "initech"
)

// runDirectory runs the part of tenants and authz.
func runDirectory(t *testing.T, rec *deftest.Record, mount Mount) {
	run := func(half string, cases []directoryCase) {
		rec.Run(t, half, func(t *testing.T) {
			for _, c := range cases {
				rec.Run(t, c.name, func(t *testing.T) { c.run(t, visit(t, mount)) })
			}
		})
	}
	run("obligations", obligations())
	run("guard", guard())
}

type directoryCase struct {
	name string
	run  func(t *testing.T, s *site)
}

func obligations() []directoryCase {
	return []directoryCase{
		{"tenants.D1 the record and the limits are those of the tenant of the handle", recordsAndLimits},
		{"tenants.D2 the active tenants are listed with no handle", listsActive},
		{"tenants.D3 a row is enabled per tenant", enabledPerTenant},
		{"tenants.D4 a binding is of one tenant and a repeated write is no error", bindings},
		{"tenants.D5 a platform user is of no tenant", platformUsers},
		{"tenants.D6 a permission is checked in the tenant of the handle, at each call", checks},
		{"tenants.D7 a hook dispatched for A is not observed from B's tree", audience},
		{"tenants.D8 the site operator holds the plugin operations and nothing else, by who verified it", siteOperator},
		{"tenants.D9 bindings and platform users need separate permissions", writers},
	}
}

func guard() []directoryCase {
	return []directoryCase{
		{"tenants.G7 disabled for T means no lookup", disabledLookup},
		{"tenants.G8 lookup never falls through to a process row", noFallThrough},
		{"tenants.G9 a declared but unmounted row is ErrNotMounted", notMounted},
		{"tenants.G10 an unknown role denies", unknownRole},
		{"tenants.G11 another plugin cannot file under a tenant", foreignFiling},
		{"tenants.G12 calls after release are ErrInactive", afterRelease},
		{"tenants.G13 no side door, and each key of the directory is provider-bound", directoryShape},
		{"tenants.G14 a directory that cannot read has no contribution called", func(t *testing.T, s *site) { noWord(t, s, s.Break) }},
		{"tenants.G15 a directory that stops has no contribution called", func(t *testing.T, s *site) { noWord(t, s, func() { s.stop(t) }) }},
	}
}

// site is a Site with a consumer of its three keys.
type site struct {
	Site
	c     *kernel.Context
	dir   tenants.Tenants
	authz tenants.Authz
	roots tenants.Roots
}

func visit(t *testing.T, mount Mount) *site {
	t.Helper()
	s := &site{Site: mount(t)}
	deftest.Active(t, s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/directory-consumer",
		Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(tenants.RootsKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.c, s.dir, s.authz, s.roots = c, tenants.Key.Of(c), tenants.AuthzKey.Of(c), tenants.RootsKey.Of(c)
			return nil
		}}), nil))
	return s
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

func handle(t *testing.T, tenant string) tenants.Handle {
	h, _ := tenants.FromContext(as(t, tenant))
	return h
}

// refused fails the test unless err matches want.
func refused(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s = %v, want %v", what, err, want)
	}
}

func recordsAndLimits(t *testing.T, s *site) {
	for tenant, status := range map[string]bool{acme: true, globex: true, suspended: false} {
		r, err := s.dir.Record(as(t, tenant))
		if err != nil || r.ID != tenant || (r.Status == tenants.StatusActive) != status {
			t.Errorf("Record as %s = %+v, %v", tenant, r, err)
		}
		if _, err := s.dir.Limits(as(t, tenant)); err != nil {
			t.Errorf("Limits as %s: %v", tenant, err)
		}
		if o, err := s.dir.Overlay(as(t, tenant), "row"); o != nil || err != nil {
			t.Errorf("Overlay as %s of a row with none = %v, %v; want nil", tenant, o, err)
		}
	}
	for name, call := range ofTenant(s) {
		refused(t, name+" with no handle", call(t.Context()), tenants.ErrNoTenant)
		refused(t, name+" as a tenant that is not there", call(as(t, "nobody")), tenants.ErrNotFound)
	}
}

// ofTenant is every method that reads the tenant of the handle and returns an error.
func ofTenant(s *site) map[string]func(context.Context) error {
	b := tenants.Binding{Subject: "ann", Role: tenants.Viewer}
	return map[string]func(context.Context) error{
		"Record":        func(ctx context.Context) error { _, err := s.dir.Record(ctx); return err },
		"Limits":        func(ctx context.Context) error { _, err := s.dir.Limits(ctx); return err },
		"Overlay":       func(ctx context.Context) error { _, err := s.dir.Overlay(ctx, "row"); return err },
		"Switch":        func(ctx context.Context) error { _, err := s.dir.Switch(ctx, "row"); return err },
		"Audience":      func(ctx context.Context) error { _, err := s.dir.Audience(ctx); return err },
		"PutBinding":    func(ctx context.Context) error { return s.dir.PutBinding(ctx, b) },
		"DeleteBinding": func(ctx context.Context) error { return s.dir.DeleteBinding(ctx, b) },
		"Bindings":      func(ctx context.Context) error { _, err := s.dir.Bindings(ctx); return err },
		"Tree": func(ctx context.Context) error {
			h, _ := tenants.FromContext(ctx)
			_, err := s.roots.Tree(h)
			return err
		},
	}
}

func listsActive(t *testing.T, s *site) {
	ids, err := s.dir.List(t.Context())
	if err != nil || !slices.IsSorted(ids) || !slices.Contains(ids, acme) || !slices.Contains(ids, globex) || slices.Contains(ids, suspended) {
		t.Errorf("List with no handle = %v, %v; want the active tenants, sorted", ids, err)
	}
}

func enabledPerTenant(t *testing.T, s *site) {
	s.Disable("pack:row", acme)
	for _, tc := range []struct {
		tenant, row string
		want        bool
	}{
		{acme, "pack:row", false}, {acme, "@acme/pack:row", false}, {acme, "pack", true},
		{globex, "pack:row", true}, {globex, "@globex/pack:row", true},
	} {
		if got := s.dir.Enabled(as(t, tc.tenant), tc.row); got != tc.want {
			t.Errorf("Enabled as %s of %q = %v, want %v", tc.tenant, tc.row, got, tc.want)
		}
		if got, err := s.dir.Switch(as(t, tc.tenant), tc.row); got != tc.want || err != nil {
			t.Errorf("Switch as %s of %q = %v, %v; want %v", tc.tenant, tc.row, got, err, tc.want)
		}
	}
	if s.dir.Enabled(t.Context(), "pack") {
		t.Error("Enabled with no handle is true")
	}
	if s.dir.Enabled(as(t, "nobody"), "pack") {
		t.Error("Enabled as a tenant that is not there is true, so a handle kept over a purge finds every row of the process")
	}
	if !s.dir.Enabled(as(t, suspended), "pack") {
		t.Error("Enabled as a suspended tenant is false: a suspension keeps the rows as they are")
	}
	s.Break()
	if _, err := s.dir.Record(as(t, globex)); err == nil {
		t.Fatal("Record succeeds after Break")
	}
	if s.dir.Enabled(as(t, acme), "pack:row") || s.dir.Enabled(as(t, acme), "@acme/pack:row") {
		t.Error("a row that the provider read as disabled is enabled once it cannot read")
	}
	if on, err := s.dir.Switch(as(t, acme), "pack"); on || err == nil {
		t.Errorf("Switch where the provider cannot read = %v, %v; want an error and no answer", on, err)
	}
	if !s.dir.Enabled(as(t, globex), "never:asked") {
		t.Error("Enabled is false where the provider cannot read: a gate takes that for a listener that is off")
	}
}

func bindings(t *testing.T, s *site) {
	want := []tenants.Binding{{Subject: "ann", Role: tenants.Approver}, {Subject: "ann", Role: tenants.Viewer}, {Subject: "bob", Role: tenants.TenantAdmin}}
	for _, i := range []int{2, 1, 0, 1} {
		if err := s.dir.PutBinding(as(t, acme), want[i]); err != nil {
			t.Fatalf("PutBinding %+v: %v", want[i], err)
		}
	}
	if got, err := s.dir.Bindings(as(t, acme)); err != nil || !slices.Equal(got, want) {
		t.Errorf("Bindings = %v, %v; want %v", got, err, want)
	}
	if got, err := s.dir.Bindings(as(t, globex)); err != nil || len(got) != 0 {
		t.Errorf("Bindings of another tenant = %v, %v; want none", got, err)
	}
	for _, tenant := range []string{globex, acme, acme} {
		if err := s.dir.DeleteBinding(as(t, tenant), want[1]); err != nil {
			t.Errorf("DeleteBinding as %s: %v", tenant, err)
		}
	}
	if got, err := s.dir.Bindings(as(t, acme)); err != nil || !slices.Equal(got, []tenants.Binding{want[0], want[2]}) {
		t.Errorf("Bindings after the delete = %v, %v", got, err)
	}
}

func platformUsers(t *testing.T, s *site) {
	before, err := s.dir.PlatformUsers(t.Context())
	if err != nil || len(before) != 0 {
		t.Fatalf("PlatformUsers = %v, %v; want none", before, err)
	}
	u := tenants.PlatformUser{Subject: "root", Role: tenants.PlatformAdmin}
	for range 2 {
		if err := s.dir.PutPlatformUser(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	for _, ctx := range []context.Context{t.Context(), as(t, globex)} {
		if got, err := s.dir.PlatformUsers(ctx); err != nil || !slices.Equal(got, []tenants.PlatformUser{u}) {
			t.Errorf("PlatformUsers = %v, %v; want %v", got, err, u)
		}
		if err := s.authz.Check(ctx, "root", tenants.ManagePlatform); err != nil {
			t.Errorf("Check of a platform permission: %v", err)
		}
	}
	refused(t, "a permission in a tenant, for a platform user", s.authz.Check(as(t, acme), "root", tenants.BindingsWrite), tenants.ErrDenied)
	refused(t, "a platform permission, for another subject", s.authz.Check(t.Context(), "ann", tenants.ManagePlatform), tenants.ErrDenied)

	other := tenants.PlatformUser{Subject: "ann", Role: tenants.PlatformAdmin}
	refused(t, "the removal of the last platform user", s.dir.DeletePlatformUser(t.Context(), u), tenants.ErrLast)
	if err := errors.Join(s.dir.DeletePlatformUser(t.Context(), other), s.dir.PutPlatformUser(t.Context(), other)); err != nil { // the first removes nobody
		t.Fatal(err)
	}
	for range 2 {
		if err := s.dir.DeletePlatformUser(as(t, globex), u); err != nil {
			t.Fatal(err)
		}
	}
	refused(t, "the check after the removal", s.authz.Check(t.Context(), "root", tenants.ManagePlatform), tenants.ErrDenied)
	for range 10 { // two who remove each other at once
		if err := errors.Join(s.dir.PutPlatformUser(t.Context(), u), s.dir.PutPlatformUser(t.Context(), other)); err != nil {
			t.Fatal(err)
		}
		var both sync.WaitGroup
		for _, who := range []tenants.PlatformUser{u, other} {
			both.Go(func() {
				if err := s.dir.DeletePlatformUser(t.Context(), who); err != nil && !errors.Is(err, tenants.ErrLast) {
					t.Errorf("DeletePlatformUser: %v", err)
				}
			})
		}
		both.Wait()
		if left, err := s.dir.PlatformUsers(t.Context()); err != nil || len(left) != 1 {
			t.Fatalf("of two who are removed at once stay %v, %v; want one", left, err)
		}
	}
}

func writers(t *testing.T, s *site) {
	ann, bob := identitiesfake.Caller(acme, "ann", true), identitiesfake.Caller(acme, "bob", true)
	ctx := as(t, acme)
	local, platform := identities.With(ctx, ann), identities.With(ctx, bob)
	b := tenants.Binding{Subject: ann.Subject(), Role: tenants.TenantAdmin}
	u := tenants.PlatformUser{Subject: bob.Subject(), Role: tenants.PlatformAdmin}
	if err := errors.Join(s.dir.PutBinding(ctx, b), s.dir.PutPlatformUser(t.Context(), u)); err != nil {
		t.Fatal(err)
	}
	other := tenants.Binding{Subject: bob.Subject(), Role: tenants.TenantAdmin}
	second := tenants.PlatformUser{Subject: ann.Subject(), Role: tenants.PlatformAdmin}
	refused(t, "a platform user grants himself a binding", s.dir.PutBinding(platform, other), tenants.ErrDenied)
	refused(t, "a platform user removes a binding", s.dir.DeleteBinding(platform, b), tenants.ErrDenied)
	refused(t, "a tenant administrator promotes herself", s.dir.PutPlatformUser(local, second), tenants.ErrDenied)
	refused(t, "a tenant administrator removes a platform user", s.dir.DeletePlatformUser(local, u), tenants.ErrDenied)
	refused(t, "a binding in another tenant", s.dir.PutBinding(identities.With(as(t, globex), ann), other), tenants.ErrDenied)
	if got, err := s.dir.Bindings(ctx); err != nil || !slices.Equal(got, []tenants.Binding{b}) {
		t.Fatalf("after refusals, bindings = %v, %v", got, err)
	}
	if got, err := s.dir.PlatformUsers(ctx); err != nil || !slices.Equal(got, []tenants.PlatformUser{u}) {
		t.Fatalf("after refusals, platform users = %v, %v", got, err)
	}
	if err := errors.Join(s.dir.PutBinding(local, other), s.dir.DeleteBinding(local, b),
		s.dir.PutPlatformUser(platform, second), s.dir.DeletePlatformUser(platform, u)); err != nil {
		t.Fatal(err)
	}
	refused(t, "a binding after revocation", s.dir.DeleteBinding(local, other), tenants.ErrDenied)
	refused(t, "a platform user after revocation", s.dir.DeletePlatformUser(platform, second), tenants.ErrDenied)
}

func checks(t *testing.T, s *site) {
	b := tenants.Binding{Subject: "ann", Role: tenants.Operator}
	refused(t, "Check with no binding", s.authz.Check(as(t, acme), "ann", tenants.ChatAsk), tenants.ErrDenied)
	if err := s.dir.PutBinding(as(t, acme), b); err != nil {
		t.Fatal(err)
	}
	for _, p := range []tenants.Permission{tenants.IncidentsView, tenants.ChatAsk} {
		if err := s.authz.Check(as(t, acme), "ann", p); err != nil {
			t.Errorf("Check of %s for an operator: %v", p, err)
		}
	}
	refused(t, "a permission that the role does not hold", s.authz.Check(as(t, acme), "ann", tenants.ApprovalsDecide), tenants.ErrDenied)
	refused(t, "a platform permission by a binding", s.authz.Check(as(t, acme), "ann", tenants.ManagePlatform), tenants.ErrDenied)
	refused(t, "another subject", s.authz.Check(as(t, acme), "bob", tenants.ChatAsk), tenants.ErrDenied)
	refused(t, "the role in another tenant", s.authz.Check(as(t, globex), "ann", tenants.ChatAsk), tenants.ErrDenied)
	refused(t, "no handle", s.authz.Check(t.Context(), "ann", tenants.ChatAsk), tenants.ErrDenied)
	for ctx, want := range map[context.Context][]tenants.Role{as(t, acme): {tenants.Operator}, as(t, globex): nil, t.Context(): nil} {
		if roles, err := s.authz.Roles(ctx, "ann"); err != nil || !slices.Equal(roles, want) {
			t.Errorf("Roles = %q, %v; want %q", roles, err, want)
		}
	}
	if err := s.dir.DeleteBinding(as(t, acme), b); err != nil {
		t.Fatal(err)
	}
	refused(t, "the check after the delete", s.authz.Check(as(t, acme), "ann", tenants.ChatAsk), tenants.ErrDenied)
}

// siteOperator: a role that somebody binds to the subject of the site operator adds nothing, and the
// same words from another verifier have what is bound to them and no more (ADR-067 decision 9).
func siteOperator(t *testing.T, s *site) {
	operator, other := identitiesfake.SiteOperator(), identitiesfake.Caller(acme, "site-operator", true)
	holds := func(who identities.Caller) (out []tenants.Permission) {
		for _, p := range []tenants.Permission{tenants.ApprovalsDecide, tenants.BindingsWrite, tenants.SecretsWrite, tenants.ManagePlatform, tenants.ManagePlugins, tenants.ReadPlatformAudit} {
			err := s.authz.Check(identities.With(as(t, acme), who), who.Subject(), p)
			if err == nil {
				out = append(out, p)
			} else if !errors.Is(err, tenants.ErrDenied) {
				t.Errorf("Check of %s = %v; want ErrDenied", p, err)
			}
		}
		return out
	}
	for _, bound := range []bool{false, true} {
		for _, who := range []identities.Caller{operator, other} {
			if !bound {
				continue
			}
			if err := s.dir.PutBinding(as(t, acme), tenants.Binding{Subject: who.Subject(), Role: tenants.TenantAdmin}); err != nil {
				t.Fatal(err)
			}
		}
		if got := holds(operator); !slices.Equal(got, []tenants.Permission{tenants.ManagePlugins}) {
			t.Errorf("bound %t, the site operator holds %q", bound, got)
		}
		if got := holds(other); slices.Contains(got, tenants.ManagePlugins) || slices.Contains(got, tenants.SecretsWrite) != bound {
			t.Errorf("bound %t, a site-operator of an issuer holds %q", bound, got)
		}
	}
	refused(t, "the site operator, for another subject", s.authz.Check(identities.With(as(t, acme), operator), "ann", tenants.ManagePlugins), tenants.ErrDenied)
}

// row mounts, from a context, a plugin that stands for the row whose entry is id.
func row(t *testing.T, from *kernel.Context, id string, p kernel.Plugin) *kernel.Fiber {
	t.Helper()
	f := from.Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(kernel.Define(p), nil)
	deftest.Active(t, f)
	return f
}

func (s *site) tree(t *testing.T, tenant string) *kernel.Context {
	t.Helper()
	c, err := s.roots.Tree(handle(t, tenant))
	if err != nil {
		t.Fatalf("Tree of %s: %v", tenant, err)
	}
	if h, ok := tenants.Scope.From(c); !ok || h != handle(t, tenant) {
		t.Fatalf("the scope of the tree of %s = %q, %v", tenant, h.Tenant(), ok)
	}
	return c
}

func audience(t *testing.T, s *site) {
	// The hook of a gate is not kernel.Scoped, since the rows of process scope are reached
	// with kernel.Unscoped (ADR-065 decision 7).
	owner := kernel.NewKey[int]("conformanceGate", 0)
	hook := kernel.NewEvent[int]("conformance/gate", kernel.OwnedBy(owner))
	var d kernel.EventDispatcher[int]
	deftest.Active(t, s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/gate-owner", Provides: []kernel.AnyKey{owner},
		Apply: func(c *kernel.Context, _ any) error { d = hook.Bind(c); return owner.Provide(c, 0) }}), nil))
	var mu sync.Mutex
	var heard []string
	under, err := s.Composition.Under("acme/pack")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []struct {
		id   string
		from *kernel.Context
	}{{"process", s.Root.Context()}, {"artifact", under}, {"@acme/each", s.tree(t, acme)}, {"@globex/each", s.tree(t, globex)}} {
		row(t, l.from, l.id, kernel.Plugin{ID: "conformance/listener", Hooks: []kernel.HookUse{hook.Use(kernel.DefaultStage)},
			Apply: func(c *kernel.Context, _ any) error {
				hook.On(c, kernel.DefaultStage, func(context.Context, int) (any, error) {
					mu.Lock()
					defer mu.Unlock()
					heard = append(heard, l.id)
					return nil, nil
				})
				return nil
			}})
	}
	for tenant, copied := range map[string]string{acme: "@acme/each", globex: "@globex/each"} {
		auds, err := s.dir.Audience(as(t, tenant))
		if err != nil {
			t.Fatal(err)
		}
		heard = nil
		for _, a := range auds {
			if _, err := d.Serial(t.Context(), a, 0); err != nil {
				t.Fatal(err)
			}
		}
		slices.Sort(heard)
		if want := []string{copied, "artifact", "process"}; !slices.Equal(heard, want) {
			t.Errorf("a dispatch for %s reached %v, want each of %v once", tenant, heard, want)
		}
	}
}

// registry mounts an owner of a Table on the site.
func (s *site) registry(t *testing.T) *tenants.Table[string] {
	t.Helper()
	return s.registryThat(t, func() {})
}

// during is a composition whose committed generation is read just when something else happens.
type during struct {
	composition.Reader
	then func()
}

func (d during) Committed(scope composition.Scope) (composition.Generation, bool) {
	d.then()
	return d.Reader.Committed(scope)
}

// registryThat is registry, whose lookups call then once they have the lease of the owner.
func (s *site) registryThat(t *testing.T, then func()) *tenants.Table[string] {
	t.Helper()
	var table *tenants.Table[string]
	key := kernel.NewKey[int]("conformanceRegistry", 0)
	deftest.Active(t, s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/registry",
		Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(composition.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			table = tenants.NewTable[string](c, key, tenants.Key.Of(c), during{composition.Key.Of(c), then})
			return nil
		}}), nil))
	return table
}

// contributes is a row that registers value under each name.
func contributes(table *tenants.Table[string], value string, names ...string) kernel.Plugin {
	return kernel.Plugin{ID: "conformance/contribution", Apply: func(c *kernel.Context, _ any) error {
		for _, n := range names {
			if err := c.Effect("conformance:"+n, func() (kernel.Disposer, error) { return table.Add(c, n, value) }); err != nil {
				return err
			}
		}
		return nil
	}}
}

// found fails the test unless name has value for the tenant.
func found(t *testing.T, table *tenants.Table[string], tenant, name, value string) {
	t.Helper()
	e, err := table.Lookup(as(t, tenant), name)
	if err != nil || e.Value != value || e.Name != name {
		t.Errorf("Lookup as %s of %q = %+v, %v; want %q", tenant, name, e, err, value)
	}
}

func values(entries []tenants.Entry[string]) (out []string) {
	for _, e := range entries {
		out = append(out, e.Value)
	}
	return out
}

func disabledLookup(t *testing.T, s *site) {
	table := s.registry(t)
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared"}},
		Unmounted: []composition.Row{{ID: "each", Scoped: true}}})
	row(t, s.Root.Context(), "shared", contributes(table, "of the process", "mail"))
	row(t, s.tree(t, acme), "@acme/each", contributes(table, "of acme", "page"))
	row(t, s.tree(t, globex), "@globex/each", contributes(table, "of globex", "page"))
	found(t, table, acme, "mail", "of the process")
	found(t, table, acme, "page", "of acme")
	s.Disable("shared", acme)
	s.Disable("each", acme)
	for _, name := range []string{"mail", "page"} {
		_, err := table.Lookup(as(t, acme), name)
		refused(t, "Lookup of "+name+", disabled for acme", err, tenants.ErrDisabled)
	}
	if got := table.All(as(t, acme)); len(got) != 0 {
		t.Errorf("All as acme = %v, want nothing", values(got))
	}
	found(t, table, globex, "mail", "of the process")
	found(t, table, globex, "page", "of globex")
	if got := values(table.All(as(t, globex))); !slices.Equal(got, []string{"of the process", "of globex"}) {
		t.Errorf("All as globex = %v", got)
	}
}

// noWord has a row that is off for the tenant, which the provider never read: Enabled says true of it
// once the provider cannot read and once it is released, which a gate needs and a lookup may not take.
// All lists the contribution all the same. Both calls are under way when it happens, each in a registry
// of its own, since that of a call that runs does not stop with the provider.
func noWord(t *testing.T, s *site, then func()) {
	lists := s.registryThat(t, sync.OnceFunc(then))
	var all []tenants.Entry[string]
	table := s.registryThat(t, sync.OnceFunc(func() { all = lists.All(as(t, acme)) }))
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared"}}})
	row(t, s.Root.Context(), "shared", contributes(lists, "of the process", "mail"))
	row(t, s.Root.Context(), "shared", contributes(table, "of the process", "mail"))
	s.Disable("shared", acme)
	if e, err := table.Lookup(as(t, acme), "mail"); err == nil || errors.Is(err, tenants.ErrDisabled) || e.Enter != nil {
		t.Errorf("Lookup = %+v, %v; want the error of the directory", e, err)
	}
	if got := values(all); !slices.Equal(got, []string{"of the process"}) {
		t.Errorf("All = %q, want the contribution that nobody could read the switch of", got)
	}
	for _, e := range all {
		if leave, ok := e.Enter(); ok {
			leave()
			t.Errorf("All gives %q to be called", e.Name)
		}
	}
}

// stop has the provider refuse from here on, while who needs it runs still.
func (s *site) stop(t *testing.T) {
	if err := s.Provider.Dispose(t.Context()); err != nil {
		t.Error(err)
	}
	for ctx := as(t, acme); ctx.Err() == nil; time.Sleep(time.Millisecond) {
		if _, err := s.dir.Record(ctx); errors.Is(err, kernel.ErrInactive) {
			return
		}
	}
}

func noFallThrough(t *testing.T, s *site) {
	table := s.registry(t)
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared"}},
		Unmounted: []composition.Row{{ID: "each", Scoped: true}, {ID: "chat", Scoped: true}}})
	row(t, s.Root.Context(), "shared", contributes(table, "of the process", "mail", "chat"))
	found(t, table, acme, "mail", "of the process")
	f := row(t, s.tree(t, acme), "@acme/each", contributes(table, "of acme", "mail"))
	found(t, table, acme, "mail", "of acme")
	away := func(tenant, name string) {
		t.Helper()
		_, err := table.Lookup(as(t, tenant), name)
		refused(t, "Lookup as "+tenant+" of "+name+", which a row of tenant scope has", err, tenants.ErrNotMounted)
	}
	away(globex, "mail") // its copy of the row has not come up
	away(acme, "chat")   // the id of the row is the name, and no copy has come up
	deftest.Dispose(t, s.Root, f)
	away(acme, "mail")
	if got := table.All(as(t, acme)); len(got) != 0 {
		t.Errorf("All as acme = %v, want nothing", values(got))
	}
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared"}}})
	found(t, table, acme, "mail", "of the process")
	found(t, table, acme, "chat", "of the process")

	// The names of a row are not known while its copy in the tree has not been ACTIVE since
	// the registry was activated, as after a restart of the process in which the copy fails.
	rows := []composition.Row{{ID: "each", Scoped: true, Registers: []string{"conformanceRegistry"}}, {ID: "other", Scoped: true, Registers: []string{"another"}},
		{ID: "off", Registers: []string{"conformanceRegistry"}}}
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared", Registers: []string{"conformanceRegistry"}}}, Unmounted: rows})
	table = s.registry(t)
	row(t, s.Root.Context(), "shared", contributes(table, "of the process", "mail", "chat"))
	away(acme, "mail")
	away(globex, "chat")
	if got := table.All(as(t, acme)); len(got) != 0 {
		t.Errorf("All as acme, whose copy has not come up = %v, want nothing", values(got))
	}
	f = row(t, s.tree(t, acme), "@acme/each", contributes(table, "of acme", "mail"))
	mounted := func(state kernel.State) {
		s.Composition.Mount(composition.ScopeProcess, []composition.Row{{ID: "@acme/each", State: state}})
	}
	mounted(kernel.Failed)
	away(acme, "chat")
	mounted(kernel.Active)
	found(t, table, acme, "chat", "of the process")
	found(t, table, acme, "mail", "of acme")
	away(globex, "chat")
	deftest.Dispose(t, s.Root, f)
	mounted(kernel.Failed)
	away(acme, "mail")
	found(t, table, acme, "chat", "of the process") // the names of the copy are known now
	s.Disable("each", globex)
	found(t, table, globex, "chat", "of the process")
	unheard(t, s)
}

// unheard is the rest of noFallThrough: a row whose copy was ACTIVE holds every name still
// where that says nothing of what the row registers now.
func unheard(t *testing.T, s *site) {
	table := s.registry(t)
	row(t, s.Root.Context(), "shared", contributes(table, "of the process", "mail", "page"))
	own := composition.Row{ID: "own", Plugin: "acme/a", Scoped: true, Hooks: []string{}, Registers: []string{"conformanceRegistry"}}
	commit := func(own composition.Row) {
		s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared"}}, Unmounted: []composition.Row{own}})
	}
	revision := "" // that the copy was mounted from
	mounted := func(plugin string, state kernel.State) {
		s.Composition.Mount(composition.ScopeProcess, []composition.Row{{ID: "@acme/own", Plugin: plugin, State: state, Revision: revision}})
	}
	away := func(name, when string) {
		t.Helper()
		_, err := table.Lookup(as(t, acme), name)
		refused(t, "Lookup of "+name+", where the row of the tenant "+when, err, tenants.ErrNotMounted)
	}
	commit(own)
	later := kernel.NewKey[int]("conformanceLater", 0)
	f := row(t, s.tree(t, acme), "@acme/own", kernel.Plugin{ID: "conformance/later", Apply: func(c *kernel.Context, _ any) error {
		c.When([]kernel.Dep{kernel.Need(later)}, func(w *kernel.Context) error {
			return contributes(table, "of acme", "chat", "page").Apply(w, nil)
		})
		return nil
	}})
	mounted("acme/a", kernel.Active)
	away("mail", "is ACTIVE and waits in a When")
	deftest.Active(t, s.Root.Plugin(kernel.Define(kernel.Plugin{ID: "conformance/later-owner", Provides: []kernel.AnyKey{later},
		Apply: func(c *kernel.Context, _ any) error { return later.Provide(c, 0) }}), nil))
	if err := s.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	found(t, table, acme, "chat", "of acme")
	found(t, table, acme, "mail", "of the process")

	own.Revision = "2" // committed while the tree holds the copy of the config before
	commit(own)
	mounted("acme/a", kernel.Active)
	found(t, table, acme, "chat", "of acme")
	away("mail", "has another config, and the copy is of the one before")
	deftest.Dispose(t, s.Root, f)
	revision = "2"
	mounted("acme/a", kernel.Failed)
	away("mail", "has another config, whose copy FAILED")
	own.Revision = ""
	commit(own)
	found(t, table, acme, "mail", "of the process") // the names of the copy are known still
	own.Plugin = "acme/b"
	commit(own)
	mounted("acme/a", kernel.Active)
	away("mail", "has another plugin, and the copy is of the one before")
	mounted("acme/b", kernel.Failed)
	away("mail", "has another plugin, whose copy FAILED")

	// A row that admission detached, which no tree mounts.
	own = composition.Row{ID: "own", Plugin: "acme/a", Denied: true}
	commit(own)
	away("page", "is denied, had the name and has no manifest that reads")
	own.ID = "lost"
	commit(own)
	away("mail", "is denied and has no manifest that reads")
	own.Hooks = []string{}
	commit(own)
	found(t, table, acme, "mail", "of the process") // of process scope, as its manifest says
	own.Scoped, own.Registers = true, []string{"conformanceRegistry"}
	commit(own)
	away("mail", "is denied")
}

func notMounted(t *testing.T, s *site) {
	table := s.registry(t)
	s.Composition.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "shared"}},
		Unmounted: []composition.Row{{ID: "page", Scoped: true}, {ID: "off"}}})
	f := row(t, s.Root.Context(), "shared", contributes(table, "of the process", "mail"))
	deftest.Dispose(t, s.Root, f)
	for name, want := range map[string]error{"page": tenants.ErrNotMounted, "off": tenants.ErrNotMounted, "mail": tenants.ErrNotMounted, "nothing": tenants.ErrUnknown} {
		_, err := table.Lookup(as(t, acme), name)
		refused(t, "Lookup of "+name, err, want)
	}
	s.Disable("page", acme)
	_, err := table.Lookup(as(t, acme), "page")
	refused(t, "Lookup of a row that is away and disabled", err, tenants.ErrDisabled)
	_, err = table.Lookup(t.Context(), "mail")
	refused(t, "Lookup with no handle", err, tenants.ErrNoTenant)
}

func unknownRole(t *testing.T, s *site) {
	for _, b := range []tenants.Binding{{Subject: "ann", Role: "owner"}, {Subject: "ann"}, {Role: tenants.Viewer}, {Subject: "ann", Role: tenants.PlatformAdmin}} {
		refused(t, "PutBinding of an invalid binding", s.dir.PutBinding(as(t, acme), b), tenants.ErrBinding)
	}
	for _, u := range []tenants.PlatformUser{{Subject: "ann", Role: "owner"}, {Subject: "ann", Role: tenants.TenantAdmin}, {Role: tenants.PlatformAdmin}} {
		refused(t, "PutPlatformUser of an invalid user", s.dir.PutPlatformUser(t.Context(), u), tenants.ErrBinding)
	}
	for _, p := range []tenants.Permission{tenants.IncidentsView, tenants.ManagePlatform, "incidents.delete", ""} {
		refused(t, "Check for a subject with no known role", s.authz.Check(as(t, acme), "ann", p), tenants.ErrDenied)
	}
	if err := s.dir.PutBinding(as(t, acme), tenants.Binding{Subject: "ann", Role: tenants.TenantAdmin}); err != nil {
		t.Fatal(err)
	}
	refused(t, "Check of an unknown permission", s.authz.Check(as(t, acme), "ann", "incidents.delete"), tenants.ErrDenied)
}

func foreignFiling(t *testing.T, s *site) {
	h := handle(t, acme)
	_, err := tenants.Scope.With(s.c, h)
	refused(t, "a scope written by a consumer", err, kernel.ErrScope)
	_, err = tenants.Scope.Audience(s.c, func(tenants.Handle) bool { return true })
	refused(t, "an audience of the trees built by a consumer", err, kernel.ErrScope)
	_, err = tenants.AudienceFor(s.c, s.Composition, h)
	refused(t, "AudienceFor of a consumer", err, kernel.ErrScope)
	table := s.registry(t)
	_, err = table.Add(s.tree(t, acme), "mail", "of a consumer")
	refused(t, "a contribution filed from the context of a tree", err, kernel.ErrScope)
	row(t, s.Root.Context(), "@acme/each", contributes(table, "of the process", "mail"))
	if got := table.Inventory(); !slices.Equal(got, []tenants.Registration{{Row: "each", Name: "mail"}}) {
		t.Errorf("a row outside every tree is filed as %+v, want under no tenant", got)
	}
}

func afterRelease(t *testing.T, s *site) {
	s.Disable("pack:row", acme)
	if s.dir.Enabled(as(t, acme), "pack:row") {
		t.Fatal("a row that was disabled is enabled")
	}
	deftest.Dispose(t, s.Root, s.Provider)
	for name, call := range ofTenant(s) {
		refused(t, name+" after release", call(as(t, acme)), kernel.ErrInactive)
	}
	_, err := s.dir.List(t.Context())
	refused(t, "List after release", err, kernel.ErrInactive)
	refused(t, "PutPlatformUser after release", s.dir.PutPlatformUser(t.Context(), tenants.PlatformUser{Subject: "root", Role: tenants.PlatformAdmin}), kernel.ErrInactive)
	refused(t, "DeletePlatformUser after release", s.dir.DeletePlatformUser(t.Context(), tenants.PlatformUser{Subject: "root", Role: tenants.PlatformAdmin}), kernel.ErrInactive)
	_, err = s.dir.PlatformUsers(t.Context())
	refused(t, "PlatformUsers after release", err, kernel.ErrInactive)
	refused(t, "Check after release", s.authz.Check(as(t, acme), "ann", tenants.ChatAsk), kernel.ErrInactive)
	_, err = s.authz.Roles(as(t, acme), "ann")
	refused(t, "Roles after release", err, kernel.ErrInactive)
	if !s.dir.Enabled(as(t, acme), "row") {
		t.Error("Enabled after release is false: a gate takes that for a listener that is off")
	}
	if s.dir.Enabled(as(t, acme), "pack:row") || s.dir.Enabled(t.Context(), "row") {
		t.Error("after release a row that was read as disabled is enabled, or one with no handle")
	}
	refused(t, "a read of tenants after release", deftest.ReadError(func() { _ = tenants.Key.Of(s.c) }), kernel.ErrInactive)
	refused(t, "a read of tenantRoots after release", deftest.ReadError(func() { _ = tenants.RootsKey.Of(s.c) }), kernel.ErrInactive)
	refused(t, "a read of authz after release", deftest.ReadError(func() { _ = tenants.AuthzKey.Of(s.c) }), kernel.ErrInactive)
}

func directoryShape(t *testing.T, s *site) {
	if doors := slices.Concat(deftest.SideDoors[tenants.Tenants](s.dir), deftest.SideDoors[tenants.Authz](s.authz), deftest.SideDoors[tenants.Roots](s.roots)); len(doors) > 0 {
		t.Errorf("the provided values have methods outside their interfaces: %v", doors)
	}
	// The holder of the context of a tree writes the scope of any tenant, so the binding of
	// tenantRoots names who gets it, and tenants, which any plugin injects, does not serve it.
	for k, only := range map[kernel.AnyKey]bool{tenants.Key: false, tenants.AuthzKey: false, tenants.Bound: false, tenants.RootsKey: true} {
		if pb, cb, ok := kernel.KeyClasses(k); !ok || !pb || cb != only {
			t.Errorf("KeyClasses(%s) = provider-bound %v, consumer-bound %v, %v; want true, %v, true", k.Name(), pb, cb, ok, only)
		}
	}
	if typ, ok := kernel.InterceptType(tenants.Key); !ok || typ != reflect.TypeFor[tenants.RowConfig]() {
		t.Errorf("InterceptType(tenants) = %v, %v", typ, ok)
	}
}
