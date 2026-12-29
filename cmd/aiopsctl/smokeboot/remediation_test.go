// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	credentiallease "github.com/mutex-solutions/aiops-platform/plugins/credential-lease"
	remediation "github.com/mutex-solutions/aiops-platform/plugins/remediation"
	verifyreadback "github.com/mutex-solutions/aiops-platform/plugins/verify-readback"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	approvalsuite "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	hubsuite "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/conformance"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	executornoop "github.com/mutex-solutions/aiops-platform/test/dist/plugins/executor-noop"
	leasestatic "github.com/mutex-solutions/aiops-platform/test/dist/plugins/lease-static"
)

// writeSite is the write path of S5, row by row: approval, change-hub, credential-lease, remediation
// and verify-readback, on the real rows of sql, jobs, events, audit and clock, with the mechanism and
// the executor of the test distribution. Nothing on it drives a job, an event or a clock.
type writeSite struct {
	*hubSite
	dispatcher *kernel.Fiber
	reg        executors.Registry
	far        *executornoop.Far
	issuer     *leasestatic.Issuer
	leased     atomic.Int32 // the writes for which the far end took a lease that its issuer holds
}

func newWriteSite(t *testing.T, noop map[string]any) *writeSite {
	t.Helper()
	dir, tp := tenantsfake.NewDirectory("default")
	for _, tenant := range []string{"acme", "globex"} {
		for _, who := range append([]string{"alice"}, voters...) {
			dir.Bind(tenant, "fake#"+who, tenants.Approver)
		}
	}
	_, scrub := piifake.New() // without which the ledger keeps no words of an executor
	row := changehub.New()
	s := &writeSite{hubSite: &hubSite{approvalSite: newApprovalSite(t, approvalsuite.Config(approvalsuite.Table()), func(root *kernel.Root) { kerneltest.Mount(root, tp, scrub) },
		ahead(row), ahead(credentiallease.Plugin), ahead(remediation.Plugin))}}
	_, store := secretsfake.New()
	var mechanism, executor kernel.Plugin
	s.issuer, mechanism = leasestatic.New()
	s.far, executor = executornoop.New()
	s.far.Admits = func(tenant, change string, rollback bool, l credentials.Lease) bool {
		held := s.issuer.Holds(tenant, changes.Claims{ChangeID: change, Rollback: rollback}, l.Value())
		if held {
			s.leased.Add(1)
		}
		return held
	}
	kerneltest.Mount(s.root, store)
	s.hub = s.mount(row, nil, moduleOf(t, row))
	s.mount(credentiallease.Plugin, nil, moduleOf(t, credentiallease.Plugin))
	s.dispatcher = s.mount(remediation.Plugin, nil, moduleOf(t, remediation.Plugin))
	s.mount(verifyreadback.Plugin, nil, moduleOf(t, verifyreadback.Plugin))
	if err := s.root.Plugin(executor, noop).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Two readers, since that of the dispatcher restarts with it.
	kerneltest.Mount(s.root, mechanism, kernel.Define(kernel.Plugin{ID: "aiops-test/ledger-reader", Inject: []kernel.Dep{kernel.Need(changes.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.led = changes.Key.Of(c); return nil }}), kernel.Define(kernel.Plugin{ID: "aiops-test/planner", Inject: []kernel.Dep{kernel.Need(executors.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.reg = executors.Key.Of(c); return nil }}))
	return s
}

// proposes does what a surface does for alice: it has the dispatcher plan the action, and proposes that.
func (s *writeSite) proposes(tenant, action, params string) changes.Change {
	s.T.Helper()
	p, err := s.reg.Plan(s.as(tenant), &executors.PlanRequest{Executor: executornoop.Name, Action: action, Target: hubsuite.Plan().Target, Params: json.RawMessage(params)})
	if err != nil {
		s.T.Fatal(err)
	}
	c, err := s.led.Propose(s.as(tenant), identitiesfake.Caller(tenant, "alice", true), p)
	if err != nil || c.State != changes.PendingApproval {
		s.T.Fatalf("the proposed change is %+v, %v", c, err)
	}
	return c
}

func (s *writeSite) get(tenant, id string) changes.Change {
	s.T.Helper()
	c, err := s.led.Get(s.as(tenant), id)
	if err != nil {
		s.T.Fatal(err)
	}
	return c
}

// steps are the states between the approval and the end of a change.
var steps = []changes.State{changes.PendingApproval, changes.Approved, changes.Applying, changes.Applied, changes.Verifying}

// story is what the chain of the tenant holds, in its order, with each record of a move as the state.
func (s *writeSite) story(tenant string, names ...string) string {
	s.T.Helper()
	rows, err := s.admin.Query(s.T.Context(), "SELECT action || ' ' || object FROM audit_chain.audit_event WHERE tenant_id = $1 AND action <> 'chain.sealed' ORDER BY seq", tenant)
	if err != nil {
		s.T.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.T.Fatal(err)
	}
	return strings.NewReplacer(names...).Replace(strings.Join(all, ", "))
}

// TestRemediationOnDSN is the whole way of one write: the dispatcher plans, alice proposes, she has no
// vote herself and a second person approves. From there on nobody does anything. The job plans again,
// the ledger signs the token, the mechanism makes the lease, the executor writes once with it, and the
// read-back finds the write. Nothing at S5 knows of the condition, so the change ends uncertain with
// no_data, and nothing rolls back. The chain of the tenant holds each step in its order.
func TestRemediationOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newWriteSite(t, map[string]any{"window": "1s"})
	c := s.proposes("acme", executornoop.Mark, `{"mark":"a"}`)
	k := s.ticket("acme", c.ID)
	if _, err := s.floor.Decide(s.as("acme"), k.ID, identitiesfake.Caller("acme", "alice", true), approval.VoteApprove, k.Digest, "test", ""); !errors.Is(err, approval.ErrRequester) {
		t.Errorf("the vote of who asks = %v", err)
	}
	if all, writes := s.far.Traffic(); all != 1 || writes != 0 {
		t.Errorf("a proposal sent %d requests, %d of them writes", all, writes)
	}
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, steps...)
	c = s.get("acme", c.ID)
	if c.State != changes.Uncertain || c.Verdict != changes.VerdictUncertain || c.Reason != changes.NoData || c.Receipt == nil || c.Receipt.Ref != "write-1" {
		t.Fatalf("the change ends as %+v", c)
	}
	if _, writes := s.far.Traffic(); writes != 1 || s.leased.Load() != 1 {
		t.Errorf("one approval made %d writes, %d with its lease", writes, s.leased.Load())
	}
	if n := s.count("change_hub.change_record WHERE rollback_of <> ''"); n != 0 {
		t.Errorf("an uncertain change asks for %d rollbacks", n)
	}
	if got, want := s.story("acme", c.ID, "it", k.ID, "ticket", "change.", ""), "planned it, approval.requested ticket, pending_approval it, approval.decided ticket, approved it, applying it, "+
		"credential.requested it, executor.called it, credential.ended it, applied it, verifying it, uncertain it"; got != want {
		t.Errorf("the chain holds\n%s, want\n%s", got, want)
	}
	if n := s.count("jobs_queue.river_job WHERE scope = '" + remediation.ID + "' AND state <> 'completed'"); n != 0 {
		t.Errorf("%d jobs of the dispatcher are not completed", n)
	}
	for _, table := range []string{"change_hub.change_record", "change_hub.change_receipt", "audit_chain.audit_event", "events_outbox.outbox", "jobs_queue.river_job", "credential_lease.lease"} {
		if n := s.count(table + " t WHERE position('" + leasestatic.Prefix + "' in t::text) > 0"); n != 0 {
			t.Errorf("%s holds a credential", table)
		}
	}
}

