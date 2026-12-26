// SPDX-License-Identifier: Apache-2.0

package tenants

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The refusals of a Table.
var (
	// ErrName reports an empty name, or one that the same tree, or the process, holds.
	ErrName = errors.New("tenants: the name of a contribution is empty or taken")
	// ErrUnknown reports a name that no row of the composition is known to register.
	ErrUnknown = errors.New("tenants: no such contribution")
	// ErrDisabled reports a contribution of a row that is not enabled for the tenant.
	ErrDisabled = errors.New("tenants: the row is disabled for the tenant")
	// ErrNotMounted reports a row that is composed and has no contribution now: its copy in
	// the tenant's tree is not ACTIVE, or the row itself is not.
	ErrNotMounted = errors.New("tenants: the row is not mounted")
)

// Table is the lookup that every registry shares (07-c4-plugin-sdk.md section 4.1): it files
// each contribution under the scope of the fiber that registers it, the process or one
// tenant, and finds it for the tenant of a call. The provider of a registry makes one at each
// activation. Once that activation is released, a method returns kernel.ErrInactive or
// nothing.
type Table[T any] struct {
	owner   *kernel.Context
	key     string // of the registry
	tenants Tenants
	comp    composition.Reader

	mu   sync.Mutex
	regs map[slot]*registration[T]
	// rows holds, by name, the rows that have registered it, true for one in a tree: what
	// tells a row that is away from a name that nobody has.
	//
	// ponytail: it keeps a name for the life of the activation. Drop the rows that left the
	// composition when a plugin registers names without end.
	rows map[string]map[string]bool
	// heard holds the copies, by their entry and what the row runs, that have been ACTIVE with
	// a contribution here: what such a copy registers is in rows.
	heard map[string]bool
}

type slot struct{ tenant, name string } // tenant is "" for the process

type registration[T any] struct {
	Registration
	c     *kernel.Context
	value T
}

// Registration says where a contribution is filed: Tenant is "" for one of process scope, and
// Row is the composed id of its row, "" where no loader mounted it.
type Registration struct{ Tenant, Row, Name string }

// Entry is a contribution that a lookup found. Enter takes the lease on the fiber of the
// contribution that the dispatcher holds around each call of Value (kernel.Context.Enter): ok
// is false once that fiber is unloading.
type Entry[T any] struct {
	Row, Name string
	Value     T
	Enter     func() (leave func(), ok bool)
	Std       context.Context // of its fiber (guard.While)
}

func (r *registration[T]) entry() Entry[T] {
	return Entry[T]{Row: r.Row, Name: r.Name, Value: r.value, Enter: r.c.Enter, Std: r.c.Std()}
}

// NewTable returns an empty table of the activation owner, which provides registry.
func NewTable[T any](owner *kernel.Context, registry kernel.AnyKey, t Tenants, r composition.Reader) *Table[T] {
	return &Table[T]{owner: owner, key: registry.Name(), tenants: t, comp: r,
		regs: map[slot]*registration[T]{}, rows: map[string]map[string]bool{}, heard: map[string]bool{}}
}

// Add files v under name for the row of c, the context of the contribution, and returns what
// takes it out again: a registry calls it inside c.Effect. The tenant is the one of the tree
// that c is in, which the provider of Key alone writes, and never one that the caller names.
func (t *Table[T]) Add(c *kernel.Context, name string, v T) (kernel.Disposer, error) {
	leave, ok := t.owner.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if name == "" {
		return nil, ErrName
	}
	h, scoped := Scope.From(c)
	if scoped {
		// Who may write the scope from c is the provider of Key, whose context Roots returns,
		// and no row of the tree.
		if _, err := Scope.With(c, h); err == nil {
			return nil, fmt.Errorf("tenants: %q is registered from the context of a tree and not from a row in it: %w", name, kernel.ErrScope)
		}
	}
	entry, _ := composition.RowOf(c)
	r := &registration[T]{Registration: Registration{Tenant: h.Tenant(), Row: RowID(entry), Name: name}, c: c, value: v}
	at := slot{r.Tenant, name}
	t.mu.Lock()
	defer t.mu.Unlock()
	if held := t.regs[at]; held != nil {
		return nil, fmt.Errorf("%w: %q is of row %q", ErrName, name, held.Row)
	}
	t.regs[at] = r
	if r.Row != "" {
		if t.rows[name] == nil {
			t.rows[name] = map[string]bool{}
		}
		t.rows[name][r.Row] = scoped
	}
	return func(context.Context) error {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.regs[at] == r {
			delete(t.regs, at)
		}
		return nil
	}, nil
}

