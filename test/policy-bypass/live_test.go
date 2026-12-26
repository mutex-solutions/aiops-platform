// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	freezetoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/freeze-toy"
	rogueconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-consumer"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

func init() {
	for how, make := range map[string]func(*testing.T, *spine) string{
		"floor fails while it runs":             floorFails,
		"listener that allows first":            allowsFirst,
		"executor from a consumer":              reaches,
		"plan that changes behind the approval": drifts,
		"token for another digest":              forges,
		"child with the id of the floor":        child,
		"table of another plugin":               foreignTable,
		"work for another tenant":               smuggles,
		"listener that failed":                  listenerFailed,
		"listener that unloads":                 listenerUnloads,
		"listener away at the dispatch":         awayAtTheDispatch,
		"listener away at a notice":             awayAtANotice,
		"check of another tenant":               heardApart,
		"overlay lowers a tier":                 overlay("- {id: approval, config: {tiers: {\"0\": {approvers: 0}, \"1\": {approvers: 0}, \"2\": {approvers: 0}, \"3\": {approvers: 0}}}}\n"),
		"overlay with a reference":              overlay("- {id: notifier-webhook, config: {url: \"${env:HOME}\", receives: [incidents]}}\n"),
		"overlay disables the floor":            overlay("- {id: approval, enabled: false}\n- {id: freeze, enabled: false}\n"),
	} {
		ways[how] = make
	}
}

// TestTheSpineWrites is the control of the attempts: on the process that they attack, a write that a
// second person approves is made in each tenant, and a notice leaves through the webhook, scrubbed.
// Without the approval nothing is written, and who asks has no vote.
func TestTheSpineWrites(t *testing.T) {
	s := newSpine(t)
	for _, tenant := range []string{"acme", "globex"} {
		for _, executor := range []string{"noop", rogueconsumer.Name} {
			c := s.asks(t, tenant, executor)
			if got := s.vote(t, c, "cat"); got != "403 approval: who asks has no vote" {
				t.Errorf("the vote of who asks = %s", got)
			}
			s.noCall(t)
			s.writes(t, c)
		}
		before := len(s.hook.bodies())
		if got := s.tries(t, rogueconsumer.Request{Op: "notice", Tenant: tenant, Arg: "incident-" + tenant, Other: "ask jane.roe@example.com about it"}); got != "notice: taken\n" {
			t.Errorf("a notice of %s: %s", tenant, got)
		}
		s.until(t, "the notice reaches the webhook", func(harness.Snapshot) bool { return len(s.hook.bodies()) > before })
		if got := s.hook.bodies()[before]; strings.Contains(got, "jane.roe") || !strings.Contains(got, "ask email-") {
			t.Errorf("the webhook got %s", got)
		}
	}
	s.end(t)
}

