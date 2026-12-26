// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/slackreplay"
	"github.com/mutex-solutions/aiops-platform/plugins/approval"
	approvalsurfaceslack "github.com/mutex-solutions/aiops-platform/plugins/approval-surface-slack"
	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	"github.com/mutex-solutions/aiops-platform/plugins/chat"
	chatcommandsslack "github.com/mutex-solutions/aiops-platform/plugins/chat-commands-slack"
	chatsurfaceslack "github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack"
	credentiallease "github.com/mutex-solutions/aiops-platform/plugins/credential-lease"
	identityrow "github.com/mutex-solutions/aiops-platform/plugins/identity"
	identitylinkslack "github.com/mutex-solutions/aiops-platform/plugins/identity-link-slack"
	"github.com/mutex-solutions/aiops-platform/plugins/notifications"
	notifierslack "github.com/mutex-solutions/aiops-platform/plugins/notifier-slack"
	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	remediation "github.com/mutex-solutions/aiops-platform/plugins/remediation"
	"github.com/mutex-solutions/aiops-platform/plugins/router"
	approvalsuite "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/conformance"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	executornoop "github.com/mutex-solutions/aiops-platform/test/dist/plugins/executor-noop"
	leasestatic "github.com/mutex-solutions/aiops-platform/test/dist/plugins/lease-static"
)

// slackSite is the bundle aiops-chatops-slack, each row of it, over the real rows that it stands on: chat
// with agent-runs, notifications, and the write path of approval, change-hub, credential-lease and
// remediation. A workspace in memory plays Slack (08-profiles-roadmap-adrs.md L22). The incidents are the
// fake of their definition, and one executor writes to its own memory.
type slackSite struct {
	*runProcess
	slack    *slackreplay.Slack
	cases    *incidentsfake.Fake
	far      *executornoop.Far
	notifier notifiers.Registry
}

func newSlackSite(t *testing.T) *slackSite {
	t.Helper()
	hub := changehub.New()
	// The test has a process of its own, so this is the list of this test alone.
	runStateful = append(runStateful, chatsurfaceslack.Plugin, notifierslack.Plugin, approvalsurfaceslack.Plugin, notifications.Plugin, approval.Plugin, ahead(hub), ahead(credentiallease.Plugin), ahead(remediation.Plugin))
	s := &slackSite{runProcess: newRunProcess(t, newSecretsSite(t, runStateful...), "all"), slack: slackreplay.New(t)}
	s.harness(t, quick())
	for user, mail := range map[string]string{"UALICE": "alice@example.com", "UBOB": "bob@example.com", "UCAROL": "carol@example.com", "UEVE": "eve@elsewhere.example"} {
		s.slack.Knows(user, slackreplay.User{Mail: mail})
	}
	for _, who := range []string{"alice", "bob", "carol"} {
		s.world.Tenants.Bind("acme", "idp#"+who+"@example.com", tenants.Operator)
		s.world.Tenants.Bind("acme", "idp#"+who+"@example.com", tenants.Approver)
	}
	var cases, noop, mechanism kernel.Plugin
	s.cases, cases = incidentsfake.New()
	s.far, noop = executornoop.New()
	_, mechanism = leasestatic.New()
	_, dial := dialerfake.New()
	_, routes := httpfake.New()
	kerneltest.Mount(s.root, cases, dial, routes)
	row := func(p kernel.Plugin, id string, cfg map[string]any) {
		t.Helper()
		f := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: id})
		s.mu.Lock()
		s.mounting = moduleOf(t, p)
		s.mu.Unlock()
		s.waitActive(f.Plugin(p, cfg), p.ID)
	}
	row(identityrow.Plugin, "identity", nil)
	row(piipseudonym.Plugin, "pii-pseudonym", nil)
	row(router.Plugin, "router", nil)
	row(chat.Plugin, "chat", nil)
	row(notifications.Plugin, "notifications", nil)
	row(approval.Plugin, "approval", approvalsuite.Config(approvalsuite.Table()))
	row(hub, "change-hub", nil)
	row(credentiallease.Plugin, "credential-lease", nil)
	row(remediation.Plugin, "remediation", nil)
	kerneltest.Mount(s.root, mechanism, noop)
	row(chatsurfaceslack.Plugin, "chat-surface-slack", map[string]any{"appToken": slackreplay.AppToken, "botToken": slackreplay.BotToken, "url": s.slack.URL(), "tenant": "acme", "pace": "1ms",
		"channels": []any{map[string]any{"id": "C0ALARM", "pillar": "incident"}}})
	row(identitylinkslack.Plugin, "identity-link-slack", nil)
	row(chatcommandsslack.Plugin, "chat-commands-slack", nil)
	row(approvalsurfaceslack.Plugin, "approval-surface-slack", nil)
	row(notifierslack.Plugin, "notifier-slack", map[string]any{"receives": []any{"incidents", "approvals", "digests", "pages"}})
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/check", Inject: []kernel.Dep{kernel.Need(verifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return verifiers.Key.Of(c).Register(c, "gone", verifiers.Condition, gone{})
		}}))
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/router", Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.notifier = notifiers.Key.Of(c); return nil }}))
	s.until("the connection to the workspace", s.slack.Connected)
	return s
}