// Lookup returns the contribution that name has for the tenant of ctx: the one in the
// tenant's tree, or else the one of process scope. A row of tenant scope that has registered
// name in any tree, or whose id is name, holds the name in every tree: where its copy is
// away the answer is ErrNotMounted, or ErrDisabled, and never the contribution of process
// scope. Which names a row holds is not known before its copy in the tenant's tree has been
// ACTIVE with a contribution here once since the owner's activation, under the plugin and the
// config that the row has now. So until then a row that contributes to the registry
// (composition.Row.Registers) and is enabled for the tenant may hold any: a name that the tree
// has not is ErrNotMounted. So may a row that admission detached and that no manifest
// describes. The other errors are ErrUnknown, for a ctx with no handle ErrNoTenant, and that of a
// directory which cannot say whether the row is enabled, kernel.ErrInactive once it has stopped.
//
// A copy that registers one name in Apply and another in a When that still waits is known by
// the first alone: the kernel tells no one of a fiber that waits, so until the When has run
// once the second falls through.
func (t *Table[T]) Lookup(ctx context.Context, name string) (Entry[T], error) {
	leave, ok := t.owner.Enter()
	if !ok {
		return Entry[T]{}, kernel.ErrInactive
	}
	defer leave()
	h, _ := FromContext(ctx)
	if h.Tenant() == "" {
		return Entry[T]{}, ErrNoTenant
	}
	e, err := t.find(ctx, h, name, t.composed())
	if err != nil {
		return Entry[T]{}, err
	}
	return e, nil
}

// LookupProcess returns the contribution of process scope under name, for a call with no
// tenant that the definition of the registry admits: it reaches no tenant's tree, and no
// tenant's switch applies to it. A registry whose calls are all of a tenant has no use for it,
// and none calls it for a ctx that carries a handle. The error is ErrUnknown for a name that
// no row of process scope has registered now.
func (t *Table[T]) LookupProcess(name string) (Entry[T], error) {
	leave, ok := t.owner.Enter()
	if !ok {
		return Entry[T]{}, kernel.ErrInactive
	}
	defer leave()
	t.mu.Lock()
	r := t.regs[slot{"", name}]
	t.mu.Unlock()
	if r == nil {
		return Entry[T]{}, fmt.Errorf("%w: %q, in the process", ErrUnknown, name)
	}
	return r.entry(), nil
}

// composed returns the rows of the committed generation by id, and nil before the first commit.
//
// ponytail: each lookup copies the generation. Have composition answer for one row when a
// profile of hundreds of rows shows it in a dispatch.
func (t *Table[T]) composed() map[string]composition.Row {
	g, ok := t.comp.Committed(composition.ScopeProcess)
	if !ok {
		return nil
	}
	rows := map[string]composition.Row{}
	for _, r := range slices.Concat(g.Rows, g.Unmounted) {
		rows[r.ID] = r
	}
	return rows
}

// unread reports a row that admission detached and of which nothing says what it is: it may be
// of tenant scope and contribute to any registry.
func unread(r composition.Row) bool { return r.Denied && r.Hooks == nil }

// unheard returns the first row that may hold any name for the tenant, as it contributes to the
// registry and its copy has not been heard yet, or "".
//
// ponytail: while there is one, each lookup asks the kernel for the state of every row. Have
// composition answer for one row when that shows in a dispatch.
func (t *Table[T]) unheard(ctx context.Context, h Handle, composed map[string]composition.Row) string {
	var mounted []composition.Row
	for _, id := range slices.Sorted(maps.Keys(composed)) {
		r, entry := composed[id], "@"+h.Tenant()+"/"+id
		if !unread(r) && !(r.Scoped && slices.Contains(r.Registers, t.key)) || t.hears(h, r, false) || !t.tenants.Enabled(ctx, id) {
			continue
		}
		if mounted == nil {
			mounted = t.comp.Mounted(composition.ScopeProcess)
		}
		if !t.hears(h, r, slices.ContainsFunc(mounted, func(m composition.Row) bool {
			return m.ID == entry && m.Plugin == r.Plugin && m.Revision == r.Revision && m.State == kernel.Active
		})) {
			return id
		}
	}
	return ""
}

// hears reports whether the copy of r in the tree of h has been heard under what r runs now,
// as it is where active is true and it has a contribution here.
func (t *Table[T]) hears(h Handle, r composition.Row, active bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	copied := strings.Join([]string{h.Tenant(), r.ID, r.Plugin, r.Revision}, "\n")
	if active && !t.heard[copied] {
		for _, reg := range t.regs {
			t.heard[copied] = t.heard[copied] || reg.Tenant == h.Tenant() && reg.Row == r.ID
		}
	}
	return t.heard[copied]
}

