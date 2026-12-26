// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type (
	externalRow struct {
		ID       string    `sql:"id"`
		Source   string    `sql:"source"`
		App      string    `sql:"app"`
		Revision string    `sql:"revision"`
		Outcome  string    `sql:"outcome"`
		Actor    string    `sql:"actor_kind"`
		Summary  string    `sql:"summary"`
		Targets  string    `sql:"targets"` // a JSON list
		At       time.Time `sql:"at"`
	}
	targetRow struct {
		Entity   string    `sql:"entity"`
		ChangeID string    `sql:"change_id"`
		External bool      `sql:"external"`
		At       time.Time `sql:"at"`
	}
	onEntity struct {
		Entity   string `sql:"entity"`
		ChangeID string `sql:"change_id"`
	}
	sinceOn struct {
		Entity string    `sql:"entity"`
		At     time.Time `sql:"at"`
	}
)

var (
	putExternal = sql.Upsert[externalRow, none]("put_external_change", "external_change", []string{"id"})
	getExternal = sql.Get[ofID, externalRow]("get_external_change", "external_change", []string{"id"})
	putTarget   = sql.Upsert[targetRow, none]("put_change_target", "change_target", []string{"entity", "change_id"})
	dropTarget  = sql.Delete[onEntity, none]("drop_change_target", "change_target", []string{"entity", "change_id"})
	listTargets = sql.List[sinceOn, targetRow]("list_change_targets", "change_target", []sql.Filter{{Column: "entity", Op: sql.FilterEqual}, {Column: "at", Op: sql.FilterGreaterOrEqual}},
		[]sql.Order{{Column: "at", Desc: true}, {Column: "change_id"}}, changes.MaxCandidates)
	listLanded = sql.List[sinceOn, targetRow]("list_landed_changes", "change_target", []sql.Filter{{Column: "entity", Op: sql.FilterEqual}, {Column: "at", Op: sql.FilterLessOrEqual}},
		[]sql.Order{{Column: "at", Desc: true}, {Column: "change_id"}}, changes.MaxLanded+1)
)

// lands files a change under what it is on, once it writes to it.
func lands(ctx context.Context, tx sql.Tx, id string, external bool, targets []entity.Ref, at time.Time) error {
	for _, r := range changes.Places(targets) {
		if _, err := sql.Exec(ctx, tx, putTarget, targetRow{r.String(), id, external, at}); err != nil {
			return err
		}
	}
	return nil
}

// left takes back what lands filed for a call that wrote nothing.
func left(ctx context.Context, tx sql.Tx, id string, targets []entity.Ref) error {
	for _, r := range changes.Places(targets) {
		if _, err := sql.Exec(ctx, tx, dropTarget, onEntity{r.String(), id}); err != nil && !errors.Is(err, sql.ErrNotFound) {
			return err
		}
	}
	return nil
}

// harvests records what the senders of changes tell of, while there is a provider of signals. The
// ledger of what the platform writes needs none.
func (r *row) harvests(w *kernel.Context) error {
	reg := signals.Key.Of(w)
	return r.events.Subscribe(w, signals.TopicReceived, func(ctx context.Context, e events.Event) error {
		var said signals.Received
		if err := json.Unmarshal(e.Payload, &said); err != nil {
			return fmt.Errorf("change-hub: the event %s does not read: %w", e.ID, err)
		}
		if said.Changes == 0 {
			return nil
		}
		g, err := reg.Group(ctx, said.Group)
		if errors.Is(err, signals.ErrUnknown) {
			return nil // it is older than any payload that is kept
		}
		if err != nil {
			return err
		}
		return r.db.InTx(ctx, func(tx sql.Tx) error {
			for _, s := range g.Signals {
				if s.Kind == signals.Change && s.Change != nil {
					if err := r.external(ctx, tx, s); err != nil {
						return fmt.Errorf("change-hub: the change %s of a sender: %w", s.ID, err)
					}
				}
			}
			return nil
		})
	})
}

// external writes the change of a sender and tells of it. One that it tells again has the id of its signal, and may
// name more of what it landed on. Who made it is for this row to say: automation, for the families
// of the row to which the controllers and the pipelines of a site post, and nobody known for the rest,
// whatever the payload says.
//
// ponytail: no row is ever dropped but with its tenant. A job that drops those which are older than any
// lookback joins when a tenant has a million of them.
func (r *row) external(ctx context.Context, tx sql.Tx, s signals.Stored) error {
	sum := sha256.Sum256([]byte(s.ID))
	id, at := "ext-"+hex.EncodeToString(sum[:8]), s.StartsAt
	if at.IsZero() || at.After(s.Seen) { // the clock of a sender may be ahead
		at = s.Seen
	}
	at = at.UTC().Truncate(time.Microsecond)
	actor := changes.Unknown
	if strings.HasPrefix(s.Family, "gitops") {
		actor = changes.Automation
	}
	targets, err := json.Marshal(slices.Clone(s.Targets))
	if err != nil {
		return err
	}
	c := s.Change
	x := externalRow{id, words(c.Source, 100), words(c.App, 200), words(c.Revision, 100), string(c.Outcome), string(actor), words(c.Summary, 1000), string(targets), at}
	if _, err := sql.Exec(ctx, tx, putExternal, x); err != nil {
		return err
	}
	if err := lands(ctx, tx, id, true, s.Targets, at); err != nil {
		return err
	}
	told, err := x.candidate()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(told)
	if err != nil {
		return err
	}
	return r.events.EmitTx(tx, events.Event{Topic: changes.TopicTold, Payload: payload})
}

