// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// view is the events view of one consumer.
type view struct {
	r *row
	c *kernel.Context
}

var _ events.Events = (*view)(nil)

func (v *view) enter() (func(), error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	return leave, nil
}

// scope is that of the consumer's row: a plugin, or an artifact that instantiates one.
func (v *view) scope() (string, error) {
	entry, _ := kernel.EntryOf(v.c)
	origin, _ := loader.OriginScope.From(v.c)
	info, ok := v.r.modules.Lookup(entry, origin)
	if !ok || info.Scope == "" {
		return "", errors.New("events-outbox: the module table names no scope for the caller")
	}
	return info.Scope, nil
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
	case event.Topic == "":
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "":
		return events.ErrRule4
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	payload := event.Payload
	if payload == nil {
		payload = []byte{} // the column takes no NULL
	}
	return v.r.drv.As(tx, func(ctx context.Context) error {
		_, err := v.r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.emit($1, $2, $3)", scope, event.Topic, payload)
		return err
	})
}

func (v *view) Subscribe(c *kernel.Context, topic string, h events.Handler) error {
	leave, err := v.enter()
	if err != nil {
		return err
	}
	defer leave()
	if topic == "" {
		return events.ErrTopicRequired
	}
	if h == nil {
		return fmt.Errorf("%w: nil handler", events.ErrInvalidSpec)
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	k := topicKey{scope, topic}
	if err := v.r.register(c.Std(), []topicKey{k}); err != nil {
		return err
	}
	return v.r.add(c, k, h)
}

func (v *view) Drained(ctx context.Context) (bool, error) {
	leave, err := v.enter()
	if err != nil {
		return false, err
	}
	defer leave()
	return v.r.drained(ctx)
}

// subscriber is one live registration. Its maps are guarded by the mutex of the row, and by
// the id of the subscription, which is one tenant's.
type subscriber struct {
	c *kernel.Context
	h events.Handler

	running map[string]context.CancelFunc // ends the context of the delivery that runs
	sent    map[string]sent               // the last job that the relay enqueued
}

// add makes h the live subscriber of k as an effect of c, beside a goroutine of c that ends
// the deliveries that h runs once c unloads.
func (r *row) add(c *kernel.Context, k topicKey, h events.Handler) error {
	s := &subscriber{c: c, h: h, running: map[string]context.CancelFunc{}, sent: map[string]sent{}}
	if err := c.Effect("events:"+k.topic, func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.live[k] != nil {
			return nil, fmt.Errorf("%w: %s to %s", events.ErrSubscribed, k.scope, k.topic)
		}
		r.live[k] = s
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(r.live, k)
			return nil
		}, nil
	}); err != nil {
		return err
	}
	c.Go("events deliveries:"+k.topic, func(std context.Context) error {
		<-std.Done()
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, end := range s.running {
			end()
		}
		return nil
	})
	r.ring()
	return nil
}

// hold returns the live subscribers that pick chooses, sorted, each held by a lease on its
// fiber until leave: none of them unloads meanwhile, so none can be purged as one that left.
func (r *row) hold(pick func(topicKey) bool) (live []topicKey, leave func()) {
	var leases []func()
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, s := range r.live {
		if !pick(k) {
			continue
		}
		if end, ok := s.c.Enter(); ok {
			live, leases = append(live, k), append(leases, end)
		}
	}
	// Two processes register the same rows, in one order.
	slices.SortFunc(live, func(a, b topicKey) int { return cmp.Or(cmp.Compare(a.scope, b.scope), cmp.Compare(a.topic, b.topic)) })
	return live, func() {
		for _, end := range leases {
			end()
		}
	}
}

// split returns the two arrays that the functions of the outbox take.
func split(keys []topicKey) (scopes, topics []string) {
	scopes, topics = []string{}, []string{} // and not NULL
	for _, k := range keys {
		scopes, topics = append(scopes, k.scope), append(topics, k.topic)
	}
	return scopes, topics
}

// register records that each of keys subscribes, in every tenant, whether it has an event of
// the topic yet or not.
func (r *row) register(ctx context.Context, keys []topicKey) error {
	scopes, topics := split(keys)
	return r.drv.InTx(ctx, func(tx sql.Tx) error {
		_, err := r.drv.Pgx(tx).Exec(ctx, "SELECT events_outbox.register(l.scope, l.topic) FROM unnest($1::text[], $2::text[]) AS l(scope, topic)", scopes, topics)
		return err
	})
}
