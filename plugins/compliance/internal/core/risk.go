// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// tier is that of a decision on a risk: it writes to no target, and one other person signs it. A
// tenant raises it by the action class in the tier table of approval.
const tier = 1

// stamp begins the id of a decision, so that ids sort by time.
func stamp(at time.Time) string { return fmt.Sprintf("%013x", at.UnixMilli()) }

func (v view) Request(ctx context.Context, by identities.Caller, q compliance.RiskRequest) (compliance.Decision, error) {
	r := v.r
	fail := func(err error) (compliance.Decision, error) { return compliance.Decision{}, err }
	f, err := v.Finding(ctx, q.Finding)
	if err != nil && !errors.Is(err, compliance.ErrUnknown) {
		return fail(err)
	}
	now := r.clk.Now().UTC().Truncate(time.Millisecond)
	q.Expires = q.Expires.UTC().Truncate(time.Second)
	switch cerr := compliance.CheckCaller(tenantOf(ctx), by); {
	case cerr != nil:
		return fail(cerr)
	case q.Check(now) != nil:
		return fail(q.Check(now))
	case err != nil:
		return fail(err)
	case !f.Open:
		return fail(fmt.Errorf("%w: the finding is closed", compliance.ErrRequest))
	case f.Entity == (entity.Ref{}):
		return fail(fmt.Errorf("%w: the finding names no resource that a person could be asked about", compliance.ErrRequest))
	}
	floor := r.floor.Load()
	if floor == nil {
		return fail(compliance.ErrNoSignOff)
	}
	text, err := json.Marshal(struct {
		compliance.RiskRequest
		Requester string `json:"requester"`
	}{q, by.Subject()})
	if err != nil {
		return fail(err)
	}
	// Whoever signs reads the same request on the ticket.
	says := approval.Matter{Kind: approval.ForRisk, ID: q.Finding, Says: [][2]string{{"decision", string(q.Risk) + " the risk"}, {"reason", q.Reason}, {"holds until", q.Expires.Format(time.RFC3339)}}}
	// The ticket binds to the digest of the whole request. The same one asked again has the ticket
	// that is open, which a decision may have already.
	t, err := (*floor).Request(ctx, approval.Request{Digest: sha256.Sum256(text), ActionClass: string(q.Risk) + "-risk", Targets: []entity.Ref{f.Entity}, Tier: tier, Requester: by.Subject(), For: says})
	if err != nil {
		return fail(err)
	}
	if d, there, err := r.ofTicket(ctx, t.ID); err != nil || there {
		return d, err
	}
	var salt [6]byte
	_, _ = rand.Read(salt[:]) // it never fails
	d := compliance.Decision{ID: stamp(now) + hex.EncodeToString(salt[:]), RiskRequest: q, Requester: by.Subject(), Approval: t.ID, Standing: compliance.Requested, Asked: now}
	if err := r.in(ctx, func(tx sql.Tx) error {
		if err := r.step(ctx, tx, d, by.Subject()); err != nil {
			return err
		}
		if next, over := settled(d, t, now); over {
			d = next
			return r.step(ctx, tx, d, "")
		}
		return nil
	}); err != nil {
		if was, there, ferr := r.ofTicket(ctx, t.ID); ferr == nil && there { // the same request came twice at once
			return was, nil
		}
		return fail(err)
	}
	return d, nil
}

// step writes one step of d with its audit record. by is who made it, "" where this row read it from
// the ticket.
func (r *row) step(ctx context.Context, tx sql.Tx, d compliance.Decision, by string) error {
	doc, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if _, err := sql.Exec(ctx, tx, addDecision, decisionRow{Key: d.ID + "." + string(d.Standing), ID: d.ID, Step: string(d.Standing), Finding: d.Finding, Approval: d.Approval, Doc: string(doc)}); err != nil {
		return err
	}
	return r.audit.AppendTx(tx, audit.Record{Actor: by, Action: "risk." + string(d.Standing), Object: d.ID,
		Detail: map[string]string{"finding": d.Finding, "risk": string(d.Risk), "approval": d.Approval, "expires": d.Expires.Format(time.RFC3339)}})
}