func (t *Table[T]) find(ctx context.Context, h Handle, name string, composed map[string]composition.Row) (Entry[T], error) {
	unheard := t.unheard(ctx, h, composed) // before the names are read: a copy that is ACTIVE has registered its own
	t.mu.Lock()
	r, process, known := t.regs[slot{h.Tenant(), name}], t.regs[slot{"", name}], maps.Clone(t.rows[name])
	t.mu.Unlock()
	if composed != nil { // the committed generation says which of the rows are left, and of which scope
		if known == nil {
			known = map[string]bool{}
		}
		known[name] = false
		maps.DeleteFunc(known, func(row string, _ bool) bool { _, in := composed[row]; return !in })
		for row := range known {
			known[row] = composed[row].Scoped || unread(composed[row])
		}
	}
	away, scoped := "", false // the row that has the name and is away, one of tenant scope first
	for _, row := range slices.Sorted(maps.Keys(known)) {
		if away == "" || known[row] && !scoped {
			away, scoped = row, known[row]
		}
	}
	if !scoped && unheard != "" {
		away, scoped = unheard, true
	}
	if r == nil && !scoped {
		r = process
	}
	switch {
	case r != nil:
		// Not Enabled, which says true where nobody could read. A provider stops before the owner.
		on, err := t.tenants.Switch(ctx, r.Row)
		if err != nil && !errors.Is(err, ErrNotFound) {
			e := r.entry()
			e.Enter = func() (func(), bool) { return func() {}, false }
			return e, fmt.Errorf("tenants: nobody says whether the row %q, of %q, is enabled: %w", r.Row, name, err)
		}
		if on && err == nil {
			return r.entry(), nil
		}
		return Entry[T]{}, fmt.Errorf("%w: row %q, %q", ErrDisabled, r.Row, name)
	case away == "":
		return Entry[T]{}, fmt.Errorf("%w: %q", ErrUnknown, name)
	case !t.tenants.Enabled(ctx, away):
		return Entry[T]{}, fmt.Errorf("%w: row %q, %q", ErrDisabled, away, name)
	}
	return Entry[T]{}, fmt.Errorf("%w: row %q, %q", ErrNotMounted, away, name)
}

// All returns, sorted by name, each contribution that Lookup finds for the tenant of ctx, and
// nothing for a ctx with no handle. Where the directory cannot say whether the row of one is enabled
// it is there too, and its Enter reports false: who judges by the answers of all misses none.
func (t *Table[T]) All(ctx context.Context) []Entry[T] {
	leave, ok := t.owner.Enter()
	if !ok {
		return nil
	}
	defer leave()
	h, _ := FromContext(ctx)
	if h.Tenant() == "" {
		return nil
	}
	var out []Entry[T]
	composed, last := t.composed(), ""
	for _, r := range t.sorted() {
		if r.Name == last || r.Tenant != "" && r.Tenant != h.Tenant() {
			continue
		}
		last = r.Name
		if e, err := t.find(ctx, h, r.Name, composed); err == nil || e.Enter != nil {
			out = append(out, e)
		}
	}
	return out
}

// Away returns the id of the first row that is to contribute to the registry for the tenant of ctx and
// is not ACTIVE now, or "": what All returns then may lack a name. A row that is disabled, for the
// process or for the tenant, is none.
func (t *Table[T]) Away(ctx context.Context) string {
	leave, ok := t.owner.Enter()
	if !ok {
		return ""
	}
	defer leave()
	h, _ := FromContext(ctx)
	g, ok := t.comp.Committed(composition.ScopeProcess)
	if h.Tenant() == "" || !ok {
		return ""
	}
	mounted := t.comp.Mounted(composition.ScopeProcess)
	for i, r := range slices.Concat(g.Rows, g.Unmounted) {
		copied := r.Scoped && slices.ContainsFunc(mounted, func(m composition.Row) bool {
			return m.ID == "@"+h.Tenant()+"/"+r.ID && m.Plugin == r.Plugin && m.Revision == r.Revision && m.State == kernel.Active
		})
		due := i < len(g.Rows) || r.Scoped || r.Denied // the others are disabled, or of another role
		if due && (unread(r) || slices.Contains(r.Registers, t.key)) && r.State != kernel.Active && !copied && t.tenants.Enabled(ctx, r.ID) {
			return r.ID
		}
	}
	return ""
}

// Inventory returns every registration, of every tenant, sorted by name, then tenant.
func (t *Table[T]) Inventory() []Registration {
	leave, ok := t.owner.Enter()
	if !ok {
		return nil
	}
	defer leave()
	return t.sorted()
}

func (t *Table[T]) sorted() []Registration {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Registration
	for _, r := range t.regs {
		out = append(out, r.Registration)
	}
	slices.SortFunc(out, func(a, b Registration) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Tenant, b.Tenant))
	})
	return out
}
