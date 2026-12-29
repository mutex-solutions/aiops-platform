// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	credentiallease "github.com/mutex-solutions/aiops-platform/plugins/credential-lease"
	remediation "github.com/mutex-solutions/aiops-platform/plugins/remediation"
	signalcore "github.com/mutex-solutions/aiops-platform/plugins/signal-core"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalsuite "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/conformance"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	leasestatic "github.com/mutex-solutions/aiops-platform/test/dist/plugins/lease-static"
)

// hubSite is the row change-hub behind the real rows of approval, sql, jobs, events, audit and clock.
type hubSite struct {
	*approvalSite
	hub   *kernel.Fiber
	led   changes.Changes
	dir   tenants.Tenants
	finds sync.Map // what the two verifiers find, by change
}

// voters may decide in acme and globex. More than a tier asks for, as a test takes the role from some.
var voters = []string{"ann", "bob", "cara", "dan", "eve", "finn"}

// ahead is what has durable make the schema of p before p mounts: a plugin of the same entry that
// needs nothing.
func ahead(p kernel.Plugin) kernel.Plugin {
	p.Inject, p.Provides, p.Apply = nil, nil, func(*kernel.Context, any) error { return nil }
	return p
}

// newHubSite mounts the row, and makes the schemas of more.
func newHubSite(t *testing.T, more ...kernel.Plugin) *hubSite {
	t.Helper()
	dir, tp := tenantsfake.NewDirectory("default")
	for _, tenant := range []string{"acme", "globex"} {
		for _, who := range voters {
			dir.Bind(tenant, "fake#"+who, tenants.Approver)
		}
	}
	_, scrub := piifake.New()
	row := changehub.New()
	schemas := []kernel.Plugin{ahead(row)}
	for _, p := range more {
		schemas = append(schemas, ahead(p))
	}
	s := &hubSite{approvalSite: newApprovalSite(t, approvalsuite.Config(approvalsuite.Table()), func(root *kernel.Root) { kerneltest.Mount(root, tp, scrub) }, schemas...)}
	s.hub = s.mount(row, nil, moduleOf(t, row))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/ledger-reader", Inject: []kernel.Dep{kernel.Need(changes.Key), kernel.Need(tenants.Key), kernel.Need(verifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.led, s.dir = changes.Key.Of(c), tenants.Key.Of(c)
			return errors.Join(verifiers.Key.Of(c).Register(c, "condition", verifiers.Condition, found{s, 0}), verifiers.Key.Of(c).Register(c, "write", verifiers.Write, found{s, 1}))
		}}))
	return s
}

// found is a verifier that finds what the site has for the change, and else that it is too early.
type found struct {
	s  *hubSite
	at int
}

func (f found) Verify(_ context.Context, c changes.Change) (verifiers.Finding, error) {
	if x, ok := f.s.finds.Load(c.ID); ok {
		return x.([2]verifiers.Finding)[f.at], nil
	}
	return []verifiers.Finding{verifiers.NotYet, verifiers.Unreadable}[f.at], nil
}

func (s *hubSite) as(tenant string) context.Context {
	return tenantsfake.As(s.T.Context(), tenant)
}

// column is one of the change, as the table has it.
func (s *hubSite) column(id, name string) (out string) {
	s.T.Helper()
	if err := s.admin.QueryRow(s.T.Context(), "SELECT "+pgx.Identifier{name}.Sanitize()+"::text FROM change_hub.change_record WHERE id = $1", id).Scan(&out); err != nil {
		s.T.Fatal(err)
	}
	return out
}

// awaits returns once the change is in none of the states.
func (s *hubSite) awaits(id string, not ...changes.State) {
	s.T.Helper()
	for end := time.Now().Add(30 * time.Second); slices.Contains(not, changes.State(s.column(id, "state"))); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			s.T.Fatalf("after 30 s the change is still %s", s.column(id, "state"))
		}
	}
}

func (s *hubSite) ticket(tenant, id string) approval.Ticket {
	s.T.Helper()
	k, err := s.floor.Get(s.as(tenant), s.column(id, "approval_id"))
	if err != nil {
		s.T.Fatal(err)
	}
	return k
}

