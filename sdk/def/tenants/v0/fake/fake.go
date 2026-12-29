// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the tenants definition: tenantMint, tenants and
// authz over fixed tenants (default, acme and globex, all active), which a test adds to with
// Put. A test mints handles with As, through the internal constructor closed to packages
// outside sdk/def/tenants/v0 (ADR-064 decision 7), and says with Disable, Config, Bind and BindGroup
// what a tenant has. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/internal"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds the tenants. It outlives the activation of its plugin, so a provider mounted
// again from the same plugin value finds what the one before left.
type Fake struct {
	calllog.Log

	mu       sync.Mutex
	tenants  map[string]*tenant
	users    map[tenants.PlatformUser]bool
	disabled map[rowOf]bool
	config   map[rowOf]string // JSON
	broken   bool
}

type tenant struct {
	record   tenants.Record
	limits   tenants.Limits
	bindings map[tenants.Binding]bool
	groups   map[tenants.Binding]bool // the subject is <issuer>#<group>
}

// rowOf is a row for one tenant.
type rowOf struct{ row, tenant string }

// Call is one recorded call of tenants or authz, with the tenant of its handle, "" for none.
type Call = calllog.Call

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin. No loader mounts an artifact's row in a test, so the
// audience of those rows matches nothing; NewWithComposition reads it from composition.
func New() (*Fake, kernel.Plugin) { return provider(kernel.Plugin{}) }

// NewFor is New for a root with p, which provides keys of the definition itself: the fake leaves
// those out, so p gets the mint from it.
func NewFor(p kernel.Plugin) (*Fake, kernel.Plugin) { return provider(p) }

// NewDirectory is New without tenantMint, for a root in which another plugin mints, as
// aiops/tenant-handle does beside the directory of a server. It holds a tenant of each of ids
// as well.
func NewDirectory(ids ...string) (*Fake, kernel.Plugin) { return directoryOf(ids) }

// NewDirectoryWithComposition is NewDirectory as NewWithComposition is New.
func NewDirectoryWithComposition(ids ...string) (*Fake, kernel.Plugin) {
	return directoryOf(ids, kernel.Need(composition.Key))
}

func directoryOf(ids []string, comp ...kernel.Dep) (*Fake, kernel.Plugin) {
	f, p := provider(kernel.Plugin{Provides: []kernel.AnyKey{tenants.MintKey}}, comp...)
	f.standard(ids...)
	return f, p
}

// NewWithComposition is New for a root that has a provider of composition, whose audience of
// the rows under an installed artifact Tenants.Audience returns, as a real provider does. Another
// plugin of the root provides the keys of the definition in has, as for NewFor.
func NewWithComposition(has ...kernel.AnyKey) (*Fake, kernel.Plugin) {
	return provider(kernel.Plugin{Provides: has}, kernel.Need(composition.Key))
}

func provider(beside kernel.Plugin, comp ...kernel.Dep) (*Fake, kernel.Plugin) {
	f := &Fake{tenants: map[string]*tenant{}, users: map[tenants.PlatformUser]bool{}, disabled: map[rowOf]bool{}, config: map[rowOf]string{}}
	f.standard("default", "acme", "globex")
	theirs := func(k kernel.AnyKey) bool {
		return slices.ContainsFunc(beside.Provides, func(o kernel.AnyKey) bool { return o.Name() == k.Name() && o.Major() == k.Major() })
	}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/tenants-fake",
		Inject:   comp,
		Provides: slices.DeleteFunc([]kernel.AnyKey{tenants.MintKey, tenants.Key, tenants.AuthzKey, tenants.RootsKey}, theirs),
		Apply: func(c *kernel.Context, _ any) error {
			v := view{f: f, act: c}
			if len(comp) > 0 {
				v.comp = composition.Key.Of(c)
			}
			var errs []error
			for _, p := range []struct {
				key     kernel.AnyKey
				provide func() error
			}{{tenants.MintKey, func() error { return tenants.ProvideMint(c) }}, {tenants.Key, func() error { return tenants.Key.Provide(c, directory{v}) }},
				{tenants.RootsKey, func() error { return tenants.RootsKey.Provide(c, roots{v}) }}, {tenants.AuthzKey, func() error { return tenants.AuthzKey.Provide(c, authz{v}) }}} {
				if !theirs(p.key) {
					errs = append(errs, p.provide())
				}
			}
			return errors.Join(errs...)
		},
	})
}

// Inventory returns nothing: the fake registers nothing.
func (*Fake) Inventory() []string { return nil }

// As returns ctx carrying the handle of id. It is the only way a test mints a handle.
func As(ctx context.Context, id string) context.Context {
	return tenants.With(ctx, internal.New(id))
}

