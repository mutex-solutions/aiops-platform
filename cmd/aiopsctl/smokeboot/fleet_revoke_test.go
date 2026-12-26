// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	fleetrow "github.com/mutex-solutions/aiops-platform/plugins/fleet"
	fleetagentapi "github.com/mutex-solutions/aiops-platform/plugins/fleet-agentapi"
	fleetcomposer "github.com/mutex-solutions/aiops-platform/plugins/fleet-composer"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestAnAgentRegistersWithASilentDatabaseOnDSN: a table that never answers stands for a database that is
// silent and refuses nothing. The keys in memory are old, and the agent is registered well before it
// would give up (ADR-068 decisions 33 and 34).
func TestAnAgentRegistersWithASilentDatabaseOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	clock, clockPlugin := clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	keks, decode := keklocalfile.Plugin, keklocalfile.Plugin.Decode
	keks.Decode = func(any) (any, error) { return decode(map[string]any{"key": "the-32-bytes-of-a-key-for-a-test"}) }
	server, httpPlugin := httpfake.New()
	s := newOneTxWith(t, []string{never}, []string{"4"}, clockPlugin, tenantdirectory.Plugin, keks, httpPlugin, auth.Plugin, fleetcomposer.Plugin, fleetrow.Plugin, fleetagentapi.Plugin)
	var agents fleet.Fleet
	var v tokens.Tokens
	life, p := lifecyclefake.New()
	kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { v, agents = tokens.Key.Of(c), fleet.Key.Of(c); return nil }}))
	acme := tenantsfake.As(t.Context(), "acme")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(life.Make(acme))
	kid, err := v.Keys().Next(t.Context(), tokens.Edge)
	must(errors.Join(err, v.Keys().Rendered(t.Context(), kid), v.Keys().Publish(t.Context(), kid, tokens.MinMargin)))
	clock.Advance(tokens.MinMargin)
	made, err := agents.Enrol(acme, fleetHost("web-1"))
	must(err)
	_, raw, err := v.CreateBootstrap(acme, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	must(err)
	grant, err := v.CheckBootstrap(t.Context(), raw, netip.MustParseAddr("192.0.2.1"))
	must(err)
	secret, err := v.Issue(t.Context(), grant, tokens.Agent{ID: made.AgentID, Kind: tokens.Host})
	must(err)
	token, err := v.Token(t.Context(), made.AgentID, secret, []string{"fleet"})
	must(err)
	register := func() (int, time.Duration) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "POST", "/fleet/collector.v1.CollectorService/RegisterCollector", strings.NewReader(`{"id": "`+made.AgentID+`"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		begun := time.Now()
		return server.Do(httpdef.Edge, r).StatusCode, time.Since(begun)
	}
	if code, _ := register(); code != 200 {
		t.Fatalf("with the database there RegisterCollector answers %d", code)
	}
	tx, err := s.admin.Begin(t.Context())
	must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(t.Context(), "LOCK TABLE auth.signing_key, fleet.agent, fleet.agent_status IN ACCESS EXCLUSIVE MODE")
	must(err)
	for range 2 {
		clock.Advance(20 * time.Second)
		if code, took := register(); code != 200 || took > 5*time.Second {
			t.Errorf("with a silent database RegisterCollector answers %d after %s; want 200 within 5 s", code, took)
		}
	}
}

// TestTheFleetEmitsBeforeItAppendsOnDSN: the directory writes the event of a binding and then its record,
// and so does the fleet, so the two never wait for each other in a ring (ADR-045).
func TestTheFleetEmitsBeforeItAppendsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	_, httpPlugin := httpfake.New()
	_, tokensPlugin := tokensfake.New()
	s := newOneTxWith(t, []string{never}, []string{"4"}, tenantdirectory.Plugin, httpPlugin, tokensPlugin, fleetcomposer.Plugin, fleetrow.Plugin)
	var agents fleet.Fleet
	var dir tenants.Tenants
	life, p := lifecyclefake.New()
	kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tenants.Key), kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { dir, agents = tenants.Key.Of(c), fleet.Key.Of(c); return nil }}))
	ctx, stop := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), time.Minute)
	defer stop()
	if err := life.Make(ctx); err != nil {
		t.Fatal(err)
	}
	eve := tenants.Binding{Subject: "fake#eve", Role: tenants.Viewer}
	var all sync.WaitGroup
	for name, write := range map[string]func(int) error{
		"a binding":    func(int) error { return errors.Join(dir.PutBinding(ctx, eve), dir.DeleteBinding(ctx, eve)) },
		"an enrolment": func(n int) error { _, err := agents.Enrol(ctx, fleetHost(fmt.Sprint("web-", n))); return err },
	} {
		all.Go(func() {
			for n := range 200 {
				if err := write(n); err != nil {
					t.Errorf("%s, round %d: %v", name, n, err)
					return
				}
			}
		})
	}
	all.Wait()
}

// TestARevocationOfTheAPIOnDSN: beside the real rows of auth, fleet, audit and sql, a call of the
// management API revokes an agent in the schemas of both, with a record of each that names the
// operator, and the token that another call made is in no table.
func TestARevocationOfTheAPIOnDSN(t *testing.T) {
	needDSN(t)
	_, clockPlugin := clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	keks, decode := keklocalfile.Plugin, keklocalfile.Plugin.Decode
	keks.Decode = func(any) (any, error) { return decode(map[string]any{"key": "the-32-bytes-of-a-key-for-a-test"}) }
	server, httpPlugin := httpfake.New()
	s := newOneTxWith(t, []string{never}, []string{"4"}, clockPlugin, tenantdirectory.Plugin, keks, httpPlugin, auth.Plugin, fleetcomposer.Plugin, fleetrow.Plugin)
	var agents fleet.Fleet
	var v tokens.Tokens
	life, p := lifecyclefake.New()
	kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { v, agents = tokens.Key.Of(c), fleet.Key.Of(c); return nil }}))
	acme := tenantsfake.As(t.Context(), "acme")
	if err := life.Make(acme); err != nil {
		t.Fatal(err)
	}
	server.Identify(func(r *nethttp.Request) (context.Context, bool) {
		return identities.With(tenantsfake.As(r.Context(), "acme"), identitiesfake.Caller("acme", "ann", true)), true
	})
	call := func(method, body string) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/aiops.fleet.v1.FleetService/"+method, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		got := server.Do(httpdef.Public, r)
		b, err := io.ReadAll(got.Body)
		if err != nil || got.StatusCode != 200 {
			t.Fatalf("%s: %s, %s, %v", method, got.Status, b, err)
		}
		return string(b)
	}

	_, raw, _ := strings.Cut(call("CreateBootstrapToken", `{"ttlSeconds": 3600, "maxUses": 1}`), `"token":"`)
	raw, _, _ = strings.Cut(raw, `"`)
	grant, err := v.CheckBootstrap(t.Context(), raw, netip.MustParseAddr("192.0.2.1"))
	if err != nil {
		t.Fatal(err)
	}
	made, err := agents.Enrol(acme, fleetHost("web-1"))
	if err != nil {
		t.Fatal(err)
	}
	secret, err := v.Issue(t.Context(), grant, tokens.Agent{ID: made.AgentID, Kind: tokens.Host})
	if err = errors.Join(err, v.CheckClient(t.Context(), made.AgentID, secret)); err != nil {
		t.Fatal(err)
	}
	call("RevokeAgent", `{"id": "`+made.AgentID+`"}`)
	if err := v.CheckClient(t.Context(), made.AgentID, secret); !errors.Is(err, tokens.ErrRevoked) {
		t.Errorf("the secret of a revoked agent: %v", err)
	}
	if _, err := agents.Serve(acme, fleet.ServeRequest{AgentID: made.AgentID}); !errors.Is(err, fleet.ErrRevoked) {
		t.Errorf("the poll of a revoked agent: %v", err)
	}
	rows, err := s.admin.Query(t.Context(), `SELECT concat_ws(' ', action, actor) FROM audit_chain.audit_event WHERE tenant_id = 'acme' AND action ~ 'revoked|bootstrap_token' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := pgx.CollectRows(rows, pgx.RowTo[string])
	by := " " + identitiesfake.Issuer + "#ann"
	if want := []string{"bootstrap_token.created" + by, fleet.Revoked + by, "agent_client.revoked" + by}; err != nil || !slices.Equal(chain, want) {
		t.Errorf("the chain has %q, %v; want %q", chain, err, want)
	}
	for _, table := range []string{"auth.bootstrap_token", "auth.agent_client", "fleet.agent", "audit_chain.audit_event", "events_outbox.outbox"} {
		for _, text := range []string{raw, raw[strings.LastIndex(raw, ".")+1:], secret} {
			if n := s.count(table + " t WHERE strpos(t::text, '" + text + "') > 0"); n != 0 {
				t.Errorf("%s holds a secret", table)
			}
		}
	}
}
