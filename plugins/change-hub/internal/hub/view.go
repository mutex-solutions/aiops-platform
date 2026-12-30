// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// view is what the row provides under changes.
type view struct{ r *row }

func (v view) Propose(ctx context.Context, by identities.Caller, p changes.Plan) (changes.Change, error) {
	r := v.r
	h, leave, err := r.enter(ctx)
	defer leave()
	switch {
	case err != nil:
	case by.Tenant() != h.Tenant() || by.Subject() == "":
		err = changes.ErrCaller
	case p.RollbackOf != "":
		err = fmt.Errorf("%w: the ledger alone asks for a rollback", changes.ErrPlan)
	default:
		if err = p.Check(); err == nil {
			err = request(held{Change: changes.Change{Plan: p, Tier: p.Tier, Requester: by.Subject()}}).Check()
		}
	}
	if errors.Is(err, approval.ErrRequest) {
		err = fmt.Errorf("%w: %w", changes.ErrPlan, err)
	}
	if err != nil {
		return changes.Change{}, err
	}
	var c held
	if err := r.write(ctx, func(u *unit) (err error) { c, err = u.add(p.Clone(), by.Subject(), p.Tier); return err }); err != nil {
		return changes.Change{}, err
	}
	// It is on the books now, so an error of this read would only make the caller propose it twice.
	if now, err := r.get(ctx, c.ID); err == nil {
		c = now
	}
	return c.Change, nil
}

// The reasons of a dispatch that stopped, beside those that name the rows of the gate.
const (
	noQuorum = "the quorum of the approval does not hold any more"
	newPlan  = "the plan is not the approved one any more"
)

func (v view) Dispatch(ctx context.Context, id string, fresh changes.Plan) (changes.ChangeToken, error) {
	r := v.r
	h, leave, err := r.enter(ctx)
	defer leave()
	if err == nil {
		err = fresh.Check()
	}
	if err != nil {
		return "", err
	}
	fresh = fresh.Clone()
	c, err := r.get(ctx, id)
	switch {
	case err != nil:
		return "", err
	case c.State != changes.Approved:
		return "", fmt.Errorf("%w: it is %s", changes.ErrState, c.State)
	case !fresh.Remakes(c.Plan):
		return "", fmt.Errorf("%w: it is not the plan of this change made again", changes.ErrPlan)
	}
	digest, approved, ticket, tier := fresh.Digest(), c.Plan.Digest(), "", c.Tier
	why := newPlan
	if digest != approved {
		tier = max(tier, fresh.Tier)
	} else if why, ticket, tier, err = r.stops(ctx, c, fresh); err != nil {
		return "", err
	}
	token := changes.ChangeToken("")
	nonce := rand.Text()
	if err := r.write(ctx, func(u *unit) error {
		now, err := u.hold(id)
		switch {
		case err != nil:
			return err
		// The move refuses another state too, as the table has none from applying to applying.
		case now.State != changes.Approved || now.ticket != c.ticket || now.Plan.Digest() != approved: // another dispatch came first
			return fmt.Errorf("%w: it is %s", changes.ErrState, now.State)
		}
		now.Plan, now.Tier = fresh, tier
		if why != "" {
			return u.back(&now, why, ticket)
		}
		at := r.now()
		now.token, now.ends, now.seen = nonce, at.Add(r.cfg.TokenTTL), at
		if err := r.keys.rotate(at, r.cfg.RotateEvery); err != nil {
			return err
		}
		if token, err = r.keys.sign(claims{Tenant: h.Tenant(), ID: id, Digest: digest[:], Ends: now.ends, Nonce: nonce}); err != nil {
			return err
		}
		if err := u.job(WatchKind, id, nonce, at.Add(watchEvery)); err != nil {
			return err
		}
		return u.move(&now, changes.Applying, "", "")
	}); err != nil {
		return "", err
	}
	if why != "" {
		return "", fmt.Errorf("%w: %s", changes.ErrReturned, why)
	}
	r.open.add(nonce, call{h, id, r})
	return token, nil
}

