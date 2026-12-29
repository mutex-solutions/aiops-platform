// SPDX-License-Identifier: Apache-2.0

package changehub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	"github.com/mutex-solutions/aiops-platform/plugins/change-hub/internal/hub"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/conformance"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The plan says which GitOps controller owns the target. A write that such a controller undoes at its next
// reconcile is offered with that warning, on the ticket that people decide on and in the ledger
// (05-c3-pillars.md section 6.2).
func TestAWriteThatGitOpsUndoesIsShownAsOne(t *testing.T) {
	s := newSite(t, nil)
	const owner = "kustomize.toolkit.fluxcd.io/name=shop"
	mine, theirs := plan(1), plan(2)
	theirs.Resolved = json.RawMessage(`{"uid":"u-2","managedBy":"` + owner + `"}`)
	first := s.propose("acme", mine)
	s.propose("acme", theirs)
	tickets := s.floor.Tickets("acme")
	if got := tickets[0].For; got.Kind != approval.ForChange || got.ID != first.ID || len(got.Says) != 0 {
		t.Errorf("the ticket of %s stands for %+v", first.ID, got)
	}
	if len(tickets) != 2 || strings.Contains(fmt.Sprintf("%+v", tickets[0]), "GitOps") || !strings.Contains(fmt.Sprintf("%+v", tickets[1]), "GitOps") || !strings.Contains(fmt.Sprintf("%+v", tickets[1]), owner) {
		t.Errorf("the tickets are %+v, want the warning with its owner on the second alone", tickets)
	}
	// What somebody wrote on the object is one line of a bounded length, whatever it holds.
	odd, err := json.Marshal(map[string]string{"managedBy": strings.Repeat("\n\x1b\"\U0001F6A2", 500)})
	if err != nil {
		t.Fatal(err)
	}
	theirs.Resolved = odd
	if c := s.propose("acme", theirs); c.State != changes.PendingApproval || strings.ContainsAny(c.Plan.Warning(), "\n\x1b") || len(c.Plan.Warning()) > approval.MaxWarning {
		t.Errorf("with an odd annotation the change is %s, with the warning %q", c.State, c.Plan.Warning())
	}
}

// Each check on a change is counted, by what it asks and what it finds (03-c3-kernel.md section 6). One that
// could not look is unreadable, and a round that does not ask a question counts none.
func TestTheChecksAreCounted(t *testing.T) {
	s := newSite(t, nil)
	s.verifies()
	series, m := metricsfake.New()
	kerneltest.Mount(s.root, m)
	if err := s.root.Settle(t.Context()); err != nil { // the child of the row that binds its metrics
		t.Fatal(err)
	}
	c := s.approved("acme", plan(1))
	s.report("acme", s.dispatch("acme", c.ID, plan(1)), applied)
	s.runDue() // too early for the condition, and the write is not looked at yet
	s.finds.Store(c.ID, findings(changes.VerdictStillPresent, ""))
	s.clock.skip(window)
	s.runDue()
	got := map[string]float64{}
	for _, x := range series.Series() {
		if x.Name == "aiops_verify_checks_total" {
			said := map[string]string{}
			for _, l := range x.Labels {
				said[l.Key] = l.Value
			}
			got[said["question"]+" "+said["finding"]] += x.Value
		}
	}
	if want := map[string]float64{"condition not_yet": 2, "write written": 1}; !maps.Equal(got, want) {
		t.Errorf("the checks are counted as %v, want %v", got, want)
	}
}

// A change that is taken back is denied with its reason and by whom, and its ticket ends with it. Another
// change of the plan that waits on the ticket keeps it, with the votes that it has.
func TestAChangeThatIsTakenBackEndsItsTicket(t *testing.T) {
	s := newSite(t, nil)
	one, other := s.propose("acme", plan(1)), s.propose("acme", plan(1))
	ticket := s.ticket("acme", one.ID)
	if s.ticket("acme", other.ID) != ticket {
		t.Fatal("two changes of one plan have a ticket each")
	}
	withdraw := func(id string) {
		t.Helper()
		if err := s.hub.Withdraw(s.as("acme"), id, "fake#amy", "the incident ended"); err != nil {
			t.Fatal(err)
		}
	}
	state := func() string {
		for _, x := range s.floor.Tickets("acme") {
			if x.ID == ticket {
				return strings.TrimSpace(string(x.State) + " " + x.Reason)
			}
		}
		return ""
	}
	withdraw(one.ID)
	if got := state(); got != "open" {
		t.Errorf("another change waits on the ticket, and it is %s", got)
	}
	if got, want := s.told("acme", one.ID), []string{"change.verdict denied  the incident ended"}; !slices.Equal(got, want) {
		t.Errorf("the outbox holds %q, want %q", got, want)
	}
	if all := s.records("acme", one.ID); all[len(all)-1].Actor != "fake#amy" || all[len(all)-1].Action != "change.denied" || all[len(all)-1].Detail["approval"] != ticket {
		t.Errorf("the chain ends with %+v", all[len(all)-1])
	}
	withdraw(other.ID)
	if got, want := state(), "denied "+approval.ReasonWithdrawn; got != want {
		t.Errorf("with nobody left the ticket is %q, want %q", got, want)
	}
	if err := s.tell("acme", ticket); err != nil { // and its event changes nothing
		t.Fatal(err)
	}
	if got := s.get("acme", other.ID); got.State != changes.Denied || got.Reason != "the incident ended" {
		t.Errorf("behind the event of its ticket the change is %s, %q", got.State, got.Reason)
	}
}

// A process that ends between the two leaves the ticket to the job of the change. One that came to the
// ticket meanwhile asks for another.
func TestATicketThatNobodyGaveBackEndsByTheJob(t *testing.T) {
	s := newSite(t, nil)
	c := s.propose("acme", plan(1))
	ticket := s.ticket("acme", c.ID)
	s.exec("acme", "UPDATE change_record SET state = 'denied' WHERE id = $1", c.ID) // the job of the proposal is there still
	s.clock.skip(time.Minute)
	s.runDue()
	if got := s.floor.Tickets("acme")[0]; got.State != approval.Denied || got.Reason != approval.ReasonWithdrawn {
		t.Errorf("the ticket is %s, %q", got.State, got.Reason)
	}
	late := s.propose("acme", plan(1))
	s.exec("acme", "UPDATE change_record SET approval_id = $2 WHERE id = $1", late.ID, ticket) // it got the ticket just before
	if err := s.tell("acme", ticket); err != nil {
		t.Fatal(err)
	}
	if got, now := s.get("acme", late.ID), s.ticket("acme", late.ID); got.State != changes.PendingApproval || now == ticket {
		t.Errorf("a change that came to a ticket which was taken back is %s on the ticket %s", got.State, now)
	}
}

