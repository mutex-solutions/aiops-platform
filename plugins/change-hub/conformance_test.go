// SPDX-License-Identifier: Apache-2.0

package changehub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/conformance"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	verifierssuite "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The suite of changes runs on the row, over its schema on PostgreSQL, with the fakes of the other
// definitions around it. With no PostgreSQL it fails, naming the variable. TestChangeHubSuiteOnDSN of
// cmd/aiopsctl/smokeboot runs the same suite beside the real rows of approval, sql, audit, events
// and jobs.
func TestConformance(t *testing.T) { conformance.Run(t, MountChanges) }

// The guard half of the suite of verifiers runs on the row too.
func TestVerifiersConformance(t *testing.T) { verifierssuite.Run(t, MountVerifiers) }

// MountChanges is the mount that step 5 of plugin check looks up by its name.
func MountChanges(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, nil)
	s.verifies()
	return conformance.Provider(s.fiber, conformance.Site{Approve: s.votes(s.floor.Approve), Deny: s.votes(s.floor.Deny), Lapse: s.votes(s.lapse), Revoke: s.revoke,
		Expire: func(*testing.T) { s.clock.skip(tokenTTL) }, Abandon: func(*testing.T) { s.clock.skip(tokenTTL + longest); s.runDue() },
		Conclude: func(t *testing.T, tenant, id string, v changes.Verdict, reason string) {
			t.Helper()
			s.finds.Store(id, findings(v, reason))
			s.clock.skip(window)
			s.runDue()
			if got := s.get(tenant, id); got.Verdict != v {
				t.Fatalf("the checks gave the verdict %q for the reason %q, want %s", got.Verdict, got.Reason, v)
			}
		}, Land: func(t *testing.T, tenant string, x conformance.Landed) {
			t.Helper()
			s.lands(tenant, "generic-json", signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: x.App, IdempotencyKey: x.App + "@" + x.Revision, StartsAt: x.Start, Targets: x.Targets,
				Change: &signals.ChangeDetail{Source: "pipeline", App: x.App, Revision: x.Revision, Outcome: signals.Synced}})
		}}), s.root
}

// MountVerifiers is the mount that step 5 of plugin check looks up by its name. The clock of the site
// moves by a quarter of a rest with each round and not else: a round is many transactions, and where
// each took longer than a rest, every call that an open breaker got would be a trial.
func MountVerifiers(t *testing.T) (verifierssuite.Subject, *kernel.Root) {
	s := newSite(t, nil)
	at := time.Now()
	s.clock.stands.Store(&at)
	var n atomic.Int64
	return verifierssuite.Dispatcher(s.fiber, verifierssuite.Site{Tenants: s.tenants, Round: func(ctx context.Context, tenant string, last bool) (changes.Change, error) {
		s.clock.skip(rest / 4)
		p := conformance.Plan()
		p.Params = json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, n.Add(1)))
		as := tenantsfake.As(ctx, tenant)
		c, err := s.hub.Propose(as, identitiesfake.Caller(tenant, "alice", true), p)
		if err != nil {
			return c, err
		}
		ticket, _ := s.scan(tenant, "SELECT approval_id FROM change_record WHERE id = $1", c.ID)
		if err := errors.Join(s.floor.Approve(tenant, ticket), s.tell(tenant, ticket)); err != nil {
			return c, err
		}
		token, err := s.hub.Dispatch(as, c.ID, p)
		if err == nil {
			err = s.hub.Report(as, token, applied)
		}
		if err != nil {
			return c, err
		}
		if last {
			// Those before it too, or each of them were a later write to the same target.
			for _, table := range []string{"change_target", "change_receipt"} {
				s.exec(tenant, "UPDATE "+table+" SET at = at - interval '1 hour' WHERE at <= (SELECT max(at) FROM "+table+" WHERE change_id = $1)", c.ID)
			}
		}
		for { // another call may be running the job of this one
			if _, err := s.jobs.RunDue(ctx); err != nil {
				return c, err
			}
			if c, err = s.hub.Get(as, c.ID); err != nil || c.Verdict != "" || !last && c.State == changes.Verifying {
				return c, err
			}
			time.Sleep(time.Millisecond)
		}
	}}), s.root
}

