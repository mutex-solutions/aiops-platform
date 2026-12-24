// SPDX-License-Identifier: Apache-2.0

// Package audittest is the test-distribution provider of audit.Key. It keeps the chains in
// memory for one activation, joins a sql.Tx through AfterCommit and seals on a timer. It is
// written apart from the fake of the definition, since the gate refuses every row of a binary
// that links a fake (ADR-060 decision 58).
package audittest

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
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops-test/audit-test"

// Plugin is the test provider. Each activation starts with no chain.
var Plugin = provider(newStore, time.Minute)

// New returns the plugin.
func New() kernel.Plugin { return Plugin }

func provider(open func() *store, sealEvery time.Duration) kernel.Plugin {
	return kernel.Define(kernel.Plugin{
		ID:       ID,
		Inject:   []kernel.Dep{kernel.Need(launch.ModuleTableKey)},
		Provides: []kernel.AnyKey{audit.Key},
		Apply: func(c *kernel.Context, _ any) error {
			s, modules := open(), launch.ModuleTableKey.Of(c)
			c.Go("audit-test seal", func(ctx context.Context) error {
				tick := time.NewTicker(sealEvery)
				defer tick.Stop()
				for {
					select {
					case <-ctx.Done():
						return nil
					case <-tick.C:
						s.sealAll()
					}
				}
			})
			return audit.Key.ProvideFor(c, func(caller *kernel.Context) audit.Audit {
				entry, _ := kernel.EntryOf(caller)
				origin, _ := loader.OriginScope.From(caller)
				info, _ := modules.Lookup(entry, origin)
				row, _ := composition.RowOf(caller)
				return &view{s: s, act: c, plugin: info.ID, row: row}
			})
		},
	})
}

// chain is the events of one chain, the event i with the seq i+1, and its seals.
type chain struct {
	events []audit.Event
	seals  []audit.Checkpoint
	hashes [][32]byte // of each sealed event
}

type store struct {
	mu     sync.Mutex
	chains map[string]*chain
}

func newStore() *store { return &store{chains: map[string]*chain{}} }

func (s *store) append(id string, e audit.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chains[id] == nil {
		s.chains[id] = &chain{}
	}
	s.chains[id].append(e)
}

func (c *chain) append(e audit.Event) {
	e.Seq = int64(len(c.events) + 1)
	c.events = append(c.events, e)
}

func (s *store) sealAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.chains {
		c.seal(id)
	}
}

// seal folds the events behind the last seal, unless the event of that seal is the only one.
func (c *chain) seal(id string) {
	n := len(c.events)
	if n == len(c.hashes) || n == len(c.hashes)+1 && c.events[n-1].Action == audit.Sealed {
		return
	}
	for _, e := range c.events[len(c.hashes):] {
		c.hashes = append(c.hashes, audit.Link(c.after(len(c.hashes)), id, e))
	}
	seal := audit.Checkpoint{Seq: int64(n), Hash: c.after(n)}
	c.seals = append(c.seals, seal)
	r := seal.Record()
	c.append(audit.Event{At: time.Now(), Plugin: ID, Record: r, Digest: audit.Digest(r.Detail)})
}

// after is the hash of the chain behind its first n events, which are sealed.
func (c *chain) after(n int) [32]byte {
	if n == 0 {
		return [32]byte{}
	}
	return c.hashes[n-1]
}

func (c *chain) page(id string, after int64, limit int) (audit.Page, error) {
	if after < 0 || after > int64(len(c.events)) || limit < 1 || limit > audit.MaxPage {
		return audit.Page{}, fmt.Errorf("%w: an export of %d events after %d", audit.ErrInvalid, limit, after)
	}
	end := min(after+int64(limit), int64(len(c.events)))
	sealed := min(int(after), len(c.hashes))
	p := audit.Page{Tenant: id, After: after, Prev: c.after(sealed), Events: slices.Clone(c.events[after:end])}
	for _, e := range c.events[sealed:after] { // those behind the last seal
		p.Prev = audit.Link(p.Prev, id, e)
	}
	for i, e := range p.Events {
		p.Events[i].Detail = maps.Clone(e.Detail)
	}
	for _, s := range c.seals {
		p.Head = s
		if s.Seq > after && s.Seq <= end {
			p.Checkpoints = append(p.Checkpoints, s)
		}
	}
	return p, nil
}

type view struct {
	s           *store
	act         *kernel.Context
	plugin, row string
}

var _ audit.Audit = (*view)(nil)

func (v *view) enter() (leave func(), err error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("audit-test after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func (v *view) event(r audit.Record) (audit.Event, error) {
	if v.plugin == "" {
		return audit.Event{}, errors.New("audit-test: the caller has no plugin in the module table")
	}
	r.Detail = maps.Clone(r.Detail)
	return audit.Event{At: time.Now(), Plugin: v.plugin, Row: v.row, Record: r, Digest: audit.Digest(r.Detail)}, r.Check()
}

func (v *view) AppendTx(tx sql.Tx, r audit.Record) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	id, err := audit.ChainOf(tx)
	if err != nil {
		return err
	}
	e, err := v.event(r)
	if err != nil {
		return err
	}
	tx.AfterCommit(func() { v.s.append(id, e) })
	return nil
}

// chainOf is the chain of the handle in ctx.
func chainOf(ctx context.Context) (string, error) {
	h, _ := tenants.FromContext(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if h.Tenant() == "" {
		return "", audit.ErrTenantRequired
	}
	return h.Tenant(), nil
}

func (v *view) Append(ctx context.Context, r audit.Record) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	id, err := chainOf(ctx)
	if err != nil {
		return err
	}
	e, err := v.event(r)
	if err != nil {
		return err
	}
	v.s.append(id, e)
	return nil
}

func (v *view) Export(ctx context.Context, after int64, limit int) (audit.Page, error) {
	leave, err := v.enter()
	if err != nil {
		return audit.Page{}, err
	}
	defer leave()
	id, err := chainOf(ctx)
	if err != nil {
		return audit.Page{}, err
	}
	v.s.mu.Lock()
	defer v.s.mu.Unlock()
	c := v.s.chains[id]
	if c == nil {
		c = &chain{}
	}
	return c.page(id, after, limit)
}