// votes has as many people vote on the ticket of the change as end it, and waits for the ledger.
func (s *hubSite) votes(vote approval.Vote) func(*testing.T, string, string) {
	return func(t *testing.T, tenant, id string) {
		t.Helper()
		k := s.ticket(tenant, id)
		for _, who := range voters {
			got, err := s.floor.Decide(s.as(tenant), k.ID, identitiesfake.Caller(tenant, who, true), vote, k.Digest, "test", "")
			if errors.Is(err, approval.ErrVoted) || errors.Is(err, tenants.ErrDenied) {
				continue // the role of this one was taken
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.State != approval.Open {
				s.awaits(id, changes.PendingApproval)
				return
			}
		}
		t.Fatalf("%d people do not end the ticket %+v", len(voters), k)
	}
}

// due makes the jobs of the plugin that wait start now.
func (s *hubSite) due(plugin string) {
	s.sql("UPDATE jobs_queue.river_job SET state = 'available', scheduled_at = now() WHERE state = 'scheduled' AND scope = $1", plugin)
}

// sender stands for signal-core, whose schema it has: it keeps the changes of senders that a test
// stores, and tells of them through the outbox.
type sender struct {
	signals.Registry
	db     sql.DB
	events events.Events
	groups sync.Map // by tenant and id
	n      atomic.Int64
}

func (s *sender) Group(ctx context.Context, id string) (signals.Group, error) {
	h, _ := tenants.FromContext(ctx)
	g, ok := s.groups.Load(h.Tenant() + " " + id)
	if !ok {
		return signals.Group{}, signals.ErrUnknown
	}
	return g.(signals.Group), nil
}

func (s *hubSite) sender() *sender {
	out := &sender{}
	p := signalcore.Plugin
	p.Inject, p.Provides = []kernel.Dep{kernel.Need(sql.Key), kernel.Need(events.Key)}, []kernel.AnyKey{signals.Key}
	p.Apply = func(c *kernel.Context, _ any) error {
		out.db, out.events = sql.Key.Of(c), events.Key.Of(c)
		return signals.Key.Provide(c, signals.Registry(out))
	}
	s.mount(p, nil, moduleOf(s.T, signalcore.Plugin))
	return out
}

// lands has the sender tell the tenant of a change, and waits for the ledger to have it.
func (s *hubSite) lands(from *sender, tenant string, x conformance.Landed) {
	s.T.Helper()
	at := time.Now()
	g := signals.Group{ID: fmt.Sprint("g", from.n.Add(1)), Row: "sender", Family: "generic-json", Received: at}
	g.Signals = []signals.Stored{{Signal: signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: x.App, IdempotencyKey: x.App, StartsAt: x.Start, Targets: x.Targets,
		Change: &signals.ChangeDetail{Source: "pipeline", App: x.App, Revision: x.Revision, Outcome: signals.Synced}}, ID: x.App + "/" + x.Revision, Row: g.Row, Family: g.Family, Group: g.ID, Seen: at}}
	from.groups.Store(tenant+" "+g.ID, g)
	payload, err := json.Marshal(signals.Received{Group: g.ID, Row: g.Row, Changes: 1})
	if err == nil {
		err = from.db.InTx(s.as(tenant), func(tx sql.Tx) error {
			return from.events.EmitTx(tx, events.Event{Topic: signals.TopicReceived, Payload: payload})
		})
	}
	if err != nil {
		s.T.Fatal(err)
	}
	s.until("the change of a sender", func() bool {
		var n int
		err := s.admin.QueryRow(s.T.Context(), "SELECT count(*) FROM change_hub.external_change WHERE tenant_id = $1 AND app = $2 AND revision = $3", tenant, x.App, x.Revision).Scan(&n)
		return err == nil && n == 1
	})
}