// TestAFailedWriteIsUndoneOnceApprovedOnDSN: the executor does a part of its write and fails. The
// ledger asks for the rollback, which is a change that a person approves, and the dispatcher undoes
// what was written. A write that its target does not show fails in the read-back.
func TestAFailedWriteIsUndoneOnceApprovedOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newWriteSite(t, map[string]any{"window": "3s"})
	rollback := func(id string) changes.Change {
		t.Helper()
		s.awaitsNone(t, "change_hub.change_record WHERE state = 'planned'")
		all, err := s.led.List(s.as("acme"), changes.Filter{RollbackOf: id})
		if err != nil || len(all) != 1 {
			t.Fatalf("the rollbacks of the change are %+v, %v", all, err)
		}
		return all[0]
	}
	s.far.Break()
	c := s.proposes("acme", executornoop.Mark, `{"mark":"a"}`)
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, steps...)
	if got := s.get("acme", c.ID); got.State != changes.Failed || got.Verdict != "" || got.Receipt != nil {
		t.Fatalf("a write that failed half way leaves %+v", got)
	}
	back := rollback(c.ID)
	if _, writes := s.far.Traffic(); writes != 1 {
		t.Errorf("before its approval the rollback made %d writes", writes-1)
	}
	s.votes(approval.VoteApprove)(t, "acme", back.ID)
	s.awaits(back.ID, steps...)
	if got := s.get("acme", back.ID); got.Receipt == nil || got.Reason != changes.NoData || s.leased.Load() != 2 {
		t.Errorf("the rollback ends as %+v, with %d leases", got, s.leased.Load())
	}
	if got, err := s.reg.Verify(s.as("acme"), c); err != nil || got.State != executors.NotApplied {
		t.Errorf("after the rollback the write reads %+v, %v", got, err)
	}

	// Somebody puts the target back before the window of the write ends.
	d := s.proposes("acme", executornoop.Mark, `{"mark":"b"}`)
	s.votes(approval.VoteApprove)(t, "acme", d.ID)
	s.awaits(d.ID, changes.PendingApproval, changes.Approved, changes.Applying)
	s.far.Lose("acme", d.Plan.Target)
	s.awaits(d.ID, changes.Applied, changes.Verifying)
	if got := s.get("acme", d.ID); got.State != changes.Failed || got.Verdict != changes.VerdictFailed {
		t.Errorf("a write that the target does not show ends as %+v", got)
	}
	rollback(d.ID)
	// A poke has no rollback, so nobody is asked for one.
	s.far.Break()
	e := s.proposes("acme", executornoop.Poke, ``)
	s.votes(approval.VoteApprove)(t, "acme", e.ID)
	s.awaits(e.ID, steps...)
	if n := s.count("change_hub.change_record WHERE rollback_of = '" + e.ID + "'"); n != 0 || s.get("acme", e.ID).State != changes.Failed {
		t.Errorf("a failed poke is %s with %d rollbacks", s.get("acme", e.ID).State, n)
	}
}

