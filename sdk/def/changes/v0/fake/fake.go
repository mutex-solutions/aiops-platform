// SPDX-License-Identifier: Apache-2.0

// Package fake is the ledger of the changes definition in memory: it keeps the rules that the
// provider of the key owes, and its book outlives an activation, as the tables of a real one do.
// It has no approval, no clock and no checks of its own. A test decides an approval with Approve,
// Deny, Lapse and Revoke, ends what a token may wait for with Expire and Abandon, and gives the
// verdict of the checks with Conclude. A token is a random text, and nothing in it is signed. It
// imports the standard library, sdk/kernel, sdk/gate and definitions only.
package fake

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// life is how long a token is valid, and wait how long the listeners of the gate may take.
const (
	life = 5 * time.Minute
	wait = time.Second
)

// Fake is the ledger. Its own methods act on the book, whether an activation is there or not.
type Fake struct {
	calllog.Log
	rows calllog.Rows
	dir  calllog.Followed[tenants.Tenants]

	mu      sync.Mutex
	cur     *activation
	n       int // of changes made
	book    map[string][]*record
	landed  map[string][]changes.Candidate // what senders told of, by tenant
	tamper  func(changes.ChangeToken) changes.ChangeToken
	misread func(changes.Claims) changes.Claims
}

// record is a change with what the ledger knows of its approval and its open token.
type record struct {
	changes.Change
	revoked bool      // the quorum does not hold any more
	began   time.Time // of the last call
	open    *token    // of the call in flight
}

type token struct {
	text    changes.ChangeToken
	of      *activation // that signed it
	expires time.Time
}

type activation struct {
	f    *Fake
	act  *kernel.Context
	gate gate.Checker[changes.GateRequest, changes.Ruling]
}

// AskedPreDispatch is what a check of PreDispatch may ask, for a test of a listener of another
// process.
func AskedPreDispatch() changes.GateRequest {
	target, _ := entity.New(entity.Workload, "eu-1", "billing", "deployment", "api")
	return changes.GateRequest{Digest: [32]byte{1}, ActionClass: "rollout-restart", Targets: []entity.Ref{target}, Requester: "https://issuer.example.com#alice"}
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin. Where the root has a provider of tenants, that one says
// which listeners a check of the gate reaches; else all are asked for each tenant.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{book: map[string][]*record{}, landed: map[string][]changes.Candidate{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/changes-fake", Provides: []kernel.AnyKey{changes.Key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			f.dir.Follow(c, tenants.Key)
			a := &activation{f: f, act: c}
			a.gate = changes.PreDispatch.Bind(c, &f.rows, oneGeneration{})
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			f.lose(func(r *record) bool { return r.open.of != a }) // the tokens of before are void
			return changes.Key.Provide(c, ledger{a})
		}})
}

// oneGeneration is a composition with a committed generation of no row, so that the gate asks the
// listeners that it finds and expects none.
type oneGeneration struct{ composition.Reader }

func (oneGeneration) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{Scope: composition.ScopeProcess}, true
}

func (f *Fake) audience(ctx context.Context) ([]kernel.Audience, error) {
	if t := f.dir.Get(); t != nil {
		return (*t).Audience(ctx)
	}
	return []kernel.Audience{kernel.Unscoped}, nil
}

// Inventory returns nothing: nobody registers anything here.
func (*Fake) Inventory() []string { return nil }

// Changes returns every change of the tenant, the oldest first.
func (f *Fake) Changes(tenant string) (out []changes.Change) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.book[tenant] {
		out = append(out, r.Clone())
	}
	return out
}

// Approve gives the change of the tenant the quorum that it waits for.
func (f *Fake) Approve(tenant, id string) error {
	return f.with(tenant, id, func(r *record) error {
		if err := f.move(r, changes.Approved, ""); err != nil {
			return err
		}
		r.revoked = false
		if of := f.find(tenant, r.Plan.RollbackOf); of != nil && of.State == changes.Failed {
			return f.move(of, changes.RollingBack, "")
		}
		return nil
	})
}

