// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	fleetrow "github.com/mutex-solutions/aiops-platform/plugins/fleet"
	fleetcomposer "github.com/mutex-solutions/aiops-platform/plugins/fleet-composer"
	ebpfprofiles "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-profiles"
	ebpftraces "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-ebpf-traces"
	hostlogs "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-logs"
	hostmetrics "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-host-metrics"
	otlpreceiver "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-otlp-receiver"
	selfmonitoring "github.com/mutex-solutions/aiops-platform/plugins/fleet-template-self-monitoring"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/conformance"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// fleetSite is fleet beside the real rows of sql, jobs, kv, events, audit, clock and durable,
// which makes its schema, the fakes of http and tokens, and over fleet-composer with the rows of templates, or with none with
// those of the suite.
type fleetSite struct {
	*testing.T
	*oneTx
	templates func(names ...string)
	fleet     fleet.Fleet
}

func newFleetSite(t *testing.T, templates ...kernel.Plugin) *fleetSite {
	t.Helper()
	needDSN(t)
	_, httpPlugin := httpfake.New()
	_, tokensPlugin := tokensfake.New()
	s := &fleetSite{T: t, oneTx: newOneTxWith(t, []string{never}, []string{"4"}, httpPlugin, tokensPlugin, fleetcomposer.Plugin, fleetrow.Plugin)}
	if kerneltest.Mount(s.root, templates...); len(templates) == 0 {
		s.templates = conformance.Templates(t, s.root)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.fleet = fleet.Key.Of(c); return nil }}))
	return s
}

func (s *fleetSite) row() *kernel.Fiber { return s.providers[len(s.providers)-1] }

func (s *fleetSite) as(tenant string) context.Context {
	return tenantsfake.As(s.T.Context(), tenant)
}

func (s *fleetSite) exec(statement string, args ...any) {
	s.T.Helper()
	if _, err := s.admin.Exec(context.Background(), statement, args...); err != nil {
		s.T.Fatal(err)
	}
}

// outage takes the login of the server away and ends its sessions, or lets it in again.
func (s *fleetSite) outage(down bool) {
	s.T.Helper()
	login, err := s.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	if err != nil {
		s.T.Fatal(err)
	}
	role := pgx.Identifier{login}.Sanitize()
	if !down {
		s.exec("ALTER ROLE " + role + " LOGIN")
		return
	}
	s.exec("ALTER ROLE " + role + " NOLOGIN")
	s.exec("SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE usename = $1", login)
}

// advance moves back what the row stored, since its clock is that of the machine.
func (s *fleetSite) advance(d time.Duration) {
	s.T.Helper()
	for table, columns := range map[string][]string{"agent": {"enrolled_at", "last_enrolled_at"}, "agent_status": {"last_seen"}, "effective_config": {"observed_at"}, "served_config": {"computed_at"}} {
		for _, column := range columns {
			s.exec(fmt.Sprintf("UPDATE fleet.%s SET %s = %s - $1::text::interval", table, column, column), fmt.Sprint(d.Microseconds(), " microseconds"))
		}
	}
}

// said are the events of the tenant in the outbox.
func (s *fleetSite) said(tenant string) (out []conformance.Event) {
	s.T.Helper()
	rows, err := s.admin.Query(context.Background(), "SELECT topic, payload FROM events_outbox.outbox WHERE tenant_id = $1 ORDER BY seq", tenant)
	if err != nil {
		s.T.Fatal(err)
	}
	var topic string
	var payload []byte
	if _, err := pgx.ForEachRow(rows, []any{&topic, &payload}, func() error {
		e := conformance.Event{Topic: topic}
		err := json.Unmarshal(payload, &e.Notice)
		out = append(out, e)
		return err
	}); err != nil {
		s.T.Fatal(err)
	}
	return out
}

// TestFleetOnDSN is the suite of fleet on the row, under the roles that durable made. An outage
// is one of the database.
func TestFleetOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T) conformance.Site {
		s := newFleetSite(t)
		return conformance.Site{Root: s.root, Provider: s.row(), Advance: s.advance, Outage: s.outage, Templates: s.templates, Events: s.said}
	})
}

func fleetHost(name string) fleet.EnrolFacts {
	return fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: "m-" + name, Token: "bt-1"}
}

func fleetReports() map[string]string {
	return map[string]string{"collector.os": "linux", "collector.version": "v1.21.3", "host.arch": "amd64", "host.kernel": "6.8.0", "host.btf": "true", "host.cgroup": "v2"}
}

func (s *fleetSite) enrol(tenant, name string) string {
	s.T.Helper()
	got, err := s.fleet.Enrol(s.as(tenant), fleetHost(name))
	if err != nil {
		s.T.Fatal(err)
	}
	return got.AgentID
}

