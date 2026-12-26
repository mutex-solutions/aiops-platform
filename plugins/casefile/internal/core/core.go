// SPDX-License-Identifier: Apache-2.0

// Package core is the provider of incidents (05-c3-pillars.md section 5.3; 03-c3-kernel.md sections 4
// and 8.4). This file has the row and what every write shares, join.go what the alerts of a payload do
// to the incidents, follow.go what a change does, run.go the investigations, people.go what a person
// asks for, read.go what is read, api.go the routes, and store.go the schema.
package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config, which has no field.
type Config struct{}

// row is one activation.
type row struct {
	act      *kernel.Context
	log      *slog.Logger
	db       sql.DB
	jobs     jobs.Jobs
	events   events.Events
	audit    audit.Audit
	clk      clock.Clock
	dir      tenants.Tenants
	trees    func(context.Context) error // tenanttrees.Trees.Ensure
	switches launch.KillSwitches
	gate     gate.Checker[incidents.Investigation, incidents.Verdict]
	ended    metrics.Instrument
	placed   metrics.Instrument
}

// Apply provides incidents on c. Each of the four providers that the row does without holds what needs
// it in a When: with none of them an incident still opens, is told of, and is ended by a person or by
// its alerts (03-c3-kernel.md section 10, A16 and A24).
func Apply(c *kernel.Context, _ *Config) error {
	dir, m := tenants.Key.Of(c), metrics.For(c)
	r := &row{act: c, log: kernel.LoggerKey.Of(c).For(c), db: sql.Key.Of(c), jobs: jobs.Key.Of(c), events: events.Key.Of(c), audit: audit.Key.Of(c), clk: clock.Key.Of(c), dir: dir,
		trees: tenanttrees.Follow(c), switches: launch.KillSwitchesKey.Of(c), gate: incidents.Investigate.Bind(c, dir, composition.Key.Of(c)),
		ended: m.Counter("aiops_casefile_investigations_total", "The investigations of incidents that ended, by how.", "state"),
		placed: m.Histogram("aiops_correlate_incident_seconds", "The time from the arrival of a payload until its alerts are in an incident, for each incident that they opened or joined.",
			[]float64{.05, .1, .25, .5, 1, 2, 5, 10, 30, 60, 300})}
	c.When([]kernel.Dep{kernel.Need(signals.Key)}, func(w *kernel.Context) error {
		reg := signals.Key.Of(w)
		return r.events.Subscribe(w, signals.TopicReceived, func(ctx context.Context, e events.Event) error { return r.received(ctx, reg, e) })
	})
	c.When([]kernel.Dep{kernel.Need(changes.Key)}, func(w *kernel.Context) error {
		ledger := changes.Key.Of(w)
		if err := r.jobs.Handle(w, kindWithdraw, func(ctx context.Context, j jobs.Job) error { return r.withdraws(ctx, ledger, j) }); err != nil {
			return err
		}
		return r.follows(w, ledger)
	})
	c.When([]kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(routing.Key)}, func(w *kernel.Context) error {
		i := &investigator{r, w, harnesses.Key.Of(w), routing.Key.Of(w)}
		return r.jobs.Handle(w, kindInvestigate, i.work)
	})
	c.When([]kernel.Dep{kernel.Need(httpdef.Key)}, func(w *kernel.Context) error { return r.serve(w, httpdef.Key.Of(w)) })
	return incidents.Key.Provide(c, view{r})
}

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// in runs fn in a transaction of the tenant of ctx, while the row lives.
func (r *row) in(ctx context.Context, fn func(sql.Tx) error) error {
	leave, ok := r.act.Enter()
	if !ok {
		return fmt.Errorf("casefile after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if tenantOf(ctx) == "" {
		return tenants.ErrNoTenant
	}
	return r.db.InTx(ctx, fn)
}

// unit is one transaction that changes incidents. The row of a key is held before the incident on it,
// and two keys in their order, so that no two of them wait for each other. What it tells of is written
// at the end, the events before the records: that is the order of their two locks (ADR-045).
type unit struct {
	r       *row
	ctx     context.Context
	tx      sql.Tx
	now     time.Time
	said    []events.Event
	records []audit.Record
}

func (r *row) write(ctx context.Context, fn func(*unit) error) error {
	return r.in(ctx, func(tx sql.Tx) error {
		u := &unit{r: r, ctx: ctx, tx: tx, now: r.now()}
		if err := fn(u); err != nil {
			return err
		}
		for _, e := range u.said {
			if err := r.events.EmitTx(tx, e); err != nil {
				return err
			}
		}
		for _, x := range u.records {
			if err := r.audit.AppendTx(tx, x); err != nil {
				return err
			}
		}
		return nil
	})
}

// now is the time as the tables keep it.
func (r *row) now() time.Time { return r.clk.Now().UTC().Truncate(time.Microsecond) }

// exec is sql.Exec in the transaction of the unit.
func exec[In, Out any](u *unit, op sql.Operation[In, Out], in In) (Out, error) {
	return sql.Exec(u.ctx, u.tx, op, in)
}

// hold returns the incident of the id, one that has ended too, which nobody else changes before the
// end of the transaction, or ErrNotFound.
func (u *unit) hold(id string) (*incidentRow, error) {
	x, found, err := absent(exec(u, getIncident, ofID{plain(id, 100)}))
	if err == nil && !found {
		err = incidents.ErrNotFound
	}
	if err == nil {
		_, err = exec(u, holdKey, keyHeld{x.Key, u.now})
	}
	if err == nil {
		x, err = exec(u, holdIncident, held{id, u.now})
	}
	return &x, err
}

// line writes one line of the timeline of x and returns its number.
func (u *unit) line(x *incidentRow, e incidents.Entry) (int, error) {
	detail, err := text(e.Detail)
	if err != nil {
		return 0, err
	}
	x.Events++
	_, err = exec(u, addLine, lineRow{x.ID, x.Events, u.now, e.Kind, e.Actor, e.Rule, plain(e.Text, 8<<10), detail})
	return int(x.Events), err
}

// tell writes a line of x under the topic, and leaves the event and the record of the audit chain that
// go with it. A record holds ids, words of ours and numbers, and no text that a sender wrote.
func (u *unit) tell(x *incidentRow, topic string, l incidents.Entry, more func(*incidents.Event)) error {
	in, err := x.incident()
	if err != nil {
		return err
	}
	e := incidents.Event{Incident: x.ID, Key: in.Key, Pillar: x.Pillar, State: incidents.State(x.State), Policy: x.Policy, Priority: x.Priority, Was: x.Priority}
	if more != nil {
		more(&e)
	}
	l.Kind, l.Detail = topic, e.Marks(l.Detail)
	if e.Entry, err = u.line(x, l); err != nil {
		return err
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	u.said = append(u.said, events.Event{Topic: topic, Payload: payload})
	if topic == incidents.TopicFinding {
		return nil // the transcript of the run has it
	}
	detail := map[string]string{"state": x.State, "priority": x.Priority, "entry": strconv.Itoa(e.Entry)}
	for k, v := range map[string]string{"rule": l.Rule, "run": e.Run, "into": e.Into} {
		if v != "" {
			detail[k] = v
		}
	}
	u.records = append(u.records, audit.Record{Actor: l.Actor, Action: topic, Object: x.ID, Detail: detail})
	return nil
}

// save writes x back.
func (u *unit) save(x *incidentRow) error {
	x.Updated = u.now
	_, err := exec(u, setIncident, *x)
	return err
}

// move takes x to the state, by the moves that lead there, and reports whether there is a way.
func (x *incidentRow) move(to incidents.State) bool {
	if _, ok := incidents.State(x.State).Way(to); !ok {
		return false
	}
	x.State = string(to)
	return true
}

// settle ends x where every alert of it has cleared and nothing else is going on. An incident that is
// investigated, or that a change is under way for, ends when that does.
func (u *unit) settle(x *incidentRow) error {
	if s := incidents.State(x.State); s != incidents.Open && s != incidents.Escalated || x.Alerts == 0 || x.Firing > 0 {
		return nil
	}
	return u.end(x, incidents.Resolved, incidents.Entry{Text: "Every alert of the incident has cleared"}, "")
}

// end ends x, and with it the investigation that waits or goes on: the context of its job ends once
// the transaction commits. The key is free for the next incident.
func (u *unit) end(x *incidentRow, to incidents.State, l incidents.Entry, into string) error {
	if x.Runs > 0 {
		v, err := exec(u, getRun, ofRun{x.ID, x.Runs})
		if err != nil {
			return err
		}
		if run, err := v.run(); err != nil {
			return err
		} else if !run.Over() {
			run.Waits, run.Failure = "", "the incident ended first"
			if err := u.finish(x, &v, run, incidents.RunCancelled); err != nil {
				return err
			}
			if err := u.r.jobs.CancelTx(u.tx, v.Job); err != nil && !errors.Is(err, jobs.ErrNotFound) {
				return err
			}
		}
	}
	x.State, x.Open, x.Into, x.Closed = string(to), false, into, &u.now
	if _, err := exec(u, setKey, keyRow{Key: x.Key}); err != nil {
		return err
	}
	for after := ""; ; {
		rows, err := sql.ExecList(u.ctx, u.tx, entitiesOf, afterEntity{x.ID, after})
		if err != nil {
			return err
		}
		for _, e := range rows {
			if _, err := exec(u, dropEntity, e); err != nil {
				return err
			}
			after = e.Entity
		}
		if len(rows) < page {
			break
		}
	}
	return u.tell(x, map[incidents.State]string{incidents.Resolved: incidents.TopicResolved, incidents.Merged: incidents.TopicMerged}[to], l, func(e *incidents.Event) { e.Into = into })
}

// names sets what the incident is about beside its key.
func (u *unit) names(x *incidentRow, refs []entity.Ref) error {
	for _, e := range refs {
		if _, err := exec(u, putEntity, entityRow{e.String(), x.ID, u.now}); err != nil {
			return err
		}
	}
	return nil
}

// newID begins with the time in microseconds, so the ids of a tenant are in the order of the incidents.
// It holds the letters and digits that every collation puts in one order.
func newID(now time.Time) string {
	return fmt.Sprintf("%013x", now.UnixMicro()) + strings.ToLower(rand.Text())
}