// The ticket of a change goes with the change also where the ledger never had its id: the write of it failed, or
// the process ended there, and the change was taken back before its job came to it.
func TestATicketThatTheLedgerNeverHadEndsWithTheChange(t *testing.T) {
	s := newSite(t, nil)
	s.appends.Store(func(r audit.Record) error {
		if r.Action == "change.pending_approval" {
			return errBroken
		}
		return nil
	})
	c, err := s.hub.Propose(s.as("acme"), identitiesfake.Caller("acme", "alice", true), plan(1))
	if all := s.floor.Tickets("acme"); err != nil || c.State != changes.Planned || len(all) != 1 || all[0].State != approval.Open {
		t.Fatalf("the change is %s, %v, and the tickets are %+v; want one that the change does not know", c.State, err, all)
	}
	s.appends.Store(func(audit.Record) error { return nil })
	if err := s.hub.Withdraw(s.as("acme"), c.ID, "fake#amy", "the incident ended"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		s.clock.skip(time.Minute)
		s.runDue()
	}
	if got, all := s.get("acme", c.ID), s.floor.Tickets("acme"); got.State != changes.Denied || len(all) != 1 || all[0].State != approval.Denied || all[0].Reason != approval.ReasonWithdrawn {
		t.Errorf("the change is %s, and the tickets are %+v, want the one taken back with it", got.State, all)
	}
}

