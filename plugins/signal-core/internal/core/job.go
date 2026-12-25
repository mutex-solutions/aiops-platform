// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
)

// away is how long a job waits for a row that is not there now, or is left alone.
const away = 5 * time.Second

// behind runs fn in a transaction of a job, of which the process has two at a time: the rows of a
// large payload take a while, and a request that waits for a connection waits in the time of its
// acknowledgement. No job holds its turn while a contribution reads.
//
// ponytail: two, whatever the pool of the process has. A field of the config when a worker with a
// large pool falls behind its queue.
func (r *row) behind(ctx context.Context, fn func(sql.Tx) error) error {
	select {
	case r.turns <- struct{}{}:
		defer func() { <-r.turns }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.db.InTx(ctx, fn)
}

// ingest is the job of one raw group: it has the contribution read the payload, maps the labels,
// has each alert placed, and writes the signals with their event in one transaction. The end of
// the group is in that transaction too, so a job that runs again finds nothing to do.
func (r *row) ingest(ctx context.Context, place correlator.Correlator, id string) error {
	var g groupRow
	if err := r.behind(ctx, func(tx sql.Tx) (err error) { g, err = sql.Exec(ctx, tx, getGroup, ofID{id}); return err }); errors.Is(err, sql.ErrNotFound) {
		return nil // it is too old
	} else if err != nil {
		return err
	}
	if g.Status != waiting {
		return nil
	}
	e, err := r.table.Lookup(ctx, g.Name)
	if errors.Is(err, tenants.ErrDisabled) || errors.Is(err, tenants.ErrNotMounted) || errors.Is(err, tenants.ErrUnknown) {
		return jobs.SnoozeFor(away) // the group ends with its age where the row does not come back
	}
	if err != nil {
		return err
	}
	i := slices.IndexFunc(e.Value.routes, func(x signals.Route) bool { return x.Suffix == g.Suffix && x.Family == g.Family })
	if i < 0 {
		return r.refuse(ctx, g, "the row has no such route any more")
	}
	route := e.Value.routes[i]
	var p *signals.Parsed
	var none error // of a row that is well: its breaker counts no failure
	held, stop := guard.While(ctx, e.Std, r.act.Std())
	defer stop()
	err = r.guard.Do(held, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) (err error) {
		if p, err = e.Value.Parse(ctx, &signals.RawGroup{Family: g.Family, Suffix: g.Suffix, Body: g.Body, Received: g.Received}); err == nil {
			err = p.Check()
		}
		if errors.Is(err, signals.ErrPayload) {
			none, err = err, nil
		}
		return err
	}, "name", e.Name)
	switch {
	case errors.Is(err, guard.ErrBusy) || errors.Is(err, guard.ErrOpen) || errors.Is(err, guard.ErrLeaving):
		return fmt.Errorf("signal-core: %w: %w", err, jobs.SnoozeFor(away))
	case err != nil:
		return err
	case none != nil:
		return r.refuse(ctx, g, none.Error())
	}
	stored, declared, err := r.normalize(ctx, g, route, p)
	if err != nil {
		return err
	}
	omitted := p.Truncated
	for i := range stored {
		if stored[i].Kind != signals.Alert {
			continue
		}
		if err := r.place(ctx, place, &stored[i], omitted, declared[i]); err != nil {
			return err
		}
		omitted = 0
	}
	return r.store(ctx, g, p, stored)
}

// kept is where the declarations for a signal that is stored have its criticality. It is that of the
// entity that the alert names, which its key does not say when a storm has it.
const kept = ""

// place asks correlator where an alert belongs, with what the tenant declares of entities.
func (r *row) place(ctx context.Context, by correlator.Correlator, s *signals.Stored, omitted int, declared signals.Map) (err error) {
	criticality := ""
	of := func(e entity.Ref) string {
		word, stored := declared.Words[kept]
		if !stored {
			word = declared.Words[e.String()]
		}
		criticality = cmp.Or(word, criticality)
		return word
	}
	s.Placement, s.Criticality = signals.Placement{}, ""
	if s.Placement, err = by.Correlate(ctx, correlator.Alert{Signal: *s, Omitted: omitted, Criticality: of}); err != nil {
		return fmt.Errorf("signal-core: an alert is not placed: %w", err)
	}
	of(s.Placement.Key) // a storm has none, and what was asked before stands
	s.Criticality = criticality
	if declared.Version > 0 {
		s.Maps = maps.Clone(s.Maps)
		if s.Maps == nil {
			s.Maps = map[string]int{}
		}
		s.Maps[string(signals.Criticalities)] = declared.Version
	}
	return nil
}

// refuse ends a group whose payload is none of the family. Its body stays as long as any other's.
func (r *row) refuse(ctx context.Context, g groupRow, why string) error {
	if err := r.behind(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, endGroup, groupRead{g.ID, refused, why, "{}"})
		return err
	}); err != nil {
		return err
	}
	r.refused.Record(ctx, 1, g.Row)
	r.log.WarnContext(ctx, "a payload is refused: it is none of the family of its route", "tenant", tenantOf(ctx), "row", g.Row, "family", g.Family, "group", g.ID, "error", why)
	return nil
}