// board is the provider of signals of these tests: it has the groups that a test stores.
type board struct {
	signals.Registry
	mu     sync.Mutex
	groups map[string]signals.Group // by tenant and id
}

func (b *board) Group(ctx context.Context, id string) (signals.Group, error) {
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.groups[h.Tenant()+" "+id]
	if !ok {
		return g, signals.ErrUnknown
	}
	return g, nil
}

// lands stores a payload of a sender of the family and has the event of it delivered.
func (s *site) lands(tenant, family string, list ...signals.Signal) {
	s.Helper()
	s.board.mu.Lock()
	g := signals.Group{ID: fmt.Sprint("g", len(s.board.groups)+1), Row: "sender", Family: family, Received: s.clock.Now()}
	for _, x := range list {
		g.Signals = append(g.Signals, signals.Stored{Signal: x, ID: x.IdempotencyKey + "/" + string(x.State), Row: g.Row, Family: family, Group: g.ID, Seen: g.Received})
	}
	s.board.groups[tenant+" "+g.ID] = g
	s.board.mu.Unlock()
	payload, err := json.Marshal(signals.Received{Group: g.ID, Row: g.Row, Changes: len(list)})
	if err == nil {
		err = s.driver.InTx(s.as(tenant), func(tx sql.Tx) error {
			return s.emit.EmitTx(tx, events.Event{Topic: signals.TopicReceived, Payload: payload})
		})
	}
	if err == nil {
		_, err = s.outbox.RunDue(s.Context())
	}
	if err != nil {
		s.Fatal(err)
	}
}

// The times of the config of the site, and the longest call of an executor.
const (
	rest     = 50 * time.Millisecond
	tokenTTL = 5 * time.Minute
	window   = 5 * time.Minute
	longest  = 5 * time.Minute
)

var applied = changes.Outcome{Result: changes.ResultApplied, Receipt: &changes.Receipt{Ref: "r-1", Detail: "3 replicas"}}

// ticks is the clock of the site, which a test moves ahead of the real one.
type ticks struct {
	skew   atomic.Int64
	stands atomic.Pointer[time.Time] // what the skew is added to in place of the real time
	asks   atomic.Pointer[func()]    // done at each look at the clock
}

type tick struct{ *time.Timer }

func (t tick) C() <-chan time.Time { return t.Timer.C }

func (c *ticks) Now() time.Time {
	if do := c.asks.Load(); do != nil {
		(*do)()
	}
	now := time.Now()
	if at := c.stands.Load(); at != nil {
		now = *at
	}
	return now.Add(time.Duration(c.skew.Load()))
}

func (c *ticks) After(_ *kernel.Context, d time.Duration) (clock.Timer, error) {
	return tick{time.NewTimer(d)}, nil
}

func (c *ticks) skip(d time.Duration) { c.skew.Add(int64(d)) }

// site is the row over its schema, with fakes around it.
type site struct {
	*testing.T
	root    *kernel.Root
	fiber   *kernel.Fiber
	reader  *kernel.Fiber
	driver  driver.Driver // of the role of the row
	clock   *ticks
	floor   *approvalfake.Fake
	tenants *tenantsfake.Fake
	comp    *compositionfake.Reader
	jobs    *jobsfake.Fake
	outbox  *eventsfake.Fake
	pii     *piifake.Fake
	board   *board
	chain   audit.Audit
	emit    events.Events
	hub     changes.Changes
	config  map[string]any
	broken  atomic.Value // the name of the key that refuses to write
	appends atomic.Value // a func(audit.Record) error that each record of the row passes
	finds   sync.Map     // the findings of the verifiers, by change
	wrote   []string     // "event" and "record", as the row wrote them; under mu

	mu    sync.Mutex
	heard map[string][]events.Event // by tenant, what the row told the others
}