func TestConfigIsChecked(t *testing.T) {
	for name, c := range map[string]struct {
		config map[string]any
		want   string // "" for a good one
	}{
		"the defaults":              {nil, ""},
		"a token of no time":        {map[string]any{"tokenTTL": "0s"}, "tokenTTL"},
		"a token of a day":          {map[string]any{"tokenTTL": "24h", "rotateEvery": "48h"}, "tokenTTL"},
		"a key under its tokens":    {map[string]any{"tokenTTL": "5m", "rotateEvery": "9m"}, "rotateEvery"},
		"a key above its tokens":    {map[string]any{"tokenTTL": "5m", "rotateEvery": "10m"}, ""},
		"no window":                 {map[string]any{"verifyWindow": "0s"}, "verifyWindow"},
		"no lookback":               {map[string]any{"candidateLookback": "1s"}, "candidateLookback"},
		"no deadline of a verifier": {map[string]any{"guard": map[string]any{"deadline": "0s"}}, "guard"},
		"an unknown field":          {map[string]any{"ttl": "5m"}, "unknown field"},
	} {
		if _, err := changehub.New().Decode(c.config); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func plan(replicas int) changes.Plan {
	p := conformance.Plan()
	p.Params = json.RawMessage(fmt.Sprintf(`{"replicas":%d}`, replicas))
	return p
}

// steps are the states that the chain says the change went through.
func (s *site) steps(tenant, id string) (out []changes.State) {
	s.Helper()
	for _, r := range s.records(tenant, id) {
		out = append(out, changes.State(strings.TrimPrefix(r.Action, "change.")))
	}
	return out
}

// Whatever state a change is in, no call, no word of the approval and no job takes it along a way
// that the table does not have.
func TestNothingMovesAChangeOutsideTheTable(t *testing.T) {
	s := newSite(t, nil)
	s.verifies()
	for i, state := range changes.States() {
		p := plan(100 + i)
		c := s.approved("acme", p)
		token := s.dispatch("acme", c.ID, p)
		s.finds.Store(c.ID, findings(changes.VerdictStillPresent, ""))
		s.exec("acme", "UPDATE change_record SET state = $2, token_ends = now() - interval '1 day' WHERE id = $1", c.ID, string(state))
		before := len(s.records("acme", c.ID))
		_, dispatch := s.hub.Dispatch(s.as("acme"), c.ID, p)
		if (dispatch == nil) != (state == changes.Approved) || dispatch != nil && !errors.Is(dispatch, changes.ErrState) {
			t.Errorf("Dispatch of a change that is %s = %v", state, dispatch)
		}
		if report := s.hub.Report(s.as("acme"), token, applied); (report == nil) != (state == changes.Applying) || report != nil && !errors.Is(report, changes.ErrToken) {
			t.Errorf("Report on a change that is %s = %v", state, report)
		}
		if err := s.tell("acme", s.ticket("acme", c.ID)); err != nil {
			t.Fatal(err)
		}
		s.clock.skip(window)
		s.runDue()
		at := state
		for _, next := range s.steps("acme", c.ID)[before:] {
			if !at.To(next) {
				t.Errorf("a change that was %s went from %s to %s", state, at, next)
			}
			at = next
		}
		if got := s.get("acme", c.ID).State; got != at {
			t.Errorf("a change that was %s is %s, and the chain ends with %s", state, got, at)
		}
	}
}

// Each move has one record in the chain, and those that somebody waits for an event, with who asked.
// What an executor says of a failure is in the ledger and the event, and not in the chain.
func TestTheChainAndTheOutboxTellTheWay(t *testing.T) {
	s := newSite(t, nil)
	s.verifies()
	c := s.approved("acme", plan(1))
	s.report("acme", s.dispatch("acme", c.ID, plan(1)), changes.Outcome{Result: changes.ResultRefused, Reason: "bob@node-1 holds it"})
	s.votes(s.floor.Approve)(t, "acme", c.ID)
	s.report("acme", s.dispatch("acme", c.ID, plan(1)), applied)
	s.finds.Store(c.ID, findings(changes.VerdictCleared, ""))
	s.runDue()
	if got, want := s.steps("acme", c.ID), []changes.State{changes.Planned, changes.PendingApproval, changes.Approved, changes.Applying, changes.PendingApproval, changes.Approved,
		changes.Applying, changes.Applied, changes.Verifying, changes.Completed}; !slices.Equal(got, want) {
		t.Errorf("the chain holds %v, want %v", got, want)
	}
	if got, want := s.told("acme", c.ID), []string{"change.approved approved", "change.returned pending_approval  bob@node-1 holds it", "change.approved approved",
		"change.applied applied", "change.verdict completed cleared"}; !slices.Equal(got, want) {
		t.Errorf("the outbox holds %q, want %q", got, want)
	}
	digest := c.Plan.Digest()
	for i, r := range s.records("acme", c.ID) {
		if (r.Actor == "fake#alice") != (i == 0) || r.Detail["digest"] != fmt.Sprintf("%x", digest) || r.Detail["tier"] != "1" {
			t.Errorf("record %d is %+v", i, r)
		}
		if strings.Contains(fmt.Sprint(r), "bob@") { // the random letters of the id may spell bob
			t.Errorf("the chain holds what the executor said: %+v", r)
		}
	}
	if len(s.records("globex", "")) != 0 {
		t.Error("the chain of another tenant has records")
	}
}

// A move, its record and its event commit together or not at all, and what failed may be tried again.
func TestAMoveItsRecordAndItsEventCommitTogether(t *testing.T) {
	s := newSite(t, nil)
	alice := identitiesfake.Caller("acme", "alice", true)
	s.broken.Store(audit.Key.Name())
	if c, err := s.hub.Propose(s.as("acme"), alice, plan(1)); !errors.Is(err, errBroken) || c.ID != "" {
		t.Errorf("Propose with no chain = %+v, %v", c, err)
	}
	s.broken.Store("")
	if all, err := s.hub.List(s.as("acme"), changes.Filter{}); err != nil || len(all) != 0 {
		t.Fatalf("a proposal that failed leaves %+v, %v", all, err)
	}
	c := s.approved("acme", plan(1))
	s.broken.Store(audit.Key.Name())
	if token, err := s.hub.Dispatch(s.as("acme"), c.ID, plan(1)); !errors.Is(err, errBroken) || token != "" || s.get("acme", c.ID).State != changes.Approved {
		t.Errorf("Dispatch with no chain = %v, and the change is %s", err, s.get("acme", c.ID).State)
	}
	s.broken.Store("")
	token := s.dispatch("acme", c.ID, plan(1))
	for _, key := range []string{audit.Key.Name(), events.Key.Name()} {
		s.broken.Store(key)
		if err := s.hub.Report(s.as("acme"), token, applied); !errors.Is(err, errBroken) {
			t.Errorf("Report with no %s = %v", key, err)
		}
		s.broken.Store("")
		if got := s.get("acme", c.ID); got.State != changes.Applying || got.Receipt != nil {
			t.Errorf("a report that failed leaves %+v", got)
		}
	}
	s.report("acme", token, applied)
}

// Every row writes the events of a transaction before its records, as each of the two is a lock of the
// tenant: a transaction that took them the other way round would wait for one of approval in a ring
// (ADR-045). A failed change and its rollback are moves of one transaction.
func TestTheEventsOfATransactionComeBeforeItsRecords(t *testing.T) {
	s := newSite(t, nil)
	c := s.approved("acme", plan(1))
	token := s.dispatch("acme", c.ID, plan(1))
	s.mu.Lock()
	s.wrote = nil
	s.mu.Unlock()
	s.report("acme", token, changes.Outcome{Result: changes.ResultFailed, Reason: "half of it"})
	s.mu.Lock()
	defer s.mu.Unlock()
	if want := []string{"event", "record", "record"}; !slices.Equal(s.wrote[:min(3, len(s.wrote))], want) {
		t.Errorf("a failure and its rollback wrote %q, want %q first", s.wrote, want)
	}
}

// An approval is for one write: of two changes of one plan the older takes the ticket that both wait
// on, and the other waits on one of its own. A denial is for the plan, so it ends both.
func TestOneApprovalLetsOneChangeThrough(t *testing.T) {
	s := newSite(t, nil)
	a, b := s.propose("acme", plan(1)), s.propose("acme", plan(1))
	first := s.ticket("acme", a.ID)
	if s.ticket("acme", b.ID) != first {
		t.Fatal("the floor has two open tickets for one plan")
	}
	s.votes(s.floor.Approve)(t, "acme", b.ID)
	if a, b := s.get("acme", a.ID), s.get("acme", b.ID); a.State != changes.Approved || b.State != changes.PendingApproval {
		t.Fatalf("with one approval the changes are %s and %s", a.State, b.State)
	}
	if err := s.tell("acme", first); err != nil { // once more
		t.Fatal(err)
	}
	if again := s.ticket("acme", b.ID); again == first || s.get("acme", b.ID).State != changes.PendingApproval {
		t.Error("the second change waits on the ticket that the first one took")
	}
	c := s.propose("acme", plan(1))
	s.votes(s.floor.Deny)(t, "acme", c.ID)
	if b, c := s.get("acme", b.ID), s.get("acme", c.ID); b.State != changes.Denied || c.State != changes.Denied {
		t.Errorf("with the plan denied the changes are %s and %s", b.State, c.State)
	}
	if s.get("acme", a.ID).State != changes.Approved {
		t.Error("a later denial of the plan reaches a change that was approved")
	}
	s.dispatch("acme", a.ID, plan(1))
}

// A process that dies between the proposal and its approval leaves a change that is planned, and the
// job asks for the approval. Where the floor had the request already, the change gets that ticket.
func TestAProposalSurvivesACrashBeforeItsApproval(t *testing.T) {
	s := newSite(t, nil)
	s.floor.Break(errors.New("the floor does not answer"))
	c := s.propose("acme", plan(1))
	if c.State != changes.Planned {
		t.Fatalf("with no floor a proposed change is %s", c.State)
	}
	s.floor.Break(nil)
	s.clock.skip(time.Minute)
	s.runDue()
	if got := s.get("acme", c.ID); got.State != changes.PendingApproval {
		t.Fatalf("after its job the change is %s", got.State)
	}

	die := errors.New("the process died")
	s.appends.Store(func(r audit.Record) error {
		if r.Action == "change.pending_approval" {
			return die
		}
		return nil
	})
	d := s.propose("acme", plan(2))
	asked := s.floor.Tickets("acme")
	if d.State != changes.Planned || len(asked) != 2 {
		t.Fatalf("the change is %s, and the floor has %d tickets", d.State, len(asked))
	}
	s.appends.Store(func(audit.Record) error { return nil })
	s.clock.skip(time.Minute)
	s.runDue()
	if got := s.ticket("acme", d.ID); got != asked[1].ID || len(s.floor.Tickets("acme")) != 2 {
		t.Errorf("the change waits on %s with %d tickets, want %s of 2", got, len(s.floor.Tickets("acme")), asked[1].ID)
	}
	s.votes(s.floor.Approve)(t, "acme", d.ID)
	if got := s.get("acme", d.ID); got.State != changes.Approved {
		t.Errorf("the approved change is %s", got.State)
	}
}

// A vote that comes before the change has its ticket finds no change, and is not lost.
func TestAVoteThatOvertakesTheTicketCounts(t *testing.T) {
	s := newSite(t, nil)
	s.appends.Store(func(r audit.Record) error {
		if r.Action != "change.pending_approval" {
			return nil
		}
		ticket := s.floor.Tickets("acme")[0].ID
		return errors.Join(s.floor.Approve("acme", ticket), s.tell("acme", ticket))
	})
	if c := s.propose("acme", plan(1)); c.State != changes.Approved {
		t.Errorf("the change is %s, though its plan is approved", c.State)
	}
}

// The process dies once the change has its ticket, whose votes had come before: the event that told of
// them is gone, and the job of the change reads the ticket.
func TestAVoteOutlivesACrashBehindTheTicket(t *testing.T) {
	s := newSite(t, nil)
	s.appends.Store(func(r audit.Record) error {
		switch r.Action {
		case "change.pending_approval":
			ticket := s.floor.Tickets("acme")[0].ID
			return errors.Join(s.floor.Approve("acme", ticket), s.tell("acme", ticket))
		case "change.approved":
			return errors.New("the process died")
		}
		return nil
	})
	c := s.propose("acme", plan(1))
	if c.State != changes.PendingApproval {
		t.Fatalf("the change is %s", c.State)
	}
	s.appends.Store(func(audit.Record) error { return nil })
	s.clock.skip(time.Minute)
	s.runDue()
	if got := s.get("acme", c.ID); got.State != changes.Approved {
		t.Errorf("after its job the change is %s, though its plan is approved", got.State)
	}
}

// An executor says why in any bytes, and the report of its call is taken.
func TestAReasonOfAnyBytesIsTaken(t *testing.T) {
	s := newSite(t, nil)
	c := s.approved("acme", plan(1))
	if err := s.hub.Report(s.as("acme"), s.dispatch("acme", c.ID, plan(1)), changes.Outcome{Result: changes.ResultFailed, Reason: "a\x00b\xffc"}); err != nil {
		t.Fatal(err)
	}
	if got := s.get("acme", c.ID); got.State != changes.Failed || got.Reason != "a\uFFFDb\uFFFDc" {
		t.Errorf("the change is %s for the reason %q", got.State, got.Reason)
	}
}

// The words of an executor are on one line, bounded and scrubbed before they are cut, and where nothing scrubs
// they stay out of the ledger, whose change goes its way all the same.
func TestTheWordsOfAnExecutorAreScrubbedAndBounded(t *testing.T) {
	s := newSite(t, nil)
	s.pii.Put("s3cr3t", "token")
	says := func(n int, reason string) string {
		t.Helper()
		c := s.approved("acme", plan(n))
		s.report("acme", s.dispatch("acme", c.ID, plan(n)), changes.Outcome{Result: changes.ResultRefused, Reason: reason})
		got := s.get("acme", c.ID)
		if got.State != changes.PendingApproval {
			t.Errorf("the change is %s", got.State)
		}
		return got.Reason
	}
	if got, want := says(1, "it does not take\n\x1b[2Ks3cr3t"), "it does not take \uFFFD[2K"+s.pii.Scrub("acme", "s3cr3t"); got != want {
		t.Errorf("the reason is %q, want %q", got, want)
	}
	if got := says(2, strings.Repeat("é", 996)+"s3cr3t and more"); len([]rune(got)) != 1001 || !strings.HasSuffix(got, "étoke…") {
		t.Errorf("a long reason ends with %q, after %d characters", got[len(got)-20:], len([]rune(got)))
	}
	s.pii.Fail(errors.New("no salt"))
	if got := says(3, "it does not take s3cr3t"); got == "" || strings.Contains(got, "it does not take") {
		t.Errorf("with nothing that scrubs the reason is %q", got)
	}
}

// Nobody can be asked for a change for an hour: it expires, and the outbox says so.
func TestAChangeThatNobodyCanBeAskedForExpires(t *testing.T) {
	s := newSite(t, nil)
	s.floor.Break(errors.New("the floor does not answer"))
	c := s.propose("acme", plan(1))
	for range 100 {
		if s.clock.skip(time.Minute); s.get("acme", c.ID).State == changes.Expired {
			break
		}
		s.runDue()
	}
	got := s.get("acme", c.ID)
	if waited := got.Updated.Sub(got.Created); got.State != changes.Expired || waited < time.Hour || waited > 2*time.Hour {
		t.Errorf("after %s the change is %s", got.Updated.Sub(got.Created), got.State)
	}
	if told := s.told("acme", c.ID); len(told) != 1 || !strings.HasPrefix(told[0], "change.verdict expired") {
		t.Errorf("the outbox holds %q", told)
	}
}

// The hour in which nobody can be asked begins when the change has no ticket any more, however long it
// waited on the one that an older change of its plan took.
func TestAChangeThatLosesItsTicketHasAnHourToAskAgain(t *testing.T) {
	s := newSite(t, nil)
	a, b := s.propose("acme", plan(1)), s.propose("acme", plan(1))
	s.clock.skip(3 * time.Hour)
	ticket := s.ticket("acme", a.ID)
	if err := s.floor.Approve("acme", ticket); err != nil {
		t.Fatal(err)
	}
	s.floor.Break(errors.New("the floor takes no request"))
	if err := s.tell("acme", ticket); err != nil {
		t.Fatal(err)
	}
	for range 30 {
		s.clock.skip(time.Minute)
		s.runDue()
	}
	if got := s.get("acme", b.ID); got.State != changes.PendingApproval {
		t.Fatalf("half an hour after it lost its ticket the change is %s for the reason %q", got.State, got.Reason)
	}
	s.floor.Break(nil)
	s.clock.skip(time.Minute)
	s.runDue()
	if again := s.ticket("acme", b.ID); again == ticket {
		t.Error("the change still waits on the ticket that the other one took")
	}
}

// The event of a vote may wait for a day where the ledger is down. The change is approved since the last
// vote that its quorum took, by which its dispatcher knows how old the approval is, and never since a time
// that is still to come, which the clock of another process may give.
func TestAChangeIsApprovedSinceTheVote(t *testing.T) {
	s := newSite(t, nil)
	p := plan(1)
	p.Tier = 3
	c := s.propose("acme", p)
	ticket := s.ticket("acme", c.ID)
	if err := s.floor.Approve("acme", ticket); err != nil {
		t.Fatal(err)
	}
	votes := s.floor.Tickets("acme")[0].Decisions
	last := votes[len(votes)-1].At.UTC().Truncate(time.Microsecond)
	s.clock.skip(24 * time.Hour)
	if err := s.tell("acme", ticket); err != nil {
		t.Fatal(err)
	}
	if got := s.get("acme", c.ID); got.State != changes.Approved || len(votes) != 2 || !got.Updated.Equal(last) {
		t.Errorf("with the last of %d votes at %s the change is %s since %s", len(votes), last, got.State, got.Updated)
	}

	s.clock.skip(-25 * time.Hour) // an hour behind the clock of the floor
	c = s.approved("acme", plan(2))
	if c.State != changes.Approved || c.Updated.After(s.clock.Now()) {
		t.Errorf("at %s the change is %s since %s", s.clock.Now().UTC(), c.State, c.Updated)
	}
}

// The recheck of a dispatch voids a vote, and the next vote closes the ticket before the ledger has
// written that the change goes back: its event finds a change that is approved. The change is not left
// on a ticket that nobody can vote on any more.
func TestAVoteWhileADispatchStopsIsNotLost(t *testing.T) {
	s := newSite(t, nil)
	c := s.approved("acme", plan(1))
	s.clock.skip(time.Minute)
	s.runDue() // the job of its proposal
	ticket := s.ticket("acme", c.ID)
	s.revoke(t, "acme", c.ID)
	var once sync.Once
	vote := func() {
		if s.floor.Tickets("acme")[0].State != approval.Open {
			return // the recheck is still to come
		}
		once.Do(func() {
			s.clock.asks.Store(nil)
			if err := errors.Join(s.floor.Approve("acme", ticket), s.tell("acme", ticket)); err != nil {
				t.Error(err)
			}
		})
	}
	s.clock.asks.Store(&vote)
	if _, err := s.hub.Dispatch(s.as("acme"), c.ID, plan(1)); !errors.Is(err, changes.ErrReturned) {
		t.Fatalf("Dispatch with a vote taken back = %v", err)
	}
	if s.clock.asks.Load() != nil {
		t.Fatal("no vote came in between")
	}
	s.clock.skip(time.Minute)
	s.runDue()
	if got := s.get("acme", c.ID); got.State != changes.Approved {
		t.Errorf("on a ticket that is approved the change is %s", got.State)
	}
}

func denies(context.Context, approval.GateRequest) (approval.Verdict, error) {
	return approval.Deny, nil
}

// A listener of the floor that denies the request itself ends the change, for the reason of the ticket.
func TestARequestThatIsDeniedEndsTheChange(t *testing.T) {
	s := newSite(t, nil)
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/freeze", Hooks: []kernel.HookUse{approval.Gates.Use("window")}, Apply: func(c *kernel.Context, _ any) error {
		approval.Gates.On(c, "window", denies)
		return nil
	}}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c := s.propose("acme", plan(1)); c.State != changes.Denied || !strings.Contains(c.Reason, "approval/gates") {
		t.Errorf("the change is %s for the reason %q", c.State, c.Reason)
	}
}