// gone is a check that finds the condition of each change gone, in the place of verify-alert-cleared.
type gone struct{}

func (gone) Verify(context.Context, changes.Change) (verifiers.Finding, error) {
	return verifiers.Cleared, nil
}

// idle waits until chat has worked on all that came.
func (s *slackSite) idle(t *testing.T) {
	t.Helper()
	c := &chatProcess{runProcess: s.runProcess}
	s.until("the end of the jobs of chat", func() bool { return c.chatJobs(t) == 0 })
}

// verified makes the link of a user one that the person proved, as a sign-in does.
func (s *slackSite) verified(t *testing.T, users ...string) {
	t.Helper()
	for _, u := range users {
		s.pgSite.exec(`INSERT INTO chat_surface_slack.user_link VALUES ('` + slackreplay.Installation + `', '` + u + `', 'idp#` + strings.ToLower(u[1:]) + `@example.com', 'oidc', true, '', '', now())
			ON CONFLICT (installation_id, slack_user_id) DO UPDATE SET link_method = 'oidc', verified_for_approvals = true`)
	}
}

// find waits for a message that holds each part and returns it.
func (s *slackSite) find(t *testing.T, parts ...string) (out slackreplay.Message) {
	t.Helper()
	s.until("a message with "+strings.Join(parts, " and "), func() bool {
		for _, m := range s.slack.Messages() {
			all := true
			for _, p := range parts {
				all = all && strings.Contains(m.Text, p)
			}
			if out = m; all {
				return true
			}
		}
		return false
	})
	return out
}

func (s *slackSite) clicks(t *testing.T, user, at string, m slackreplay.Message, label string) {
	t.Helper()
	for _, b := range m.Buttons {
		if b.Label == label {
			if !s.slack.Send("interactive", "click-"+user+at, slackreplay.Click(user, at, m, b), 3*time.Second) {
				t.Fatalf("the click of %s on %s is not acknowledged within three seconds", user, label)
			}
			s.idle(t)
			return
		}
	}
	t.Fatalf("the message has no button %q: %+v", label, m)
}

