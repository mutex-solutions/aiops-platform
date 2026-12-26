// SPDX-License-Identifier: Apache-2.0

// Package eventstest is the test-distribution provider of events.Key. It keeps an outbox
// in memory for one activation and delivers from a relay of its own. The gate refuses a
// binary that links a fake (ADR-060 decision 58), so it is not built on the definition's.
package eventstest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ID is the plugin id.
const ID = "aiops-test/events-test"

type record struct {
	event  events.Event
	handle tenants.Handle
}

// subscriber is the subscription of one plugin to one topic. It stays when its plugin
// leaves, with a nil handler, and holds the seq acknowledged in each tenant.
type subscriber struct {
	c     *kernel.Context
	h     events.Handler
	acked map[string]int64
}

type key struct {
	tree   string // of a tenant, whose events alone it gets, "" for a row of the process
	plugin kernel.Entry
	topic  string
}

type outbox struct {
	mu          sync.Mutex
	ids         int
	records     map[string][]record // by tenant, in seq order
	subscribers map[key]*subscriber
}

type view struct {
	o      *outbox
	act    *kernel.Context
	tree   string
	plugin kernel.Entry
}

var _ events.Events = (*view)(nil)

// Plugin is the test provider.
var Plugin = kernel.Define(kernel.Plugin{
	ID:       ID,
	Provides: []kernel.AnyKey{events.Key},
	Apply: func(c *kernel.Context, _ any) error {
		o := &outbox{records: map[string][]record{}, subscribers: map[key]*subscriber{}}
		c.Go("events-test relay", func(std context.Context) error {
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-std.Done():
					return nil
				case <-tick.C:
					o.relay(std)
				}
			}
		})
		return events.Key.ProvideFor(c, func(caller *kernel.Context) events.Events {
			e, _ := kernel.EntryOf(caller)
			tree, _ := tenants.Scope.From(caller)
			return &view{o: o, act: c, tree: tree.Tenant(), plugin: e}
		})
	},
})

// New returns the plugin.
func New() kernel.Plugin { return Plugin }

func (v *view) enter() (leave func(), err error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("events-test after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func (v *view) EmitTx(tx sql.Tx, event events.Event) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	switch {
	case tx == nil:
		return fmt.Errorf("%w: EmitTx needs a transaction", events.ErrInvalidSpec)
	case events.CheckTopic(event.Topic) != nil:
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx):
		return events.ErrRule4
	}
	r := record{events.Event{Topic: event.Topic, Payload: slices.Clone(event.Payload)}, tx.Tenant()}
	tx.AfterCommit(func() {
		v.o.mu.Lock()
		defer v.o.mu.Unlock()
		v.o.ids++
		tenant := r.tenant()
		r.event.ID, r.event.Seq = fmt.Sprintf("event-%d", v.o.ids), int64(len(v.o.records[tenant])+1)
		v.o.records[tenant] = append(v.o.records[tenant], r)
	})
	return nil
}

func (v *view) Subscribe(c *kernel.Context, topic string, h events.Handler) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if events.CheckTopic(topic) != nil {
		return events.ErrTopicRequired
	}
	if h == nil {
		return fmt.Errorf("%w: nil handler", events.ErrInvalidSpec)
	}
	return c.Effect("events:"+topic, func() (kernel.Disposer, error) {
		v.o.mu.Lock()
		defer v.o.mu.Unlock()
		s := v.o.subscribers[key{v.tree, v.plugin, topic}]
		if s == nil {
			s = &subscriber{acked: map[string]int64{}}
			v.o.subscribers[key{v.tree, v.plugin, topic}] = s
		}
		if s.h != nil {
			return nil, events.ErrSubscribed
		}
		s.c, s.h = c, h
		return func(context.Context) error {
			v.o.mu.Lock()
			defer v.o.mu.Unlock()
			s.c, s.h = nil, nil
			return nil
		}, nil
	})
}

func (v *view) Drained(context.Context) (bool, error) {
	leave, err := v.enter()
	if err != nil {
		return false, err
	}
	defer leave()
	v.o.mu.Lock()
	defer v.o.mu.Unlock()
	for k, s := range v.o.subscribers {
		for tenant := range v.o.records {
			if _, waits := v.o.next(k, s, tenant); waits {
				return false, nil
			}
		}
	}
	return true, nil
}

// next is the lowest event that s has not acknowledged in a tenant, with o.mu held.
func (o *outbox) next(k key, s *subscriber, tenant string) (record, bool) {
	if k.tree != "" && k.tree != tenant {
		return record{}, false
	}
	for _, r := range o.records[tenant] {
		if r.event.Topic == k.topic && r.event.Seq > s.acked[tenant] {
			return r, true
		}
	}
	return record{}, false
}

// tenant is whose row it is.
func (r record) tenant() string { return cmp.Or(r.handle.Tenant(), tenants.Platform) }

type delivery struct {
	record
	s *subscriber
	c *kernel.Context
	h events.Handler
}

// call reports whether the handler accepted the event.
func (d delivery) call(ctx context.Context) (accepted bool) {
	leave, ok := d.c.Enter()
	if !ok {
		return false
	}
	defer leave()
	ctx, cancel := context.WithCancel(events.Delivered(tenants.With(ctx, d.handle)))
	defer cancel()
	defer context.AfterFunc(d.c.Std(), cancel)()
	defer func() {
		if recover() != nil {
			accepted = false
		}
	}()
	return d.h(ctx, d.event) == nil
}

// relay delivers the next event of each live subscriber in each tenant, once.
func (o *outbox) relay(ctx context.Context) {
	var due []delivery
	o.mu.Lock()
	for k, s := range o.subscribers {
		for tenant := range o.records {
			if r, waits := o.next(k, s, tenant); waits && s.h != nil {
				due = append(due, delivery{r, s, s.c, s.h})
			}
		}
	}
	o.mu.Unlock()
	for _, d := range due {
		if d.call(ctx) {
			o.mu.Lock()
			d.s.acked[d.tenant()] = d.event.Seq
			o.mu.Unlock()
		}
	}
}