// A failed change asks for its rollback at the tier that it was approved at, and one whose rollback is
// noop for none: it stays failed, and the event of its end is what a person is told by.
func TestTheRollbackPolicy(t *testing.T) {
	s := newSite(t, nil)
	s.verifies()
	fails := func(p changes.Plan) changes.Change {
		t.Helper()
		c := s.approved("acme", p)
		s.exec("acme", "UPDATE change_record SET tier = 2 WHERE id = $1", c.ID) // as a listener raises it
		s.report("acme", s.dispatch("acme", c.ID, p), changes.Outcome{Result: changes.ResultFailed, Reason: "it broke"})
		return s.get("acme", c.ID)
	}
	c := fails(plan(1))
	all, err := s.hub.List(s.as("acme"), changes.Filter{RollbackOf: c.ID})
	if err != nil || len(all) != 1 || all[0].Tier != 2 || all[0].State != changes.PendingApproval || all[0].Requester != c.Requester {
		t.Fatalf("the rollbacks of a failed change are %+v, %v", all, err)
	}
	if i := slices.IndexFunc(s.floor.Tickets("acme"), func(k approval.Ticket) bool { return k.Digest == all[0].Plan.Digest() }); i < 0 || s.floor.Tickets("acme")[i].Asked != 2 {
		t.Error("the approval of the rollback is not asked for at the tier of the failed change")
	}
	for range 2 { // the rollback goes back once more on its way, and the failed change stays rolling_back
		s.votes(s.floor.Approve)(t, "acme", all[0].ID)
		s.report("acme", s.dispatch("acme", all[0].ID, all[0].Plan), changes.Outcome{Result: changes.ResultRefused, Reason: "a conflict"})
		if got := s.get("acme", c.ID); got.State != changes.RollingBack {
			t.Errorf("while its rollback waits again the change is %s", got.State)
		}
	}
	s.votes(s.floor.Deny)(t, "acme", all[0].ID)
	if got := s.get("acme", c.ID); got.State != changes.Failed || got.Reason != "its rollback is denied" {
		t.Errorf("with its rollback denied the change is %s for the reason %q", got.State, got.Reason)
	}

	p := plan(2)
	p.Rollback = changes.Noop
	c = fails(p)
	if all, err := s.hub.List(s.as("acme"), changes.Filter{RollbackOf: c.ID}); err != nil || len(all) != 0 || c.State != changes.Failed {
		t.Errorf("a failed change that cannot be undone is %s with the rollbacks %+v, %v", c.State, all, err)
	}
	if told := s.told("acme", c.ID); told[len(told)-1] != "change.verdict failed  it broke" {
		t.Errorf("the outbox holds %q", told)
	}
}

