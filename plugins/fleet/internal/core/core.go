// SPDX-License-Identifier: Apache-2.0

// Package core is the provider behind plugins/fleet: core.go holds the row and what its calls
// share, store.go its schema, enrol.go the inventory, serve.go the poll of an agent, held.go what
// waits while the database is down, publish.go the revisions, and sweep.go the sweep.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type row struct {
	act       *kernel.Context
	log       *slog.Logger
	db        sql.DB
	audit     audit.Audit
	events    events.Events
	templates fleettemplates.Registry
	clock     clock.Clock
	dropped   metrics.Instrument

	// Each has one place. An enrolment looks for a match and then writes, and a publication
	// composes with the other pipelines and then writes, so two of either at once would not see
	// each other.
	//
	// ponytail: one place for every tenant of the process. One for each tenant once enrolments
	// wait, and a lock in the database when S9b splits the roles.
	enrolling, publishing chan struct{}

	mu   sync.Mutex
	held map[agentOf]contact // what the database did not take
}

type agentOf struct {
	tenant tenants.Handle
	id     string
}

// Provide provides fleet for the activation c, and returns what it provides.
func Provide(c *kernel.Context) (fleet.Fleet, error) {
	r := &row{act: c, log: kernel.LoggerKey.Of(c).For(c), db: sql.Key.Of(c), audit: audit.Key.Of(c), events: events.Key.Of(c),
		templates: fleettemplates.Key.Of(c), clock: clock.Key.Of(c), enrolling: make(chan struct{}, 1), publishing: make(chan struct{}, 1), held: map[agentOf]contact{},
		dropped: metrics.For(c).Counter("aiops_fleet_status_dropped_total", "The agents whose status did not fit into memory while the database was down.")}
	c.Go("held", func(ctx context.Context) error { r.follow(ctx); return nil })
	return view{r}, fleet.Key.Provide(c, view{r})
}

type view struct{ r *row }

// enter begins a call: it takes a lease on the row, and the tenant of ctx.
func (r *row) enter(ctx context.Context) (h tenants.Handle, leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return h, nil, fmt.Errorf("fleet after release: %w", kernel.ErrInactive)
	}
	if h, _ = tenants.FromContext(ctx); h.Tenant() == "" {
		leave()
		return h, nil, tenants.ErrNoTenant
	}
	return h, leave, nil
}

// in runs fn in a transaction of the tenant of ctx, as one whole call.
func (r *row) in(ctx context.Context, fn func(tenants.Handle, sql.Tx) error) error {
	h, leave, err := r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return r.db.InTx(ctx, func(tx sql.Tx) error { return fn(h, tx) })
}

// alone waits for the one place of a.
func alone(ctx context.Context, a chan struct{}) (leave func(), err error) {
	select {
	case a <- struct{}{}:
		return func() { <-a }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// now is the time as the database keeps it.
func (r *row) now() time.Time { return r.clock.Now().UTC().Truncate(time.Microsecond) }

// say emits an event with the pairs of detail, but for those with no value.
func (r *row) say(tx sql.Tx, topic, object string, detail ...string) error {
	payload, err := json.Marshal(notice(object, detail))
	if err != nil {
		return err
	}
	return r.events.EmitTx(tx, events.Event{Topic: topic, Payload: payload})
}

func notice(object string, detail []string) fleet.Notice {
	n := fleet.Notice{Object: object}
	for i := 0; i < len(detail); i += 2 {
		if detail[i+1] == "" {
			continue
		}
		if n.Detail == nil {
			n.Detail = map[string]string{}
		}
		n.Detail[detail[i]] = detail[i+1]
	}
	return n
}

// record is say with a record in the chain of the tenant, for what somebody did. The event is first:
// that is the order of the two locks (ADR-045).
func (r *row) record(ctx context.Context, tx sql.Tx, topic, object string, detail ...string) error {
	if err := r.say(tx, topic, object, detail...); err != nil {
		return err
	}
	by, _ := identities.FromContext(ctx)
	return r.audit.AppendTx(tx, audit.Record{Actor: by.Subject(), Action: topic, Object: object, Detail: notice(object, detail).Detail})
}

// absent is err, and nil for a row that is not there. there says whether it is.
func absent(err error) (there bool, _ error) {
	if errors.Is(err, sql.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// encode returns v, attributes or facts, as the text of a column.
func encode(v any) string {
	b, _ := json.Marshal(v) // no value of theirs has no form in JSON
	return string(b)
}

func attributes(column string) (map[string]string, error) {
	out := map[string]string{}
	if err := json.Unmarshal([]byte(column), &out); err != nil {
		return nil, fmt.Errorf("fleet: the attributes of an agent: %w", err)
	}
	return out, nil
}