// TestChatopsSlackTurnOnDSN replays the cassette of a turn: a mention becomes a run and its answer a
// stream, a mention that comes again is one, and nothing leaves unscrubbed (06-c3-chatops-oncall.md
// section 6).
func TestChatopsSlackTurnOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSlackSite(t)
	s.slack.Replay(slackreplay.Load(t, "../../../plugins/chat-surface-slack/testdata/cassettes/turn.json"), func() { s.idle(t) })
	count := func(query string) (n int) {
		t.Helper()
		if err := s.admin.QueryRow(t.Context(), query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM agent_runs.run WHERE tenant_id = 'acme' AND actor = 'idp#alice@example.com' AND trigger_ref = 'chat'`); n != 2 {
		t.Errorf("two questions are %d runs", n)
	}
	if n := count(`SELECT count(*) FROM chat_surface_slack.interaction_log WHERE tenant_id = 'acme'`); n != 6 {
		t.Errorf("the log has %d lines, want one for each envelope that was taken", n)
	}
	for _, m := range s.slack.Messages() {
		if strings.Contains(m.Text, "203.0.113.77") {
			t.Errorf("an address leaves unscrubbed: %+v", m)
		}
	}
	for _, table := range []string{"chat_surface_slack.installation", "chat_surface_slack.interaction_log", "chat_surface_slack.thread_session"} {
		if n := count(`SELECT count(*) FROM ` + table + ` t WHERE position('xoxb' in t::text) + position('checkout' in t::text) > 0`); n != 0 {
			t.Errorf("%s holds a token or what a person wrote", table)
		}
	}
}

// TestChatopsSlackApprovalOnDSN is the figure of 06-c3-chatops-oncall.md section 7 from end to end: the
// notice of an incident offers an action, alice asks for it in the thread and fills in its value, the card
// comes to the thread, alice has no vote, bob has none before he has signed in, and carol approves. The
// write is made once, and the card says how it ended.
func TestChatopsSlackApprovalOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newSlackSite(t)
	s.verified(t, "UCAROL")
	target, err := entity.New(entity.Workload, "eu-1", "billing", "deployment", "api")
	if err != nil {
		t.Fatal(err)
	}
	service, err := entity.New(entity.Service, "", "", "billing")
	if err != nil {
		t.Fatal(err)
	}
	incident := s.cases.Apply("acme", signals.Placement{Key: service, Fingerprint: "f1", Rule: correlator.Open, Priority: "P1", Policy: "on-demand"}).ID
	id, err := s.notifier.Notify(runAs(t), notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "slack", Pillar: "incident", IncidentKey: service.String(), Severity: "P1", DedupeKey: "n1",
		Title: "billing is slow", Body: "nobody was asked yet", Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: incident}, {Kind: notifiers.Investigate, Ref: incident}, {Kind: notifiers.Catalogue, Name: executornoop.Mark, Ref: target.String()}}})
	if err != nil || id == "" {
		t.Fatalf("Notify = %q, %v", id, err)
	}
	root := s.find(t, "billing is slow")
	if root.Channel != "C0ALARM" || root.Thread != "" {
		t.Errorf("the notice stands at %+v", root)
	}
	s.clicks(t, "UALICE", "1.1", root, "Investigate")
	if in := s.cases.Kept("acme")[0]; len(in.Runs) != 1 || in.Runs[0].By != "idp#alice@example.com" {
		t.Errorf("a click on Investigate leaves the runs %+v", in.Runs)
	}
	s.clicks(t, "UALICE", "1.2", root, "Ack") // nothing pages here
	s.find(t, "not enabled in this profile")

	// The action needs a value, for which Slack shows a form.
	s.clicks(t, "UALICE", "1.3", root, "Mark")
	form := s.find(t, "needs a value")
	if form.Only != "UALICE" || form.Thread != root.TS {
		t.Errorf("the question for the value is %+v", form)
	}
	fills := func(at, value string) {
		t.Helper()
		s.slack.Calls()
		s.clicks(t, "UALICE", at, form, "Fill in")
		calls := s.slack.Calls()
		i := slices.IndexFunc(calls, func(c slackreplay.Call) bool { return c.Method == "views.open" }) // a thread may be told its state too
		if i < 0 {
			t.Fatalf("the click for the form makes the calls %+v", calls)
		}
		note := between(calls[i].With["view"], `"private_metadata":"`, `","`)
		if !s.slack.Send("interactive", "form-"+at, map[string]any{"type": "view_submission", "api_app_id": slackreplay.App, "team": map[string]any{"id": slackreplay.Team}, "user": map[string]any{"id": "UALICE", "team_id": slackreplay.Team},
			"view": map[string]any{"id": "V" + at, "private_metadata": strings.ReplaceAll(note, `\"`, `"`), "state": map[string]any{"values": map[string]any{"mark": map[string]any{"mark": map[string]any{"type": "plain_text_input", "value": value}}}}}}, 3*time.Second) {
			t.Fatal("the form is not acknowledged")
		}
		s.idle(t)
	}
	fills("1.4", "blue")
	card := s.find(t, "Approval needed", target.String(), "blue", "0 of 1")
	if card.Thread != root.TS || card.Only != "" || len(card.Buttons) != 2 || strings.Join(card.Buttons[0].Only, " ") != "UCAROL" || !card.Buttons[0].Confirm {
		t.Fatalf("the card is %+v", card)
	}
	if _, writes := s.far.Traffic(); writes != 0 {
		t.Fatalf("%d writes before anybody approved", writes)
	}
	s.verified(t, "UALICE")
	s.clicks(t, "UALICE", "2.1", card, "Approve")
	s.find(t, "who asks has no vote")
	s.clicks(t, "UBOB", "2.2", card, "Approve")
	if m := s.find(t, "Sign in to link your account first"); m.Only != "UBOB" {
		t.Errorf("bob is told by %+v", m)
	}
	s.clicks(t, "UCAROL", "2.3", card, "Approve")
	s.clicks(t, "UCAROL", "2.3", card, "Approve") // Slack sends the click again
	done := s.find(t, "Approved: "+executornoop.Mark, "1 of 1", "applied, verified, and the condition is gone")
	if done.TS != card.TS || len(done.Buttons) != 0 {
		t.Errorf("the end is %+v, want an edit of the card %s", done, card.TS)
	}
	if _, writes := s.far.Traffic(); writes != 1 {
		t.Errorf("one approval made %d writes", writes)
	}
	var votes, voter string
	if err := errors.Join(s.admin.QueryRow(t.Context(), `SELECT string_agg(slack_user_id || ' ' || verdict || ' ' || outcome, ', ' ORDER BY received_at) FROM chat_surface_slack.interaction_log WHERE verdict <> ''`).Scan(&votes),
		s.admin.QueryRow(t.Context(), `SELECT string_agg(subject || ' ' || vote || ' ' || source, ', ') FROM approval.approval_decision`).Scan(&voter)); err != nil {
		t.Fatal(err)
	}
	if votes != "UALICE approve refused, UBOB approve refused, UCAROL approve done" || voter != "idp#carol@example.com approve approval-surface-slack" {
		t.Errorf("the log has %q, and the floor %q", votes, voter)
	}
	// A page goes to one person, and its text to nobody else.
	if _, err := s.notifier.Notify(runAs(t), notifiers.Notification{Class: notifiers.Page, Kind: "step-1", Target: "slack", Recipient: &notifiers.Recipient{Subject: "idp#bob@example.com", Address: "UBOB"}, IncidentKey: service.String(), Severity: "P1", DedupeKey: "p1", Title: "wake up"}); err != nil {
		t.Fatal(err)
	}
	if m := s.find(t, "wake up"); m.Channel != "DBOB" {
		t.Errorf("the page stands at %+v", m)
	}
	// Two requests for one plan wait on one ticket. It is for one of them, so the ledger asks again for the
	// other, whose card stands where alice asked for it too.
	fills("3.1", "green")
	one := s.find(t, "Approval needed", "green")
	fills("3.2", "green")
	s.clicks(t, "UCAROL", "3.3", one, "Approve")
	s.find(t, "Approved: "+executornoop.Mark, "green", "applied, verified, and the condition is gone")
	if two := s.find(t, "Approval needed", "green"); two.TS == one.TS || two.Channel != root.Channel || two.Thread != root.TS {
		t.Errorf("the card of the second change is %+v, want one in the thread %s", two, root.TS)
	}
}

func between(s, from, to string) string {
	_, s, _ = strings.Cut(s, from)
	s, _, _ = strings.Cut(s, to)
	return s
}