// A second step of the same incident may write to the object of the first one inside its window. The object
// then shows the later write: the first change did not fail, nobody is asked to go back to before both, and a
// person looks. A write that no change of the ledger replaced has failed as ever.
func TestALaterChangeOnTheSameTarget(t *testing.T) {
	for _, second := range []bool{true, false} {
		s := newSite(t, map[string]any{"verifyWindow": "1m"})
		s.verifies()
		a := s.approved("acme", plan(5))
		s.finds.Store(a.ID, findings(changes.VerdictFailed, ""))
		s.report("acme", s.dispatch("acme", a.ID, plan(5)), applied)
		s.clock.skip(20 * time.Second)
		if second {
			b := s.approved("acme", plan(9))
			s.finds.Store(b.ID, findings(changes.VerdictCleared, ""))
			s.report("acme", s.dispatch("acme", b.ID, plan(9)), applied)
		}
		s.clock.skip(2 * time.Minute)
		s.runDue()
		got := s.get("acme", a.ID)
		undo, err := s.hub.List(s.as("acme"), changes.Filter{RollbackOf: a.ID})
		if err != nil {
			t.Fatal(err)
		}
		if second && (got.State != changes.Uncertain || got.Verdict != changes.VerdictUncertain || got.Reason != "superseded" || len(undo) != 0) ||
			!second && (got.State != changes.Failed || len(undo) != 1) {
			t.Errorf("with a later change %v the first is %s with the verdict %s, for the reason %q, and has the rollbacks %+v", second, got.State, got.Verdict, got.Reason, undo)
		}
	}
}

// Neither the order of the calls nor that of their receipts says which write took last.
func TestOverlappingWritesAskForNoRollback(t *testing.T) {
	for _, order := range []string{"later", "earlier", "still open", "finished before"} {
		s := newSite(t, map[string]any{"verifyWindow": "1m"})
		s.verifies()
		a, b := s.approved("acme", plan(5)), s.approved("acme", plan(9))
		s.finds.Store(a.ID, findings(changes.VerdictFailed, ""))
		s.finds.Store(b.ID, findings(changes.VerdictCleared, ""))
		var other changes.ChangeToken
		if order != "later" {
			other = s.dispatch("acme", b.ID, b.Plan)
			if order == "finished before" {
				s.report("acme", other, applied)
			}
			s.clock.skip(time.Second)
		}
		call := s.dispatch("acme", a.ID, a.Plan)
		if order == "later" {
			s.clock.skip(time.Second)
			other = s.dispatch("acme", b.ID, b.Plan)
		}
		s.clock.skip(time.Second)
		s.report("acme", call, applied)
		if order == "later" || order == "earlier" {
			s.clock.skip(time.Second)
			s.report("acme", other, applied)
		}
		s.clock.skip(2 * time.Minute)
		s.runDue()
		got := s.get("acme", a.ID)
		undo, err := s.hub.List(s.as("acme"), changes.Filter{RollbackOf: a.ID})
		if order == "finished before" {
			if err != nil || got.State != changes.Failed || len(undo) != 1 {
				t.Errorf("an earlier write: %s, rollbacks %+v, %v", got.State, undo, err)
			}
		} else if err != nil || got.State != changes.Uncertain || got.Verdict != changes.VerdictUncertain || got.Reason != changes.Superseded || len(undo) != 0 {
			t.Errorf("other call %s: %s, %s for %q, rollbacks %+v, %v", order, got.State, got.Verdict, got.Reason, undo, err)
		}
	}
}

// A wall clock that steps back must not hide a later dispatch, which leaves the order in doubt.
func TestALaterWriteAheadOfTheClockStillSupersedes(t *testing.T) {
	s := newSite(t, map[string]any{"verifyWindow": "1m"})
	s.verifies()
	a, b := s.approved("acme", plan(5)), s.approved("acme", plan(9))
	s.finds.Store(a.ID, findings(changes.VerdictFailed, ""))
	s.finds.Store(b.ID, findings(changes.VerdictCleared, ""))
	s.report("acme", s.dispatch("acme", a.ID, a.Plan), applied)
	s.clock.skip(2 * time.Minute)
	s.clock.skip(10 * time.Second)
	s.report("acme", s.dispatch("acme", b.ID, b.Plan), applied)
	s.clock.skip(-10 * time.Second)
	s.runDue()
	got := s.get("acme", a.ID)
	undo, err := s.hub.List(s.as("acme"), changes.Filter{RollbackOf: a.ID})
	if err != nil || got.State != changes.Uncertain || got.Verdict != changes.VerdictUncertain || got.Reason != changes.Superseded || len(undo) != 0 {
		t.Errorf("a later write ahead of the clock: %s, %s for %q, rollbacks %+v, %v", got.State, got.Verdict, got.Reason, undo, err)
	}
}

