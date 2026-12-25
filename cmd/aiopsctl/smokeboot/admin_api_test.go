// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// TestAdminAPIOnTheBinary: on the built binary, with aiops-base, an operator whom an issuer of the
// site vouches for has what the bindings of the tenant give: a first administrator from the
// row config binds others, writes the secret of a plugin and cannot be removed, and each write
// is on the chain of the tenant with its operator. An operator of another tenant, one with no
// binding and nobody reach nothing.
func TestAdminAPIOnTheBinary(t *testing.T) {
	s := newLifecycleSite(t)
	o := harness.NewOperators(t)
	ann, bob, eve := o.Subject("default", "ann"), o.Subject("default", "bob"), o.Subject("acme", "eve")
	p := s.boot("[default, acme]", "{}", "{}", o.Rows("[api, worker]", "default", "acme"),
		fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: platform-admin}]}}\n", ann, ann))
	s.until("the sagas", time.Minute, s.saga, "acme"+made+"1 ", "default"+made+"1 ")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		return got.RowState("admin-api") == "ACTIVE" && got.RowState("operators-default") == "ACTIVE" && got.RowState("operators-acme") == "ACTIVE"
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	wants := func(who harness.Operator, route, body string, code int, answer string) {
		t.Helper()
		if got, text := who.Ask(route, body); got != code || strings.TrimSpace(text) != answer {
			t.Errorf("%s = %d %q, want %d %q", route, got, text, code, answer)
		}
	}
	admin, other, nobody := o.At(p, "default", "ann"), o.At(p, "default", "bob"), o.At(p, "", "")
	const value, forbidden = "a-token-that-nobody-sees", "the subject lacks the permission of the route"
	secret := "/v1/admin/secrets/aiops%2Fnotifier-webhook"
	binding := func(subject, role string) string { return "/v1/admin/bindings/" + url.PathEscape(subject) + "/" + role }

	wants(nobody, "GET /v1/admin/bindings", "", 401, "the request is not identified")
	wants(other, "GET /v1/admin/bindings", "", 403, forbidden)
	wants(o.At(p, "acme", "ann"), "GET /v1/admin/bindings", "", 403, forbidden) // whom another issuer calls ann
	wants(admin, "GET /v1/admin/bindings", "", 200, fmt.Sprintf(`{"bindings":[{"subject":%q,"role":"tenant-admin"}]}`, ann))
	wants(admin, "DELETE "+binding(ann, "tenant-admin"), "", 409, "the binding is the last of the role tenant-admin in the tenant: bind another subject first")
	wants(admin, "PUT "+binding(bob, "tenant-admin"), "", 204, "")
	wants(other, "PUT "+secret+"/url", value, 204, "")
	wants(other, "GET "+secret, "", 200, `{"names":["url"]}`)
	wants(other, "GET /v1/admin/platform-users", "", 403, forbidden)
	wants(admin, "PUT /v1/admin/platform-users", fmt.Sprintf(`{"subject":%q,"role":"platform-admin"}`, eve), 204, "")
	wants(o.At(p, "acme", "eve"), "GET /v1/admin/platform-users", "", 200, fmt.Sprintf(`{"platformUsers":[{"subject":%q,"role":"platform-admin"},{"subject":%q,"role":"platform-admin"}]}`, eve, ann))
	wants(o.At(p, "acme", "eve"), "PUT "+secret+"/url", value, 403, forbidden)
	user := func(subject string) string {
		return "/v1/admin/platform-users/" + url.PathEscape(subject) + "/platform-admin"
	}
	wants(admin, "DELETE "+user(eve), "", 204, "")
	wants(o.At(p, "acme", "eve"), "GET /v1/admin/platform-users", "", 403, forbidden) // from the next request on
	wants(admin, "DELETE "+user(ann), "", 409, "tenants: the last platform user stays: name another first")
	wants(admin, "DELETE "+binding(bob, "tenant-admin"), "", 204, "")
	wants(other, "PUT "+secret+"/url", "another", 403, forbidden) // from the next request on

	s.is("the secret", "SELECT concat_ws(' ', tenant_id, scope, name) FROM secrets.secret", "default aiops/notifier-webhook url")
	s.is("the chain of the tenant", `SELECT concat_ws(' ', action, object, detail, plugin, row_id, actor) FROM audit_chain.audit_event
		WHERE tenant_id = 'default' AND action ~ '^(secret|tenant_binding)' ORDER BY seq`,
		"tenant_binding.added "+ann+` {"role":"tenant-admin"} aiops/tenant-directory tenant-directory `,
		"tenant_binding.added "+bob+` {"role":"tenant-admin"} aiops/tenant-directory tenant-directory `+ann,
		`secret.put url {"scope":"aiops/notifier-webhook"} aiops/secrets secrets `+bob,
		"tenant_binding.removed "+bob+` {"role":"tenant-admin"} aiops/tenant-directory tenant-directory `+ann)
	s.is("the chain of the platform", `SELECT concat_ws(' ', action, object, actor) FROM audit_chain.audit_event
		WHERE tenant_id = 'platform' AND action ~ '^platform_user' ORDER BY seq`, "platform_user.added "+ann+" ", "platform_user.added "+eve+" "+ann, "platform_user.removed "+eve+" "+ann)
	s.stop(p)
	if strings.Contains(p.Output(), value) {
		t.Error("the output of the process holds the secret")
	}
	for _, table := range []string{"audit_chain.audit_event", "secrets.secret", "events_outbox.outbox", "jobs_queue.river_job"} {
		s.is("the value in "+table, "SELECT count(*)::text FROM "+table+" t WHERE strpos(t::text, '"+value+"') > 0", "0")
	}
}