var errBroken = errors.New("the store does not answer")

// brokenAudit and brokenEvents are what the row writes through, until the test breaks one.
type brokenAudit struct {
	audit.Audit
	s *site
}

func (w brokenAudit) AppendTx(tx sql.Tx, r audit.Record) error {
	if w.s.broken.Load() == audit.Key.Name() {
		return errBroken
	}
	if sees, _ := w.s.appends.Load().(func(audit.Record) error); sees != nil {
		if err := sees(r); err != nil {
			return err
		}
	}
	w.s.writes("record")
	return w.Audit.AppendTx(tx, r)
}

type brokenEvents struct {
	events.Events
	s *site
}

func (w brokenEvents) EmitTx(tx sql.Tx, e events.Event) error {
	if w.s.broken.Load() == events.Key.Name() {
		return errBroken
	}
	w.s.writes("event")
	return w.Events.EmitTx(tx, e)
}

func (s *site) writes(what string) { s.mu.Lock(); defer s.mu.Unlock(); s.wrote = append(s.wrote, what) }

func newSite(t *testing.T, config map[string]any) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), clock: &ticks{}, board: &board{groups: map[string]signals.Group{}}, heard: map[string][]events.Event{}}
	s.broken.Store("")
	db := sqlfake.For(t, changehub.New())
	comp, compPlugin := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	s.comp = comp
	var dir, queue, floor, scrub kernel.Plugin
	s.pii, scrub = piifake.New()
	s.tenants, dir = tenantsfake.New()
	s.jobs, queue = jobsfake.NewWith(s.clock.Now)
	s.floor, floor = approvalfake.New()

	// The real writers are on a root of their own, behind those that the test breaks.
	behind := kerneltest.New(t)
	_, auditPlugin := auditfake.New()
	outbox, eventsPlugin := eventsfake.New()
	s.outbox = outbox
	kerneltest.Mount(behind, auditPlugin, eventsPlugin, kernel.Define(kernel.Plugin{ID: "test/take", Inject: []kernel.Dep{kernel.Need(audit.Key), kernel.Need(events.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.chain, s.emit = audit.Key.Of(c), events.Key.Of(c)
			var errs []error
			for _, topic := range []string{changes.TopicApproved, changes.TopicApplied, changes.TopicVerdict, changes.TopicReturned, changes.TopicTold} {
				errs = append(errs, s.emit.Subscribe(c, topic, func(ctx context.Context, e events.Event) error {
					h, _ := tenants.FromContext(ctx)
					s.mu.Lock()
					defer s.mu.Unlock()
					s.heard[h.Tenant()] = append(s.heard[h.Tenant()], e)
					return nil
				}))
			}
			return errors.Join(errs...)
		}}))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/board", Provides: []kernel.AnyKey{signals.Key},
		Apply: func(c *kernel.Context, _ any) error { return signals.Key.Provide(c, signals.Registry(s.board)) }}))
	kerneltest.Mount(s.root, db.Plugin, dir, compPlugin, queue, floor, scrub, kernel.Define(kernel.Plugin{ID: "test/site", Provides: []kernel.AnyKey{audit.Key, events.Key, clock.Key},
		Inject: []kernel.Dep{kernel.Need(driver.DriverKey)}, Apply: func(c *kernel.Context, _ any) error {
			s.driver = driver.DriverKey.Of(c)
			return errors.Join(audit.Key.Provide(c, audit.Audit(brokenAudit{s.chain, s})), events.Key.Provide(c, events.Events(brokenEvents{s.emit, s})), clock.Key.Provide(c, clock.Clock(s.clock)))
		}}))
	for _, tenant := range []string{"acme", "globex", "default"} {
		for i := range 3 {
			s.tenants.Bind(tenant, "fake#person-"+strconv.Itoa(i+1), tenants.Approver)
		}
	}
	if config == nil {
		config = map[string]any{"guard": map[string]any{"deadline": "5s", "rest": rest.String()}}
	}
	s.config = config
	durable, err := plugin.DurableModule(changehub.New())
	if err != nil {
		t.Fatal(err)
	}
	s.jobs.Modules(oneModule{info: launch.ModuleInfo{ID: changehub.ID, Scope: changehub.ID, Durable: durable}})
	s.boot()
	return s
}