// stops says why c, whose plan is still the approved one, may not be applied now: the quorum is asked
// again, and then the gate. The change then goes back to ticket, or to a new one for "", at the tier.
// why is "" where nothing stops it.
func (r *row) stops(ctx context.Context, c held, fresh changes.Plan) (why, ticket string, tier int, err error) {
	t, err := r.approval.Recheck(ctx, c.ticket)
	if err != nil {
		return "", "", 0, fmt.Errorf("change-hub: the approval cannot be checked again: %w", err)
	}
	if t.State != approval.Approved || t.Digest != fresh.Digest() {
		if t.State == approval.Open && t.Digest == fresh.Digest() {
			ticket = t.ID // it waits for votes again
		}
		return noQuorum, ticket, c.Tier, nil
	}
	ruling, who, err := r.judge(ctx, c.Request(fresh))
	switch {
	case err != nil:
		return "", "", 0, fmt.Errorf("change-hub: the gate cannot be asked: %w", err)
	case ruling == changes.Allow || ruling == changes.Raise && t.Tier >= fresh.RaisedTier(): // which people voted on
		return "", "", c.Tier, nil
	case ruling == changes.Raise:
		return "change/pre-dispatch asks for a higher tier, by the word " + who, "", fresh.RaisedTier(), nil
	}
	return "change/pre-dispatch denies it, by the word " + who, "", c.Tier, nil
}

// is reports whether c waits for the report of the call that t is for.
func (c held) is(t claims) bool {
	digest := c.Plan.Digest()
	return c.State == changes.Applying && c.token != "" && c.token == t.Nonce && string(digest[:]) == string(t.Digest)
}

// spent is the answer for a token whose call has ended, or that its change does not know.
func spent(err error) error {
	if err == nil || errors.Is(err, changes.ErrUnknown) {
		return fmt.Errorf("%w: it is spent", changes.ErrToken)
	}
	return err
}

func (v view) Check(ctx context.Context, t changes.ChangeToken) (changes.Claims, error) {
	h, leave, err := v.r.enter(ctx)
	defer leave()
	if err != nil {
		return changes.Claims{}, err
	}
	of, ok := v.r.keys.read(t)
	if !ok || of.Tenant != h.Tenant() {
		return changes.Claims{}, changes.ErrToken
	}
	c, err := v.r.get(ctx, of.ID)
	if err != nil || !c.is(of) {
		return changes.Claims{}, spent(err)
	}
	if now := v.r.now(); !now.Before(of.Ends) || !now.Before(c.ends) {
		return changes.Claims{}, fmt.Errorf("%w: it expired", changes.ErrToken)
	}
	return changes.Claims{ChangeID: c.ID, Digest: c.Plan.Digest(), Action: c.Plan.Action, Target: c.Plan.Target, Rollback: c.Plan.RollbackOf != "", Expires: c.ends}, nil
}

func (v view) Report(ctx context.Context, t changes.ChangeToken, o changes.Outcome) error {
	r := v.r
	h, leave, err := r.enter(ctx)
	defer leave()
	if err == nil {
		err = o.Check()
	}
	if err != nil {
		return err
	}
	of, ok := r.keys.read(t)
	if !ok || of.Tenant != h.Tenant() {
		return changes.ErrToken
	}
	if o.Reason != "" {
		o.Reason = r.words(ctx, o.Reason)
	}
	if err := r.write(ctx, func(u *unit) error {
		c, err := u.hold(of.ID)
		if err != nil || !c.is(of) {
			return spent(err)
		}
		switch o.Result {
		case changes.ResultApplied:
			doc, err := json.Marshal(o.Receipt)
			if err == nil {
				_, err = sql.Exec(u.ctx, u.tx, addReceipt, receiptRow{c.ID, c.token, string(doc), r.now()})
			}
			if err == nil {
				err = u.job(VerifyKind, c.ID, "", r.now())
			}
			if err != nil {
				return err
			}
			return u.move(&c, changes.Applied, "", "")
		case changes.ResultRefused:
			u.foreign = true
			return u.back(&c, o.Reason, "")
		case changes.ResultFailed:
			u.foreign = true
			return u.fail(&c, o.Reason)
		}
		return u.conclude(&c, changes.VerdictUncertain, changes.ExecutorLost)
	}); err != nil {
		return err
	}
	r.open.drop(of.Nonce)
	return nil
}

