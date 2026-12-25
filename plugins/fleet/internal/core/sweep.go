// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"time"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// noClientAfter is the age of an enrolment that got no client at which its agent is removed, and
// unusedAfter that of a composition that no agent has: one that a publication made waits for the
// next poll of its agents.
const noClientAfter, unusedAfter = 24 * time.Hour, time.Hour

// Sweep implements fleet.Fleet. It reads the agents of a state in pages and judges each in a
// transaction of its own under the lock of its row, so a poll in between, or another sweep, is
// seen, and each transition is told once. Nothing that p asks is asked under a transaction.
func (v view) Sweep(ctx context.Context, p fleet.Probe) (out fleet.SweepReport, err error) {
	_, leave, err := v.r.enter(ctx)
	if err != nil {
		return out, err
	}
	defer leave()
	limit := v.r.now().Add(-fleet.InactiveAfter)
	err = each(ctx, v.r, listInState, func(after string) inState { return inState{after, isNew} }, func(s status) error {
		if s.LastSeen != nil {
			return v.r.judge(ctx, s, limit, p, &out) // its first poll is no transition
		}
		return v.r.abandon(ctx, s, p, &out)
	})
	for _, state := range []string{deaf, polling} { // the deaf first, so that nobody is asked for twice
		if err == nil {
			err = each(ctx, v.r, listSilent, func(after string) silent { return silent{after, state, limit} }, func(s status) error {
				return v.r.judge(ctx, s, limit, p, &out)
			})
		}
	}
	for _, state := range []string{lapsed, deaf} {
		if err == nil {
			err = each(ctx, v.r, listHeard, func(after string) silent { return silent{after, state, limit} }, func(s status) error {
				return v.r.judge(ctx, s, limit, p, &out)
			})
		}
	}
	if err == nil {
		out.Compositions, err = v.r.collect(ctx)
	}
	return out, err
}

// each calls fn for every row that op lists, page by page, with no transaction open.
func each[In any](ctx context.Context, r *row, op sql.Operation[In, status], from func(after string) In, fn func(status) error) error {
	for after := ""; ; {
		var page []status
		if err := r.db.InTx(ctx, func(tx sql.Tx) (err error) { page, err = sql.ExecList(ctx, tx, op, from(after)); return err }); err != nil {
			return err
		}
		for _, s := range page {
			if err := fn(s); err != nil {
				return err
			}
			after = s.Agent
		}
		if len(page) < batch {
			return nil
		}
	}
}

// judge moves the agent of s, whose state was read with it, to where its last call puts it:
// silent when that is before limit, and polling otherwise. One that is deaf lapses once its telemetry
// ends too, and stays deaf while nobody can tell.
func (r *row) judge(ctx context.Context, s status, limit time.Time, p fleet.Probe, out *fleet.SweepReport) error {
	to := polling
	if s.LastSeen.Before(limit) {
		to = lapsed
		if s.State == deaf && p.Arriving == nil {
			return nil
		}
		// One that said that it stops left telemetry of its last minutes behind.
		if p.Arriving != nil && !s.Stopped {
			if arriving, err := p.Arriving(ctx, s.Agent); err != nil && s.State == deaf {
				return nil
			} else if err != nil {
				r.log.Warn("whether the telemetry of a silent agent arrives is not known, so it has lapsed", "agent", s.Agent, "error", err)
			} else if arriving {
				to = deaf
			}
		}
	}
	if to == s.State {
		return nil
	}
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		now, err := sql.Exec(ctx, tx, judge, judged{s.Agent, r.now()})
		if there, err := absent(err); err != nil || !there {
			return err
		}
		if now.State != s.State || now.LastSeen.Before(limit) != (to != polling) {
			return nil // it was heard, revoked or judged since: the next sweep sees it as it is then
		}
		if _, err := sql.Exec(ctx, tx, setState, inState{s.Agent, to}); err != nil {
			return err
		}
		topic, n := fleet.Lapsed, &out.Lapsed
		switch {
		case to == deaf:
			topic, n = fleet.Deaf, &out.Deaf
		case to == polling && s.State == isNew:
			return nil
		case to == polling:
			topic, n = fleet.Recovered, &out.Recovered
		}
		*n++
		return r.say(tx, topic, s.Agent)
	})
}

// abandon removes the agent of s, which was never heard, where its enrolment was cut off a day ago
// before it got a client (ADR-068 decision 5).
func (r *row) abandon(ctx context.Context, s status, p fleet.Probe, out *fleet.SweepReport) error {
	if p.HasClient == nil {
		return nil
	}
	var a agentRow
	if err := r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		a, err = sql.Exec(ctx, tx, getAgent, ofID{s.Agent})
		_, err = absent(err)
		return err
	}); err != nil {
		return err
	}
	if a.ID == "" || r.now().Sub(a.Last) < noClientAfter {
		return nil
	}
	if has, err := p.HasClient(ctx, a.ID); err != nil {
		r.log.Warn("whether an agent has a client is not known, so it stays", "agent", a.ID, "error", err)
		return nil
	} else if has {
		return nil
	}
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		// The time is in the key: an enrolment that matched the agent meanwhile keeps it.
		_, err := sql.Exec(ctx, tx, dropAgent, enrolledAt{a.ID, a.Last})
		if there, err := absent(err); err != nil || !there {
			return err
		}
		if _, err := sql.Exec(ctx, tx, dropStatus, ofAgent{a.ID}); err != nil {
			return err
		}
		out.Removed++
		return r.record(ctx, tx, fleet.Removed, a.ID)
	})
}

// collect removes the compositions that no agent has. One that is removed while an agent gets it
// is made again when that agent asks for its content.
func (r *row) collect(ctx context.Context) (n int, err error) {
	before := r.now().Add(-unusedAfter)
	for last := ""; ; {
		var page []composedBefore
		if err := r.db.InTx(ctx, func(tx sql.Tx) (err error) {
			if page, err = sql.ExecList(ctx, tx, listComposed, composedBefore{last, before}); err != nil {
				return err
			}
			for _, c := range page {
				used, err := sql.Exec(ctx, tx, countServing, ofKey{c.Key})
				if err != nil {
					return err
				}
				if used > 0 {
					continue
				}
				if _, err := sql.Exec(ctx, tx, dropComposition, ofKey{c.Key}); err != nil {
					if _, err := absent(err); err != nil {
						return err
					}
					continue
				}
				n++
			}
			return nil
		}); err != nil {
			return n, err
		}
		if len(page) < batch {
			return n, nil
		}
		last = page[len(page)-1].Key
	}
}