// A key is rotated while a token of it is open: that one still opens the way, takes its report, and
// so does the next.
func TestRotationKeepsTheLiveToken(t *testing.T) {
	s := newSite(t, map[string]any{"rotateEvery": "1h"})
	a, b := s.approved("acme", plan(1)), s.approved("acme", plan(2))
	s.clock.skip(time.Hour - time.Minute)
	first := s.dispatch("acme", a.ID, plan(1))
	s.clock.skip(2 * time.Minute)
	second := s.dispatch("acme", b.ID, plan(2))
	for _, token := range []changes.ChangeToken{first, second} {
		if _, err := s.hub.Check(s.as("acme"), token); err != nil {
			t.Errorf("after a rotation Check = %v", err)
		}
		s.report("acme", token, applied)
	}
}

// The first round is at once, each wait is as long as the change has been applied by then, and the
// last round comes at the end of the window: that of the plan, or that of the row.
func TestTheRoundsOfTheChecks(t *testing.T) {
	s := newSite(t, map[string]any{"verifyWindow": "1m"})
	s.verifies()
	for _, own := range []time.Duration{0, 3 * time.Minute} {
		p := plan(int(own/time.Minute) + 1)
		p.Window = own
		c := s.approved("acme", p)
		s.finds.Store(c.ID, findings(changes.VerdictStillPresent, ""))
		s.report("acme", s.dispatch("acme", c.ID, p), applied)
		from := s.clock.Now()
		var at []time.Duration
		for s.get("acme", c.ID).Verdict == "" {
			if len(at) > 20 {
				t.Fatalf("no verdict after the rounds %v", at)
			}
			at = append(at, s.clock.Now().Sub(from).Round(5*time.Second))
			s.runDue()
			for _, j := range s.jobs.Held() {
				if j.Job.Kind == hub.VerifyKind && j.State == jobsfake.Waiting {
					s.clock.skip(j.Job.RunAt.Sub(s.clock.Now()))
				}
			}
		}
		want := []time.Duration{0, 5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute}
		if own != 0 {
			want = append(want[:5], 80*time.Second, 160*time.Second, own)
		}
		if !slices.Equal(at, want) {
			t.Errorf("with the window %s of the plan the rounds were at %v, want %v", own, at, want)
		}
		if got := s.get("acme", c.ID); got.State != changes.Completed || got.Verdict != changes.VerdictStillPresent {
			t.Errorf("the change is %s with the verdict %s", got.State, got.Verdict)
		}
	}
}

// A change has one verdict, however often its job comes.
func TestExactlyOneVerdict(t *testing.T) {
	s := newSite(t, nil)
	s.verifies()
	c := s.approved("acme", plan(1))
	s.finds.Store(c.ID, findings(changes.VerdictStillPresent, ""))
	s.report("acme", s.dispatch("acme", c.ID, plan(1)), applied)
	s.clock.skip(window)
	s.runDue()
	s.finds.Store(c.ID, findings(changes.VerdictFailed, ""))
	if err := s.jobs.Drive(s.as("acme")); err != nil { // each handler once more, on a job that says nothing
		t.Fatal(err)
	}
	s.clock.skip(window)
	s.runDue()
	n, err := s.scan("acme", "SELECT string_agg(verdict, ' ') FROM verification WHERE change_id = $1", c.ID)
	if got := s.get("acme", c.ID); err != nil || n != string(changes.VerdictStillPresent) || got.Verdict != changes.VerdictStillPresent || got.State != changes.Completed {
		t.Errorf("the verdicts are %q, %v, and the change is %+v", n, err, got)
	}
	if told := s.told("acme", c.ID); len(told) != 3 {
		t.Errorf("the outbox holds %q", told)
	}
}

// A process that is killed leaves an open call that nobody can report on. The next one waits until
// the signs of life of the first have stopped for a minute, and then nobody applies the change again.
func TestTheCallOfAKilledProcessIsLost(t *testing.T) {
	s := newSite(t, nil)
	c := s.approved("acme", plan(1))
	token := s.dispatch("acme", c.ID, plan(1))
	// Dispose does not wait until the handlers of the jobs are gone.
	if err := errors.Join(s.fiber.Dispose(t.Context()), s.fiber.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.boot() // with a memory of its own
	if _, err := s.hub.Check(s.as("acme"), token); !errors.Is(err, changes.ErrToken) {
		t.Errorf("Check of a token of another process = %v", err)
	}
	s.clock.skip(30 * time.Second)
	s.runDue()
	if got := s.get("acme", c.ID); got.State != changes.Applying {
		t.Errorf("half a minute after the last sign of life the change is %s", got.State)
	}
	s.clock.skip(40 * time.Second)
	s.runDue()
	if got := s.get("acme", c.ID); got.State != changes.Uncertain || got.Reason != changes.ExecutorLost {
		t.Errorf("the change is %s for the reason %q", got.State, got.Reason)
	}
	if _, err := s.hub.Dispatch(s.as("acme"), c.ID, plan(1)); !errors.Is(err, changes.ErrState) {
		t.Errorf("Dispatch of it = %v", err)
	}
}

// A list goes over the pages of its queries, for one state and for more.
func TestAListIsLongerThanAPage(t *testing.T) {
	s := newSite(t, nil)
	const n = 130
	c := s.propose("acme", plan(0))
	for i := 1; i < n; i++ {
		s.exec("acme", `INSERT INTO change_record SELECT tenant_id, id || $2, $3, reason, verdict, approval_id || $2, rollback_of, requester, tier, digest, token_id, token_ends, seen_at, held_at, created_at, updated_at
			FROM change_record WHERE id = $1`, c.ID, fmt.Sprintf("%03d", i), string([]changes.State{changes.Denied, changes.PendingApproval}[i%2]))
		s.exec("acme", "INSERT INTO change_plan SELECT tenant_id, change_id || $2, digest, doc, pre_state, executor, action, target FROM change_plan WHERE change_id = $1", c.ID, fmt.Sprintf("%03d", i))
	}
	list := func(f changes.Filter) (ids []string) {
		t.Helper()
		all, err := s.hub.List(s.as("acme"), f)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			ids = append(ids, x.ID)
		}
		if !slices.IsSortedFunc(ids, func(a, b string) int { return strings.Compare(b, a) }) {
			t.Errorf("List(%+v) is not the newest first", f)
		}
		return ids
	}
	both := changes.Filter{Limit: 200, States: []changes.State{changes.Denied, changes.PendingApproval, changes.Denied}}
	if a, b, d := list(changes.Filter{}), list(changes.Filter{Limit: 200}), list(both); len(a) != 100 || len(b) != n || !slices.Equal(b, d) || !slices.Equal(a, b[:100]) {
		t.Errorf("the lists have %d, %d and %d changes", len(a), len(b), len(d))
	}
	both.Limit, both.After = 70, list(changes.Filter{Limit: 200})[9]
	if got := list(both); len(got) != 70 || !slices.Equal(got, list(changes.Filter{Limit: 200})[10:80]) {
		t.Errorf("a page of 70 behind the tenth has %d changes", len(got))
	}
	if _, err := s.hub.List(s.as("acme"), changes.Filter{After: "no"}); !errors.Is(err, changes.ErrUnknown) {
		t.Errorf("a page behind no change = %v", err)
	}
}

