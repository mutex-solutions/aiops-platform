// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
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
	case events.CheckTopic(event.Topic) != nil:
		return events.ErrTopicRequired
	case tx.Tenant().Tenant() == "" && !sql.OfPlatform(tx):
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
	// emit stamps the tenant of the transaction, which As makes the platform's in one of platformSql.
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
	if events.CheckTopic(topic) != nil {
		return events.ErrTopicRequired
	}
	if h == nil {
		return fmt.Errorf("%w: nil handler", events.ErrInvalidSpec)
	}
	scope, err := v.scope()
	if err != nil {
		return err
	}
	tree, _ := tenants.Scope.From(v.c)
	k := topicKey{scope, topic}
	if err := v.r.register(c.Std(), []topicKey{k}); err != nil {
		return err
	}
	return v.r.add(c, liveKey{tree.Tenant(), k}, h)
}

func (v *view) Drained(ctx context.Context) (bool, error) {
	leave, err := v.enter()
	if err != nil {
		return false, err
	}
	defer leave()
	return v.r.drained(ctx)
}

// subscriber is one live registration. Its maps are guarded by the mutex of the row, and the
// first two are by the id of the subscription, which is one tenant's.
type subscriber struct {
	c *kernel.Context
	h events.Handler

	running map[string]context.CancelFunc         // ends the context of the delivery that runs
	sent    map[string]sent                       // the last job that the relay enqueued
	held    map[*context.CancelCauseFunc]struct{} // ends the work that holds the subscriber
}

// add makes h the live subscriber of k as an effect of c, beside a goroutine of c that ends
// the deliveries that h runs, and what else holds c, once c unloads.
func (r *row) add(c *kernel.Context, k liveKey, h events.Handler) error {
	s := &subscriber{c: c, h: h, running: map[string]context.CancelFunc{}, sent: map[string]sent{}, held: map[*context.CancelCauseFunc]struct{}{}}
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
		for _, end := range s.running {
			end()
		}
		r.mu.Unlock()
		r.letGo(s)
		return nil
	})
	r.ring()
	return nil
}

// errLeaves ends the work that holds a subscriber which unloads.
var errLeaves = errors.New("a subscriber unloads")

// unloadGrace is how long work that holds a subscriber may go on once that unloads. A database
// that does not answer would hold it past its drain deadline, and the process with it.
const unloadGrace = 3 * time.Second

// hold registers end, which ends work that has a lease on s. The mutex of the row is held.
func (s *subscriber) hold(end *context.CancelCauseFunc) {
	s.held[end] = struct{}{}
	if s.c.Std().Err() != nil {
		(*end)(errLeaves) // its unload may have passed over this
	}
}

func (r *row) drop(s *subscriber, end *context.CancelCauseFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(s.held, end)
}

// letGo waits until nothing holds s, which unloads, and ends what still does after the grace.
func (r *row) letGo(s *subscriber) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for until := time.Now().Add(unloadGrace); ; <-tick.C {
		r.mu.Lock()
		over := len(s.held) == 0 || time.Now().After(until)
		if over {
			for end := range s.held {
				(*end)(errLeaves)
			}
		}
		r.mu.Unlock()
		if over {
			return
		}
	}
}

// subscriber is the live one of k for the events of the tenant: that in its tree, or that of the
// process, and never one of another tree. The mutex of the row is held.
func (r *row) subscriber(tenant string, k topicKey) *subscriber {
	return cmp.Or(r.live[liveKey{tenant, k}], r.live[liveKey{"", k}])
}

// holding runs fn with what the live subscribers that pick chooses subscribe to, sorted, each held by a lease
// on its fiber: none of them unloads meanwhile, so none can be purged as one that left. One
// that unloads ends the context of fn after a grace.
func (r *row) holding(ctx context.Context, pick func(topicKey) bool, fn func(context.Context, []topicKey) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var live []topicKey
	r.mu.Lock()
	for k, s := range r.live {
		if !pick(k.topicKey) {
			continue
		}
		if end, ok := s.c.Enter(); ok {
			live = append(live, k.topicKey)
			defer end()
			s.hold(&cancel)
			defer r.drop(s, &cancel)
		}
	}
	r.mu.Unlock()
	// Two processes register the same rows, in one order.
	slices.SortFunc(live, func(a, b topicKey) int { return cmp.Or(cmp.Compare(a.scope, b.scope), cmp.Compare(a.topic, b.topic)) })
	err := fn(ctx, slices.Compact(live))
	if err != nil && errors.Is(context.Cause(ctx), errLeaves) {
		return errLeaves
	}
	return err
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