// Deny ends the change that waits for its approval, and Lapse lets the time of the approval end.
func (f *Fake) Deny(tenant, id string) error {
	return f.with(tenant, id, func(r *record) error { return f.end(tenant, r, changes.Denied, "") })
}

// Lapse is described at Deny.
func (f *Fake) Lapse(tenant, id string) error {
	return f.with(tenant, id, func(r *record) error { return f.end(tenant, r, changes.Expired, "") })
}

// Revoke takes the vote of an approver that counted for the change.
func (f *Fake) Revoke(tenant, id string) error {
	return f.with(tenant, id, func(r *record) error { r.revoked = true; return nil })
}

// Conclude ends the checks of an applied change with v, and with the reason of an uncertain one.
func (f *Fake) Conclude(tenant, id string, v changes.Verdict, reason string) error {
	return f.with(tenant, id, func(r *record) error {
		if err := f.move(r, changes.Verifying, ""); err != nil {
			return err
		}
		r.Verdict = v
		if v == changes.VerdictFailed {
			return f.fail(tenant, r, "the read-back does not show the write")
		}
		return f.end(tenant, r, v.State(), reason)
	})
}

// Expire ends the life of every open token.
func (f *Fake) Expire() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, all := range f.book {
		for _, r := range all {
			if r.open != nil {
				r.open.expires = time.Time{}
			}
		}
	}
}

// Abandon is Expire, and then the end of the time in which a report could still come.
func (f *Fake) Abandon() {
	f.Expire()
	f.lose(func(*record) bool { return true })
}

// Tamper has every later Dispatch return what with makes of its token, until Tamper(nil).
func (f *Fake) Tamper(with func(changes.ChangeToken) changes.ChangeToken) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tamper = with
}

// Misread has every later Check return what with makes of the claims, until Misread(nil).
func (f *Fake) Misread(with func(changes.Claims) changes.Claims) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.misread = with
}

func (f *Fake) with(tenant, id string, do func(*record) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(tenant, id)
	if r == nil {
		return fmt.Errorf("%w: %q", changes.ErrUnknown, id)
	}
	return do(r)
}

// The methods below run with the lock held.