func (s *fleetSite) agent(tenant, id string) fleet.Agent {
	s.T.Helper()
	got, err := s.fleet.Agents(s.as(tenant), fleet.AgentQuery{ID: id})
	if err != nil || len(got) != 1 {
		s.T.Fatalf("Agents(%s) = %+v, %v", id, got, err)
	}
	return got[0]
}

// TestRegisterSucceedsWithTheDatabaseDown: in an outage of the database the row stays, each agent
// of each tenant that starts is registered in time, one that polls gets an error, on which it goes
// on, and what they said is in the inventory once the database is back.
func TestRegisterSucceedsWithTheDatabaseDown(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	s := newFleetSite(t)
	ids := map[string]string{"acme": s.enrol("acme", "one"), "globex": s.enrol("globex", "one")}
	s.advance(time.Hour)
	s.outage(true)
	for range 3 { // the third finds an outage that the row knows of
		for tenant, id := range ids {
			start := time.Now()
			if err := s.fleet.Started(s.as(tenant), id, "renamed-"+tenant, fleetReports()); err != nil {
				t.Errorf("Started of %s = %v", tenant, err)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("a registration took %s, and an agent waits no longer", took)
			}
			if got, err := s.fleet.Serve(s.as(tenant), fleet.ServeRequest{AgentID: id, Hash: "h", LocalAttributes: fleetReports()}); err == nil || !strings.Contains(err.Error(), "kernel-db") {
				t.Errorf("Serve of %s = %+v, %v; want the error of the database", tenant, got, err)
			}
			if err := s.fleet.Stopped(s.as(tenant), id); err != nil {
				t.Errorf("Stopped of %s = %v", tenant, err)
			}
		}
	}
	if st, err := s.row().State(t.Context()); err != nil || st != kernel.Active {
		t.Errorf("in the outage the row is %s, %v", st, err)
	}
	if n := s.count("fleet.agent WHERE name LIKE 'renamed-%'"); n != 0 {
		t.Errorf("%d registrations reached the database in its outage", n)
	}
	s.outage(false)
	eventually(t, 20*time.Second, "the registrations of the outage", func() bool {
		return s.count("fleet.agent WHERE name = 'renamed-' || tenant_id") == 2 && s.count("fleet.agent_status WHERE last_seen > now() - interval '1 minute' AND stopped") == 2
	})
	for tenant, id := range ids {
		if a := s.agent(tenant, id); a.Name != "renamed-"+tenant || a.LocalAttributes["host.kernel"] != "6.8.0" || a.Inactive {
			t.Errorf("the inventory of %s holds %+v", tenant, a)
		}
		if got, err := s.fleet.Serve(s.as(tenant), fleet.ServeRequest{AgentID: id, LocalAttributes: fleetReports()}); err != nil || got.Content == "" {
			t.Errorf("a poll of %s behind the outage = %+v, %v", tenant, got, err)
		}
	}
}