// standard puts an active tenant of each of ids, with the same record but for its id.
func (f *Fake) standard(ids ...string) {
	for _, id := range ids {
		f.Put(tenants.Record{ID: id, Plan: "standard", Status: tenants.StatusActive, Cohort: "stable", Pool: "shared", Cell: "default"},
			tenants.Limits{Version: 1})
	}
}

// Put adds the tenant of r, or replaces its record and its limits.
func (f *Fake) Put(r tenants.Record, l tenants.Limits) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l.JobRates, l.ModelBudget = maps.Clone(l.JobRates), maps.Clone(l.ModelBudget)
	l.Ingest, l.RunBudgets = maps.Clone(l.Ingest), maps.Clone(l.RunBudgets)
	if t := f.tenants[r.ID]; t != nil {
		t.record, t.limits = r, l
		return
	}
	f.tenants[r.ID] = &tenant{record: r, limits: l, bindings: map[tenants.Binding]bool{}, groups: map[tenants.Binding]bool{}}
}

// Bind gives subject the role in the tenant, which exists. It panics otherwise, and for a
// binding that no provider stores.
func (f *Fake) Bind(id, subject string, role tenants.Role) {
	f.give(id, tenants.Binding{Subject: subject, Role: role}, func(t *tenant) map[tenants.Binding]bool { return t.bindings })
}

// BindGroup is Bind for whoever is in group, "<issuer>#<name>", by the token of the request alone.
func (f *Fake) BindGroup(id, group string, role tenants.Role) {
	f.give(id, tenants.Binding{Subject: group, Role: role}, func(t *tenant) map[tenants.Binding]bool { return t.groups })
}

func (f *Fake) give(id string, b tenants.Binding, in func(*tenant) map[tenants.Binding]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tenants[id] == nil {
		panic(fmt.Errorf("tenants fake: %w: %q", tenants.ErrNotFound, id))
	}
	if err := b.Validate(); err != nil {
		panic(err)
	}
	in(f.tenants[id])[b] = true
}

// Disable makes row not enabled for the tenant. The row is its composed id, and "" is the row
// that a test mounts with no loader.
func (f *Fake) Disable(row, tenant string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disabled[rowOf{row, tenant}] = true
}

// Break makes every read of a tenant fail from now on, as with a store that does not answer.
func (f *Fake) Break() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broken = true
}

// Config sets the tenant-writable fields that the tenant has on row, a JSON object, in place
// of those before. The row is as in Disable. It panics for a text that is no JSON object.
func (f *Fake) Config(row, tenant, fields string) {
	if _, err := parse(fields); err != nil {
		panic(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.config[rowOf{row, tenant}] = fields
}

// Calls returns every call of tenants and authz so far, in order.
func (f *Fake) Calls() []Call { return f.Log.TenantCalls() }

// TenantCalls returns the Calls but those that need no handle and had none: the list of the
// tenants, and what is of the platform.
func (f *Fake) TenantCalls() []Call {
	return slices.DeleteFunc(f.Calls(), func(c Call) bool { return c.Tenant == "" && platform[c.Method] })
}

const checkPlatform = "Check of the platform"

var platform = map[string]bool{"List": true, "PlatformUsers": true, "PutPlatformUser": true, "DeletePlatformUser": true, checkPlatform: true}

// parse reads a JSON object as a config tree, which keeps integers and floats apart.
func parse(fields string) (map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(fields))
	d.UseNumber()
	var tree map[string]any
	if err := d.Decode(&tree); err != nil || tree == nil || d.More() {
		return nil, fmt.Errorf("tenants fake: the fields %s are not one JSON object: %v", fields, err)
	}
	return numbers(tree).(map[string]any), nil
}

func numbers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = numbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = numbers(e)
		}
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	}
	return v
}

// view is what one activation of the plugin provides.
type view struct {
	f    *Fake
	act  *kernel.Context
	comp composition.Reader // nil for none
}

// enter takes the lease of a call, records it and holds the lock until leave.
func (v view) enter(ctx context.Context, method string) (h tenants.Handle, leave func(), err error) {
	done, ok := v.act.Enter()
	if !ok {
		return h, nil, kernel.ErrInactive
	}
	h, _ = tenants.FromContext(ctx)
	v.f.Add(ctx, method)
	v.f.mu.Lock()
	return h, func() { v.f.mu.Unlock(); done() }, nil
}

// of returns the tenant of h, with the lock held.
func (v view) of(h tenants.Handle) (*tenant, error) {
	if h.Tenant() == "" {
		return nil, tenants.ErrNoTenant
	}
	if v.f.broken {
		return nil, errors.New("tenants fake: the store does not answer")
	}
	t := v.f.tenants[h.Tenant()]
	if t == nil {
		return nil, fmt.Errorf("%w: %q", tenants.ErrNotFound, h.Tenant())
	}
	return t, nil
}

