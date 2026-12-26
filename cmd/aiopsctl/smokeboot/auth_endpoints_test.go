// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	authendpoints "github.com/mutex-solutions/aiops-platform/plugins/auth-endpoints"
	authkeys "github.com/mutex-solutions/aiops-platform/plugins/auth-keys"
	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	fleetrow "github.com/mutex-solutions/aiops-platform/plugins/fleet"
	fleetcomposer "github.com/mutex-solutions/aiops-platform/plugins/fleet-composer"
	gatewayrenderer "github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer"
	httpserver "github.com/mutex-solutions/aiops-platform/plugins/http-server"
	identityrow "github.com/mutex-solutions/aiops-platform/plugins/identity"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// configured is p with the config that it gets where its mount brings none.
func configured(p kernel.Plugin, config map[string]any) kernel.Plugin {
	decode := p.Decode
	p.Decode = func(v any) (any, error) {
		if v == nil {
			v = config
		}
		return decode(v)
	}
	return p
}

// TestEnrolmentOnDSN: a host enrols and gets its tokens over the edge listener of the real
// http-server, whose identity, directory, handle and gate it passes with no role, beside the real
// rows of auth, fleet, audit and sql. A run that the database cuts off between the two transactions
// spends no use and is completed by the next one, and of fifty hosts that come at once as many
// enrol as the token has uses.
func TestEnrolmentOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	clocks, clockPlugin := clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	keks := configured(keklocalfile.Plugin, map[string]any{"key": "the-32-bytes-of-a-key-for-a-test"})
	l, err := net.Listen("tcp", "127.0.0.3:0") // an address of its own, whose port nobody takes meanwhile
	if err != nil {
		t.Fatal(err)
	}
	edge := l.Addr().String()
	l.Close()
	server := configured(httpserver.New(), map[string]any{"listen": map[string]any{"public": "127.0.0.1:0", "internal": "127.0.0.1:0", "edge": edge}})
	s := newOneTxWith(t, []string{never}, []string{"16"}, clockPlugin, identityrow.Plugin, tenantdirectory.Plugin, keks, auth.Plugin, fleetcomposer.Plugin, server, fleetrow.Plugin)
	var v tokens.Tokens
	var agents fleet.Fleet
	life, lives := lifecyclefake.New()
	kerneltest.Mount(s.root, lives, kernel.Define(kernel.Plugin{ID: "aiops-test/tokens", Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { v, agents = tokens.Key.Of(c), fleet.Key.Of(c); return nil }}))
	acme := tenantsfake.As(t.Context(), "acme")
	if err := life.Make(acme); err != nil {
		t.Fatal(err)
	}
	keys := v.Keys()
	kid, err := keys.Next(t.Context(), tokens.Edge)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.Rendered(t.Context(), kid); err != nil {
		t.Fatal(err)
	}
	if err := keys.Publish(t.Context(), kid, tokens.MinMargin); err != nil {
		t.Fatal(err)
	}
	clocks.Advance(tokens.MinMargin)

	s.mount(authendpoints.Plugin, map[string]any{"edgeUrl": "https://edge.example.com"}, moduleOf(t, authendpoints.Plugin))
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: s.comp.Mounted(composition.ScopeProcess)}) // the gate asks it who listens

	ask := func(method, path, authorization, kind, body string) (int, string) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, "http://"+edge+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", kind)
		r.Header.Set("X-Forwarded-For", "203.0.113.9, 192.0.2.7")
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Error(err)
			return 0, ""
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Error(err)
		}
		return res.StatusCode, string(b)
	}
	host := func(name string) string {
		return fmt.Sprintf(`{"hostname":%q,"machineId":"m-%[1]s","os":"linux","arch":"arm64","distro":"rocky-9.4","kernel":"5.14.0","kind":"host","attributes":{}}`, name)
	}
	bootstrap := func(uses int) (id, raw string) {
		t.Helper()
		b, raw, err := v.CreateBootstrap(acme, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: uses})
		if err != nil {
			t.Fatal(err)
		}
		return b.ID, raw
	}
	uses := func(id string) string { return "auth.bootstrap_token WHERE id = '" + id + "' AND uses = %d" }

	// The cut between the two transactions: auth cannot write, and fleet has.
	id, raw := bootstrap(1)
	exec := func(statement string) {
		t.Helper()
		if _, err := s.admin.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE audit_chain.audit_event ADD CONSTRAINT refused CHECK (action <> 'agent_client.issued') NOT VALID")
	if code, text := ask("POST", "/v1/enrol", "Bearer "+raw, "application/json", host("web-1")); code != 503 || !strings.Contains(text, "answered") {
		t.Fatalf("an enrolment that is cut off = %d %q, want 503", code, text)
	}
	if s.count("fleet.agent") != 1 || s.count("auth.agent_client") != 0 || s.count(fmt.Sprintf(uses(id), 0)) != 1 {
		t.Fatalf("a cut-off enrolment left %d agents and %d clients, and spent no use: %t; want one agent alone", s.count("fleet.agent"), s.count("auth.agent_client"), s.count(fmt.Sprintf(uses(id), 0)) == 1)
	}
	exec("ALTER TABLE audit_chain.audit_event DROP CONSTRAINT refused")
	code, text := ask("POST", "/v1/enrol", "Bearer "+raw, "application/json", host("web-1"))
	var got struct{ AgentID, ClientSecret string }
	if err := json.Unmarshal([]byte(text), &got); err != nil || code != 200 {
		t.Fatalf("the rerun = %d %q, %v", code, text, err)
	}
	if s.count("fleet.agent WHERE id = '"+got.AgentID+"'") != 1 || s.count("fleet.agent") != 1 || s.count(fmt.Sprintf(uses(id), 1)) != 1 {
		t.Errorf("the rerun got %s, and there are %d agents", got.AgentID, s.count("fleet.agent"))
	}

	// Its token, which the public keys verify, and the credential on a route of another row.
	r, err := http.NewRequest("GET", "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.SetBasicAuth(got.AgentID, got.ClientSecret)
	mine := r.Header.Get("Authorization")
	const grant = "grant_type=client_credentials&scope=fleet+metrics%3Awrite"
	code, text = ask("POST", "/oauth2/token", mine, "application/x-www-form-urlencoded", grant)
	var token struct {
		Token string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(text), &token); err != nil || code != 200 {
		t.Fatalf("the token = %d %q, %v", code, text, err)
	}
	if c, err := v.Verify(t.Context(), token.Token, tokens.Audience); err != nil || c.Subject != got.AgentID || c.Tenant != "acme" {
		t.Errorf("the claims of the token are %+v, %v", c, err)
	}
	if code, text := ask("GET", "/.well-known/jwks.json", "", "", ""); code != 200 || !strings.Contains(text, kid) {
		t.Errorf("the public keys = %d %q", code, text)
	}
	for name, a := range map[string]string{"no credential": "", "a token of a tenant that is not there": "Bearer " + strings.Replace(raw, "acme", "globex", 1), "an access token": "Bearer " + token.Token} {
		if code, text := ask("POST", "/v1/enrol", a, "application/json", host("web-2")); code != 401 {
			t.Errorf("an enrolment with %s = %d %q, want 401", name, code, text)
		}
	}

	// Fifty hosts at once, on a token of ten uses.
	id, raw = bootstrap(10)
	var all sync.WaitGroup
	codes := make([]int, 50)
	for i := range codes {
		all.Go(func() {
			codes[i], _ = ask("POST", "/v1/enrol", "Bearer "+raw, "application/json", host(fmt.Sprint("many-", i)))
		})
	}
	all.Wait()
	slices.Sort(codes)
	if want := append(slices.Repeat([]int{200}, 10), slices.Repeat([]int{409}, 40)...); !slices.Equal(codes, want) {
		t.Errorf("fifty hosts at once got %v; want ten times 200 and forty times 409", codes)
	}
	if s.count(fmt.Sprintf(uses(id), 10)) != 1 || s.count("auth.agent_client") != 11 {
		t.Errorf("%d clients behind fifty hosts at once, want 11", s.count("auth.agent_client"))
	}

	// The chain names the credential as the one who asked, and no table has a secret.
	rows, err := s.admin.Query(t.Context(), "SELECT DISTINCT (action || ' ' || actor) COLLATE \"C\" FROM audit_chain.audit_event WHERE tenant_id = 'acme' AND object = $1 ORDER BY 1", got.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if len(chain) != 2 || err != nil || !strings.HasPrefix(chain[0], "agent.enrolled aiops-bootstrap#") || !strings.HasPrefix(chain[1], "agent_client.issued aiops-bootstrap#") {
		t.Errorf("the chain has %q, %v", chain, err)
	}
	for _, table := range []string{"auth.bootstrap_token", "auth.agent_client", "fleet.agent", "audit_chain.audit_event", "events_outbox.outbox"} {
		for _, secret := range []string{raw[strings.LastIndex(raw, ".")+1:], got.ClientSecret, token.Token} {
			if s.count(table+" t WHERE strpos(t::text, '"+secret+"') > 0") != 0 {
				t.Errorf("%s holds a secret", table)
			}
		}
	}
	if a, err := agents.Agents(acme, fleet.AgentQuery{ID: got.AgentID}); err != nil || len(a) != 1 || a[0].Facts.Distro != "rocky-9.4" {
		t.Errorf("the agent in the inventory: %+v, %v", a, err)
	}

	// A third machine under one id has an agent of its own, and changes nothing of the first one.
	var ids, chains []string
	for _, env := range []string{"prod", "prod", "dev"} {
		_, raw, err := v.CreateBootstrap(acme, tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1, Attributes: map[string]string{"env": env}})
		if err != nil {
			t.Fatal(err)
		}
		code, text := ask("POST", "/v1/enrol", "Bearer "+raw, "application/json", host("cloned"))
		var got struct{ AgentID string }
		if err := json.Unmarshal([]byte(text), &got); err != nil || code != 200 {
			t.Fatalf("a machine of three = %d %q, %v", code, text, err)
		}
		ids = append(ids, got.AgentID)
		chains = append(chains, fmt.Sprint(s.count("audit_chain.audit_event WHERE action = 'agent.enrolled' AND object = '"+ids[0]+"'")))
	}
	if ids[1] != ids[0] || ids[2] == ids[0] || !slices.Equal(chains, []string{"1", "2", "2"}) {
		t.Errorf("three machines got %q, and the chain has %q enrolments of the first", ids, chains)
	}
	for i, env := range map[int]string{0: "prod", 2: "dev"} {
		if a, err := agents.Agents(acme, fleet.AgentQuery{ID: ids[i]}); err != nil || len(a) != 1 || a[0].RemoteAttributes["env"] != env {
			t.Errorf("the machine %d: %+v, %v; want env=%s", i, a, err, env)
		}
	}
}

// TestARotationOnDSN: with the real auth, gateway-renderer and queue the first keys of a site are
// made and rendered as the row starts, and published once both replicas serve them, and the schedule
// makes a step each minute.
// A compromised key leaves the files of the gateway with the config that names it.
func TestARotationOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	clocks, clockPlugin := clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	keks := configured(keklocalfile.Plugin, map[string]any{"key": "the-32-bytes-of-a-key-for-a-test"})
	s := newGatewayReplicas(t)
	s.oneTx = newOneTxWith(t, []string{never}, []string{"4"}, clockPlugin, tenantdirectory.Plugin, keks, auth.Plugin, dialerguarded.Plugin, configured(gatewayrenderer.Plugin, s.config), authkeys.Plugin)
	var v tokens.Tokens
	var gw gateway.Gateway
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(gateway.Key)},
		Apply: func(c *kernel.Context, _ any) error { v, gw = tokens.Key.Of(c), gateway.Key.Of(c); return nil }}))
	list := func() []tokens.SigningKey {
		t.Helper()
		all, err := v.Keys().List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	served := func(kid string) {
		t.Helper()
		var version string
		eventually(t, 90*time.Second, "a render with the key", func() bool {
			got, ok, err := gw.Version(t.Context(), kid)
			version = got
			return err == nil && ok && s.holds(kid)
		})
		s.serve(version, version)
	}
	published := func() bool {
		return !slices.ContainsFunc(list(), func(k tokens.SigningKey) bool { return k.Published.IsZero() })
	}

	eventually(t, 30*time.Second, "the first keys are made and rendered", func() bool {
		return len(list()) == 2 && !slices.ContainsFunc(list(), func(k tokens.SigningKey) bool { return k.Rendered.IsZero() })
	})
	keys := list()
	served(keys[0].Kid)
	eventually(t, 150*time.Second, "both keys are published", published)
	eventually(t, 90*time.Second, "a step is a job of the platform", func() bool {
		return s.count("jobs_queue.river_job WHERE scope = 'aiops/auth-keys' AND tenant_id = '' AND queue = 'platform_reconcile' AND state = 'completed'") > 0
	})
	if _, err := v.MintAdmin(t.Context(), time.Minute); err == nil {
		t.Error("a key signs before its margin")
	}
	clocks.Advance(tokens.MinMargin)
	if _, err := v.MintAdmin(t.Context(), time.Minute); err != nil {
		t.Errorf("no key signs behind its margin: %v", err)
	}

	lost, err := tokens.Signer(list(), tokens.Edge, clocks.Now())
	if err != nil {
		t.Fatal(err)
	}
	row, config := s.providers[len(s.providers)-1], map[string]any{"drop": []any{lost.Kid}}
	again := func() { // a step that waits for no minute
		t.Helper()
		s.unload(row)
		row = s.mount(authkeys.Plugin, config, moduleOf(t, authkeys.Plugin))
	}
	again()
	eventually(t, 30*time.Second, "the files of the gateway are without the key", func() bool { return !s.holds(lost.Kid) })
	i := slices.IndexFunc(list(), func(k tokens.SigningKey) bool { return k.Purpose == tokens.Edge })
	if i < 0 {
		t.Fatal("no key took the place of the one that was dropped")
	}
	next := list()[i]
	served(next.Kid)
	again()
	eventually(t, 30*time.Second, "the next key is published", published)
}