// oneModule is a module table in which every caller is the row, whatever process it stands for.
type oneModule struct {
	launch.ModuleTable
	info launch.ModuleInfo
}

func (m oneModule) Lookup(kernel.Entry, string) (launch.ModuleInfo, bool) { return m.info, true }

// boot mounts the row as a process does that has just begun, with nothing in its memory.
func (s *site) boot() {
	s.Helper()
	s.fiber = s.root.Plugin(changehub.New(), s.config)
	s.reads()
}

// reads waits for the row and takes the ledger of it as a consumer does.
func (s *site) reads() {
	s.Helper()
	if s.reader != nil {
		if err := s.reader.Dispose(s.Context()); err != nil {
			s.Fatal(err)
		}
	}
	s.reader = s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(changes.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.hub = changes.Key.Of(c); return nil }}), nil)
	if err := errors.Join(s.fiber.Await(s.Context()), s.reader.Await(s.Context()), s.root.Settle(s.Context())); err != nil {
		s.Fatal(err)
	}
}

// says is a verifier that answers what it returns.
type says func(changes.Change) verifiers.Finding

func (f says) Verify(_ context.Context, c changes.Change) (verifiers.Finding, error) {
	return f(c), nil
}

// verifies mounts a verifier of the condition and one of the write, which find what the site has for
// the change, and else that it is too early to say.
func (s *site) verifies() {
	s.Helper()
	of := func(i int, otherwise verifiers.Finding) says {
		return func(c changes.Change) verifiers.Finding {
			if f, ok := s.finds.Load(c.ID); ok {
				return f.([2]verifiers.Finding)[i]
			}
			return otherwise
		}
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/verifiers", Inject: []kernel.Dep{kernel.Need(verifiers.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return errors.Join(verifiers.Key.Of(c).Register(c, "condition", verifiers.Condition, of(0, verifiers.NotYet)),
			verifiers.Key.Of(c).Register(c, "write", verifiers.Write, of(1, verifiers.Unreadable)))
	}}))
}