// Withdraw denies the change first and gives its ticket back once that is committed, as the job of the
// change does where this process does not come to it.
func (v view) Withdraw(ctx context.Context, id, by, reason string) error {
	r := v.r
	_, leave, err := r.enter(ctx)
	defer leave()
	if err != nil {
		return err
	}
	return r.write(ctx, func(u *unit) error {
		c, err := u.hold(id)
		switch {
		case err != nil || c.State == changes.Denied || c.State == changes.Expired:
			return err
		case c.State.Wrote():
			return fmt.Errorf("%w: it is %s, and is not taken back", changes.ErrState, c.State)
		case c.State != changes.PendingApproval: // the one state that a change is denied from
			if err := u.move(&c, changes.PendingApproval, "", by); err != nil {
				return err
			}
		}
		if err := u.later(id); err != nil {
			return err
		}
		c.back = true
		return u.move(&c, changes.Denied, reason, by)
	})
}

func (v view) Get(ctx context.Context, id string) (changes.Change, error) {
	_, leave, err := v.r.enter(ctx)
	defer leave()
	if err != nil {
		return changes.Change{}, err
	}
	c, err := v.r.get(ctx, id)
	return c.Change, err
}

func (v view) Told(ctx context.Context, id string) (changes.Candidate, error) {
	x, err := v.external(ctx, id)
	if err != nil {
		return changes.Candidate{}, err
	}
	return x.candidate()
}

func (v view) external(ctx context.Context, id string) (x externalRow, err error) {
	_, leave, err := v.r.enter(ctx)
	defer leave()
	if err != nil {
		return x, err
	}
	err = v.r.db.InTx(ctx, func(tx sql.Tx) error {
		var err error
		x, err = sql.Exec(ctx, tx, getExternal, ofID{id})
		if errors.Is(err, sql.ErrNotFound) {
			return fmt.Errorf("%w: %q", changes.ErrUnknown, id)
		}
		return err
	})
	return x, err
}

// List reads the ids that f names a page at a time, and then each change.
//
// ponytail: that is up to three queries for each change of the answer. Join them in one operation
// when a list of the console shows it.
func (v view) List(ctx context.Context, f changes.Filter) (out []changes.Change, err error) {
	_, leave, err := v.r.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	err = v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if f.After != "" {
			if _, err := sql.Exec(ctx, tx, getChange, ofID{f.After}); errors.Is(err, sql.ErrNotFound) {
				return fmt.Errorf("%w: %q", changes.ErrUnknown, f.After)
			} else if err != nil {
				return err
			}
		}
		// Each query gives its ids the newest first; those of several states are merged below.
		queries := []func(string) ([]ofID, error){func(under string) ([]ofID, error) { return sql.ExecList(ctx, tx, listChanges, below{under}) }}
		if f.RollbackOf != "" {
			queries[0] = func(under string) ([]ofID, error) {
				return sql.ExecList(ctx, tx, listRollbacks, belowRollback{under, f.RollbackOf})
			}
		} else if len(f.States) > 0 {
			queries = nil
			for _, s := range slices.Compact(slices.Sorted(slices.Values(f.States))) {
				queries = append(queries, func(under string) ([]ofID, error) {
					return sql.ExecList(ctx, tx, listInState, belowState{under, string(s)})
				})
			}
		}
		for _, q := range queries {
			n := 0
			for under := cmp.Or(f.After, newest); n < limit; {
				ids, err := q(under)
				if err != nil {
					return err
				}
				for _, x := range ids {
					c, err := load(ctx, tx, x.ID)
					if err != nil {
						return err
					}
					if under = x.ID; n < limit && (len(f.States) == 0 || slices.Contains(f.States, c.State)) {
						out, n = append(out, c.Change), n+1
					}
				}
				if len(ids) < page {
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b changes.Change) int { return cmp.Compare(b.ID, a.ID) })
	return out[:min(len(out), limit)], nil
}