// words is s as one line of text of most bytes at most.
func words(s string, most int) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")), " ")
	if len(s) > most {
		s = strings.ToValidUTF8(s[:most], "")
	}
	return s
}

func (x externalRow) candidate() (changes.Candidate, error) {
	c := changes.Candidate{ID: x.ID, Source: x.Source, Actor: changes.ActorKind(x.Actor), Start: x.At.UTC(), Outcome: x.Outcome, Summary: strings.TrimSpace(x.App + " at the revision " + x.Revision)}
	if x.Summary != "" {
		c.Summary += ": " + x.Summary
	}
	return c, json.Unmarshal([]byte(x.Targets), &c.Targets)
}

// Candidates reads the newest changes on each thing that the scope names, the nearest first, until the
// list is full (05-c3-pillars.md section 5.2; ADR-030 decision 6).
func (v view) Candidates(ctx context.Context, s changes.Scope) (out changes.Candidates, err error) {
	r := v.r
	_, leave, err := r.enter(ctx)
	defer leave()
	if err != nil {
		return out, err
	}
	if s.Began.IsZero() {
		s.Began = r.now()
	}
	out.Since = s.Began.UTC().Add(-r.cfg.CandidateLookback).Truncate(time.Microsecond)
	near := s.Near()
	err = r.db.InTx(ctx, func(tx sql.Tx) error {
		had := map[string]bool{}
		for _, m := range changes.Matches() {
			var found []targetRow
			for _, on := range near[m] {
				rows, err := sql.ExecList(ctx, tx, listTargets, sinceOn{on.String(), out.Since})
				if err != nil {
					return err
				}
				found = append(found, rows...)
			}
			slices.SortFunc(found, func(a, b targetRow) int {
				if n := b.At.Compare(a.At); n != 0 {
					return n
				}
				return strings.Compare(a.ChangeID, b.ChangeID)
			})
			for _, x := range found {
				if len(out.List) == changes.MaxCandidates {
					return nil
				}
				if had[x.ChangeID] {
					continue
				}
				had[x.ChangeID] = true
				c, err := candidate(ctx, tx, x)
				if err != nil {
					return err
				}
				c.Match = m
				out.List = append(out.List, c)
			}
		}
		return nil
	})
	if err != nil {
		return changes.Candidates{}, err
	}
	return out, nil
}

// Landed reads the newest changes on the thing up to the end of the window, and leaves out those from
// before its start: a query has one bound for a column.
func (v view) Landed(ctx context.Context, w changes.Window) (out changes.Landed, err error) {
	r := v.r
	_, leave, err := r.enter(ctx)
	defer leave()
	if err != nil {
		return out, err
	}
	if err := w.Check(); err != nil {
		return out, err
	}
	err = r.db.InTx(ctx, func(tx sql.Tx) error {
		out = changes.Landed{}
		rows, err := sql.ExecList(ctx, tx, listLanded, sinceOn{w.On.String(), w.To.UTC()})
		if err != nil {
			return err
		}
		for _, x := range rows {
			if x.At.Before(w.From) {
				return nil
			}
			if out.More = len(out.List) == w.Limit; out.More {
				return nil
			}
			c, err := candidate(ctx, tx, x)
			if err != nil {
				return err
			}
			out.List = append(out.List, c)
		}
		return nil
	})
	if err != nil {
		return changes.Landed{}, err
	}
	return out, nil
}

// The target shows the last write. Calls are filed at dispatch, not at receipt. Where they
// overlap either may have written last, so a rollback could undo both.
func (u *unit) superseded(c held) (bool, error) {
	rows, err := sql.ExecList(u.ctx, u.tx, listLanded, sinceOn{c.Plan.Target.String(), u.r.now().Add(maxTokenTTL)})
	if err != nil {
		return false, err
	}
	var start time.Time
	for _, x := range rows { // newest dispatch first
		if x.At.Add(maxTokenTTL + longest).Before(start) {
			return false, nil // even the longest call had ended before this dispatch
		}
		if x.External {
			continue
		}
		if x.ChangeID == c.ID {
			start = x.At
			continue
		}
		if start.IsZero() || x.At.Equal(start) {
			return true, nil
		}
		receipts, err := sql.ExecList(u.ctx, u.tx, getReceipt, ofChange{x.ChangeID})
		if err != nil {
			return false, err
		}
		if len(receipts) > 0 {
			if !receipts[0].At.Before(start) {
				return true, nil
			}
			continue
		}
		// A failed or lost call has no receipt. Its end bounds when it may have written.
		other, err := sql.Exec(u.ctx, u.tx, getChange, ofID{x.ChangeID})
		if err != nil {
			return false, err
		}
		state := changes.State(other.State)
		if state == changes.Applying || state.Wrote() && !other.UpdatedAt.Before(start) {
			return true, nil
		}
	}
	return start.IsZero() || len(rows) > changes.MaxLanded, nil // the page may have left out an overlapping call
}

func candidate(ctx context.Context, tx sql.Tx, x targetRow) (changes.Candidate, error) {
	if x.External {
		e, err := sql.Exec(ctx, tx, getExternal, ofID{x.ChangeID})
		if err != nil {
			return changes.Candidate{}, err
		}
		return e.candidate()
	}
	c, err := load(ctx, tx, x.ChangeID)
	return c.Candidate(x.At.UTC()), err
}