// TestFleetAuditAndEventCommitTogether: an enrolment, a match, a revision, a removal and a
// revocation are each one transaction with their audit record and their event: where one of the
// three is refused, none is there.
func TestFleetAuditAndEventCommitTogether(t *testing.T) {
	s := newFleetSite(t)
	var id string
	document := []byte(`{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"all"},"features":{}}`)
	for _, w := range []struct {
		name, state, action string
		write               func() error
	}{
		{"an enrolment", "agent", fleet.Enrolled, func() error {
			got, err := s.fleet.Enrol(s.as("acme"), fleetHost("one"))
			if err == nil {
				id = got.AgentID
			}
			return err
		}},
		{"a match", "agent WHERE facts LIKE '%6.9.0%'", fleet.Enrolled, func() error {
			again := fleetHost("one")
			again.Kernel = "6.9.0"
			return s.fleet.Confirm(s.as("acme"), id, again)
		}},
		{"a revision", "pipeline_revision", fleet.RevisionMade, func() error {
			_, err := s.fleet.PutPipeline(s.as("acme"), fleet.Pipeline{Document: document}, false)
			return err
		}},
		{"a revocation", "agent WHERE status = 'revoked'", fleet.Revoked, func() error { return s.fleet.Revoke(s.as("acme"), id) }},
	} {
		counts := func() [3]int {
			return [3]int{s.count("fleet." + w.state), s.count("audit_chain.audit_event WHERE tenant_id = 'acme' AND plugin = 'aiops/fleet' AND action = '" + w.action + "'"),
				s.count("events_outbox.outbox WHERE tenant_id = 'acme' AND topic = '" + w.action + "'")}
		}
		before := counts()
		for table, column := range map[string]string{"audit_chain.audit_event": "action", "events_outbox.outbox": "topic"} {
			s.exec(fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT refused CHECK (%s <> '%s') NOT VALID", table, column, w.action))
			err := w.write()
			if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "23514" { // check_violation
				t.Errorf("%s with %s refused = %v", w.name, table, err)
			}
			s.exec("ALTER TABLE " + table + " DROP CONSTRAINT refused")
			if got := counts(); got != before {
				t.Errorf("%s with %s refused leaves %v rows of the state, the chain and the outbox, want %v", w.name, table, got, before)
			}
		}
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if got, want := counts(), [3]int{before[0] + 1, before[1] + 1, before[2] + 1}; got != want {
			t.Errorf("%s leaves %v rows of the state, the chain and the outbox, want %v", w.name, got, want)
		}
	}
}

// TestNoTableOfTheFleetIsReadWithoutAHandle: every table of the schema has the policy of its
// tenant, so the role of the row sees no row with no handle, and those of one tenant with one.
func TestNoTableOfTheFleetIsReadWithoutAHandle(t *testing.T) {
	s := newFleetSite(t)
	for _, tenant := range []string{"acme", "globex"} {
		id := s.enrol(tenant, "one")
		if _, err := s.fleet.PutPipeline(s.as(tenant), fleet.Pipeline{Document: []byte(`{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"all"},"features":{}}`)}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.fleet.Serve(s.as(tenant), fleet.ServeRequest{AgentID: id, LocalAttributes: fleetReports(), EffectiveConfig: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	role, err := driver.PluginRole(s.db.RolePrefix, fleetrow.ID)
	if err != nil {
		t.Fatal(err)
	}
	tables := []string{"agent", "agent_status", "effective_config", "pipeline", "pipeline_revision", "served_config"}
	names, err := s.admin.Query(t.Context(), "SELECT tablename::text FROM pg_tables WHERE schemaname = 'fleet' AND tablename NOT LIKE '\\_%' ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pgx.CollectRows(names, pgx.RowTo[string]); err != nil || !slices.Equal(got, tables) {
		t.Fatalf("the tables of the schema are %q, %v; want %q", got, err, tables)
	}
	for tenant, want := range map[string]int{"": 0, "acme": 1} {
		if err := pgx.BeginFunc(t.Context(), s.admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
				return err
			}
			if _, err := tx.Exec(t.Context(), "SELECT set_config('aiops.tenant', $1, true)", tenant); err != nil {
				return err
			}
			for _, table := range tables {
				var n int
				if err := tx.QueryRow(t.Context(), "SELECT count(*) FROM fleet."+table).Scan(&n); err != nil || n != want {
					t.Errorf("under the tenant %q the role sees %d rows of %s, %v; want %d", tenant, n, table, err, want)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestFleetWithTheTemplatesOfAgentBase: over fleet-composer and the six rows of agent-base an agent
// gets what a features document says, with its glob escaped, and its tier decides on the eBPF
// pipelines. A document whose glob is no path is refused where it is published.
func TestFleetWithTheTemplatesOfAgentBase(t *testing.T) {
	s := newFleetSite(t, hostmetrics.Plugin, hostlogs.Plugin, otlpreceiver.Plugin, selfmonitoring.Plugin, ebpftraces.Plugin, ebpfprofiles.Plugin)
	put := func(glob string) error {
		doc, err := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": map[string]any{"name": "prod", "matchers": []string{`env="prod"`}},
			"features": map[string]any{"hostLogs": map[string]any{"enabled": true, "files": []string{glob}}, "ebpfProfiles": map[string]any{"enabled": true}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.fleet.PutPipeline(s.as("acme"), fleet.Pipeline{Document: doc}, false)
		return err
	}
	if err := put("var/log/*.log"); err == nil {
		t.Error("a glob that is no absolute path is published")
	}
	if err := put(`/var/log/"app"/*.log`); err != nil {
		t.Fatal(err)
	}
	content := func(id string, more ...string) string {
		attrs := fleetReports()
		for i := 0; i < len(more); i += 2 {
			attrs[more[i]] = more[i+1]
		}
		got, err := s.fleet.Serve(s.as("acme"), fleet.ServeRequest{AgentID: id, LocalAttributes: attrs})
		if err != nil || got.Content == "" {
			t.Fatalf("Serve = %+v, %v", got, err)
		}
		return got.Content
	}
	high, low := s.enrol("acme", "high"), s.enrol("acme", "low")
	a, c := content(high, "env", "prod"), content(low, "env", "prod", "host.kernel", "3.10.0")
	for text, in := range map[string][2]bool{"fleet_self_monitoring": {true, true}, "fleet_host_metrics": {true, true}, `/var/log/\"app\"/`: {true, true}, "fleet_ebpf_traces": {true, false}, "fleet_ebpf_profiles": {true, false}} {
		if strings.Contains(a, text) != in[0] || strings.Contains(c, text) != in[1] {
			t.Errorf("%q is in the configuration of tier A and of tier C: %t, %t; want %v", text, strings.Contains(a, text), strings.Contains(c, text), in)
		}
	}
	if other := content(high); strings.Contains(other, `\"app\"`) || strings.Contains(other, "fleet_ebpf_profiles") {
		t.Error("the document reached an agent that it does not select")
	}
}