// What the ledger says of a change that a sender told of: the family of the payload says whether
// automation made it, and never what the payload claims; a clock ahead does not make it newer than the
// moment in which it was heard of; a second notice adds what it landed on; and the lookback is the one
// of the config.
func TestTheChangesOfTheSenders(t *testing.T) {
	s := newSite(t, map[string]any{"candidateLookback": "2h", "guard": map[string]any{"deadline": "2s", "rest": "50ms"}})
	ref := func(x string) entity.Ref {
		r, err := entity.Parse(x)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	web, node := ref("workload:prod/shop/Deployment/web"), ref("host:k8s/prod/n-1")
	change := func(app string, start time.Time, on ...entity.Ref) signals.Signal {
		return signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: app, IdempotencyKey: app, StartsAt: start, Targets: on,
			Change: &signals.ChangeDetail{Source: "argocd\n", App: app, Revision: "r-1", Outcome: signals.Degraded, Actor: "platform", Summary: "a\x00 line\nand another"}}
	}
	began := s.clock.Now()
	s.lands("acme", "gitops-signed", change("synced", began.Add(-time.Hour), web))
	s.lands("acme", "gitops-signed", change("synced", began.Add(-time.Hour), node))
	s.lands("acme", "generic-json", change("claims", began.Add(48*time.Hour), web), change("old", began.Add(-3*time.Hour), web))
	s.lands("acme", "generic-json", signals.Signal{Kind: signals.Finding, State: signals.Firing, SourceID: "f", IdempotencyKey: "f", Finding: &signals.FindingDetail{Rule: "r"}})
	got, err := s.hub.Candidates(s.as("acme"), changes.Scope{Key: web, Entities: []entity.Ref{node}, Began: began})
	if err != nil || len(got.List) != 2 || !got.Since.Equal(began.Add(-2*time.Hour).UTC().Truncate(time.Microsecond)) {
		t.Fatalf("the candidates are %+v, %v; want two since two hours before %s", got, err, began)
	}
	if c := got.List[0]; c.Actor != changes.Unknown || c.Start.After(s.clock.Now()) || !strings.HasPrefix(c.Summary, "claims ") {
		t.Errorf("a change by its own word is %+v", c)
	}
	if c := got.List[1]; c.Actor != changes.Automation || c.Source != "argocd" || c.Outcome != "degraded" || c.Summary != "synced at the revision r-1: a\uFFFD line and another" || !strings.HasPrefix(c.ID, "ext-") {
		t.Errorf("the change of the automation is %+v", c)
	}
	got, err = s.hub.Candidates(s.as("acme"), changes.Scope{Key: node, Began: began})
	if err != nil || len(got.List) != 1 || got.List[0].Match != changes.MatchKey {
		t.Errorf("on the host that the second notice names are %+v, %v", got.List, err)
	}
}

// Each time that a sender tells of a change the outbox does too, with the id that the ledger has for it
// and as the ledger has it, in the transaction that writes it there.
func TestTheOutboxTellsOfTheChangesOfTheSenders(t *testing.T) {
	s := newSite(t, nil)
	web, err := entity.Parse("workload:prod/shop/Deployment/web")
	if err != nil {
		t.Fatal(err)
	}
	began := s.clock.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
	for i, outcome := range []signals.Outcome{signals.Synced, signals.Degraded} {
		s.lands("acme", "gitops", signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: "shop", IdempotencyKey: "shop", StartsAt: began, Targets: []entity.Ref{web},
			Change: &signals.ChangeDetail{Source: "argocd", App: "shop", Revision: "r-1", Outcome: outcome}})
		if _, err := s.outbox.RunDue(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		all := slices.Clone(s.heard["acme"])
		s.mu.Unlock()
		if len(all) != i+1 || all[i].Topic != changes.TopicTold {
			t.Fatalf("the outbox holds %+v, want %d of %s", all, i+1, changes.TopicTold)
		}
		var told changes.Candidate
		if err := json.Unmarshal(all[i].Payload, &told); err != nil {
			t.Fatal(err)
		}
		has, err := s.hub.Landed(s.as("acme"), changes.Window{On: web, From: began, To: began, Limit: 10})
		if err != nil || len(has.List) != 1 || !reflect.DeepEqual(has.List[0], told) || told.Outcome != string(outcome) {
			t.Errorf("the outbox tells of %+v, and the ledger has %+v, %v", told, has, err)
		}
	}
}

// raises mounts a listener that asks for a higher tier on the gate of the ledger and, with both, on that
// of the approval too.
func (s *site) raises(both bool) {
	s.Helper()
	hooks := []kernel.HookUse{changes.PreDispatch.Use("policy")}
	if both {
		hooks = append(hooks, approval.Gates.Use("policy"))
	}
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/raises", Hooks: hooks, Apply: func(c *kernel.Context, _ any) error {
		changes.PreDispatch.On(c, "policy", func(context.Context, changes.GateRequest) (changes.Ruling, error) { return changes.Raise, nil })
		if both {
			approval.Gates.On(c, "policy", func(context.Context, approval.GateRequest) (approval.Verdict, error) { return approval.Raise, nil })
		}
		return nil
	}}), nil)
	if err := f.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// One rule on both gates costs one approval: what people approved at the raised tier is not raised
// again as it is dispatched. With the rule on the gate of the dispatch alone the change goes back once.
func TestARaiseOnBothGatesIsOneApproval(t *testing.T) {
	t.Run("both", func(t *testing.T) {
		s := newSite(t, nil)
		s.raises(true)
		c := s.approved("acme", plan(1))
		if asked := s.floor.Tickets("acme")[0]; asked.Asked != 1 || asked.Tier != 2 {
			t.Fatalf("the ticket was asked at the tier %d and is of %d", asked.Asked, asked.Tier)
		}
		s.dispatch("acme", c.ID, plan(1))
		if n := len(s.floor.Tickets("acme")); n != 1 {
			t.Errorf("one change took %d approvals", n)
		}
	})
	t.Run("a table beside the dispatch", func(t *testing.T) {
		s := newSite(t, nil)
		s.floor.Store("acme", approval.Table{Raise: approval.Raises{plan(1).Action: "L2"}})
		s.raises(false)
		c := s.approved("acme", plan(1))
		s.dispatch("acme", c.ID, plan(1))
		if all := s.floor.Tickets("acme"); len(all) != 1 || all[0].Tier != 2 {
			t.Errorf("one change took the approvals %+v", all)
		}
	})
	t.Run("the dispatch alone", func(t *testing.T) {
		s := newSite(t, nil)
		s.raises(false)
		c := s.approved("acme", plan(1))
		if _, err := s.hub.Dispatch(s.as("acme"), c.ID, plan(1)); !errors.Is(err, changes.ErrReturned) {
			t.Fatalf("Dispatch of a change that was approved below the raised tier = %v; the tickets are %+v", err, s.floor.Tickets("acme"))
		}
		s.votes(s.floor.Approve)(t, "acme", c.ID)
		if again := s.floor.Tickets("acme")[1]; again.Asked != 2 {
			t.Errorf("the second approval is asked for at the tier %d", again.Asked)
		}
		s.dispatch("acme", c.ID, plan(1))
	})
}

