// SPDX-License-Identifier: Apache-2.0

// Package fake is the approval floor in memory: it keeps the rules that the provider of the key
// owes, and its book outlives an activation, as the tables of a real one do. It has no clock and
// runs no job: a test ends the time of a ticket with Lapse and has the overdue ones swept with
// Sweep. Approve, Deny and Revoke script the decisions that a consumer waits for. Where the root has providers of tenants, authz and composition they count; with none each
// verified caller may vote, and the gate expects no listener. It imports the standard library,
// sdk/kernel, sdk/gate and definitions only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Floor is the tier table of the fake: the floor, with an hour for each ticket.
func Floor() approval.Table {
	return approval.Table{Tiers: approval.Tiers{"0": {Approvers: 1}, "1": {Approvers: 1}, "2": {Approvers: 1}, "3": {Approvers: 2}}}.Within(time.Hour)
}

// Fake is the floor. Its own methods act on the book, whether an activation is there or not.
type Fake struct {
	calllog.Log
	rows  calllog.Rows
	dir   calllog.Followed[tenants.Tenants]
	authz calllog.Followed[tenants.Authz]
	comp  calllog.Followed[composition.Reader]

	mu     sync.Mutex
	n      int // of tickets made
	book   map[string][]*approval.Ticket
	tables map[string]approval.Table
	said   map[string][]Said
	broken error
	gone   map[string]bool // the tickets whose approvers have lost their right, by Revoke
}

// Said is what a change of a ticket wrote beside the ticket: an audit record, or an event under its
// topic.
type Said struct {
	Record audit.Record
	Topic  string
	Event  approval.Event
}

// AskedGates is what a check of Gates may ask, for a test of a listener of another process.
func AskedGates() approval.GateRequest {
	target, _ := entity.New(entity.Workload, "eu-1", "billing", "deployment", "api")
	return approval.GateRequest{Digest: [32]byte{1}, ActionClass: "rollout-restart", Targets: []entity.Ref{target}, Requester: "https://issuer.example.com#alice", At: time.Now()}
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{book: map[string][]*approval.Ticket{}, tables: map[string]approval.Table{}, said: map[string][]Said{}, gone: map[string]bool{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/approval-fake", Provides: []kernel.AnyKey{approval.Key},
		Inject: []kernel.Dep{kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			f.rows.Follow(c)
			f.dir.Follow(c, tenants.Key)
			f.authz.Follow(c, tenants.AuthzKey)
			f.comp.Follow(c, composition.Key)
			return approval.Key.Provide(c, floor{f: f, act: c, gate: approval.Gates.Bind(c, &f.rows, reader{f: f})})
		}})
}

// reader is the composition of the root, and with none a generation of no row.
type reader struct {
	composition.Reader
	f *Fake
}

func (r reader) Committed(s composition.Scope) (composition.Generation, bool) {
	if c := r.f.comp.Get(); c != nil {
		return (*c).Committed(s)
	}
	return composition.Generation{Scope: s}, true
}

func (r reader) Mounted(s composition.Scope) []composition.Row {
	if c := r.f.comp.Get(); c != nil {
		return (*c).Mounted(s)
	}
	return nil
}

// Inventory returns nothing: nobody registers anything here.
func (*Fake) Inventory() []string { return nil }

// Tickets returns every ticket of the tenant, the oldest first.
func (f *Fake) Tickets(tenant string) (out []approval.Ticket) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.book[tenant] {
		out = append(out, t.Clone())
	}
	return out
}

// Said returns what the changes of the tickets of the tenant wrote, in order.
func (f *Fake) Said(tenant string) []Said {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.said[tenant])
}

// Store sets the tier table that the tenant stores, valid or not. A part of it that is nil is that
// of Floor.
func (f *Fake) Store(tenant string, table approval.Table) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tables[tenant] = table
}

// Break has every later change fail with err in the place of its records, until Break(nil).
func (f *Fake) Break(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broken = err
}