// normalize gives each signal its id and, where it is a new one, its canonical labels, and returns
// with it the declarations that count for it. One that is stored keeps what it has, whatever the
// maps of the tenant say now.
func (r *row) normalize(ctx context.Context, g groupRow, route signals.Route, p *signals.Parsed) (out []signals.Stored, declared []signals.Map, err error) {
	var m [4]signals.Map // the severities, the criticalities, the labels of every row, those of this one
	var fresh []bool
	at := map[string]int{}
	if err := r.behind(ctx, func(tx sql.Tx) (err error) {
		for i, of := range []ofMap{{string(signals.Severities), ""}, {string(signals.Criticalities), ""}, {string(signals.Labels), ""}, {string(signals.Labels), g.Row}} {
			if m[i], err = last(ctx, tx, of); err != nil {
				return err
			}
		}
		for _, s := range p.Signals {
			id := digest(g.Row, s.IdempotencyKey, string(s.State))
			if i, twice := at[id]; twice { // one payload may say a thing twice
				out[i].Signal = s
				continue
			}
			v, found, err := find(ctx, tx, id)
			if err != nil {
				return err
			}
			words := m[1]
			if found {
				words = signals.Map{Version: v.Maps[string(signals.Criticalities)], Words: map[string]string{kept: v.Criticality}}
				for _, t := range v.Targets { // two notices of one change may each name a part of what it landed on
					if !slices.Contains(s.Targets, t) {
						s.Targets = append(slices.Clone(s.Targets), t)
					}
				}
			} else {
				v = signals.Stored{ID: id, Row: g.Row, Family: g.Family, NoResolve: route.NoResolve}
			}
			v.Signal, v.Group, v.Seen = s, g.ID, g.Received
			at[id] = len(out)
			out, declared, fresh = append(out, v), append(declared, words), append(fresh, !found)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	aud, err := r.dir.Audience(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i := range out {
		for _, to := range aud {
			if out[i], err = r.normal.RunWith(ctx, to, out[i], func(_ context.Context, s signals.Stored) (signals.Stored, error) {
				if fresh[i] { // once, however many audiences there are
					fresh[i] = false
					s = signals.Normalized(s, route.DefaultLabelMap, m[0], m[2], m[3])
				}
				return s, nil
			}); err != nil {
				return nil, nil, err
			}
		}
	}
	return out, declared, nil
}

// store writes the signals, the end of the group and the event that says so.
func (r *row) store(ctx context.Context, g groupRow, p *signals.Parsed, stored []signals.Stored) error {
	doc := groupDoc{Truncated: p.Truncated, Complete: p.CompleteSnapshot, Snapshot: p.Snapshot}
	said := signals.Received{Group: g.ID, Row: g.Row, Snapshot: p.Snapshot != nil}
	rows := make([]signalRow, len(stored))
	for i, s := range stored {
		var err error
		if rows[i], err = rowOf(s); err != nil {
			return err
		}
		doc.Signals = append(doc.Signals, s.ID)
		switch s.Kind {
		case signals.Alert:
			said.Alerts++
		case signals.Change:
			said.Changes++
		case signals.Finding:
			said.Findings++
		}
	}
	text, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(said)
	if err != nil {
		return err
	}
	// Two groups that share signals take their rows in one order.
	slices.SortFunc(rows, func(a, b signalRow) int { return strings.Compare(a.ID, b.ID) })
	return r.behind(ctx, func(tx sql.Tx) error {
		for _, s := range rows {
			if _, err := sql.Exec(ctx, tx, putSignal, s); err != nil {
				return err
			}
		}
		if _, err := sql.Exec(ctx, tx, endGroup, groupRead{g.ID, read, "", string(text)}); err != nil {
			return err
		}
		if len(rows) == 0 && !said.Snapshot {
			return nil
		}
		return r.events.EmitTx(tx, events.Event{Topic: signals.TopicReceived, Payload: payload})
	})
}

// expire drops the payloads that are older than Config.Keep, and the counts of those days. The
// signals stay.
//
// ponytail: signals are kept until the tenant is purged, since no document says for how long. A
// second pass here when one does.
func (r *row) expire(ctx context.Context, _ jobs.Job) error {
	end := r.clk.Now().Add(-r.cfg.Keep)
	for {
		n := 0
		if err := r.behind(ctx, func(tx sql.Tx) error {
			old, err := sql.ExecList(ctx, tx, oldGroups, before{end})
			for _, g := range old {
				if err == nil {
					_, err = sql.Exec(ctx, tx, dropGroup, g)
				}
			}
			days, derr := sql.ExecList(ctx, tx, oldDays, ofDay{end.UTC().Format(time.DateOnly)})
			err = cmp.Or(err, derr)
			for _, d := range days {
				if err == nil {
					_, err = sql.Exec(ctx, tx, dropDay, d)
				}
			}
			n = len(old)
			if errors.Is(err, sql.ErrNotFound) {
				err = nil // another worker was first
			}
			return err
		}); err != nil {
			return err
		}
		if n < page {
			return nil
		}
	}
}