type directory struct{ view }

func (d directory) Record(ctx context.Context) (tenants.Record, error) {
	h, leave, err := d.enter(ctx, "Record")
	if err != nil {
		return tenants.Record{}, err
	}
	defer leave()
	t, err := d.of(h)
	if err != nil {
		return tenants.Record{}, err
	}
	return t.record, nil
}

func (d directory) Limits(ctx context.Context) (tenants.Limits, error) {
	h, leave, err := d.enter(ctx, "Limits")
	if err != nil {
		return tenants.Limits{}, err
	}
	defer leave()
	t, err := d.of(h)
	if err != nil {
		return tenants.Limits{}, err
	}
	l := t.limits
	l.JobRates, l.ModelBudget = maps.Clone(l.JobRates), maps.Clone(l.ModelBudget)
	l.Ingest, l.RunBudgets = maps.Clone(l.Ingest), maps.Clone(l.RunBudgets)
	return l, nil
}

func (d directory) List(ctx context.Context) ([]string, error) {
	_, leave, err := d.enter(ctx, "List")
	if err != nil {
		return nil, err
	}
	defer leave()
	var ids []string
	for _, id := range slices.Sorted(maps.Keys(d.f.tenants)) {
		if d.f.tenants[id].record.Status == tenants.StatusActive {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (d directory) Enabled(ctx context.Context, row string) bool {
	h, leave, err := d.enter(ctx, "Enabled")
	if err != nil { // released: it says what it holds
		h, _ = tenants.FromContext(ctx)
		d.f.mu.Lock()
		leave = d.f.mu.Unlock
	}
	defer leave()
	_, err = d.of(h)
	return !errors.Is(err, tenants.ErrNoTenant) && !errors.Is(err, tenants.ErrNotFound) && !d.f.disabled[rowOf{tenants.RowID(row), h.Tenant()}]
}

func (d directory) Switch(ctx context.Context, row string) (bool, error) {
	h, leave, err := d.enter(ctx, "Switch")
	if err != nil {
		return false, err
	}
	defer leave()
	_, err = d.of(h)
	return err == nil && !d.f.disabled[rowOf{tenants.RowID(row), h.Tenant()}], err
}

func (d directory) Overlay(ctx context.Context, row string) (map[string]any, error) {
	h, leave, err := d.enter(ctx, "Overlay")
	if err != nil {
		return nil, err
	}
	defer leave()
	if _, err := d.of(h); err != nil {
		return nil, err
	}
	fields, ok := d.f.config[rowOf{tenants.RowID(row), h.Tenant()}]
	if !ok {
		return nil, nil
	}
	return parse(fields)
}

func (d directory) Audience(ctx context.Context) ([]kernel.Audience, error) {
	h, leave, err := d.enter(ctx, "Audience")
	if err != nil {
		return nil, err
	}
	defer leave()
	if _, err := d.of(h); err != nil {
		return nil, err
	}
	comp := d.comp
	if comp == nil {
		none, err := tenants.Scope.Audience(d.act, func(tenants.Handle) bool { return false })
		if err != nil {
			return nil, err
		}
		comp = noArtifacts{audience: none}
	}
	return tenants.AudienceFor(d.act, comp, h)
}

// noArtifacts is the composition of a root that has none: AudienceFor reads Artifacts alone.
type noArtifacts struct {
	composition.Reader
	audience kernel.Audience
}

func (n noArtifacts) Artifacts() kernel.Audience { return n.audience }

type roots struct{ view }

func (d roots) Tree(h tenants.Handle) (*kernel.Context, error) {
	_, leave, err := d.enter(tenants.With(context.Background(), h), "Tree")
	if err != nil {
		return nil, err
	}
	defer leave()
	if _, err := d.of(h); err != nil {
		return nil, err
	}
	return tenants.Scope.With(d.act, h)
}

func (d directory) PutBinding(ctx context.Context, b tenants.Binding) error {
	return d.bind(ctx, "PutBinding", func(t *tenant) error {
		if err := d.checkWrite(ctx, tenants.BindingsWrite); err != nil {
			return err
		}
		if err := b.Validate(); err != nil {
			return err
		}
		t.bindings[b] = true
		return nil
	})
}

func (d directory) DeleteBinding(ctx context.Context, b tenants.Binding) error {
	return d.bind(ctx, "DeleteBinding", func(t *tenant) error {
		if err := d.checkWrite(ctx, tenants.BindingsWrite); err != nil {
			return err
		}
		delete(t.bindings, b)
		return nil
	})
}

func (d directory) bind(ctx context.Context, method string, write func(*tenant) error) error {
	h, leave, err := d.enter(ctx, method)
	if err != nil {
		return err
	}
	defer leave()
	t, err := d.of(h)
	if err != nil {
		return err
	}
	return write(t)
}

func (d directory) Bindings(ctx context.Context) (out []tenants.Binding, err error) {
	err = d.bind(ctx, "Bindings", func(t *tenant) error {
		out = slices.SortedFunc(maps.Keys(t.bindings), func(a, b tenants.Binding) int {
			return cmp.Or(cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Role, b.Role))
		})
		return nil
	})
	return out, err
}

func (d directory) PutPlatformUser(ctx context.Context, u tenants.PlatformUser) error {
	_, leave, err := d.enter(ctx, "PutPlatformUser")
	if err != nil {
		return err
	}
	defer leave()
	if err := d.checkWrite(ctx, tenants.ManagePlatform); err != nil {
		return err
	}
	if err := u.Validate(); err != nil {
		return err
	}
	d.f.users[u] = true
	return nil
}

func (d directory) DeletePlatformUser(ctx context.Context, u tenants.PlatformUser) error {
	_, leave, err := d.enter(ctx, "DeletePlatformUser")
	if err != nil {
		return err
	}
	defer leave()
	if err := d.checkWrite(ctx, tenants.ManagePlatform); err != nil {
		return err
	}
	if d.f.users[u] && len(d.f.users) == 1 {
		return tenants.ErrLast
	}
	delete(d.f.users, u)
	return nil
}

func (d directory) PlatformUsers(ctx context.Context) ([]tenants.PlatformUser, error) {
	_, leave, err := d.enter(ctx, "PlatformUsers")
	if err != nil {
		return nil, err
	}
	defer leave()
	return slices.SortedFunc(maps.Keys(d.f.users), func(a, b tenants.PlatformUser) int {
		return cmp.Or(cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Role, b.Role))
	}), nil
}

type authz struct{ view }

func (a authz) Roles(ctx context.Context, subject string) ([]tenants.Role, error) {
	h, leave, err := a.enter(ctx, "Roles")
	if err != nil {
		return nil, err
	}
	defer leave()
	if _, err := a.of(h); a.f.broken && h.Tenant() != "" {
		return nil, err
	}
	return a.roles(ctx, subject), nil
}

// roles are those that are bound to subject in the tenant of ctx, and those of its groups where the caller in
// ctx is the subject. The lock is held.
func (v view) roles(ctx context.Context, subject string) (out []tenants.Role) {
	h, _ := tenants.FromContext(ctx)
	who, _ := identities.FromContext(ctx)
	t, is := v.f.tenants[h.Tenant()], who.Subject() == subject
	if t == nil || is && identities.IsSiteOperator(who) {
		return nil
	}
	for b := range t.bindings {
		if b.Subject == subject {
			out = append(out, b.Role)
		}
	}
	issuer, _, _ := strings.Cut(subject, "#")
	for g := range t.groups {
		if name, ok := strings.CutPrefix(g.Subject, issuer+"#"); ok && is && who.Tenant() == h.Tenant() && slices.Contains(who.Groups(), name) {
			out = append(out, g.Role)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (d directory) checkWrite(ctx context.Context, p tenants.Permission) error {
	if who, ok := identities.FromContext(ctx); ok {
		return d.check(ctx, who.Subject(), p)
	}
	return nil
}

func (a authz) Check(ctx context.Context, subject string, p tenants.Permission) error {
	method := "Check"
	if p.Platform() {
		method = checkPlatform
	}
	_, leave, err := a.enter(ctx, method)
	if err != nil {
		return err
	}
	defer leave()
	return a.check(ctx, subject, p)
}

// check reads the roles with the lock held, also during a write.
func (a view) check(ctx context.Context, subject string, p tenants.Permission) error {
	if who, _ := identities.FromContext(ctx); identities.IsSiteOperator(who) && who.Subject() == subject {
		if p == tenants.ManagePlugins {
			return nil
		}
		return fmt.Errorf("%w: %s", tenants.ErrDenied, p)
	}
	if a.f.broken {
		return errors.New("tenants fake: the store does not answer")
	}
	if p.Platform() {
		for u := range a.f.users {
			if u.Subject == subject && u.Role.Allows(p) {
				return nil
			}
		}
	} else if slices.ContainsFunc(a.roles(ctx, subject), func(r tenants.Role) bool { return r.Allows(p) }) {
		return nil
	}
	return fmt.Errorf("%w: %s", tenants.ErrDenied, p)
}