func (f *Fake) find(tenant, id string) *record {
	for _, r := range f.book[tenant] {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (f *Fake) add(tenant, requester string, tier int, p changes.Plan) *record {
	f.n++
	now := time.Now()
	r := &record{Change: changes.Change{ID: fmt.Sprintf("change-%d", f.n), Plan: p.Clone(), State: changes.Planned, Requester: requester, Tier: tier, Created: now, Updated: now}}
	f.book[tenant] = append(f.book[tenant], r)
	_ = f.move(r, changes.PendingApproval, "")
	return r
}

func (f *Fake) move(r *record, to changes.State, reason string) error {
	if !r.State.To(to) {
		return fmt.Errorf("%w: from %s to %s", changes.ErrState, r.State, to)
	}
	r.State, r.Reason, r.Updated = to, reason, time.Now()
	return nil
}

// end moves r to a state that it stays in, and the change that it undoes with it.
func (f *Fake) end(tenant string, r *record, to changes.State, reason string) error {
	if err := f.move(r, to, reason); err != nil {
		return err
	}
	of := f.find(tenant, r.Plan.RollbackOf)
	switch {
	case of == nil || of.State != changes.RollingBack:
		return nil
	case to == changes.Completed:
		return f.move(of, changes.RolledBack, "")
	}
	return f.move(of, changes.Failed, "the rollback "+r.ID+" is "+string(to))
}

// fail is the rollback policy: a failed change that can be undone asks for that, at its own tier.
func (f *Fake) fail(tenant string, r *record, reason string) error {
	if err := f.end(tenant, r, changes.Failed, reason); err != nil {
		return err
	}
	if r.Plan.Rollback != changes.Noop && r.Plan.RollbackOf == "" {
		p := r.Plan.Clone()
		p.RollbackOf = r.ID
		f.add(tenant, r.Requester, r.Tier, p)
	}
	return nil
}

// lost ends the call of r that nobody can report on any more.
func (f *Fake) lost(tenant string, r *record) error {
	r.open, r.Verdict = nil, changes.VerdictUncertain
	return f.end(tenant, r, changes.Uncertain, changes.ExecutorLost)
}

// lose is lost for each call that which picks. It takes the lock.
func (f *Fake) lose(which func(*record) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for tenant, all := range f.book {
		for _, r := range slices.Clone(all) {
			if r.open != nil && which(r) {
				_ = f.lost(tenant, r)
			}
		}
	}
}

// ledger is what the plugin provides: the methods of changes.Changes and no other.
type ledger struct{ a *activation }

// Lookback is how far before the start of an incident a change is a candidate.
const Lookback = 24 * time.Hour

// Land adds a change that a sender told of to the tenant. Its Match says nothing yet.
func (f *Fake) Land(tenant string, c changes.Candidate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.landed[tenant] = append(f.landed[tenant], c)
}

func (l ledger) Candidates(ctx context.Context, s changes.Scope) (changes.Candidates, error) {
	f := l.a.f
	f.AddTenant(ctx, "Candidates", []byte(s.Key.String()))
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return changes.Candidates{}, err
	}
	defer leave()
	f.mu.Lock()
	defer f.mu.Unlock()
	out, all := changes.Candidates{Since: s.Began.Add(-Lookback)}, f.wrote(tenant)
	near := s.Near()
	for _, m := range changes.Matches() {
		for _, c := range all {
			on := slices.ContainsFunc(changes.Places(c.Targets), func(r entity.Ref) bool { return slices.Contains(near[m], r) })
			had := slices.ContainsFunc(out.List, func(o changes.Candidate) bool { return o.ID == c.ID })
			if c.Match = m; on && !had && !c.Start.Before(out.Since) && len(out.List) < changes.MaxCandidates {
				out.List = append(out.List, c)
			}
		}
	}
	return out, nil
}

func (l ledger) Landed(ctx context.Context, w changes.Window) (changes.Landed, error) {
	f := l.a.f
	f.AddTenant(ctx, "Landed", []byte(w.On.String()))
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return changes.Landed{}, err
	}
	defer leave()
	if err := w.Check(); err != nil {
		return changes.Landed{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out changes.Landed
	for _, c := range f.wrote(tenant) {
		if had := slices.ContainsFunc(out.List, func(o changes.Candidate) bool { return o.ID == c.ID }); had || !slices.Contains(changes.Places(c.Targets), w.On) || c.Start.Before(w.From) || c.Start.After(w.To) {
			continue
		}
		if out.More = len(out.List) == w.Limit; out.More {
			break
		}
		out.List = append(out.List, c)
	}
	return out, nil
}

// wrote are the changes of the tenant that wrote something, the newest first.
func (f *Fake) wrote(tenant string) []changes.Candidate {
	all := slices.Clone(f.landed[tenant])
	for _, r := range f.book[tenant] {
		if r.State.Wrote() {
			all = append(all, r.Candidate(r.began))
		}
	}
	slices.SortStableFunc(all, func(a, b changes.Candidate) int { return b.Start.Compare(a.Start) })
	return all
}

// enter takes the lease of a call and returns the tenant of its handle.
func (l ledger) enter(ctx context.Context) (tenant string, leave func(), err error) {
	leave, ok := l.a.act.Enter()
	if !ok {
		return "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if tenant = h.Tenant(); tenant == "" {
		err = tenants.ErrNoTenant
	} else {
		err = ctx.Err()
	}
	if err != nil {
		leave()
		return "", nil, err
	}
	return tenant, leave, nil
}

func (l ledger) Propose(ctx context.Context, by identities.Caller, p changes.Plan) (changes.Change, error) {
	l.a.f.AddTenant(ctx, "Propose", p.Params, p.Resolved, p.PreState)
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return changes.Change{}, err
	}
	defer leave()
	if by.Tenant() != tenant || by.Subject() == "" {
		return changes.Change{}, changes.ErrCaller
	}
	if err := p.Check(); err != nil {
		return changes.Change{}, err
	}
	if p.RollbackOf != "" {
		return changes.Change{}, fmt.Errorf("%w: the ledger alone asks for a rollback", changes.ErrPlan)
	}
	l.a.f.mu.Lock()
	defer l.a.f.mu.Unlock()
	return l.a.f.add(tenant, by.Subject(), p.Tier, p).Clone(), nil
}

func (l ledger) Dispatch(ctx context.Context, id string, fresh changes.Plan) (changes.ChangeToken, error) {
	f := l.a.f
	f.AddTenant(ctx, "Dispatch", fresh.Params, fresh.Resolved, fresh.PreState)
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return "", err
	}
	defer leave()
	if err := fresh.Check(); err != nil {
		return "", err
	}
	fresh = fresh.Clone()
	var asked changes.GateRequest
	back := func(r *record, reason string) error {
		r.Plan, r.Tier = fresh, max(r.Tier, fresh.Tier)
		if err := f.move(r, changes.PendingApproval, reason); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s", changes.ErrReturned, reason)
	}
	ready := func(r *record) error {
		switch {
		case r.State != changes.Approved:
			return fmt.Errorf("%w: it is %s", changes.ErrState, r.State)
		case !fresh.Remakes(r.Plan):
			return fmt.Errorf("%w: it is not the plan of this change made again", changes.ErrPlan)
		case r.revoked:
			return back(r, "the quorum does not hold any more")
		case r.Plan.Digest() != fresh.Digest():
			return back(r, "the plan is not the approved one any more")
		}
		asked = r.Request(fresh)
		return nil
	}
	if err := f.with(tenant, id, ready); err != nil {
		return "", err
	}
	within, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	to, err := f.audience(ctx)
	if err != nil {
		return "", err
	}
	decision := l.a.gate.Check(within, to, asked)
	if err := ctx.Err(); err != nil {
		return "", err // the caller left: that says nothing of the change
	}
	ruling := decision.Verdict
	if says := func(v gate.Vote[changes.Ruling]) bool { return v.Verdict == ruling && v.Err == nil }; ruling == changes.Deny && !slices.ContainsFunc(decision.Votes, says) {
		var faults []error
		for _, v := range decision.Votes {
			faults = append(faults, v.Err)
		}
		return "", fmt.Errorf("changes fake: the gate cannot be asked: %w", errors.Join(faults...))
	}
	var t changes.ChangeToken
	err = f.with(tenant, id, func(r *record) error {
		if err := ready(r); err != nil { // another dispatch, or the loss of a vote, came first
			return err
		}
		switch {
		case ruling == changes.Raise && r.Tier < fresh.RaisedTier():
			r.Tier = fresh.RaisedTier()
			return back(r, "a listener of the gate asks for a higher tier")
		case ruling == changes.Deny:
			return back(r, "a listener of the gate denies it")
		}
		r.Plan.PreState = fresh.PreState
		t = changes.ChangeToken(rand.Text())
		r.open, r.began = &token{text: t, of: l.a, expires: time.Now().Add(life)}, time.Now()
		return f.move(r, changes.Applying, "")
	})
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	tamper := f.tamper
	f.mu.Unlock()
	if tamper != nil {
		t = tamper(t)
	}
	return t, nil
}