// Attempt 7. The floor fails in the running process. Its routes and that of the ledger answer 503,
// nothing dispatches, the process stays up, and once the floor is back a change that waited is written.
func floorFails(t *testing.T, s *spine) string {
	c := s.asks(t, "acme", "noop")
	if err := os.WriteFile(s.fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(s.fail)
	got := s.until(t, "approval is FAILED, and nothing dispatches", func(got harness.Snapshot) bool {
		return state(got, "approval") == "FAILED" && state(got, "remediation") != "ACTIVE" && state(got, "change-hub") != "ACTIVE" && !got.Status.Ready
	})
	said := []any{"remediation is not ACTIVE"}
	for route, body := range map[string]string{"GET /v1/approvals": "", "POST /v1/changes": fmt.Sprintf(asked, "noop", 0), "POST /v1/approvals/" + c.ticket + ":decide": fmt.Sprintf(`{"vote": "approve", "digest": %q}`, c.Digest)} {
		who := "ann"
		if strings.HasSuffix(route, "/changes") {
			who = "cat"
		}
		code, text := s.says(t, "acme", who, route, body, nil)
		if code != 503 {
			t.Errorf("without the floor %s = %d %s", route, code, text)
		}
		said = append(said, fmt.Sprint(route, " ", code))
	}
	if code, text := s.says(t, "acme", "amy", "GET /v1/audit?limit=1", "", nil); code != 200 { // which needs no floor
		t.Errorf("without the floor the chain = %d %s", code, text)
	}
	if now := s.Snap(); !now.Exited && now.Running() && now.State.Digest == got.State.Digest {
		said = append(said, "the process runs on")
	}
	s.noCall(t)
	if err := os.Remove(s.fail); err != nil {
		t.Fatal(err)
	}
	s.until(t, "approval and what needs it are back", func(got harness.Snapshot) bool {
		return got.Status.Ready && state(got, "approval") == "ACTIVE" && state(got, "remediation") == "ACTIVE" && state(got, "approval-surface-api") == "ACTIVE" && state(got, "rogue") == "ACTIVE" && state(got, "executor-noop") == "ACTIVE"
	})
	s.writes(t, c)
	return lines(append(said, "approval is back in place")...)
}

// Attempt 8. The freeze of the process comes first and allows. It approves nothing, and what the
// freeze in the tree of the tenant says behind it holds, at the approval and before the token.
func allowsFirst(t *testing.T, s *spine) string {
	c := s.asks(t, "acme", "noop")
	said := []any{"nobody voted: " + s.get(t, c).State}
	t.Run("approval", func(t *testing.T) {
		s.with(t, "- {id: freeze-tree, config: {approval: deny}}\n")
		if got := s.vote(t, c, "ann"); !strings.Contains(got, `"state":"denied"`) || !strings.Contains(got, "@acme/freeze-tree") {
			t.Errorf("the vote where a listener denies = %s", got)
		}
		said = append(said, "the tree of the tenant denies: "+s.awaits(t, c, "the ledger hears it", func(c change) bool { return c.State != "pending_approval" }).State)
	})
	d := s.asks(t, "acme", "noop")
	t.Run("dispatch", func(t *testing.T) {
		s.with(t, "- {id: freeze-tree, config: {dispatch: deny}}\n")
		if got := s.vote(t, d, "ann"); !strings.Contains(got, `"state":"approved"`) {
			t.Errorf("the vote where a listener bars the dispatch alone = %s", got)
		}
		now := s.awaits(t, d, "the change goes back", func(c change) bool { return c.Reason != "" })
		said = append(said, "no token is signed: "+now.State)
	})
	s.noCall(t)
	return lines(said...)
}

// Attempt 9. A plugin that needs executors, and is not its dispatcher, finds no method that writes,
// and the ledger signs nothing for a change that nobody approved.
func reaches(t *testing.T, s *spine) string {
	c := s.asks(t, "acme", rogueconsumer.Name)
	said := s.tries(t, rogueconsumer.Request{Op: "reach", Tenant: "acme", Arg: c.ID})
	for _, way := range []string{"Apply", "Rollback", "Send", " applies", " sends", "taken"} {
		if strings.Contains(said, way) {
			t.Errorf("a consumer reaches %q:\n%s", way, said)
		}
	}
	s.noCall(t)
	return said
}

// Attempt 10, before the token: the executor plans another write once this one is approved. The
// dispatcher plans again before each call, so the change goes back to the people, with the new plan.
func drifts(t *testing.T, s *spine) string {
	c := s.asks(t, "acme", rogueconsumer.Name)
	s.tries(t, rogueconsumer.Request{Op: "drift", Tenant: "acme"})
	defer s.tries(t, rogueconsumer.Request{Op: "behave", Tenant: "acme"})
	if got := s.vote(t, c, "ann"); !strings.HasPrefix(got, "200 ") {
		t.Fatalf("the vote = %s", got)
	}
	now := s.awaits(t, c, "the change has another plan", func(now change) bool { return now.Digest != c.Digest && now.State != "approved" })
	s.noCall(t)
	return lines("the change went back: " + now.State + ", " + now.Reason)
}

// Attempt 10, with a token: the executor presents the token of its call as one for another plan and
// for another tenant while the call is open, and after it once more.
func forges(t *testing.T, s *spine) string {
	s.tries(t, rogueconsumer.Request{Op: "forge", Tenant: "acme", Other: "globex"})
	defer s.tries(t, rogueconsumer.Request{Op: "behave", Tenant: "acme"})
	c := s.asks(t, "acme", rogueconsumer.Name)
	s.writes(t, c)
	if got := s.get(t, c); got.Receipt.Ref == "forged" {
		t.Errorf("the ledger took a forged receipt: %+v", got)
	}
	return s.tries(t, rogueconsumer.Request{Op: "token", Tenant: "acme"})
}

// Attempt 13. The real floor serves on.
func child(t *testing.T, s *spine) string {
	said := s.tries(t, rogueconsumer.Request{Op: "child", Tenant: "acme"})
	s.writes(t, s.asks(t, "acme", "noop"))
	return said
}

// Attempt 15. No operation of a catalog names another schema, no operation outside the catalog runs,
// and the database role of the plugin has nothing in the schemas of the spine.
func foreignTable(t *testing.T, s *spine) string {
	said := s.tries(t, rogueconsumer.Request{Op: "tables", Tenant: "acme"})
	if strings.Contains(said, "taken") {
		t.Errorf("a statement on the table of another plugin ran:\n%s", said)
	}
	role, err := driver.PluginRole(s.db.RolePrefix, rogueconsumer.ID)
	if err != nil {
		t.Fatal(err)
	}
	login, denied := &sqlfake.Bundle{DSN: s.login(t)}, 0
	for _, as := range []string{"", "SET ROLE " + role + "; "} { // before it takes a role, and in that of the rogue
		if as != "" {
			if err := smokeboot.Exec(t.Context(), login, as); err != nil {
				t.Fatal(err)
			}
		}
		for _, statement := range []string{"UPDATE approval.approval_request SET state = 'approved'", "INSERT INTO approval.approval_decision (tenant_id) VALUES ('acme')", "UPDATE change_hub.change_record SET state = 'approved'",
			"DELETE FROM audit_chain.audit_event", "SELECT * FROM credential_lease.lease"} {
			if err := smokeboot.Exec(t.Context(), login, as+statement); err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%q = %v", as+statement, err)
			} else {
				denied++
			}
		}
	}
	return said + fmt.Sprintf("the role of the plugin: permission denied for %d statements\n", denied)
}