// ofTicket returns the decision of a ticket as it stands.
func (r *row) ofTicket(ctx context.Context, ticket string) (d compliance.Decision, there bool, err error) {
	err = r.in(ctx, func(tx sql.Tx) error {
		steps, err := sql.ExecList(ctx, tx, stepsOfTicket, ofTicket{ticket})
		if err != nil || len(steps) == 0 {
			return err
		}
		all, err := merge(steps)
		if err == nil {
			d, there = all[0], true
		}
		return err
	})
	return d, there, err
}

// merge makes one decision of the steps of each, in the order of steps.
func merge(steps []decisionRow) (out []compliance.Decision, err error) {
	at := map[string]int{}
	for _, s := range steps {
		d, err := s.decision()
		if err != nil {
			return out, err
		}
		if i, there := at[s.ID]; !there {
			at[s.ID] = len(out)
			out = append(out, d)
		} else if out[i].Standing == compliance.Requested {
			out[i] = d
		}
	}
	return out, nil
}

// settled is d with what its ticket came to, and whether it came to anything.
func settled(d compliance.Decision, t approval.Ticket, now time.Time) (compliance.Decision, bool) {
	switch t.State {
	case approval.Approved:
		d.Standing = compliance.Signed
		for _, x := range t.Decisions {
			if x.Vote == approval.VoteApprove && !x.Void {
				d.SignedBy = append(d.SignedBy, x.Subject)
			}
		}
	case approval.Denied:
		d.Standing = compliance.Refused
	case approval.Expired:
		d.Standing = compliance.Lapsed
	default:
		return d, false
	}
	d.Settled = now
	return d, true
}

// signer is the plugin that alone may provide approval (00-decisions.md section 4.2).
const signer = "aiops/approval"

var errAway = errors.New("compliance: a decision waits for its ticket, and " + signer + ", which the composition has, is not active")

// settle writes what became of the tickets that decisions wait for. The quorum of an approval has to
// hold when it is written: afterwards the decision stands until it expires. It fails while a ticket
// cannot be read, since the control of a signature that goes unread fails and has an incident. Where
// the composition has no approval nobody can sign, and the decisions wait.
func (r *row) settle(ctx context.Context) error {
	var all map[string]compliance.Decision
	if err := r.in(ctx, func(tx sql.Tx) (err error) { all, err = r.standing(ctx, tx); return err }); err != nil {
		return err
	}
	maps.DeleteFunc(all, func(_ string, d compliance.Decision) bool { return d.Standing != compliance.Requested })
	if len(all) == 0 {
		return nil
	}
	if err := r.signs.Await(ctx); err != nil {
		return fmt.Errorf("compliance: approval: %w", err)
	}
	floor := r.floor.Load()
	if floor == nil && r.composed() {
		return errAway
	}
	if floor == nil {
		return nil
	}
	var errs []error
	for _, d := range sorted(all) {
		t, err := (*floor).Get(ctx, d.Approval)
		if err == nil && t.State == approval.Approved {
			t, err = (*floor).Recheck(ctx, d.Approval)
		}
		if errors.Is(err, approval.ErrUnknown) {
			t, err = approval.Ticket{State: approval.Expired}, nil
		}
		if err == nil {
			if next, over := settled(d, t, r.clk.Now().UTC().Truncate(time.Millisecond)); over {
				err = r.in(ctx, func(tx sql.Tx) error { return r.step(ctx, tx, next, "") })
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("compliance: the decision %s: %w", d.ID, err))
		}
	}
	return errors.Join(errs...)
}

// composed reports whether the committed composition has a row of approval that is to run here. With no
// generation yet nobody can tell, and it is true.
func (r *row) composed() bool {
	g, ok := r.rows.Committed(composition.ScopeProcess)
	is := func(x composition.Row) bool { return x.Plugin == signer }
	return !ok || slices.ContainsFunc(g.Rows, is) || slices.ContainsFunc(g.Unmounted, func(x composition.Row) bool { return is(x) && x.Denied })
}

func (v view) Decisions(ctx context.Context, finding string) (out []compliance.Decision, err error) {
	err = v.r.in(ctx, func(tx sql.Tx) error {
		var steps []decisionRow
		if finding == "" {
			steps, err = sql.ExecList(ctx, tx, lastSteps, none{})
		} else {
			steps, err = sql.ExecList(ctx, tx, stepsOfFinding, ofFinding{finding})
		}
		if err == nil {
			out, err = merge(steps)
		}
		return err
	})
	return out[:min(len(out), page)], err
}
