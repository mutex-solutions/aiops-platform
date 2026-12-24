// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// TestTheSurfacesOnTheBinary: on the built binary an operator whom the issuer of the site vouches for
// asks for a write through /v1/changes, two other people approve it through /v1/approvals, the
// dispatcher makes it, and an administrator of the tenant exports the chain that says so, which anybody
// can compute again. Who asked has no vote, though an approver too. A body that names another
// requester or voter is refused, and a tenant finds neither the change, nor the ticket, nor the chain
// of another one. The executor is the no-op one, and no statement of the test writes a change or a ticket.
func TestTheSurfacesOnTheBinary(t *testing.T) {
	s := newLifecycleSite(t)
	o := harness.NewOperators(t)
	ann, bob, cat, amy := o.Subject("default", "ann"), o.Subject("default", "bob"), o.Subject("default", "cat"), o.Subject("default", "amy")
	const roles = "[api, worker]"
	// An executor makes the way of a write required, and with it what that needs, which a release requires anyway.
	required := func(ids ...string) (lines string) {
		for _, id := range ids {
			lines += "- {id: " + id + ", required: true}\n"
		}
		return lines
	}
	p := s.boot("[default, acme]", "{}", "{}", o.Rows(roles, "default", "acme"),
		fmt.Sprintf("    - {id: lease-static, plugin: aiops-test/lease-static, roles: %[1]s}\n    - {id: executor-noop, plugin: aiops-test/executor-noop, roles: %[1]s}\n", roles),
		`- {id: approval, required: true, config: {tiers: {"0": {approvers: 1}, "1": {approvers: 2}, "2": {approvers: 2}, "3": {approvers: 2}}}}
`+required("sql-postgres", "tenant-handle", "kv-postgres", "jobs-queue", "events-outbox", "audit-chain", "tenant-directory", "identity", "secrets", "kek-local-file"),
		fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}]}}\n", amy))
	s.until("the sagas", time.Minute, s.saga, "acme"+made+"1 ", "default"+made+"1 ")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		for _, row := range []string{"approval", "approval-surface-api", "change-hub", "credential-lease", "remediation", "lease-static", "executor-noop", "audit-chain", "admin-api", "operators-default", "operators-acme"} {
			if got.RowState(row) != "ACTIVE" {
				return false
			}
		}
		return true
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	wants := func(who harness.Operator, route, body string, code int, part string) string {
		t.Helper()
		got, text := who.Ask(route, body)
		if got != code || !strings.Contains(text, part) {
			t.Errorf("%s = %d %q, want %d with %q", route, got, text, code, part)
		}
		return text
	}
	read := func(text string, into any) {
		t.Helper()
		if err := json.Unmarshal([]byte(text), into); err != nil {
			t.Fatalf("%v: %s", err, text)
		}
	}
	const forbidden = "the subject lacks the permission of the route"
	const asked = `{"executor": "noop", "action": "mark", "target": "workload:prod/shop/Deployment/web", "params": {"mark": "blue"}}`
	of := func(name string) harness.Operator { return o.At(p, "default", name) }
	binds := func(name, role string) {
		t.Helper()
		wants(of("amy"), "PUT /v1/admin/bindings/"+url.PathEscape(o.Subject("default", name))+"/"+role, "", 204, "")
	}
	admin, err := pgx.Connect(t.Context(), s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	eve := o.At(p, "acme", "eve")
	if _, err := admin.Exec(t.Context(), "INSERT INTO tenant_directory.tenant_binding VALUES ('acme', $1, 'approver', now()), ('acme', $1, 'tenant-admin', now())", o.Subject("acme", "eve")); err != nil {
		t.Fatal(err)
	}

	wants(o.At(p, "", ""), "POST /v1/changes", asked, 401, "the request is not identified")
	wants(of("cat"), "POST /v1/changes", asked, 403, forbidden)
	binds("cat", "operator")
	binds("cat", "approver")
	wants(of("cat"), "POST /v1/changes", strings.Replace(asked, "{", `{"requester": "`+bob+`", `, 1), 400, "the caller of the request is who asks")
	var change struct{ ID, State, Requester, Digest string }
	read(wants(of("cat"), "POST /v1/changes", asked, 201, `"state":"pending_approval"`), &change)
	if change.Requester != cat {
		t.Errorf("the change is one of %q, want %q", change.Requester, cat)
	}
	var open struct {
		Approvals []struct{ ID, Digest, Requester string }
	}
	read(wants(of("cat"), "GET /v1/approvals?state=open", "", 200, change.Digest), &open)
	if len(open.Approvals) != 1 || open.Approvals[0].Digest != change.Digest || open.Approvals[0].Requester != cat {
		t.Fatalf("the open tickets are %+v, want the one of %+v", open.Approvals, change)
	}
	entry, id := "/v1/changes/"+change.ID, open.Approvals[0].ID
	ticket := "/v1/approvals/" + id
	wants(of("ann"), "GET "+entry, "", 403, forbidden)

	vote := func(more string) string {
		return fmt.Sprintf(`{"vote": "approve", "digest": %q%s}`, change.Digest, more)
	}
	for _, name := range []string{"ann", "bob"} {
		wants(of(name), "POST "+ticket+":decide", vote(""), 403, forbidden)
		binds(name, "approver")
	}
	wants(o.At(p, "", ""), "GET "+ticket, "", 401, "the request is not identified")
	wants(of("ann"), "GET "+ticket, "", 200, `"digest":"`+change.Digest+`"`)
	wants(of("ann"), "GET "+entry, "", 200, `"params":{"mark":"blue"}`)
	wants(eve, "GET "+ticket, "", 404, "no such ticket")
	wants(eve, "GET "+entry, "", 404, "no such change")
	wants(eve, "POST "+ticket+":decide", vote(""), 404, "no such ticket")
	wants(eve, "GET /v1/approvals", "", 200, `{"approvals":[]}`)
	wants(eve, "GET /v1/changes", "", 200, `{"changes":[]}`)
	wants(of("ann"), "GET /v1/approvals/%00", "", 404, "no such ticket") // which the store would take for no text
	wants(of("cat"), "POST "+ticket+":decide", vote(""), 403, "who asks has no vote")
	wants(of("ann"), "POST "+ticket+":decide", vote(`, "subject": "`+bob+`"`), 400, "the voter is the caller of the request")
	wants(of("ann"), "POST "+ticket+":decide", vote(""), 200, `"state":"open"`)
	wants(of("ann"), "POST "+ticket+":decide", vote(""), 409, "has voted already")
	wants(of("ann"), "GET "+entry, "", 200, `"state":"pending_approval"`)
	wants(of("bob"), "POST "+ticket+":decide", vote(""), 200, `"state":"approved"`)
	s.is("the votes", "SELECT concat_ws(' ', tenant_id, request_id, subject, vote, source) FROM approval.approval_decision ORDER BY at",
		"default "+id+" "+ann+" approve approval-surface-api", "default "+id+" "+bob+" approve approval-surface-api")

	// The checks after the write last longer than this test, as no row of it answers them.
	written := ""
	for end := time.Now().Add(time.Minute); !strings.Contains(written, `"state":"verifying"`); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after a minute the approved change is %s", written)
		}
		_, written = of("cat").Ask("GET "+entry, "")
	}
	if !strings.Contains(written, `"receipt":{"ref":"write-1","detail":"mark"}`) {
		t.Errorf("the change was applied as %s", written)
	}

	wants(of("ann"), "GET /v1/audit", "", 403, forbidden)
	page := exported(t, wants(of("amy"), "GET /v1/audit?limit=1000", "", 200, `"tenant":"default"`))
	var voted, moved []string
	for _, e := range page.Events {
		if e.Action == "approval.decided" {
			voted = append(voted, e.Actor+" "+e.Object+" "+e.Detail["state"]+" "+e.Row)
		}
		if e.Object == change.ID && e.Row == "change-hub" {
			moved = append(moved, strings.TrimSpace(e.Action+" "+e.Actor))
		}
	}
	if got, want := strings.Join(voted, "|"), ann+" "+id+" open approval|"+bob+" "+id+" approved approval"; got != want {
		t.Errorf("the chain says %q, want %q", got, want)
	}
	if got, want := strings.Join(moved, "|"), "change.planned "+cat+"|change.pending_approval|change.approved|change.applying|change.applied|change.verifying"; got != want {
		t.Errorf("the chain says of the change %q, want %q", got, want)
	}
	if err := audit.Verify(page); err != nil {
		t.Error(err)
	}
	if theirs := exported(t, wants(eve, "GET /v1/audit", "", 200, `"tenant":"acme"`)); len(theirs.Events) == 0 || strings.Contains(fmt.Sprint(theirs.Events), id) || strings.Contains(fmt.Sprint(theirs.Events), change.ID) {
		t.Errorf("the chain of acme holds %+v", theirs.Events)
	}
	s.stop(p)
}