// Approve gives the open ticket the votes of as many people as its quorum asks for, and Deny one
// that ends it, for a test of a consumer that has no people of its own.
func (f *Fake) Approve(tenant, id string) error {
	return f.with(tenant, id, func(t *approval.Ticket) error {
		delete(f.gone, id)
		return f.script(tenant, t, approval.VoteApprove, t.Quorum)
	})
}

// Deny is described at Approve.
func (f *Fake) Deny(tenant, id string) error {
	return f.with(tenant, id, func(t *approval.Ticket) error { return f.script(tenant, t, approval.VoteDeny, 1) })
}

// Revoke takes the right to decide from everybody who approved of the ticket: the next Recheck
// opens it again.
func (f *Fake) Revoke(tenant, id string) error {
	return f.with(tenant, id, func(*approval.Ticket) error { f.gone[id] = true; return nil })
}

// Lapse ends the time of the ticket and sweeps nothing.
func (f *Fake) Lapse(tenant, id string) error {
	return f.with(tenant, id, func(t *approval.Ticket) error { t.Expires = time.Now().Add(-time.Second); return nil })
}

func (f *Fake) with(tenant, id string, do func(*approval.Ticket) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t := f.find(tenant, id); t != nil {
		return do(t)
	}
	return fmt.Errorf("%w: %q", approval.ErrUnknown, id)
}

// Sweep denies each ticket of the tenant whose time is over.
func (f *Fake) Sweep(tenant string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var errs []error
	for _, t := range f.book[tenant] {
		if t.Over(time.Now()) {
			next := t.Clone()
			next.State = approval.Expired
			errs = append(errs, f.commit(tenant, t, next, "", approval.TopicDecided))
		}
	}
	return errors.Join(errs...)
}

// The methods below run with the lock held.

// script puts the votes of n people in the place of those on t.
func (f *Fake) script(tenant string, t *approval.Ticket, v approval.Vote, n int) error {
	if t.State != approval.Open {
		return fmt.Errorf("%w: it is %s", approval.ErrClosed, t.State)
	}
	next := t.Clone()
	next.Decisions = nil
	for i := range n {
		next.Decisions = append(next.Decisions, approval.Decision{Subject: fmt.Sprintf("fake#person-%d", i+1), Vote: v, Source: "fake", At: time.Now()})
	}
	next.State = next.Settle()
	return f.commit(tenant, t, next, "", approval.TopicDecided)
}

