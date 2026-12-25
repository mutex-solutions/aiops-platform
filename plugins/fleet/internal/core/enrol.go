// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// newID returns <tenant>.<uuid>, with a UUID of version 4 (ADR-068 decision 2).
func newID(tenant string) string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%s.%x-%x-%x-%x-%x", tenant, b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Enrol implements fleet.Fleet.
func (v view) Enrol(ctx context.Context, f fleet.EnrolFacts) (out fleet.Enrolment, err error) {
	h, leave, err := v.r.enter(ctx)
	if err != nil {
		return out, err
	}
	defer leave()
	if err := f.Check(); err != nil {
		return out, err
	}
	free, err := alone(ctx, v.r.enrolling)
	if err != nil {
		return out, err
	}
	defer free()
	err = v.r.db.InTx(ctx, func(tx sql.Tx) error { out, err = v.r.enrol(ctx, tx, h, f); return err })
	if err != nil {
		return fleet.Enrolment{}, err
	}
	return out, nil
}

func (r *row) enrol(ctx context.Context, tx sql.Tx, h tenants.Handle, f fleet.EnrolFacts) (out fleet.Enrolment, err error) {
	now := r.now()
	var matches []agentRow
	if !f.New && f.Kind == fleet.Host && f.MachineID != "" && f.Hostname != "" {
		if matches, err = sql.ExecList(ctx, tx, matchAgents, sameMachine{f.MachineID, f.Hostname, string(f.Kind), active}); err != nil {
			return out, err
		}
	}
	if out.Matched = len(matches) == 1; out.Matched {
		out.AgentID = matches[0].ID
		_, err := sql.Exec(ctx, tx, touchAgent, enrolledAt{out.AgentID, now}) // Confirm does the rest
		return out, err
	}
	out.AgentID = newID(h.Tenant())
	attrs := f.Attributes
	if attrs == nil {
		attrs = map[string]string{}
	}
	if _, err := sql.Exec(ctx, tx, addAgent, agentRow{ID: out.AgentID, Name: f.Name(), Machine: f.MachineID, Kind: string(f.Kind), Status: active, Facts: encode(f), EnrolledAt: now, Last: now}); err != nil {
		return out, err
	}
	if _, err := sql.Exec(ctx, tx, addStatus, newStatus{out.AgentID, isNew, encode(attrs)}); err != nil {
		return out, err
	}
	return out, r.enrolled(ctx, tx, out, f)
}

func (r *row) enrolled(ctx context.Context, tx sql.Tx, e fleet.Enrolment, f fleet.EnrolFacts) error {
	return r.record(ctx, tx, fleet.Enrolled, e.AgentID, "kind", string(f.Kind), "matched", strconv.FormatBool(e.Matched), "token", f.Token)
}

// Confirm implements fleet.Fleet.
func (v view) Confirm(ctx context.Context, id string, f fleet.EnrolFacts) error {
	if err := f.Check(); err != nil {
		return err
	}
	return v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) error {
		a, err := sql.Exec(ctx, tx, getAgent, ofID{id})
		if there, err := absent(err); err != nil {
			return err
		} else if !there {
			return fmt.Errorf("%w: %s", fleet.ErrNotFound, id)
		}
		if a.Status == revoked {
			return fmt.Errorf("%w: %s", fleet.ErrRevoked, id)
		}
		now := v.r.now()
		if _, err := sql.Exec(ctx, tx, enrolAgain, enrolledAgain{id, encode(f), now}); err != nil {
			return err
		}
		s, err := sql.Exec(ctx, tx, getStatus, ofAgent{id})
		if err != nil {
			return err
		}
		attrs, err := attributes(s.Remote)
		if err != nil {
			return err
		}
		maps.Copy(attrs, f.Attributes)
		if _, err := sql.Exec(ctx, tx, giveRemote, remote{id, encode(attrs)}); err != nil {
			return err
		}
		if err := v.r.enrolled(ctx, tx, fleet.Enrolment{AgentID: id, Matched: true}, f); err != nil || s.LastSeen == nil || now.Sub(*s.LastSeen) > fleet.InactiveAfter {
			return err
		}
		return v.r.say(tx, fleet.ReEnrolled, id, "address", f.Address, "token", f.Token)
	})
}