// exported is the page that an answer of /v1/audit holds.
func exported(t *testing.T, text string) (p audit.Page) {
	t.Helper()
	hash := func(s string) (h [32]byte) {
		if n, err := hex.Decode(h[:], []byte(s)); n != 32 || err != nil {
			t.Fatalf("%q is no hash: %v", s, err)
		}
		return h
	}
	type seal struct {
		Seq  int64
		Hash string
	}
	var a struct {
		Tenant string
		After  int64
		Prev   string
		Events []struct {
			Seq                                int64
			At                                 time.Time
			Plugin, Row, Actor, Action, Object string
			Detail                             map[string]string
			Digest                             string
		}
		Checkpoints []seal
		Head        seal
	}
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	p = audit.Page{Tenant: a.Tenant, After: a.After, Prev: hash(a.Prev), Head: audit.Checkpoint{Seq: a.Head.Seq, Hash: hash(a.Head.Hash)}}
	for _, e := range a.Events {
		p.Events = append(p.Events, audit.Event{Seq: e.Seq, At: e.At, Plugin: e.Plugin, Row: e.Row, Digest: hash(e.Digest),
			Record: audit.Record{Actor: e.Actor, Action: e.Action, Object: e.Object, Detail: e.Detail}})
	}
	for _, c := range a.Checkpoints {
		p.Checkpoints = append(p.Checkpoints, audit.Checkpoint{Seq: c.Seq, Hash: hash(c.Hash)})
	}
	return p
}
