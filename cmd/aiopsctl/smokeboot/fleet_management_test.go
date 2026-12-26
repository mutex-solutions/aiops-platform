// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// TestTheFleetOnTheBinary: on the built binary, with aiops-base and the rows of the fleet, the
// commands of aiops-stack-cli reach the management API as operators whom an issuer of the site vouches for:
// a tenant-admin makes a token that is printed once, publishes a features document in YAML and
// revokes an agent, a viewer reads alone, and a stranger does neither. Meanwhile the sweeper, on
// its schedule, says once that the agent fell silent.
func TestTheFleetOnTheBinary(t *testing.T) {
	s := newLifecycleSite(t)
	o := harness.NewOperators(t)
	ann, bob := o.Subject("default", "ann"), o.Subject("default", "bob")
	p := s.boot("[default, acme]", "{}", "{}", o.Rows("[api, worker]", "default", "acme"), `    - {id: auth, plugin: aiops/auth, roles: [api, worker]}
    - {id: fleet, plugin: aiops/fleet, roles: [api, worker]}
    - {id: fleet-composer, plugin: aiops/fleet-composer, roles: [api, worker]}
    - {id: fleet-template-self-monitoring, plugin: aiops/fleet-template-self-monitoring, roles: [api, worker]}
    - {id: fleet-template-host-metrics, plugin: aiops/fleet-template-host-metrics, roles: [api, worker]}
    - {id: fleet-sweeper, plugin: aiops/fleet-sweeper, roles: [worker]}
`, fmt.Sprintf("- {id: tenant-directory, config: {admins: [{subject: %q, role: tenant-admin}, {subject: %q, role: viewer}]}}\n", ann, bob))
	s.until("the sagas", time.Minute, s.saga, "acme"+made+"1 ", "default"+made+"1 ")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		return got.RowState("fleet-sweeper") == "ACTIVE" && got.RowState("operators-default") == "ACTIVE" && got.RowState("operators-acme") == "ACTIVE"
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	public := regexp.MustCompile(`http listener open.*listener=public.*?(127\.0\.0\.1:\d+)`).FindStringSubmatch(p.Output())
	if public == nil {
		t.Fatal("the process has not opened its public listener")
	}

	d, err := testdist.Distribution()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := write(p.Home, map[string]string{"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n"}); err != nil {
		t.Fatal(err)
	}
	const features = "apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: base}\nfeatures:\n  hostMetrics: {enabled: true}\n"
	if err := os.WriteFile(filepath.Join(dir, "base.yaml"), []byte(features), 0o600); err != nil {
		t.Fatal(err)
	}
	ctl := func(token string, args ...string) (int, string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := aiopsctl.Run(t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errOut, Dir: dir, Files: os.DirFS("/"),
			Environ: []string{"AIOPS_HOME=" + p.Home, "PWD=" + dir, "AIOPS_API_URL=http://" + public[1], "AIOPS_API_TOKEN=" + token}},
			aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites})
		return code, out.String(), errOut.String()
	}
	wants := func(token string, code int, stdout, stderr string, args ...string) string {
		t.Helper()
		got, out, errOut := ctl(token, args...)
		if got != code || !regexp.MustCompile("^(?:"+stdout+")$").MatchString(out) || !strings.Contains(errOut, stderr) {
			t.Errorf("aiopsctl %q: exit %d, %q, %q; want %d, %s, %q", args, got, out, errOut, code, stdout, stderr)
		}
		return strings.TrimSpace(out)
	}
	admin, viewer := o.Token("default", "ann"), o.Token("default", "bob")

	token := wants(admin, 0, `aiops-bt\.default\.[A-Za-z0-9_-]{43}\n`, "may be used 5 times", "agent", "token", "create", "--uses", "5", "--attr", "env=prod")
	wants(viewer, 1, "", "lacks the permission", "agent", "token", "create")
	wants("nobody", 1, "", "does not know the token", "agent", "list")
	wants(admin, 0, "base is at revision 1, which composes for 1 configurations\n", "", "agent", "features", "apply", "-f", "base.yaml")
	wants(viewer, 1, "", "lacks the permission", "agent", "features", "apply", "-f", "base.yaml")
	wants(admin, 0, "base is at revision 2, which .*\n", "", "agent", "features", "apply", "-f", "base.yaml", "--disabled")
	wants(viewer, 1, "", "lacks the permission", "agent", "features", "restore", "base", "1")
	wants(admin, 1, "", "not_found", "agent", "features", "restore", "base", "9")
	wants(admin, 0, "base is at revision 3, which composes for 1 configurations\n", "", "agent", "features", "restore", "base", "1")
	wants(viewer, 0, "REVISION .*\n3 +restore +true +"+regexp.QuoteMeta(ann)+" .*\n2 +update +false .*\n1 +create +true .*\n", "", "agent", "features", "history", "base")
	wants(admin, 1, "", "invalid_argument", "agent", "token", "create", "--attr", "host.name=x")
	wants(admin, 1, "", "unavailable: tokens: no signing key is published", "service-token", "create", "--name", "ci", "--scope", "metrics:read") // auth-keys publishes one

	const id = "default.5d6c3f0e-7c55-4a1b-8f0e-6b8f6a1f3b10"
	for _, statement := range []string{
		`INSERT INTO fleet.agent (tenant_id, id, name, machine_id, kind, status, facts, enrolled_at, last_enrolled_at)
			VALUES ('default', '` + id + `', 'web-1', 'm-1', 'host', 'active', '{"kind": "host", "hostname": "web-1"}', now() - interval '1 hour', now() - interval '1 hour') RETURNING id`,
		`INSERT INTO fleet.agent_status (tenant_id, agent_id, state, remote_attributes, last_seen) VALUES ('default', '` + id + `', 'polling', '{}', now() - interval '10 minutes') RETURNING agent_id`,
	} {
		s.is("an agent that polled", statement, id)
	}
	const lapsed = `SELECT topic || ' ' || tenant_id || ' ' || (convert_from(payload, 'UTF8')::json ->> 'object') FROM events_outbox.outbox WHERE topic ~ '^agent\.(lapsed|deaf|recovered|removed)$'`
	s.until("the sweep", 3*time.Minute, lapsed, "agent.lapsed default "+id)
	wants(viewer, 0, `ID .*\n`+regexp.QuoteMeta(id)+` +web-1 +host +inactive +.*\n`, "", "agent", "list")
	wants(viewer, 1, "", "lacks the permission", "agent", "revoke", id)
	wants(o.Token("acme", "ann"), 1, "", "lacks the permission", "agent", "list")
	wants(admin, 0, "", "is revoked", "agent", "revoke", id)
	wants(viewer, 0, `ID .*\n`+regexp.QuoteMeta(id)+` +web-1 +host +revoked +.*\n`, "", "agent", "list")
	wants(admin, 1, "", "not_found", "agent", "revoke", "default.nobody")

	s.is("the transitions", lapsed, "agent.lapsed default "+id)
	s.is("the chain", `SELECT concat_ws(' ', action, actor) FROM audit_chain.audit_event WHERE tenant_id = 'default' AND action ~ '^(revision|agent|bootstrap)' ORDER BY seq`,
		"bootstrap_token.created "+ann, "revision.published "+ann, "revision.published "+ann, "revision.published "+ann, "agent.revoked "+ann, "agent_client.revoked "+ann)
	s.stop(p)
	for _, text := range []string{token, token[strings.LastIndex(token, ".")+1:], admin} {
		if strings.Contains(p.Output(), text) {
			t.Error("the output of the process holds a token")
		}
		for _, table := range []string{"auth.bootstrap_token", "audit_chain.audit_event", "events_outbox.outbox", "jobs_queue.river_job"} {
			s.is("a token in "+table, "SELECT count(*)::text FROM "+table+" t WHERE strpos(t::text, '"+text+"') > 0", "0")
		}
	}
}