// Revoke implements fleet.Fleet.
func (v view) Revoke(ctx context.Context, id string) error {
	return v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) error {
		a, err := sql.Exec(ctx, tx, getAgent, ofID{id})
		if there, err := absent(err); err != nil {
			return err
		} else if !there {
			return fmt.Errorf("%w: %s", fleet.ErrNotFound, id)
		}
		if a.Status == revoked {
			return nil
		}
		if _, err := sql.Exec(ctx, tx, endAgent, inStatus{id, revoked}); err != nil {
			return err
		}
		s, err := sql.Exec(ctx, tx, getStatus, ofAgent{id})
		if err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, setState, inState{id, ended}); err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, tx, putServing, serving{Agent: id, Hash: s.Hash}); err != nil { // its composition is of no use to it
			return err
		}
		return v.r.record(ctx, tx, fleet.Revoked, id)
	})
}

// Agents implements fleet.Fleet.
func (v view) Agents(ctx context.Context, q fleet.AgentQuery) (out []fleet.Agent, err error) {
	now := v.r.now
	err = v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) error {
		if q.Limit < 0 || q.Limit > fleet.MaxPage {
			return fmt.Errorf("%w: a page of %d agents", fleet.ErrInvalid, q.Limit)
		}
		var rows []agentRow
		var states []status
		if q.ID != "" {
			a, err := sql.Exec(ctx, tx, getAgent, ofID{q.ID})
			if there, err := absent(err); err != nil || !there {
				return err
			}
			s, err := sql.Exec(ctx, tx, getStatus, ofAgent{q.ID})
			if err != nil {
				return err
			}
			rows, states = []agentRow{a}, []status{s}
		} else {
			// The two tables hold a row for each agent, so the pages are of the same ones.
			//
			// ponytail: it reads the largest page and returns the first of it.
			if rows, err = sql.ExecList(ctx, tx, listAgents, ofID{q.After}); err != nil {
				return err
			}
			if states, err = sql.ExecList(ctx, tx, listStatus, ofAgent{q.After}); err != nil {
				return err
			}
			rows = rows[:min(len(rows), cmp.Or(q.Limit, 100))]
		}
		of := map[string]status{}
		for _, s := range states {
			of[s.Agent] = s
		}
		for _, a := range rows {
			s, ok := of[a.ID]
			if !ok { // it was removed between the two reads, and stays in the page, whose length says whether it is the last
				s = status{Remote: "{}", Local: "{}"}
			}
			agent := fleet.Agent{ID: a.ID, Name: a.Name, Entity: fleet.Kind(a.Kind).Entity(a.ID, a.Name), Revoked: a.Status == revoked, EnrolledAt: a.EnrolledAt.UTC(),
				Version: s.Version, Inactive: true, Config: fleet.ConfigStatus{State: fleet.ConfigState(s.Config), Error: s.Error}, ServedHash: s.Hash, Withheld: s.Withheld}
			if s.LastSeen != nil {
				agent.LastSeen, agent.Inactive = s.LastSeen.UTC(), now().Sub(*s.LastSeen) > fleet.InactiveAfter
			}
			var errs [3]error
			errs[0] = json.Unmarshal([]byte(a.Facts), &agent.Facts)
			agent.RemoteAttributes, errs[1] = attributes(s.Remote)
			agent.LocalAttributes, errs[2] = attributes(s.Local)
			if err := errors.Join(errs[:]...); err != nil {
				return fmt.Errorf("fleet: the row of %s: %w", a.ID, err)
			}
			out = append(out, agent)
		}
		return nil
	})
	return out, err
}

// EffectiveConfigs implements fleet.Fleet.
func (v view) EffectiveConfigs(ctx context.Context, id string, limit int) (out []fleet.Effective, err error) {
	err = v.r.in(ctx, func(_ tenants.Handle, tx sql.Tx) error {
		if limit < 1 {
			return fmt.Errorf("%w: %d configurations", fleet.ErrInvalid, limit)
		}
		rows, err := sql.ExecList(ctx, tx, listEffective, ofAgent{id})
		for _, e := range rows[:min(limit, len(rows))] {
			out = append(out, fleet.Effective{At: e.At.UTC(), Body: e.Body})
		}
		return err
	})
	return out, err
}