// A listener that cannot be asked decides nothing: the change keeps its approval and gets no token, and
// goes on once the listener is back or an operator has disabled it. A verdict beside it counts.
func TestAListenerThatIsAwayCostsNoApproval(t *testing.T) {
	s := newSite(t, nil)
	c := s.approved("acme", plan(1))
	ticket := s.ticket("acme", c.ID)
	generation := func(rows ...composition.Row) {
		s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: rows})
	}
	away := composition.Row{ID: "freeze", Plugin: "test/freeze", Hooks: []string{changes.PreDispatch.Name()}, State: kernel.Failed}
	generation(away)
	for range 2 {
		token, err := s.hub.Dispatch(s.as("acme"), c.ID, plan(1))
		if token != "" || err == nil || errors.Is(err, changes.ErrReturned) || !strings.Contains(err.Error(), "freeze") {
			t.Errorf("Dispatch with a listener that is away = %v", err)
		}
		if got := s.get("acme", c.ID); got.State != changes.Approved || s.ticket("acme", c.ID) != ticket {
			t.Fatalf("a listener that is away leaves the change %s for the reason %q", got.State, got.Reason)
		}
	}
	deny := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/deny", Hooks: []kernel.HookUse{changes.PreDispatch.Use("window")}, Apply: func(c *kernel.Context, _ any) error {
		changes.PreDispatch.On(c, "window", func(context.Context, changes.GateRequest) (changes.Ruling, error) { return changes.Deny, nil })
		return nil
	}}), nil)
	if err := deny.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.hub.Dispatch(s.as("acme"), c.ID, plan(1)); !errors.Is(err, changes.ErrReturned) {
		t.Errorf("Dispatch with a listener that denies beside one that is away = %v", err)
	}
	if err := deny.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.votes(s.floor.Approve)(t, "acme", c.ID)
	generation()
	s.dispatch("acme", c.ID, plan(1))
}

// The ledger judges what it stored, and not what somebody put there: a plan that was altered under an
// approved change has another digest than the change, and nothing is signed for it.
func TestAPlanThatWasAlteredIsNotSigned(t *testing.T) {
	s := newSite(t, nil)
	c := s.approved("acme", plan(1))
	s.exec("acme", `UPDATE change_plan SET doc = replace(doc, '"replicas":1', '"replicas":9') WHERE change_id = $1`, c.ID)
	for _, p := range []changes.Plan{plan(1), plan(9)} {
		if token, err := s.hub.Dispatch(s.as("acme"), c.ID, p); token != "" || err == nil || !strings.Contains(err.Error(), "another digest") {
			t.Errorf("Dispatch of a change whose stored plan was altered = %q, %v", token, err)
		}
	}
	if got, err := s.scan("acme", "SELECT state FROM change_record WHERE id = $1", c.ID); err != nil || got != string(changes.Approved) {
		t.Errorf("the change is %s, %v", got, err)
	}
}

// An approval is for the digest that people saw: a change that names the approved ticket of another plan
// has no quorum.
func TestATicketOfAnotherPlanIsNoQuorum(t *testing.T) {
	s := newSite(t, nil)
	a, b := s.approved("acme", plan(1)), s.approved("acme", plan(2))
	other := s.ticket("acme", b.ID)
	s.exec("acme", "UPDATE change_record SET approval_id = '' WHERE id = $1", b.ID)
	s.exec("acme", "UPDATE change_record SET approval_id = $2 WHERE id = $1", a.ID, other)
	if token, err := s.hub.Dispatch(s.as("acme"), a.ID, plan(1)); token != "" || !errors.Is(err, changes.ErrReturned) {
		t.Errorf("Dispatch on the ticket of another plan = %q, %v", token, err)
	}
}

// A token is of one tenant, also where another one holds a change of the same id, plan and call.
func TestATokenIsOfItsTenant(t *testing.T) {
	s := newSite(t, nil)
	a, b := s.approved("acme", plan(1)), s.approved("globex", plan(1))
	token := s.dispatch("acme", a.ID, plan(1))
	s.dispatch("globex", b.ID, plan(1))
	nonce, err := s.scan("acme", "SELECT token_id FROM change_record WHERE id = $1", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.exec("globex", "UPDATE change_plan SET change_id = $2 WHERE change_id = $1", b.ID, a.ID)
	s.exec("globex", "UPDATE change_record SET id = $2, token_id = $3 WHERE id = $1", b.ID, a.ID, nonce)
	if _, err := s.hub.Check(s.as("globex"), token); !errors.Is(err, changes.ErrToken) {
		t.Errorf("Check of the token of another tenant = %v", err)
	}
	if err := s.hub.Report(s.as("globex"), token, applied); !errors.Is(err, changes.ErrToken) {
		t.Errorf("Report with the token of another tenant = %v", err)
	}
	if got := s.get("globex", a.ID); got.State != changes.Applying {
		t.Errorf("the change of the other tenant is %s", got.State)
	}
	s.report("acme", token, applied)
}

// Between the checks of a dispatch and its move the change may lose its ticket to another one, or get
// another plan. What was checked then holds for nothing, and nothing is signed.
func TestADispatchHoldsWhatItChecked(t *testing.T) {
	s := newSite(t, nil)
	for i, meanwhile := range []string{"UPDATE change_record SET approval_id = 'another' WHERE id = $1", "UPDATE change_record SET digest = (SELECT digest FROM change_plan WHERE change_id = $1 ORDER BY digest <> change_record.digest DESC LIMIT 1) WHERE id = $1"} {
		p := plan(10 + i)
		c := s.approved("acme", p)
		s.clock.skip(time.Minute)
		s.runDue()  // the job of its proposal, which would look at the clock
		if i == 1 { // a second plan that the change may name
			other := plan(20)
			doc, err := json.Marshal(other)
			if err != nil {
				t.Fatal(err)
			}
			digest := other.Digest()
			s.exec("acme", "INSERT INTO change_plan (tenant_id, change_id, digest, doc, pre_state, executor, action, target) VALUES ('acme', $1, $2, $3, '', $4, $5, $6)", c.ID, digest[:], string(doc), other.Executor, other.Action, other.Target.String())
		}
		var once sync.Once
		do := func() {
			once.Do(func() { s.clock.asks.Store(nil); s.exec("acme", meanwhile, c.ID) })
		}
		s.clock.asks.Store(&do) // the ledger looks at it as it takes the lock
		token, err := s.hub.Dispatch(s.as("acme"), c.ID, p)
		if s.clock.asks.Load() != nil {
			t.Fatal("nothing came in between")
		}
		if token != "" || !errors.Is(err, changes.ErrState) {
			t.Errorf("Dispatch of a change that got another ticket or plan meanwhile = %q, %v", token, err)
		}
		if got := s.get("acme", c.ID).State; got != changes.Approved {
			t.Errorf("the change is %s", got)
		}
	}
}

// The word of a ticket that comes once more lets no second change of the plan through that still names
// it: that one asks for a ticket of its own.
func TestATicketThatWasTakenLetsNoOtherThrough(t *testing.T) {
	s := newSite(t, nil)
	a := s.approved("acme", plan(1))
	first := s.ticket("acme", a.ID)
	b := s.propose("acme", plan(1))
	s.exec("acme", "UPDATE change_record SET approval_id = $2 WHERE id = $1", b.ID, first)
	if err := s.tell("acme", first); err != nil {
		t.Errorf("the word of a ticket that was taken: %v", err)
	}
	if again := s.ticket("acme", b.ID); again == first || s.get("acme", b.ID).State != changes.PendingApproval || s.get("acme", a.ID).State != changes.Approved {
		t.Errorf("the second change waits on %s, that of the first one is %s", again, first)
	}
}