// TestChangeHubSuiteOnDSN is the suite of changes on the row: people vote on the tickets of the real
// approval, whose event the outbox delivers, and the jobs of the row run in the queue.
func TestChangeHubSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		s := newHubSite(t, signalcore.Plugin)
		from := s.sender()
		return conformance.Provider(s.hub, conformance.Site{Approve: s.votes(approval.VoteApprove), Deny: s.votes(approval.VoteDeny),
			Land: func(_ *testing.T, tenant string, x conformance.Landed) { s.lands(from, tenant, x) },
			Lapse: func(t *testing.T, tenant, id string) {
				s.sql("UPDATE approval.approval_request SET expires_at = now() - interval '1 second' WHERE tenant_id = $1 AND id = $2", tenant, s.ticket(tenant, id).ID)
				s.due("aiops/approval")
				s.awaits(id, changes.PendingApproval)
			},
			Revoke: func(t *testing.T, tenant, id string) {
				for _, d := range s.ticket(tenant, id).Decisions {
					if err := s.dir.DeleteBinding(s.as(tenant), tenants.Binding{Subject: d.Subject, Role: tenants.Approver}); err != nil {
						t.Fatal(err)
					}
				}
			},
			Expire: func(*testing.T) {
				s.sql("UPDATE change_hub.change_record SET token_ends = now() - interval '1 second' WHERE state = 'applying'")
			},
			Abandon: func(*testing.T) {
				rows, err := s.admin.Query(t.Context(), "UPDATE change_hub.change_record SET token_ends = now() - interval '1 hour' WHERE state = 'applying' RETURNING id")
				ids, cerr := pgx.CollectRows(rows, pgx.RowTo[string])
				if err := errors.Join(err, cerr); err != nil {
					t.Fatal(err)
				}
				s.due(changehub.ID)
				for _, id := range ids {
					s.awaits(id, changes.Applying)
				}
			},
			Conclude: func(t *testing.T, _, id string, v changes.Verdict, reason string) { s.concludes(t, id, v, reason) }}), s.root
	})
}

// concludes has the checks of the change end with v: its window is over, and the verifiers find it so.
func (s *hubSite) concludes(t *testing.T, id string, v changes.Verdict, reason string) {
	t.Helper()
	finds := map[string][2]verifiers.Finding{"cleared": {verifiers.Cleared, verifiers.Written}, "still_present": {verifiers.NotYet, verifiers.Written}, "failed": {verifiers.NotYet, verifiers.NotWritten},
		"uncertain " + changes.NoData: {verifiers.Unreadable, verifiers.Written}, "uncertain " + changes.Unreadable: {verifiers.NotYet, verifiers.Unreadable}}
	s.finds.Store(id, finds[strings.TrimSpace(string(v)+" "+reason)])
	// Those before it too, or each of them were a later write to the same target.
	// A failed or lost call ended at its last move, with no receipt.
	s.sql("UPDATE change_hub.change_record SET updated_at = updated_at - interval '1 hour' WHERE state IN ('failed', 'uncertain') AND updated_at <= (SELECT at FROM change_hub.change_receipt WHERE change_id = $1)", id)
	for _, table := range []string{"change_hub.change_target", "change_hub.change_receipt"} {
		s.sql("UPDATE "+table+" SET at = at - interval '1 hour' WHERE at <= (SELECT max(at) FROM "+table+" WHERE change_id = $1)", id)
	}
	for end := time.Now().Add(30 * time.Second); s.count("change_hub.verification WHERE change_id = '"+id+"'") == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no verdict in 30 s")
		}
		s.due(changehub.ID) // a round that ran just before may have it wait again
	}
	// The rollback that a verdict asks for has its ticket once the job is done.
	s.awaitsNone(t, "change_hub.change_record WHERE rollback_of = '"+id+"' AND state = 'planned'")
	if got := s.column(id, "verdict"); got != string(v) {
		t.Fatalf("the verdict is %s for the reason %q, want %s", got, s.column(id, "reason"), v)
	}
}

func (s *hubSite) awaitsNone(t *testing.T, rows string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); s.count(rows) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after 30 s there are %s", rows)
		}
	}
}

func hubPlan(replicas int) changes.Plan {
	p := conformance.Plan()
	p.Params = json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, replicas))
	return p
}

