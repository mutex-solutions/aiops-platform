// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the audit definition. AppendTx joins a sql.Tx
// through AfterCommit, so a rollback leaves nothing, and a test calls Seal, which a real
// provider runs as a job. It imports the standard library, sdk/kernel and driver-free
// definitions only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type chain struct {
	events []audit.Event // the event i has the seq i+1
	seals  []audit.Checkpoint
}

func (c *chain) head() audit.Checkpoint {
	if len(c.seals) == 0 {
		return audit.Checkpoint{}
	}
	return c.seals[len(c.seals)-1]
}

// Fake holds the chains. It outlives its provider's activation, so a provider mounted again
// from the same plugin value finds what the one before left. Set Now before the plugin is
// mounted.
type Fake struct {
	calllog.Log

	Now func() time.Time // nil: time.Now

	mu     sync.Mutex
	chains map[string]*chain
	ids    map[kernel.Entry]string // without moduleTable: a plugin id per entry
}

// New returns the fake and the plugin that provides audit.Key. It names the plugins that
// call it plugin-1, plugin-2 and so on, in the order in which they come.
func New() (*Fake, kernel.Plugin) { return provider() }

// NewWithModules is New with the plugin id that moduleTable answers for the caller's row, as
// a real provider reads it (ADR-064 decision 3).
func NewWithModules() (*Fake, kernel.Plugin) { return provider(kernel.Need(launch.ModuleTableKey)) }

func provider(modules ...kernel.Dep) (*Fake, kernel.Plugin) {
	f := &Fake{chains: map[string]*chain{}, ids: map[kernel.Entry]string{}}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops/audit-fake",
		Inject:   modules,
		Provides: []kernel.AnyKey{audit.Key},
		Apply: func(c *kernel.Context, _ any) error {
			plugin := f.numbered
			if len(modules) > 0 {
				table := launch.ModuleTableKey.Of(c)
				plugin = func(caller *kernel.Context) string {
					entry, _ := kernel.EntryOf(caller)
					origin, _ := loader.OriginScope.From(caller)
					info, _ := table.Lookup(entry, origin)
					return info.ID
				}
			}
			return audit.Key.ProvideFor(c, func(caller *kernel.Context) audit.Audit {
				row, _ := composition.RowOf(caller)
				return &view{f: f, act: c, plugin: plugin(caller), row: row}
			})
		},
	})
}

func (f *Fake) numbered(caller *kernel.Context) string {
	entry, _ := kernel.EntryOf(caller)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.ids[entry]; !ok {
		f.ids[entry] = fmt.Sprintf("plugin-%d", len(f.ids)+1)
	}
	return f.ids[entry]
}

// Inventory returns nothing: an event is data, not a registration.
func (*Fake) Inventory() []string { return nil }

func (f *Fake) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// append adds e to a chain under the next seq, with f.mu held.
func (f *Fake) append(id string, e audit.Event) {
	c := f.chains[id]
	if c == nil {
		c = &chain{}
		f.chains[id] = c
	}
	e.Seq = int64(len(c.events) + 1)
	c.events = append(c.events, e)
}

// Seal seals the chain of the handle in ctx: it folds the events that are not sealed yet and
// appends the event that says so. A chain whose only such event is that of the last seal is
// at rest and stays as it is.
func (f *Fake) Seal(ctx context.Context) error {
	h, _ := tenants.FromContext(ctx)
	id := h.Tenant()
	if id == "" {
		return audit.ErrTenantRequired
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.chains[id]
	if c == nil {
		return nil
	}
	head := c.head()
	rest := c.events[head.Seq:]
	if !slices.ContainsFunc(rest, func(e audit.Event) bool { return e.Action != audit.Sealed }) {
		return nil
	}
	for _, e := range rest {
		head = audit.Checkpoint{Seq: e.Seq, Hash: audit.Link(head.Hash, id, e)}
	}
	c.seals = append(c.seals, head)
	r := head.Record()
	f.append(id, audit.Event{At: f.now(), Plugin: "aiops/audit-fake", Record: r, Digest: audit.Digest(r.Detail)})
	return nil
}

type view struct {
	f           *Fake
	act         *kernel.Context
	plugin, row string
}

var _ audit.Audit = (*view)(nil)

func (v *view) enter() (leave func(), err error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("audit fake after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

// event is what the caller appends now.
func (v *view) event(r audit.Record) (audit.Event, error) {
	if v.plugin == "" {
		return audit.Event{}, errors.New("audit fake: moduleTable names no plugin for the caller")
	}
	r.Detail = maps.Clone(r.Detail)
	return audit.Event{At: v.f.now(), Plugin: v.plugin, Row: v.row, Record: r, Digest: audit.Digest(r.Detail)}, r.Check()
}

func (v *view) AppendTx(tx sql.Tx, r audit.Record) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	id, err := audit.ChainOf(tx)
	if tx != nil && id != audit.Platform {
		v.f.AddFor(tx.Tenant(), "AppendTx", fmt.Append(nil, r))
	}
	if err != nil {
		return err
	}
	e, err := v.event(r)
	if err != nil {
		return err
	}
	tx.AfterCommit(func() {
		v.f.mu.Lock()
		defer v.f.mu.Unlock()
		v.f.append(id, e)
	})
	return nil
}

func (v *view) Append(ctx context.Context, r audit.Record) error {
	v.f.Add(ctx, "Append", fmt.Append(nil, r))
	leave, id, err := v.of(ctx)
	if err != nil {
		return err
	}
	defer leave()
	e, err := v.event(r)
	if err != nil {
		return err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	v.f.append(id, e)
	return nil
}

// of takes a lease and returns the chain of the handle in ctx.
func (v *view) of(ctx context.Context) (leave func(), id string, err error) {
	if leave, err = v.enter(); err != nil {
		return nil, "", err
	}
	h, _ := tenants.FromContext(ctx)
	if err = ctx.Err(); err == nil && h.Tenant() == "" {
		err = audit.ErrTenantRequired
	}
	if err != nil {
		leave()
		return nil, "", err
	}
	return leave, h.Tenant(), nil
}

func (v *view) Export(ctx context.Context, after int64, limit int) (audit.Page, error) {
	v.f.Add(ctx, "Export")
	leave, id, err := v.of(ctx)
	if err != nil {
		return audit.Page{}, err
	}
	defer leave()
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	c := v.f.chains[id]
	if c == nil {
		c = &chain{}
	}
	if after < 0 || after > int64(len(c.events)) || limit < 1 || limit > audit.MaxPage {
		return audit.Page{}, fmt.Errorf("%w: an export of %d events after %d", audit.ErrInvalid, limit, after)
	}
	p := audit.Page{Tenant: id, After: after, Head: c.head()}
	for _, e := range c.events[:after] {
		p.Prev = audit.Link(p.Prev, id, e)
	}
	for _, e := range c.events[after:min(after+int64(limit), int64(len(c.events)))] {
		e.Detail = maps.Clone(e.Detail)
		p.Events = append(p.Events, e)
	}
	for _, s := range c.seals {
		if s.Seq > after && s.Seq <= after+int64(len(p.Events)) {
			p.Checkpoints = append(p.Checkpoints, s)
		}
	}
	return p, nil
}