func (f *Fake) find(tenant, id string) *approval.Ticket {
	for _, t := range f.book[tenant] {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// opened returns the open ticket for the digest, nil for none. One whose time is over it ends.
func (f *Fake) opened(tenant string, digest [32]byte) (*approval.Ticket, error) {
	for _, t := range f.book[tenant] {
		switch {
		case t.State != approval.Open || t.Digest != digest:
		case !t.Over(time.Now()):
			return t, nil
		default:
			next := t.Clone()
			next.State = approval.Expired
			if err := f.commit(tenant, t, next, "", approval.TopicDecided); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}

// commit puts next in the place of t, or into the book for a nil t, with its records and, but for
// approval.ActionVoided, an event for each action, or does nothing.
func (f *Fake) commit(tenant string, t *approval.Ticket, next approval.Ticket, actor string, actions ...string) error {
	if f.broken != nil {
		return f.broken
	}
	for _, a := range actions {
		f.said[tenant] = append(f.said[tenant], Said{Record: audit.Record{Actor: actor, Action: a, Object: next.ID, Detail: map[string]string{"state": string(next.State), "digest": next.Event().Digest}}})
		if a != approval.ActionVoided {
			f.said[tenant] = append(f.said[tenant], Said{Topic: a, Event: next.Event()})
		}
	}
	if next = next.Clone(); t != nil {
		*t = next
	} else {
		f.book[tenant] = append(f.book[tenant], &next)
	}
	return nil
}

// floor is what the plugin provides: the methods of approval.Approval and no other.
type floor struct {
	f    *Fake
	act  *kernel.Context
	gate gate.Checker[approval.GateRequest, approval.Verdict]
}

// enter takes the lease of a call and returns the tenant of its handle.
func (l floor) enter(ctx context.Context, method string, data ...string) (tenant string, leave func(), err error) {
	raw := make([][]byte, len(data))
	for i, d := range data {
		raw[i] = []byte(d)
	}
	l.f.AddTenant(ctx, method, raw...)
	leave, ok := l.act.Enter()
	if !ok {
		return "", nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	if tenant, err = h.Tenant(), ctx.Err(); err == nil && tenant == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return "", nil, err
	}
	return tenant, leave, nil
}

// table is the tier table of the tenant.
func (l floor) table(tenant string) (approval.Table, error) {
	l.f.mu.Lock()
	own := l.f.tables[tenant]
	l.f.mu.Unlock()
	if own.Tiers == nil {
		own.Tiers = Floor().Tiers
	}
	own = own.Within(time.Hour)
	err := own.Check()
	if err == nil {
		own, err = own.Over(Floor())
	}
	if err != nil {
		return own, fmt.Errorf("%w: %w", approval.ErrPolicy, err)
	}
	return own, nil
}

func (l floor) ask(ctx context.Context, t approval.Ticket) (approval.Verdict, string, error) {
	dir := l.f.dir.Get()
	within, cancel := context.WithTimeout(ctx, approval.GateTime)
	defer cancel()
	to := []kernel.Audience{kernel.Unscoped}
	if dir != nil {
		var err error
		if to, err = (*dir).Audience(within); err != nil {
			return approval.Deny, "", fmt.Errorf("%w: %w", approval.ErrGate, err)
		}
	}
	return approval.Ruled(l.gate.Check(within, to, t.Gate(time.Now())))
}

// may returns why subject has no vote at a tier that asks for roles.
func (l floor) may(ctx context.Context, subject string, roles []string) error {
	authz := l.f.authz.Get()
	if authz == nil || l.f.dir.Get() == nil {
		return nil
	}
	if err := (*authz).Check(ctx, subject, tenants.ApprovalsDecide); err != nil {
		return err
	}
	held, err := (*authz).Roles(ctx, subject)
	for _, r := range roles {
		if err == nil && !slices.Contains(held, tenants.Role(r)) {
			err = fmt.Errorf("%w: the role %s", tenants.ErrDenied, r)
		}
	}
	return err
}

func (l floor) Request(ctx context.Context, r approval.Request) (approval.Ticket, error) {
	tenant, leave, err := l.enter(ctx, "Request", r.ActionClass, r.Requester)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	if err := r.Check(); err != nil {
		return approval.Ticket{}, err
	}
	table, err := l.table(tenant)
	if err != nil {
		return approval.Ticket{}, err
	}
	now := time.Now()
	next := approval.Ticket{Digest: r.Digest, ActionClass: r.ActionClass, Targets: r.Targets, Requester: r.Requester, Warning: r.Warning, For: r.For, Asked: r.Tier, State: approval.Open, Created: now}
	verdict, reason, err := l.ask(ctx, next)
	if err != nil {
		return approval.Ticket{}, err
	}
	var rule approval.Tier
	next.Tier, rule = table.At(r.ActionClass, r.Tier, verdict == approval.Raise)
	next.Quorum, next.Expires = rule.Approvers, now.Add(rule.TTL)
	f := l.f
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, err := f.opened(tenant, r.Digest); err != nil {
		return approval.Ticket{}, err
	} else if t != nil {
		again := t.Clone()
		switch {
		case t.Requester != r.Requester:
			return approval.Ticket{}, approval.ErrTaken
		case verdict == approval.Deny:
			again.State, again.Reason = approval.Denied, reason
			err = f.commit(tenant, t, again, r.Requester, approval.TopicDecided)
		case next.Tier > t.Tier || next.Quorum > t.Quorum:
			again.Tier, again.Quorum, again.Asked = max(next.Tier, t.Tier), max(next.Quorum, t.Quorum), max(next.Asked, t.Asked)
			err = f.commit(tenant, t, again, r.Requester, approval.TopicRequested)
		}
		return again, err
	}
	f.n++
	next.ID = "approval" + strconv.Itoa(f.n)
	action := approval.TopicRequested
	if verdict == approval.Deny {
		next.State, next.Reason, action = approval.Denied, reason, approval.TopicDecided
	}
	if err := f.commit(tenant, nil, next, r.Requester, action); err != nil {
		return approval.Ticket{}, err
	}
	return next.Clone(), nil
}

// errMoved is a ticket that has got votes or a tier since it was read.
var errMoved = errors.New("approval fake: the ticket has changed since it was read")

func (l floor) Rule(ctx context.Context, t approval.Ticket) (approval.Tier, error) {
	tenant, leave, err := l.enter(ctx, "Rule", t.ID)
	if err != nil {
		return approval.Tier{}, err
	}
	defer leave()
	table, err := l.table(tenant)
	if err != nil {
		return approval.Tier{}, err
	}
	_, rule := table.At(t.ActionClass, t.Tier, false)
	return rule, nil
}

func (l floor) Decide(ctx context.Context, id string, by identities.Caller, v approval.Vote, digest [32]byte, source string, read approval.Revision) (approval.Ticket, error) {
	tenant, leave, err := l.enter(ctx, "Decide", id, by.Subject(), source)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	for {
		if t, err := l.decide(ctx, tenant, id, by, v, digest, source, read); !errors.Is(err, errMoved) {
			return t, err
		}
	}
}

func (l floor) decide(ctx context.Context, tenant, id string, by identities.Caller, v approval.Vote, digest [32]byte, source string, read approval.Revision) (approval.Ticket, error) {
	if err := approval.CheckVote(tenant, by, v, source); err != nil {
		return approval.Ticket{}, err
	}
	table, err := l.table(tenant)
	if err != nil {
		return approval.Ticket{}, err
	}
	if err := l.may(ctx, by.Subject(), nil); err != nil {
		return approval.Ticket{}, err
	}
	t, err := l.Get(ctx, id)
	if err == nil {
		err = t.Admits(by.Subject(), digest, time.Now())
	}
	if err != nil {
		return approval.Ticket{}, err
	}
	verdict, reason := approval.Allow, ""
	if v == approval.VoteApprove {
		if verdict, reason, err = l.ask(ctx, t); err != nil {
			return approval.Ticket{}, err
		}
	}
	tier, rule := table.At(t.ActionClass, t.Asked, verdict == approval.Raise)
	if tier < t.Tier {
		tier, rule = table.At(t.ActionClass, t.Tier, false)
	}
	if err := l.may(ctx, by.Subject(), rule.Roles); err != nil {
		return approval.Ticket{}, err
	}
	gone := map[string]bool{}
	if len(rule.Roles) > 0 {
		if gone, err = l.gone(ctx, t, rule.Roles); err != nil {
			return approval.Ticket{}, err
		}
	}
	f := l.f
	f.mu.Lock()
	defer f.mu.Unlock()
	at := f.find(tenant, id)
	if err := at.Admits(by.Subject(), digest, time.Now()); err != nil { // another vote came first
		return approval.Ticket{}, err
	}
	if read != "" && at.Revision() != read {
		return approval.Ticket{}, approval.ErrRevision
	}
	if at.Tier > tier || len(rule.Roles) > 0 && !slices.Equal(at.Approvers(), t.Approvers()) {
		return approval.Ticket{}, errMoved
	}
	next, actions := at.Clone(), []string{}
	next.Tier, next.Quorum = max(at.Tier, tier), max(at.Quorum, rule.Approvers)
	if verdict == approval.Deny {
		next.State, next.Reason = approval.Denied, reason
	} else {
		actions = voids(next, gone)
		next.Decisions = slices.DeleteFunc(next.Decisions, func(d approval.Decision) bool { return d.Subject == by.Subject() })
		next.Decisions = append(next.Decisions, approval.Decision{Subject: by.Subject(), Vote: v, Source: source, At: time.Now()})
		next.State = next.Settle()
	}
	if err := f.commit(tenant, at, next, by.Subject(), append(actions, approval.TopicDecided)...); err != nil {
		return approval.Ticket{}, err
	}
	return next, nil
}

// gone are the people whose approval counts for t and who have no vote any more, or lack one of roles.
// They are behind their requests, so what their groups were last counts (ADR-071 decision 6).
func (l floor) gone(ctx context.Context, t approval.Ticket, roles []string) (map[string]bool, error) {
	gone := map[string]bool{}
	for _, who := range t.Approvers() {
		if err := l.may(tenants.LastSeen(ctx), who, roles); errors.Is(err, tenants.ErrDenied) {
			gone[who] = true
		} else if err != nil {
			return nil, err
		}
	}
	return gone, nil
}

// voids makes the votes of gone on t void, and returns an action for each.
func voids(t approval.Ticket, gone map[string]bool) (actions []string) {
	for i, d := range t.Decisions {
		if gone[d.Subject] && !d.Void {
			t.Decisions[i].Void = true
			actions = append(actions, approval.ActionVoided)
		}
	}
	return actions
}

func (l floor) Recheck(ctx context.Context, id string) (approval.Ticket, error) {
	tenant, leave, err := l.enter(ctx, "Recheck", id)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	table, err := l.table(tenant)
	if err != nil {
		return approval.Ticket{}, err
	}
	t, err := l.Get(ctx, id)
	if err != nil {
		return approval.Ticket{}, err
	}
	tier, rule := table.At(t.ActionClass, t.Tier, false)
	l.f.mu.Lock()
	revoked := l.f.gone[id]
	l.f.mu.Unlock()
	gone, err := l.gone(ctx, t, rule.Roles)
	if err != nil {
		return approval.Ticket{}, err
	}
	for _, who := range t.Approvers() {
		gone[who] = gone[who] || revoked
	}
	f := l.f
	f.mu.Lock()
	defer f.mu.Unlock()
	at := f.find(tenant, id)
	if at.State != approval.Open && at.State != approval.Approved {
		return at.Clone(), nil
	}
	next := at.Clone()
	actions := voids(next, gone)
	next.Tier, next.Quorum = max(at.Tier, tier), max(at.Quorum, rule.Approvers)
	if at.State == approval.Approved && !next.Holds() {
		if other, err := f.opened(tenant, at.Digest); err != nil {
			return approval.Ticket{}, err
		} else if other != nil { // one ticket of a plan is open at a time
			next.State, next.Reason = approval.Denied, approval.ReasonSuperseded
			actions = append(actions, approval.TopicDecided)
		} else {
			next.State, next.Expires = approval.Open, time.Now().Add(rule.TTL)
			actions = append(actions, approval.TopicRequested)
		}
	}
	if len(actions) == 0 {
		return at.Clone(), nil
	}
	return next, f.commit(tenant, at, next, "", actions...)
}

func (l floor) Withdraw(ctx context.Context, id string) (approval.Ticket, error) {
	tenant, leave, err := l.enter(ctx, "Withdraw", id)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	var out approval.Ticket
	err = l.f.with(tenant, id, func(t *approval.Ticket) (err error) {
		if out = t.Clone(); t.State == approval.Open {
			out.State, out.Reason = approval.Denied, approval.ReasonWithdrawn
			err = l.f.commit(tenant, t, out, "", approval.TopicDecided)
		}
		return err
	})
	return out, err
}

func (l floor) Get(ctx context.Context, id string) (approval.Ticket, error) {
	tenant, leave, err := l.enter(ctx, "Get", id)
	if err != nil {
		return approval.Ticket{}, err
	}
	defer leave()
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	if t := l.f.find(tenant, id); t != nil {
		return t.Clone(), nil
	}
	return approval.Ticket{}, fmt.Errorf("%w: %q", approval.ErrUnknown, id)
}

func (l floor) List(ctx context.Context, state approval.State) (out []approval.Ticket, err error) {
	tenant, leave, err := l.enter(ctx, "List")
	if err != nil {
		return nil, err
	}
	defer leave()
	for _, t := range slices.Backward(l.f.Tickets(tenant)) {
		if state == "" || t.State == state {
			t.Decisions = nil
			out = append(out, t)
		}
	}
	return out, nil
}