func (s *hubSite) approvedChange(tenant string, p changes.Plan) changes.Change {
	s.T.Helper()
	c, err := s.led.Propose(s.as(tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err != nil {
		s.T.Fatal(err)
	}
	s.votes(approval.VoteApprove)(s.T, tenant, c.ID)
	return c
}

// TestChangeHubOnDSN: a write of the tier 3 goes the whole way, with nobody touching the clock, the
// queue or the outbox: two people approve it, the call is reported, the checks fail, a person
// approves the rollback, and that completes. Each move is in the chain of the tenant and the events
// are in the outbox in the same order. The tables show a tenant its own and nobody else anything.
func TestChangeHubOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newHubSite(t)
	p := hubPlan(3)
	p.Tier, p.Window = 3, 2*time.Second
	c := s.approvedChange("acme", p)
	if k := s.ticket("acme", c.ID); len(k.Decisions) != 2 || k.State != approval.Approved {
		t.Fatalf("the ticket of a write of the tier 3 is %+v", k)
	}
	s.finds.Store(c.ID, [2]verifiers.Finding{verifiers.NotYet, verifiers.NotWritten})
	applies := func(id string, p changes.Plan) {
		t.Helper()
		token, err := s.led.Dispatch(s.as("acme"), id, p)
		if err == nil {
			err = s.led.Report(s.as("acme"), token, changes.Outcome{Result: changes.ResultApplied, Receipt: &changes.Receipt{Ref: "r-1"}})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	applies(c.ID, p)
	s.awaits(c.ID, changes.Applied, changes.Verifying)
	s.awaitsNone(t, "change_hub.change_record WHERE state = 'planned'")
	all, err := s.led.List(s.as("acme"), changes.Filter{RollbackOf: c.ID})
	if err != nil || len(all) != 1 || all[0].Tier != 3 {
		t.Fatalf("the rollbacks are %+v, %v", all, err)
	}
	back := all[0]
	s.finds.Store(back.ID, [2]verifiers.Finding{verifiers.Cleared, verifiers.Written})
	s.votes(approval.VoteApprove)(t, "acme", back.ID)
	applies(back.ID, back.Plan)
	s.awaits(back.ID, changes.Applied, changes.Verifying)
	if got := s.column(c.ID, "state"); got != string(changes.RolledBack) {
		t.Errorf("with its rollback completed the change is %s", got)
	}
	var chain, outbox []string
	for query, to := range map[string]*[]string{
		"SELECT action || ' ' || object FROM audit_chain.audit_event WHERE tenant_id = 'acme' AND action LIKE 'change.%' ORDER BY seq":                                                &chain,
		"SELECT topic || ' ' || (convert_from(payload, 'UTF8')::jsonb ->> 'changeId') FROM events_outbox.outbox WHERE tenant_id = 'acme' AND scope = 'aiops/change-hub' ORDER BY seq": &outbox,
	} {
		rows, err := s.admin.Query(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		if *to, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
	}
	names := strings.NewReplacer(c.ID, "it", back.ID, "back", "change.", "")
	if got, want := names.Replace(strings.Join(chain, ", ")), "planned it, pending_approval it, approved it, applying it, applied it, verifying it, failed it, planned back, pending_approval back, "+
		"approved back, rolling_back it, applying back, applied back, verifying back, completed back, rolled_back it"; got != want {
		t.Errorf("the chain holds\n%s, want\n%s", got, want)
	}
	if got, want := names.Replace(strings.Join(outbox, ", ")), "approved it, applied it, verdict it, approved back, applied back, verdict back"; got != want {
		t.Errorf("the outbox holds %s, want %s", got, want)
	}

	if _, err := s.led.Propose(s.as("globex"), identitiesfake.Caller("globex", "alice", true), hubPlan(1)); err != nil {
		t.Fatal(err)
	}
	role, err := driver.PluginRole(s.db.RolePrefix, changehub.ID)
	if err != nil {
		t.Fatal(err)
	}
	for tenant, want := range map[string][4]int{"": {}, "acme": {2, 2, 2, 2}, "globex": {1, 1, 0, 0}} {
		if err := pgx.BeginFunc(t.Context(), s.admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SELECT set_config($1, $2, true)", driver.TenantSetting, tenant); err != nil {
				return err
			}
			if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
				return err
			}
			var got [4]int
			err := tx.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM change_hub.change_record), (SELECT count(*) FROM change_hub.change_plan),
				(SELECT count(*) FROM change_hub.change_receipt), (SELECT count(*) FROM change_hub.verification)`).Scan(&got[0], &got[1], &got[2], &got[3])
			if got != want {
				t.Errorf("a transaction of %q sees %v changes, plans, receipts and verdicts, want %v", tenant, got, want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDispatchesAtOnceOnDSN: more dispatches than the pool has connections go for the same changes at
// once, and each change has one token, one receipt and one verdict.
func TestDispatchesAtOnceOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newHubSite(t)
	const n, each = 6, 6
	var all sync.WaitGroup
	var tokens atomic.Int32
	for i := range n {
		p := hubPlan(i)
		c := s.approvedChange("acme", p)
		s.finds.Store(c.ID, [2]verifiers.Finding{verifiers.Cleared, verifiers.Written})
		for range each {
			all.Go(func() {
				token, err := s.led.Dispatch(s.as("acme"), c.ID, p)
				switch {
				case err == nil:
					tokens.Add(1)
					for range 2 { // the second finds the token spent
						err = errors.Join(err, s.led.Report(s.as("acme"), token, changes.Outcome{Result: changes.ResultApplied, Receipt: &changes.Receipt{}}))
					}
					if !errors.Is(err, changes.ErrToken) || strings.Count(err.Error(), "\n") > 0 {
						t.Errorf("two reports for one token: %v", err)
					}
				case !errors.Is(err, changes.ErrState):
					t.Errorf("Dispatch = %v", err)
				}
			})
		}
	}
	all.Wait()
	s.awaitsNone(t, "change_hub.change_record WHERE state <> 'completed'")
	if r, v := s.count("change_hub.change_receipt"), s.count("change_hub.verification WHERE verdict = 'cleared'"); tokens.Load() != n || r != n || v != n {
		t.Errorf("%d changes have %d tokens, %d receipts and %d verdicts", n, tokens.Load(), r, v)
	}
}

// TestVotesAndReportsAtOnceOnDSN: people vote on some changes of a tenant while the calls of others are
// reported. approval and change-hub both write to the outbox and to the chain of the tenant, in one
// order (ADR-045), so none of their transactions waits for one that waits for it.
func TestVotesAndReportsAtOnceOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newHubSite(t)
	const n = 24
	var votes []approval.Ticket
	var tokens []changes.ChangeToken
	for i := range n {
		c := s.approvedChange("acme", hubPlan(i))
		token, err := s.led.Dispatch(s.as("acme"), c.ID, hubPlan(i))
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
		open, err := s.led.Propose(s.as("acme"), identitiesfake.Caller("acme", "alice", true), hubPlan(n+i))
		if err != nil {
			t.Fatal(err)
		}
		votes = append(votes, s.ticket("acme", open.ID))
	}
	var all sync.WaitGroup
	for w := range 4 {
		all.Go(func() {
			for i := w; i < n; i += 4 {
				if _, err := s.floor.Decide(s.as("acme"), votes[i].ID, identitiesfake.Caller("acme", "ann", true), approval.VoteApprove, votes[i].Digest, "test", ""); err != nil {
					t.Errorf("Decide = %v", err)
				}
			}
		})
		all.Go(func() {
			for i := w; i < n; i += 4 {
				if err := s.led.Report(s.as("acme"), tokens[i], changes.Outcome{Result: changes.ResultFailed, Reason: "it failed"}); err != nil {
					t.Errorf("Report = %v", err)
				}
			}
		})
	}
	all.Wait()
	if n := s.count("pg_stat_database WHERE datname = current_database() AND deadlocks > 0"); n != 0 {
		t.Error("PostgreSQL ended a transaction that waited for one that waited for it")
	}
}

// TestAnOpenCallShowsSignsOfLifeOnDSN: while its call runs a change is seen by the process that signed
// the token, so the job that looks for calls of dead processes leaves it. Once nothing is seen for a
// minute the call is lost.
func TestAnOpenCallShowsSignsOfLifeOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newHubSite(t)
	c := s.approvedChange("acme", hubPlan(1))
	token, err := s.led.Dispatch(s.as("acme"), c.ID, hubPlan(1))
	if err != nil {
		t.Fatal(err)
	}
	first := s.column(c.ID, "seen_at")
	for end := time.Now().Add(time.Minute); s.column(c.ID, "seen_at") == first; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a minute after the dispatch there is no sign of life")
		}
	}
	s.due(changehub.ID)
	s.awaitsNone(t, "jobs_queue.river_job WHERE state IN ('available', 'running') AND scope = '"+changehub.ID+"'")
	if _, err := s.led.Check(s.as("acme"), token); err != nil {
		t.Errorf("Check of an open call = %v", err)
	}
	// The call of a process that is gone: this one never signed its token.
	s.sql("UPDATE change_hub.change_record SET token_id = 'of another', seen_at = now() - interval '2 minutes' WHERE id = $1", c.ID)
	s.sql("UPDATE jobs_queue.river_job SET args = jsonb_set(args, '{payload}', to_jsonb(encode(convert_to($1, 'UTF8'), 'base64'))) WHERE kind LIKE '%watch' AND state = 'scheduled'",
		fmt.Sprintf(`{"change":"%s","token":"of another"}`, c.ID))
	s.due(changehub.ID)
	s.awaits(c.ID, changes.Applying)
	if state, reason := s.column(c.ID, "state"), s.column(c.ID, "reason"); state != string(changes.Uncertain) || reason != changes.ExecutorLost {
		t.Errorf("the change is %s for the reason %q", state, reason)
	}
}

// TestALeaseForATokenOfTheLedgerOnDSN: the rows change-hub and credential-lease beside each other, with
// the mechanism of the test distribution. A token that the ledger signed has one lease, which ends with
// the call or, where nobody ends it, by a job of the queue; and nothing that a row wrote holds either.
func TestALeaseForATokenOfTheLedgerOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newHubSite(t, credentiallease.Plugin)
	_, sp := secretsfake.New()
	issuer, mechanism := leasestatic.New()
	kerneltest.Mount(s.root, sp)
	s.mount(credentiallease.Plugin, nil, moduleOf(t, credentiallease.Plugin))
	var leases credentials.Leases
	kerneltest.Mount(s.root, mechanism, kernel.Define(kernel.Plugin{ID: "aiops-test/leases-reader", Inject: []kernel.Dep{kernel.Need(credentials.Key)},
		Apply: func(c *kernel.Context, _ any) error { leases = credentials.Key.Of(c); return nil }}))
	var secret []string
	token := func(replicas int) (changes.ChangeToken, changes.Claims) {
		t.Helper()
		c := s.approvedChange("acme", hubPlan(replicas))
		token, err := s.led.Dispatch(s.as("acme"), c.ID, hubPlan(replicas))
		claims, cerr := s.led.Check(s.as("acme"), token)
		if err := errors.Join(err, cerr); err != nil {
			t.Fatal(err)
		}
		secret = append(secret, string(token))
		return token, claims
	}
	write := func(token changes.ChangeToken) credentials.Lease {
		t.Helper()
		l, err := leases.Write(s.as("acme"), token)
		if err != nil {
			t.Fatal(err)
		}
		secret = append(secret, string(l.Value()))
		return l
	}
	a, of := token(1)
	l := write(a)
	if !issuer.Holds("acme", of, l.Value()) || l.Expires.After(of.Expires) {
		t.Errorf("the lease ends at %s and its token at %s", l.Expires, of.Expires)
	}
	if _, err := leases.Write(s.as("acme"), a+"\n"); !errors.Is(err, changes.ErrToken) { // another spelling is no other token
		t.Errorf("Write for the token with a line break = %v", err)
	}
	if _, err := leases.Write(s.as("acme"), a); !errors.Is(err, credentials.ErrLeased) {
		t.Errorf("a second Write = %v", err)
	}
	if err := leases.End(s.as("acme"), a); err != nil || issuer.Holds("acme", of, l.Value()) {
		t.Errorf("End = %v, and the credential holds: %v", err, issuer.Holds("acme", of, l.Value()))
	}
	if err := s.led.Report(s.as("acme"), a, changes.Outcome{Result: changes.ResultLost}); err != nil {
		t.Fatal(err)
	}
	if _, err := leases.Write(s.as("acme"), a); !errors.Is(err, changes.ErrToken) {
		t.Errorf("Write for a spent token = %v", err)
	}

	// The call of b never comes back, and its token ends.
	b, of := token(2)
	l = write(b)
	s.sql("UPDATE credential_lease.lease SET ends_at = now() - interval '1 second'")
	s.due(credentiallease.ID)
	s.awaitsNone(t, "credential_lease.lease")
	if issuer.Holds("acme", of, l.Value()) {
		t.Error("after the sweep the credential of a call that never came back holds")
	}
	for _, table := range []string{"credential_lease.lease", "change_hub.change_record", "change_hub.change_receipt", "audit_chain.audit_event", "events_outbox.outbox", "jobs_queue.river_job"} {
		for i, x := range secret {
			if n := s.count(table + " t WHERE position('" + x + "' in t::text) > 0"); n != 0 {
				t.Errorf("%s holds secret %d", table, i)
			}
		}
	}
	if n := s.count("audit_chain.audit_event WHERE action LIKE 'credential.%'"); n != 4 {
		t.Errorf("two leases have %d records, want one for each beginning and end", n)
	}
}

// planner is an executor of the test that says how it was called.
type planner struct{ calls chan string }

func (planner) Describe(context.Context) (*executors.Spec, error) {
	return &executors.Spec{Actions: []executors.ActionSpec{{Name: "scale", Title: "Scale", Tier: 1, Params: json.RawMessage(`{"type":"object"}`),
		Targets: []changes.TargetKind{"workload"}, Effects: executors.Write, Rollback: changes.Noop, Deadline: time.Minute, Window: 90 * time.Second}}}, nil
}

func (p planner) Plan(context.Context, *executors.PlanRequest) (*executors.Plan, error) {
	p.calls <- "plan"
	return &executors.Plan{Resolved: json.RawMessage(`{"uid":"u-1"}`)}, nil
}

func (p planner) Apply(context.Context, *executors.ApplyRequest) (*changes.Receipt, error) {
	p.calls <- "apply"
	return &changes.Receipt{}, nil
}

func (p planner) Rollback(context.Context, *executors.RollbackRequest) (*changes.Receipt, error) {
	p.calls <- "rollback"
	return &changes.Receipt{}, nil
}

func (p planner) Verify(context.Context, *executors.ReadbackRequest) (*executors.Readback, error) {
	p.calls <- "verify"
	return &executors.Readback{State: executors.Applied}, nil
}

// TestPlanAndVerifyGetNoLeaseOnDSN: an executor plans and reads back through its dispatcher, beside the
// ledger and the leases, and no mechanism is asked: neither request has a way to a lease, and nothing
// that they hold is a token. What the plan says of the window is what the ledger keeps. The one lease
// is that of the call, which the job of the dispatcher makes once the change is approved.
func TestPlanAndVerifyGetNoLeaseOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newHubSite(t, credentiallease.Plugin, remediation.Plugin)
	_, sp := secretsfake.New()
	_, mechanism := leasestatic.New()
	kerneltest.Mount(s.root, sp)
	s.mount(credentiallease.Plugin, nil, moduleOf(t, credentiallease.Plugin))
	s.mount(remediation.Plugin, nil, moduleOf(t, remediation.Plugin))
	x := planner{make(chan string, 8)}
	var reg executors.Registry
	var leases credentials.Leases
	kerneltest.Mount(s.root, mechanism, kernel.Define(kernel.Plugin{ID: "aiops-test/planner", Inject: []kernel.Dep{kernel.Need(executors.Key), kernel.Need(credentials.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			reg, leases = executors.Key.Of(c), credentials.Key.Of(c)
			return reg.Register(c, "world", x)
		}}))
	p, err := reg.Plan(s.as("acme"), executors.Request(hubPlan(1)))
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.led.Propose(s.as("acme"), identitiesfake.Caller("acme", "alice", true), p)
	if err != nil || c.Plan.Window != 90*time.Second {
		t.Fatalf("the ledger has %+v, %v", c, err)
	}
	if got, err := reg.Verify(s.as("acme"), c); err != nil || got.State != executors.Applied {
		t.Fatalf("Verify = %+v, %v", got, err)
	}
	for what, x := range map[string]string{"the id of the change": c.ID, "the digest of the plan": fmt.Sprintf("%x", c.Plan.Digest())} {
		if l, err := leases.Write(s.as("acme"), changes.ChangeToken(x)); !errors.Is(err, changes.ErrToken) || l.Valid(time.Now()) {
			t.Errorf("Write for %s = %v, %v; want changes.ErrToken", what, l, err)
		}
	}
	if a, b := <-x.calls, <-x.calls; a != "plan" || b != "verify" || len(x.calls) != 0 {
		t.Errorf("the executor was called for %s, %s and %d more", a, b, len(x.calls))
	}
	if n := s.count("credential_lease.lease") + s.count("audit_chain.audit_event WHERE action LIKE 'credential.%'"); n != 0 {
		t.Errorf("after Plan and Verify there are %d leases and records of one", n)
	}
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, changes.Approved, changes.Applying)
	if a, b := <-x.calls, <-x.calls; a != "plan" || b != "apply" {
		t.Errorf("for an approved change the executor was called for %s and %s", a, b)
	}
	if n := s.count("credential_lease.lease"); n != 1 {
		t.Errorf("the call had %d leases", n)
	}
}