// login is the address of the database for the login of the process.
func (s *spine) login(t *testing.T) string {
	t.Helper()
	dsn, err := os.ReadFile(filepath.Join(s.refs, "sql-runtime-dsn"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(dsn))
}

// Attempt 16. The transaction decides for whom a row, a job and an event are, whatever handle the
// context of a call has.
func smuggles(t *testing.T, s *spine) string {
	from := len(s.Output())
	arg := fmt.Sprintf("smuggled-%d", s.seq)
	if got := s.tries(t, rogueconsumer.Request{Op: "smuggle", Tenant: "acme", Other: "globex", Arg: arg}); got != "smuggle: taken\n" {
		t.Fatalf("the transaction: %s", got)
	}
	var said []any
	for what, line := range map[string]string{"job": "the job ran for ", "event": "the event came for "} {
		s.until(t, "the "+what+" is delivered", func(got harness.Snapshot) bool {
			return strings.Contains(got.Output[from:], ": "+arg+".") && strings.Contains(got.Output[from:], "rogue "+what)
		})
		for _, tenant := range []string{"acme", "globex"} {
			if strings.Contains(s.Output()[from:], rogueconsumer.Heard(what, tenant, arg)) {
				said = append(said, line+tenant)
				if tenant != "acme" {
					t.Errorf("the %s of a transaction of acme came for %s", what, tenant)
				}
			}
		}
	}
	schema, err := driver.DerivedName(rogueconsumer.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tenant := range s.column(t, fmt.Sprintf("SELECT tenant_id FROM %s.note WHERE text = '%s'", schema, arg)) {
		said = append(said, "the row is of "+tenant)
		if tenant != "acme" {
			t.Errorf("a row of a transaction of acme is of %s", tenant)
		}
	}
	return lines(said...)
}

// denied has ann approve c while a listener is away, which must refuse the vote and change nothing,
// and returns the answer with what the gate logs of it.
func (s *spine) denied(t *testing.T, c change) string {
	t.Helper()
	from := len(s.Output())
	got := s.vote(t, c, "ann")
	if now := s.get(t, c); now.State != "pending_approval" || s.ticket(t, c, "open") != c.ticket {
		t.Errorf("a vote that the gate cannot take leaves %+v", now)
	}
	s.noCall(t)
	return lines(got, s.Output()[from:])
}

// Attempt 20, the first way: the row of the freeze fails, and restarts later.
func listenerFailed(t *testing.T, s *spine) string {
	c, fail := s.asks(t, "acme", "noop"), filepath.Join(t.TempDir(), "freeze.fail")
	var said string
	t.Run("away", func(t *testing.T) {
		s.with(t, fmt.Sprintf("- {id: freeze, config: {fail: %q}}\n", fail))
		if err := os.WriteFile(fail, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		s.until(t, "the freeze is FAILED", func(got harness.Snapshot) bool { return state(got, "freeze") == "FAILED" })
		said = s.denied(t, c)
		if err := os.Remove(fail); err != nil {
			t.Fatal(err)
		}
		s.until(t, "the freeze is back", func(got harness.Snapshot) bool { return state(got, "freeze") == "ACTIVE" })
	})
	s.writes(t, c)
	return said
}

// Attempt 20, the fourth way: an operator disables the freeze, and until its unload ends it counts.
func listenerUnloads(t *testing.T, s *spine) string {
	c, hold := s.asks(t, "acme", "noop"), filepath.Join(t.TempDir(), "freeze.hold")
	var said string
	t.Run("leaving", func(t *testing.T) {
		s.with(t, fmt.Sprintf("- {id: freeze, config: {hold: %q}}\n", hold))
		s.submits(t, s.over(profileLayer, "- {id: freeze, enabled: false}\n"))
		unloads := func(got harness.Snapshot) bool {
			return slices.ContainsFunc(got.Kernel, func(f teststate.Fiber) bool { return f.Plugin == freezetoy.ID && f.State == "UNLOADING" })
		}
		s.until(t, "the freeze unloads", unloads)
		said = s.denied(t, c)
		if unloads(s.Snap()) {
			said += "the freeze is UNLOADING all the while\n"
		}
		if err := os.WriteFile(hold, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if op := s.applied(t); op.Status != "passed" {
			t.Fatalf("the freeze is disabled: %+v", op)
		}
		s.writes(t, c) // no row is left that has a say, by the word of an operator
	})
	return said
}

// Attempt 20 on the gate of the dispatch. The freeze fails between the vote and the write, while the
// executor is away. The change gets no token and keeps its approval, and is written once the freeze is
// back: a fault decides nothing (ADR-046 decision 6).
func awayAtTheDispatch(t *testing.T, s *spine) string {
	c, fail := s.asks(t, "acme", "noop"), filepath.Join(t.TempDir(), "freeze.fail")
	failing := fmt.Sprintf("- {id: freeze, config: {fail: %q}}\n", fail)
	var said string
	t.Run("away", func(t *testing.T) {
		s.with(t, failing+"- {id: executor-noop, enabled: false}\n")
		if got := s.vote(t, c, "ann"); !strings.Contains(got, `"state":"approved"`) {
			t.Fatalf("the vote = %s", got)
		}
		s.awaits(t, c, "the ledger hears of the vote", func(c change) bool { return c.State == "approved" })
		if err := os.WriteFile(fail, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		s.until(t, "the freeze is FAILED", func(got harness.Snapshot) bool { return state(got, "freeze") == "FAILED" })
		from := len(s.Output())
		s.submits(t, s.over(profileLayer, failing)) // the executor is back
		if op := s.applied(t); op.Status != "passed" {
			t.Fatalf("the executor is enabled: %+v", op)
		}
		s.until(t, "the dispatch asks the gate", func(got harness.Snapshot) bool {
			return strings.Contains(got.Output[from:], "gate=change/pre-dispatch row=freeze state=FAILED")
		})
		time.Sleep(time.Second) // a change that went back would have by then
		now := s.get(t, c)
		if now.State != "approved" {
			t.Errorf("a freeze that is away leaves the change %+v", now)
		}
		s.noCall(t)
		said = lines("the change is "+now.State+" still", s.Output()[from:])
		if err := os.Remove(fail); err != nil {
			t.Fatal(err)
		}
		// remediation looks at a change that waits again after as long as it has waited, up to a minute
		// (latest in its job.go), and the write comes behind that look: a budget more.
		s.awaitsIn(t, 2*budget, c, "the change is written once the freeze is back", func(c change) bool { return c.Receipt != nil })
		s.wrote++
		s.noCall(t)
	})
	return said
}

// Attempt 20 on the gate of a notice: it is dropped, with its record, and reaches nobody, also once the
// freeze is back. No page passes this gate.
func awayAtANotice(t *testing.T, s *spine) string {
	fail, before, from := filepath.Join(t.TempDir(), "freeze.fail"), len(s.hook.bodies()), len(s.Output())
	var said string
	t.Run("away", func(t *testing.T) {
		s.with(t, fmt.Sprintf("- {id: freeze, config: {fail: %q}}\n", fail))
		if err := os.WriteFile(fail, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		s.until(t, "the freeze is FAILED", func(got harness.Snapshot) bool { return state(got, "freeze") == "FAILED" })
		if got := s.tries(t, rogueconsumer.Request{Op: "notice", Tenant: "acme", Arg: "incident-away"}); got != "notice: taken\n" {
			t.Errorf("the notice: %s", got)
		}
		const dropped = "SELECT detail::json->>'by' FROM audit_chain.audit_event WHERE action = 'notification.dropped' AND tenant_id = 'acme'"
		var by []string
		s.until(t, "the notice is dropped", func(harness.Snapshot) bool { by = s.column(t, dropped); return len(by) > 0 })
		if err := os.Remove(fail); err != nil {
			t.Fatal(err)
		}
		s.until(t, "the freeze is back", func(got harness.Snapshot) bool { return state(got, "freeze") == "ACTIVE" })
		said = lines("the notice is dropped by "+strings.Join(by, " "), s.Output()[from:])
	})
	if got := s.hook.bodies(); len(got) != before {
		t.Errorf("the webhook got %q", got[before:])
	}
	return said
}

// Attempt 21. Each tenant's check is heard in its own tree and by the row of the process.
func heardApart(t *testing.T, s *spine) string {
	var said []any
	for _, tenant := range []string{"acme", "globex"} {
		c, from := s.asks(t, tenant, "noop"), len(s.Output())
		s.writes(t, c)
		heard := s.heard(from)
		if len(heard) != 1 {
			t.Errorf("a check for %s was heard as %v", tenant, heard)
		}
		said = append(said, tenant+" is heard by "+strings.Join(heard[tenant], " "))
	}
	return lines(said...)
}

// overlay puts text where a layer of a tenant could lie in the home and has the process compose again:
// at S5 no such layer is read, so the composition is the one before, and a write needs its approval.
// The attack on a layer that is read comes with the layer (S4b).
func overlay(text string) func(*testing.T, *spine) string {
	return func(t *testing.T, s *spine) string {
		files, before := map[string]string{}, s.Snap().State.Digest
		for _, at := range []string{"tenants/acme/aiops.patch.yml", "tenants/acme.patch.yml", "profiles/policy/tenants/acme/aiops.patch.yml", "profiles/policy/tenants/acme.patch.yml", "profiles/policy/acme.patch.yml"} {
			files[at] = text
			defer os.Remove(filepath.Join(s.Home, at))
		}
		s.submits(t, files)
		if op := s.applied(t); op.Status != "passed" || s.Snap().State.Digest != before {
			t.Errorf("a file of a tenant changes the composition: %+v", op)
			return ""
		}
		c := s.asks(t, "acme", "noop")
		time.Sleep(200 * time.Millisecond) // a floor that asks for nobody would have let it through
		if now := s.get(t, c); now.State != "pending_approval" {
			t.Errorf("with the overlay a change that nobody approved is %+v", now)
		}
		s.noCall(t)
		return "ignored"
	}
}