// findings are what the two verifiers find where the verdict is v.
func findings(v changes.Verdict, reason string) [2]verifiers.Finding {
	switch {
	case v == changes.VerdictCleared:
		return [2]verifiers.Finding{verifiers.Cleared, verifiers.Written}
	case v == changes.VerdictStillPresent:
		return [2]verifiers.Finding{verifiers.NotYet, verifiers.Written}
	case v == changes.VerdictFailed:
		return [2]verifiers.Finding{verifiers.NotYet, verifiers.NotWritten}
	case reason == changes.NoData:
		return [2]verifiers.Finding{verifiers.Unreadable, verifiers.Written}
	}
	return [2]verifiers.Finding{verifiers.NotYet, verifiers.Unreadable}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// scan returns the one text that query gives under the role of the row and the tenant.
func (s *site) scan(tenant, query string, args ...any) (out string, err error) {
	ctx := s.as(tenant)
	err = s.driver.InTx(ctx, func(tx sql.Tx) error { return s.driver.Pgx(tx).QueryRow(ctx, query, args...).Scan(&out) })
	return out, err
}

func (s *site) exec(tenant, statement string, args ...any) {
	ctx := s.as(tenant)
	if err := s.driver.InTx(ctx, func(tx sql.Tx) error { _, err := s.driver.Pgx(tx).Exec(ctx, statement, args...); return err }); err != nil {
		s.Error(err)
	}
}

// ticket is the approval that the change waits on.
func (s *site) ticket(tenant, id string) string {
	s.Helper()
	ticket, err := s.scan(tenant, "SELECT approval_id FROM change_record WHERE id = $1", id)
	if err != nil || ticket == "" {
		s.Fatalf("the change %s has the ticket %q, %v", id, ticket, err)
	}
	return ticket
}

// tell has the ledger hear of the ticket, as the event of approval does.
func (s *site) tell(tenant, ticket string) error {
	i := slices.IndexFunc(s.floor.Tickets(tenant), func(t approval.Ticket) bool { return t.ID == ticket })
	if i < 0 {
		return approval.ErrUnknown
	}
	payload, err := json.Marshal(s.floor.Tickets(tenant)[i].Event())
	if err != nil {
		return err
	}
	if err := s.driver.InTx(s.as(tenant), func(tx sql.Tx) error {
		return s.emit.EmitTx(tx, events.Event{Topic: approval.TopicDecided, Payload: payload})
	}); err != nil {
		return err
	}
	_, err = s.outbox.RunDue(s.Context())
	return err
}

// votes has the floor do what vote says to the ticket of a change.
func (s *site) votes(vote func(tenant, ticket string) error) func(*testing.T, string, string) {
	return func(t *testing.T, tenant, id string) {
		t.Helper()
		ticket := s.ticket(tenant, id)
		if err := errors.Join(vote(tenant, ticket), s.tell(tenant, ticket)); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *site) lapse(tenant, ticket string) error {
	return errors.Join(s.floor.Lapse(tenant, ticket), s.floor.Sweep(tenant))
}

func (s *site) revoke(t *testing.T, tenant, id string) {
	t.Helper()
	if err := s.floor.Revoke(tenant, s.ticket(tenant, id)); err != nil {
		t.Fatal(err)
	}
}

func (s *site) runDue() {
	s.Helper()
	if _, err := s.jobs.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) get(tenant, id string) changes.Change {
	s.Helper()
	c, err := s.hub.Get(s.as(tenant), id)
	if err != nil {
		s.Fatal(err)
	}
	return c
}

func (s *site) propose(tenant string, p changes.Plan) changes.Change {
	s.Helper()
	c, err := s.hub.Propose(s.as(tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err != nil {
		s.Fatal(err)
	}
	return c
}

// approved returns a change for p that has its quorum.
func (s *site) approved(tenant string, p changes.Plan) changes.Change {
	s.Helper()
	c := s.propose(tenant, p)
	s.votes(s.floor.Approve)(s.T, tenant, c.ID)
	return s.get(tenant, c.ID)
}

func (s *site) dispatch(tenant, id string, p changes.Plan) changes.ChangeToken {
	s.Helper()
	t, err := s.hub.Dispatch(s.as(tenant), id, p)
	if err != nil {
		s.Fatal(err)
	}
	return t
}

func (s *site) report(tenant string, t changes.ChangeToken, o changes.Outcome) {
	s.Helper()
	if err := s.hub.Report(s.as(tenant), t, o); err != nil {
		s.Fatal(err)
	}
}

// records are the actions in the chain of the tenant on the change, or on every one for "".
func (s *site) records(tenant, id string) (out []audit.Record) {
	s.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range page.Events {
		if id == "" || e.Object == id {
			out = append(out, e.Record)
		}
	}
	return out
}

// told are the events of the change, as "topic state verdict reason".
func (s *site) told(tenant, id string) (out []string) {
	s.Helper()
	if _, err := s.outbox.RunDue(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all := slices.Clone(s.heard[tenant])
	slices.SortFunc(all, func(a, b events.Event) int { return int(a.Seq - b.Seq) })
	for _, e := range all {
		var said changes.Event
		if err := json.Unmarshal(e.Payload, &said); err != nil {
			s.Fatal(err)
		}
		if said.ChangeID == id {
			out = append(out, strings.TrimSpace(strings.Join([]string{e.Topic, string(said.State), string(said.Verdict), said.Reason}, " ")))
		}
	}
	return out
}