// TestApplyTwiceIsOneWriteOnDSN: the queue runs the job of each change again and again, before the call
// has ended and after it, and each change is written once.
func TestApplyTwiceIsOneWriteOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newWriteSite(t, map[string]any{"window": "1m"})
	release := s.far.Hang("acme")
	defer release()
	const n = 3
	var ids []string
	for i := range n {
		c := s.proposes("acme", executornoop.Mark, `{"mark":"`+string(rune('a'+i))+`"}`)
		s.votes(approval.VoteApprove)(t, "acme", c.ID)
		ids = append(ids, c.ID)
	}
	for _, id := range ids {
		s.awaits(id, changes.PendingApproval, changes.Approved)
	}
	again := func() {
		t.Helper()
		// The same job under another id, as an event that is delivered again leaves it.
		s.sql(`INSERT INTO jobs_queue.river_job (args, kind, max_attempts, queue, scheduled_at, state, priority, metadata)
			SELECT args, kind, max_attempts, queue, now(), 'available', priority, metadata FROM jobs_queue.river_job WHERE scope = $1`, remediation.ID)
		s.awaitsNone(t, "jobs_queue.river_job WHERE state IN ('available', 'retryable') AND scope = '"+remediation.ID+"'")
	}
	again()
	if _, writes := s.far.Traffic(); writes != 0 {
		t.Errorf("a far end that hangs has %d writes", writes)
	}
	release()
	for _, id := range ids {
		s.awaits(id, changes.Applying)
	}
	again()
	s.awaitsNone(t, "jobs_queue.river_job WHERE state <> 'completed' AND scope = '"+remediation.ID+"'")
	if _, writes := s.far.Traffic(); writes != n || s.count("change_hub.change_receipt") != n || s.count("audit_chain.audit_event WHERE action = 'executor.called'") != n {
		t.Errorf("%d approvals made %d writes, %d receipts and %d calls on record", n, writes, s.count("change_hub.change_receipt"), s.count("audit_chain.audit_event WHERE action = 'executor.called'"))
	}
}

// TestAHungExecutorIsLostAndTheNextTenantStillRunsOnDSN: an executor that does not come back for one
// tenant, whatever its context says, costs that tenant its change, which ends uncertain with
// executor_lost and has no lease any more. The change of the next tenant is applied meanwhile.
func TestAHungExecutorIsLostAndTheNextTenantStillRunsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newWriteSite(t, map[string]any{"window": "1m", "deadline": "5s"})
	release := s.far.Hang("acme")
	defer release()
	c, d := s.proposes("acme", executornoop.Mark, `{"mark":"a"}`), s.proposes("globex", executornoop.Mark, `{"mark":"a"}`)
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, changes.PendingApproval, changes.Approved)
	s.votes(approval.VoteApprove)(t, "globex", d.ID)
	s.awaits(d.ID, changes.PendingApproval, changes.Approved, changes.Applying)
	if got, hung := s.get("globex", d.ID), s.get("acme", c.ID); got.Receipt == nil || hung.State != changes.Applying {
		t.Errorf("while the change of acme is %s that of globex is %+v", hung.State, got)
	}
	s.awaits(c.ID, changes.Applying)
	if got := s.get("acme", c.ID); got.State != changes.Uncertain || got.Reason != changes.ExecutorLost || got.Receipt != nil {
		t.Errorf("the change of a call that never came back is %+v", got)
	}
	if n := s.count("credential_lease.lease WHERE NOT ended"); n != 0 {
		t.Errorf("%d leases outlive their calls", n)
	}
	if n := s.count("change_hub.change_record WHERE rollback_of <> ''"); n != 0 {
		t.Errorf("a lost call asks for %d rollbacks", n)
	}
}