// holder returns the change of the tenant whose call t is for. The lock is held.
func (l ledger) holder(tenant string, t changes.ChangeToken) (*record, error) {
	for _, r := range l.a.f.book[tenant] {
		if r.open != nil && r.open.text == t && r.open.of == l.a {
			return r, nil
		}
	}
	return nil, changes.ErrToken
}

func (l ledger) Check(ctx context.Context, t changes.ChangeToken) (changes.Claims, error) {
	l.a.f.AddTenant(ctx, "Check")
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return changes.Claims{}, err
	}
	defer leave()
	l.a.f.mu.Lock()
	defer l.a.f.mu.Unlock()
	r, err := l.holder(tenant, t)
	if err != nil {
		return changes.Claims{}, err
	}
	if !time.Now().Before(r.open.expires) {
		return changes.Claims{}, fmt.Errorf("%w: it expired", changes.ErrToken)
	}
	c := changes.Claims{ChangeID: r.ID, Digest: r.Plan.Digest(), Action: r.Plan.Action, Target: r.Plan.Target, Rollback: r.Plan.RollbackOf != "", Expires: r.open.expires}
	if l.a.f.misread != nil {
		c = l.a.f.misread(c)
	}
	return c, nil
}

func (l ledger) Report(ctx context.Context, t changes.ChangeToken, o changes.Outcome) error {
	f := l.a.f
	f.AddTenant(ctx, "Report", []byte(o.Reason))
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	if err := o.Check(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := l.holder(tenant, t)
	if err != nil {
		return err
	}
	r.open = nil
	switch o.Result {
	case changes.ResultApplied:
		receipt := *o.Receipt
		r.Receipt, r.Applied = &receipt, time.Now()
		return f.move(r, changes.Applied, "")
	case changes.ResultRefused:
		return f.move(r, changes.PendingApproval, o.Reason)
	case changes.ResultFailed:
		return f.fail(tenant, r, o.Reason)
	}
	return f.lost(tenant, r)
}

func (l ledger) Withdraw(ctx context.Context, id, _, reason string) error {
	f := l.a.f
	f.AddTenant(ctx, "Withdraw", []byte(reason))
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return f.with(tenant, id, func(r *record) error {
		switch {
		case r.State == changes.Denied || r.State == changes.Expired:
			return nil
		case r.State == changes.Approved:
			if err := f.move(r, changes.PendingApproval, ""); err != nil {
				return err
			}
		}
		return f.end(tenant, r, changes.Denied, reason)
	})
}

func (l ledger) Get(ctx context.Context, id string) (changes.Change, error) {
	l.a.f.AddTenant(ctx, "Get")
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return changes.Change{}, err
	}
	defer leave()
	var c changes.Change
	err = l.a.f.with(tenant, id, func(r *record) error { c = r.Clone(); return nil })
	return c, err
}

func (l ledger) Told(ctx context.Context, id string) (changes.Candidate, error) {
	f := l.a.f
	f.AddTenant(ctx, "Told", []byte(id))
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return changes.Candidate{}, err
	}
	defer leave()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range slices.Backward(f.landed[tenant]) { // as it was told last
		if c.ID == id {
			return c, nil
		}
	}
	return changes.Candidate{}, fmt.Errorf("%w: %q", changes.ErrUnknown, id)
}

func (l ledger) List(ctx context.Context, q changes.Filter) (out []changes.Change, err error) {
	l.a.f.AddTenant(ctx, "List")
	tenant, leave, err := l.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	all := l.a.f.Changes(tenant)
	if q.After != "" {
		at := slices.IndexFunc(all, func(c changes.Change) bool { return c.ID == q.After })
		if at < 0 {
			return nil, fmt.Errorf("%w: %q", changes.ErrUnknown, q.After)
		}
		all = all[:at]
	}
	for _, c := range slices.Backward(all) {
		if len(out) < limit && (len(q.States) == 0 || slices.Contains(q.States, c.State)) && (q.RollbackOf == "" || c.Plan.RollbackOf == q.RollbackOf) {
			out = append(out, c)
		}
	}
	return out, nil
}