// TestARestartOfTheDispatcherLosesItsCallOnDSN: the row restarts while an executor is at work that takes
// longer than an unload may. The change does not stay applying, and the queue does not apply it again.
func TestARestartOfTheDispatcherLosesItsCallOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newWriteSite(t, map[string]any{"window": "1m"})
	c := s.proposes("acme", executornoop.Mark, `{"mark":"a"}`)
	next := s.proposes("acme", executornoop.Mark, `{"mark":"b"}`)
	s.votes(approval.VoteApprove)(t, "acme", next.ID)
	s.awaits(next.ID, changes.PendingApproval, changes.Approved, changes.Applying)
	// The plan is made and the ledger has signed before the far end stalls, which the write alone meets.
	release := s.far.Hang("acme")
	s.votes(approval.VoteApprove)(t, "acme", c.ID)
	s.awaits(c.ID, changes.PendingApproval, changes.Approved)
	defer release()
	s.until("the executor is at work", func() bool { return s.far.Hanging() == 1 }) // which its record comes before
	restarted := make(chan error, 1)
	go func() {
		restarted <- errors.Join(s.dispatcher.Update(t.Context(), map[string]any{"patience": "1m"}), s.dispatcher.Await(t.Context()))
	}()
	s.awaits(c.ID, changes.Applying) // the row gives the call up before the kernel gives up the row
	release()
	if err := <-restarted; err != nil {
		t.Fatal(err)
	}
	if got := s.get("acme", c.ID); got.State != changes.Uncertain || got.Reason != changes.ExecutorLost {
		t.Errorf("after a restart in the middle of its call the change is %s for the reason %q", got.State, got.Reason)
	}
	s.awaitsNone(t, "jobs_queue.river_job WHERE state <> 'completed' AND scope = '"+remediation.ID+"'")
	if n := s.count("audit_chain.audit_event WHERE action = 'executor.called'"); n != 2 {
		t.Errorf("two changes had %d calls", n)
	}
	if !slices.Contains([]changes.State{changes.Applied, changes.Verifying}, s.get("acme", next.ID).State) {
		t.Errorf("the change before it is %s", s.get("acme", next.ID).State)
	}
}

// TestAVoteThatIsHeardOfLateIsNotWrittenOnDSN: the ledger is down when a person approves, and hears of
// it a day later. The change goes back for approval, and the executor is not called.
func TestAVoteThatIsHeardOfLateIsNotWrittenOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newWriteSite(t, map[string]any{"window": "1s"})
	c := s.proposes("acme", executornoop.Mark, `{"mark":"a"}`)
	k := s.ticket("acme", c.ID)
	s.unload(s.hub)
	if got, err := s.floor.Decide(s.as("acme"), k.ID, identitiesfake.Caller("acme", "ann", true), approval.VoteApprove, k.Digest, "test", ""); err != nil || got.State != approval.Approved {
		t.Fatalf("the vote gives %+v, %v", got, err)
	}
	s.sql("UPDATE approval.approval_request SET created_at = created_at - interval '1 day', updated_at = updated_at - interval '1 day'")
	s.sql("UPDATE approval.approval_decision SET at = at - interval '1 day'")
	s.sql("UPDATE change_hub.change_record SET created_at = created_at - interval '1 day', updated_at = updated_at - interval '1 day'")
	row := changehub.New()
	s.hub = s.mount(row, nil, moduleOf(t, row))
	s.until("the change ends or goes back", func() bool { return s.column(c.ID, "reason") != "" })
	if state, why := s.column(c.ID, "state"), s.column(c.ID, "reason"); state != string(changes.PendingApproval) || !strings.Contains(why, "it waited longer than 15m0s") {
		t.Errorf("a day after the vote the change is %s for the reason %q", state, why)
	}
	if _, writes := s.far.Traffic(); writes != 0 || s.count("audit_chain.audit_event WHERE action = 'executor.called'") != 0 {
		t.Errorf("a day after the vote there are %d writes", writes)
	}
}
