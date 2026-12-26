// SPDX-License-Identifier: Apache-2.0

package fleetagentapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	collectorv1 "github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1"
	"github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1/collectorv1connect"

	fleetagentapi "github.com/mutex-solutions/aiops-platform/plugins/fleet-agentapi"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleetfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is the row with the fakes of the definitions that it injects. It counts the handles that
// the row mints and keeps what is logged.
type site struct {
	*testing.T
	root   *kernel.Root
	row    *kernel.Fiber
	http   *httpfake.Fake
	agents *fleetfake.Fake

	fleet  fleet.Fleet
	tokens tokens.Tokens

	mu     sync.Mutex
	minted []string
	logged bytes.Buffer
}

func (s *site) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logged.Write(p)
}

// counted is a mint that writes down for whom.
type counted struct {
	of tenants.Mint
	s  *site
}

func (c counted) Mint(tenant string) (tenants.Handle, error) {
	c.s.mu.Lock()
	c.s.minted = append(c.s.minted, tenant)
	c.s.mu.Unlock()
	return c.of.Mint(tenant)
}

// handles returns for whom the row minted since the last call.
func (s *site) handles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.minted
	s.minted = nil
	return out
}

// newSite mounts the row on the edge of a process, over verify where a test has a token service
// of its own.
func newSite(t *testing.T, verify ...func(tokens.Tokens) tokens.Tokens) *site {
	t.Helper()
	s := &site{T: t}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(s, &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	var real tenants.Mint
	var service tokens.Tokens
	_, minter := tenantsfake.New()
	tokenService, tokensPlugin := tokensfake.NewOnEdge()
	kerneltest.Mount(kerneltest.New(t), minter, tokensPlugin, kernel.Define(kernel.Plugin{ID: "aiops-test/take", Inject: []kernel.Dep{kernel.Need(tenants.MintKey), kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			real, service = tenants.MintKey.Of(c), tokens.Key.Of(c)
			return nil
		}}))
	tokenService.Ready(tokens.Edge)
	s.tokens = service
	for _, v := range verify {
		service = v(service)
	}
	var fleetPlugin, httpPlugin kernel.Plugin
	s.agents, fleetPlugin = fleetfake.New()
	s.http, httpPlugin = httpfake.New()
	kerneltest.Mount(s.root, fleetPlugin, httpPlugin, kernel.Define(kernel.Plugin{ID: "aiops-test/site", Provides: []kernel.AnyKey{tenants.MintKey, tokens.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(tenants.MintKey.Provide(c, counted{real, s}), tokens.Key.Provide(c, service))
		}}), kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(fleet.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.fleet = fleet.Key.Of(c); return nil }}))
	s.row = s.root.Plugin(fleetagentapi.Plugin, nil)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.handles() // http proves the mint of each route
	return s
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// agent is an enrolled agent with its secret.
type agent struct {
	s          *site
	id, secret string
	opts       []connect.ClientOption
}

func (s *site) enrol(tenant, name string) *agent {
	s.Helper()
	e, err := s.fleet.Enrol(s.as(tenant), fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: "m-" + name})
	if err != nil {
		s.Fatal(err)
	}
	return &agent{s: s, id: e.AgentID, secret: s.issue(tenant, e.AgentID)}
}

// issue gives a secret for the agent id, which the fleet may not hold.
func (s *site) issue(tenant, id string) string {
	s.Helper()
	_, raw, err := s.tokens.CreateBootstrap(s.as(tenant), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	if err != nil {
		s.Fatal(err)
	}
	grant, err := s.tokens.CheckBootstrap(s.Context(), raw, netip.MustParseAddr("192.0.2.1"))
	if err != nil {
		s.Fatal(err)
	}
	secret, err := s.tokens.Issue(s.Context(), grant, tokens.Agent{ID: id, Kind: tokens.Host})
	if err != nil {
		s.Fatal(err)
	}
	return secret
}

func (a *agent) token(scopes ...string) string {
	a.s.Helper()
	raw, err := a.s.tokens.Token(a.s.Context(), a.id, a.secret, scopes)
	if err != nil {
		a.s.Fatal(err)
	}
	return raw
}

// Do sends the request of the client to the edge listener with the token of the agent, as the
// gateway forwards it.
func (a *agent) Do(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+a.token("fleet"))
	return a.s.http.Do(httpdef.Edge, r), nil
}

func (a *agent) client() collectorv1connect.CollectorServiceClient {
	return collectorv1connect.NewCollectorServiceClient(a, "http://edge/fleet", a.opts...)
}

func reports() map[string]string {
	return map[string]string{"collector.os": "linux", "collector.version": "v1.21.3", "host.arch": "amd64"}
}

// poll sends a GetConfig, which says no more than the hash and the attributes but for more.
func (a *agent) poll(hash string, more ...func(*collectorv1.GetConfigRequest)) (*collectorv1.GetConfigResponse, error) {
	r := &collectorv1.GetConfigRequest{Id: a.id, Hash: hash, LocalAttributes: reports()}
	for _, m := range more {
		m(r)
	}
	res, err := a.client().GetConfig(a.s.Context(), connect.NewRequest(r))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// served is a poll that is answered.
func (a *agent) served(hash string, more ...func(*collectorv1.GetConfigRequest)) *collectorv1.GetConfigResponse {
	a.s.Helper()
	got, err := a.poll(hash, more...)
	if err != nil {
		a.s.Fatal(err)
	}
	return got
}

func (a *agent) row() fleet.Agent {
	a.s.Helper()
	tenant, _, _ := strings.Cut(a.id, ".")
	got, err := a.s.fleet.Agents(a.s.as(tenant), fleet.AgentQuery{ID: a.id})
	if err != nil || len(got) != 1 {
		a.s.Fatalf("Agents(%s) = %+v, %v", a.id, got, err)
	}
	return got[0]
}

func (a *agent) register(name string) error {
	_, err := a.client().RegisterCollector(a.s.Context(), connect.NewRequest(&collectorv1.RegisterCollectorRequest{Id: a.id, Name: name, LocalAttributes: reports()}))
	return err
}

func (s *site) publish(tenant, name, text string, disabled bool) {
	s.Helper()
	doc := `{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"` + name + `"},"features":{"probe":{"enabled":true,"text":"` + text + `"}}}`
	if _, err := s.fleet.PutPipeline(s.as(tenant), fleet.Pipeline{Document: []byte(doc), Disabled: disabled}, false); err != nil {
		s.Fatal(err)
	}
}

func says(state collectorv1.RemoteConfigStatuses, message string) func(*collectorv1.GetConfigRequest) {
	return func(r *collectorv1.GetConfigRequest) {
		r.RemoteConfigStatus = &collectorv1.RemoteConfigStatus{Status: state, ErrorMessage: message}
	}
}

func runs(files map[string]string) func(*collectorv1.GetConfigRequest) {
	return func(r *collectorv1.GetConfigRequest) {
		r.EffectiveConfig = &collectorv1.EffectiveConfig{ConfigMap: &collectorv1.AgentConfigMap{ConfigMap: map[string]*collectorv1.AgentConfigFile{}}}
		for name, body := range files {
			r.EffectiveConfig.ConfigMap.ConfigMap[name] = &collectorv1.AgentConfigFile{Body: []byte(body), ContentType: "text/plain"}
		}
	}
}

func code(err error) connect.Code {
	if err == nil {
		return 0
	}
	return connect.CodeOf(err)
}

const (
	applied = collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_APPLIED
	failed  = collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_FAILED
)

// Each row of the table in gap-remotecfg section 1.3, "server response": what the server sends for
// it, and what the inventory holds of the state that the agent reports next.
func TestResponseTable(t *testing.T) {
	config := func(a *agent) fleet.ConfigStatus { return a.row().Config }
	for _, c := range []struct {
		name string
		run  func(*testing.T, *site, *agent)
	}{
		{"not modified", func(t *testing.T, _ *site, a *agent) {
			first := a.served("")
			if got := a.served(first.Hash); !got.NotModified || got.Hash != first.Hash || got.Content != "" {
				t.Errorf("a poll with the hash that was served = %v; want not_modified with that hash and no content", got)
			}
			a.served(first.Hash, says(applied, ""))
			if got := config(a); got != (fleet.ConfigStatus{State: fleet.ConfigApplied}) {
				t.Errorf("the state is %+v", got)
			}
		}},
		{"the content that was received last", func(t *testing.T, _ *site, a *agent) {
			first := a.served("")
			again := a.served("") // an agent that did not keep the hash
			if again.NotModified || again.Content != first.Content || again.Hash != first.Hash || first.Content == "" {
				t.Errorf("a poll with no hash = %v; want the whole configuration again, %v", again, first)
			}
			if got := config(a); got != (fleet.ConfigStatus{}) {
				t.Errorf("the state is %+v, and the agent said none", got)
			}
		}},
		{"the content that is loaded", func(t *testing.T, s *site, a *agent) {
			s.publish("acme", "one", "a", false)
			first := a.served("")
			s.publish("acme", "two", "b", false)
			second := a.served(first.Hash)
			s.publish("acme", "two", "b", true)
			back := a.served(second.Hash)
			if second.NotModified || second.Content == first.Content || back.Content != first.Content || back.Hash != first.Hash {
				t.Errorf("a revision and the one before it again serve %v and %v behind %v", second, back, first)
			}
			a.served(back.Hash, says(applied, ""))
			if got := config(a).State; got != fleet.ConfigApplied {
				t.Errorf("the state is %s", got)
			}
		}},
		{"no content", func(t *testing.T, s *site, a *agent) {
			s.agents.Templates() // nothing composes, and the agent was served nothing yet
			if got := a.served(""); got.NotModified || got.Content != "" || got.Hash != "" {
				t.Errorf("a poll with nothing to serve = %v; want an answer with no content", got)
			}
			a.served("", says(applied, ""))
			if got := config(a).State; got != fleet.ConfigApplied {
				t.Errorf("the state is %s", got)
			}
		}},
		{"new content that loads", func(t *testing.T, s *site, a *agent) {
			first := a.served("")
			if sum := sha256.Sum256([]byte(first.Content)); first.Hash != hex.EncodeToString(sum[:]) || first.NotModified {
				t.Errorf("the hash %s is not that of the content", first.Hash)
			}
			a.served(first.Hash, says(applied, ""), runs(map[string]string{"": first.Content})) // the second call right behind the change
			if got := config(a).State; got != fleet.ConfigApplied {
				t.Errorf("the state is %s", got)
			}
			if got, err := s.fleet.EffectiveConfigs(s.as("acme"), a.id, 5); err != nil || len(got) != 1 || string(got[0].Body) != first.Content {
				t.Errorf("the configurations that the agent loaded are %v, %v", got, err)
			}
		}},
		{"new content that does not load", func(t *testing.T, s *site, a *agent) {
			first := a.served("")
			a.served(first.Hash, says(applied, ""), runs(map[string]string{"": first.Content}))
			s.publish("acme", "one", "broken", false)
			second := a.served(first.Hash)
			got := a.served(second.Hash, says(failed, "3:1: unknown block"), runs(map[string]string{"": first.Content}))
			if !got.NotModified {
				t.Errorf("an agent that could not load what it got is answered %v; want not_modified, or it tries at each poll", got)
			}
			if got := config(a); got != (fleet.ConfigStatus{State: fleet.ConfigFailed, Error: "3:1: unknown block"}) {
				t.Errorf("the state is %+v", got)
			}
		}},
		{"an error", func(t *testing.T, s *site, a *agent) {
			first := a.served("")
			s.agents.Outage(true)
			if _, err := a.poll(first.Hash); code(err) != connect.CodeUnavailable {
				t.Errorf("a poll in an outage of the database = %v; want unavailable, on which the agent runs on", err)
			}
			s.agents.Outage(false)
			a.served(first.Hash, says(failed, "unavailable"))
			if got := config(a); got.State != fleet.ConfigFailed || got.Error != "unavailable" {
				t.Errorf("the state is %+v", got)
			}
		}},
		{"a registration at the start", func(t *testing.T, s *site, a *agent) {
			if err := a.register("web-1.example.com"); err != nil {
				t.Fatal(err)
			}
			if got := a.row(); got.Name != "web-1.example.com" || got.Version != "v1.21.3" || got.Inactive {
				t.Errorf("the inventory holds %+v", got)
			}
		}},
		{"a registration behind a reload", func(t *testing.T, s *site, a *agent) {
			for _, name := range []string{"web-1", "web-1", "web-2"} {
				if err := a.register(name); err != nil {
					t.Fatal(err)
				}
				if got := a.row(); got.Name != name {
					t.Errorf("the name is %s, want %s", got.Name, name)
				}
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSite(t)
			c.run(t, s, s.enrol("acme", "web-1"))
		})
	}
}

// An agent whose registration fails polls no more until somebody restarts it. So every agent with
// a token of the scope fleet is registered: in an outage of the database, where it is in the
// inventory afterwards, and when the fleet has no such agent, or no more.
func TestEveryAgentWithATokenIsRegistered(t *testing.T) {
	s := newSite(t)
	a, gone := s.enrol("acme", "web-1"), s.enrol("acme", "web-2")
	s.agents.Advance(time.Hour)
	s.agents.Outage(true)
	if err := a.register("renamed"); err != nil {
		t.Errorf("a registration in an outage = %v", err)
	}
	s.agents.Outage(false)
	if got := a.row(); got.Name != "renamed" || got.Inactive {
		t.Errorf("behind the outage the inventory holds %+v", got)
	}
	if err := s.fleet.Revoke(s.as("acme"), gone.id); err != nil {
		t.Fatal(err)
	}
	if err := gone.register("web-2"); err != nil {
		t.Errorf("a registration of a revoked agent = %v", err)
	}
	if _, err := gone.poll(""); code(err) != connect.CodePermissionDenied {
		t.Errorf("a poll of a revoked agent = %v; want permission_denied", err)
	}
	stray := s.enrol("acme", "web-3")
	stray.id = tokens.NewClientID("acme")
	stray.secret = s.issue("acme", stray.id)
	if err := stray.register("web-3"); err != nil {
		t.Errorf("a registration of an agent that has no row = %v", err)
	}
	if _, err := stray.poll(""); code(err) != connect.CodeNotFound {
		t.Errorf("a poll of an agent that has no row = %v; want not_found", err)
	}
}

// What a poll does not say stays as it was (gap-remotecfg section 1.4, obligation 6), and the
// attributes that count are the local ones, never those of the field that has left (7).
func TestWhatAPollLeavesOutStays(t *testing.T) {
	s := newSite(t)
	a := s.enrol("acme", "web-1")
	first := a.served("", says(failed, "why"), runs(map[string]string{"": "logging { }"}))
	s.agents.Advance(time.Hour)
	if got := a.row(); !got.Inactive {
		t.Errorf("an agent that is silent for an hour is %+v", got)
	}
	a.served(first.Hash, func(r *collectorv1.GetConfigRequest) { r.Attributes = map[string]string{"collector.version": "v0.0.1"} })
	got := a.row()
	if got.Inactive || got.Config.State != fleet.ConfigFailed || got.Config.Error != "why" || got.Version != "v1.21.3" {
		t.Errorf("a poll that says nothing leaves %+v", got)
	}
	a.served(first.Hash, says(99, ""))
	if got := a.row().Config.State; got != fleet.ConfigFailed {
		t.Errorf("a state that no version of the protocol has leaves %s", got)
	}
	a.served(first.Hash, runs(map[string]string{"b": "two", "a": "one "}))
	a.served(first.Hash, runs(nil)) // a map of no file is no configuration
	loaded, err := s.fleet.EffectiveConfigs(s.as("acme"), a.id, 5)
	if err != nil || len(loaded) != 2 || string(loaded[0].Body) != "one two" || string(loaded[1].Body) != "logging { }" {
		t.Errorf("the configurations that the agent loaded are %q, %v", loaded, err)
	}
	if _, err := a.client().UnregisterCollector(t.Context(), connect.NewRequest(&collectorv1.UnregisterCollectorRequest{Id: a.id})); err != nil {
		t.Errorf("UnregisterCollector = %v", err)
	}
	if got := a.row(); got.ID != a.id {
		t.Errorf("an agent that stops is %+v; want it in the inventory", got)
	}
}

// The handle is made for the tenant of the token, and only once the request names the agent of the
// token: another agent of the tenant, one of another tenant, none, and one that nobody has are
// refused before a handle is there and before the fleet is asked.
func TestIdOtherThanSubIsRefusedBeforeAMint(t *testing.T) {
	s := newSite(t)
	a, b, c := s.enrol("acme", "web-1"), s.enrol("acme", "web-2"), s.enrol("globex", "web-1")
	asked := len(s.agents.TenantCalls())
	for name, id := range map[string]string{"another agent": b.id, "an agent of another tenant": c.id, "no agent": "", "an unknown one": tokens.NewClientID("acme"), "a prefix": a.id[:len(a.id)-1]} {
		_, polled := a.client().GetConfig(t.Context(), connect.NewRequest(&collectorv1.GetConfigRequest{Id: id, LocalAttributes: reports()}))
		_, registered := a.client().RegisterCollector(t.Context(), connect.NewRequest(&collectorv1.RegisterCollectorRequest{Id: id, Name: "mine"}))
		_, stopped := a.client().UnregisterCollector(t.Context(), connect.NewRequest(&collectorv1.UnregisterCollectorRequest{Id: id}))
		for call, err := range map[string]error{"GetConfig": polled, "RegisterCollector": registered, "UnregisterCollector": stopped} {
			if code(err) != connect.CodePermissionDenied || strings.Contains(err.Error(), a.id) {
				t.Errorf("%s of %s = %v; want permission_denied", call, name, err)
			}
		}
	}
	if got := s.handles(); len(got) != 0 {
		t.Errorf("handles were made for %q", got)
	}
	if got := s.agents.TenantCalls()[asked:]; len(got) != 0 {
		t.Errorf("the fleet was asked %+v", got)
	}
	a.served("")
	c.served("")
	if got := s.handles(); !slices.Equal(got, []string{"acme", "globex"}) {
		t.Errorf("handles were made for %q; want one for the tenant of each token", got)
	}
	for i, call := range s.agents.TenantCalls()[asked:] {
		if want := []string{"acme", "globex"}[i]; call.Tenant != want || call.Method != "Serve" {
			t.Errorf("the call %d of the fleet is %+v; want Serve under %s", i, call, want)
		}
	}
}

// unread fails the test when somebody reads the body.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) { u.t.Error("the body is read"); return 0, io.EOF }

// Who has no token of the scope fleet is refused before a byte of the body is read, and before a
// handle is there. Neither the answer nor the log holds the token.
func TestWithoutATokenNothingIsRead(t *testing.T) {
	s := newSite(t)
	a := s.enrol("acme", "web-1")
	old := a.token("fleet")
	_, service, err := s.tokens.MintService(s.as("acme"), tokens.ServiceSpec{Name: "reads", Scopes: []string{"metrics:read"}})
	if err != nil {
		t.Fatal(err)
	}
	forged := old[:strings.LastIndex(old, ".")+1] + strings.Repeat("A", 86)
	for name, c := range map[string]struct {
		header []string
		code   int
	}{
		"no header":            {nil, 401},
		"an empty token":       {[]string{"Bearer "}, 401},
		"another scheme":       {[]string{"Basic " + old}, 401},
		"no token":             {[]string{"Bearer anything"}, 401},
		"a wrong signature":    {[]string{"Bearer " + forged}, 401},
		"a scope of the data":  {[]string{"Bearer " + a.token("metrics:write")}, 403},
		"the token of a query": {[]string{"Bearer " + service}, 403},
	} {
		for _, call := range []string{"GetConfig", "RegisterCollector", "UnregisterCollector"} {
			r, err := http.NewRequestWithContext(t.Context(), "POST", "http://edge/fleet/collector.v1.CollectorService/"+call, unread{t})
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Content-Type", "application/proto")
			if c.header != nil {
				r.Header["Authorization"] = c.header
			}
			res := s.http.Do(httpdef.Edge, r)
			b, _ := io.ReadAll(res.Body)
			if res.StatusCode != c.code || c.code == 401 != (res.Header.Get("WWW-Authenticate") != "") {
				t.Errorf("%s with %s = %d %s %v; want %d", call, name, res.StatusCode, b, res.Header, c.code)
			}
			for _, h := range c.header {
				if _, token, _ := strings.Cut(h, " "); token != "" && strings.Contains(string(b), token) {
					t.Errorf("%s with %s: the answer holds the token", call, name)
				}
			}
		}
	}
	if got := s.handles(); len(got) != 0 {
		t.Errorf("handles were made for %q", got)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, token := range []string{old, forged, service} {
		if strings.Contains(s.logged.String(), token) {
			t.Error("the log holds a token")
		}
	}
}

// broken is a token service that cannot tell.
type broken struct{ tokens.Tokens }

func (broken) Verify(context.Context, string, string) (tokens.Claims, error) {
	return tokens.Claims{}, errors.New("db-7.internal does not answer")
}

// typed is a token service whose tokens are of another type.
type typed struct {
	tokens.Tokens
	as string
}

func (y typed) Verify(ctx context.Context, raw, audience string) (tokens.Claims, error) {
	c, err := y.Tokens.Verify(ctx, raw, audience)
	c.Type = y.as
	return c, err
}

// No service and no administrator is an agent, whatever the scopes of its token are.
func TestOnlyAnAgentIsAnAgent(t *testing.T) {
	for _, as := range []string{tokens.ServiceType, tokens.AdminType} {
		s := newSite(t, func(real tokens.Tokens) tokens.Tokens { return typed{real, as} })
		if _, err := s.enrol("acme", "web-1").poll(""); code(err) != connect.CodePermissionDenied || len(s.handles()) != 0 {
			t.Errorf("a token of the type %s = %v; want permission_denied and no handle", as, err)
		}
	}
}

// An agent keeps its configuration on any error, but it writes the text into its log and reports
// it back, so an error says what the agent may know and the log of the kernel the reason.
func TestAnErrorKeepsItsReason(t *testing.T) {
	s := newSite(t, func(real tokens.Tokens) tokens.Tokens { return broken{real} })
	a := s.enrol("acme", "web-1")
	if _, err := a.poll(""); code(err) != connect.CodeUnavailable || strings.Contains(err.Error(), "db-7") {
		t.Errorf("a token that cannot be checked now = %v; want unavailable with no reason", err)
	}
	if s.mu.Lock(); !strings.Contains(s.logged.String(), "db-7") {
		t.Errorf("the log has no reason:\n%s", s.logged.String())
	}
	s.mu.Unlock()

	s = newSite(t)
	a = s.enrol("acme", "web-1")
	s.agents.Outage(true)
	if _, err := a.poll(""); code(err) != connect.CodeUnavailable || strings.Contains(err.Error(), fleetfake.ErrDown.Error()) {
		t.Errorf("a poll in an outage = %v; want unavailable with no reason", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.Contains(s.logged.String(), fleetfake.ErrDown.Error()) {
		t.Errorf("the log has no reason:\n%s", s.logged.String())
	}
}

// A request holds 8 MiB at most, as it goes over the wire and once it is decompressed, and what is
// larger is resource_exhausted (gap-remotecfg section 1.4, obligation 8).
func TestARequestIsBounded(t *testing.T) {
	s := newSite(t)
	a := s.enrol("acme", "web-1")
	body := func(n int) func(*collectorv1.GetConfigRequest) {
		return runs(map[string]string{"": strings.Repeat("x", n)})
	}
	for _, opts := range [][]connect.ClientOption{nil, {connect.WithSendGzip()}} {
		a.opts = opts
		if _, err := a.poll("", body(8<<20-4096)); err != nil {
			t.Errorf("a request below the bound = %v", err)
		}
		if _, err := a.poll("", body(8<<20)); code(err) != connect.CodeResourceExhausted {
			t.Errorf("a request over the bound = %v; want resource_exhausted", err)
		}
	}
	loaded, err := s.fleet.EffectiveConfigs(s.as("acme"), a.id, 5)
	if err != nil || len(loaded) != 1 || len(loaded[0].Body) != 8<<20-4096 {
		t.Errorf("the fleet holds %d configurations, %v; want the one below the bound", len(loaded), err)
	}
}

// The three calls take the protocol of the agent, binary and as JSON, compressed or not (obligation
// 1), at the path under /fleet that every agent has in its configuration (04 assumption A5), and
// nothing else answers there. While the row is away the path is 503.
func TestTheThreeCallsAreRoutesOfTheEdge(t *testing.T) {
	s := newSite(t)
	want := []string{"http:edge POST /fleet/collector.v1.CollectorService/GetConfig", "http:edge POST /fleet/collector.v1.CollectorService/RegisterCollector",
		"http:edge POST /fleet/collector.v1.CollectorService/UnregisterCollector"}
	if got := s.http.Inventory(); !slices.Equal(got, want) {
		t.Errorf("the routes are %q, want %q", got, want)
	}
	a := s.enrol("acme", "web-1")
	first := a.served("")
	for name, opts := range map[string][]connect.ClientOption{"JSON": {connect.WithProtoJSON()}, "gzip": {connect.WithSendGzip()}, "gRPC-Web": {connect.WithGRPCWeb()}} {
		a.opts = opts
		if got := a.served(""); got.Content != first.Content || got.Hash != first.Hash {
			t.Errorf("%s is served %v", name, got)
		}
		if err := a.register("by " + name); err != nil || a.row().Name != "by "+name {
			t.Errorf("a registration by %s = %v and leaves %q", name, err, a.row().Name)
		}
	}
	ask := func(method, path string) int {
		r, err := http.NewRequestWithContext(t.Context(), method, "http://edge"+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+a.token("fleet"))
		return s.http.Do(httpdef.Edge, r).StatusCode
	}
	for _, c := range []struct {
		method, path string
		code         int
	}{
		{"POST", "/fleet/collector.v1.CollectorService/ListCollectors", 404}, {"POST", "/collector.v1.CollectorService/GetConfig", 404},
		{"GET", "/fleet/collector.v1.CollectorService/GetConfig", 404}, {"POST", "/fleet/collector.v1.CollectorService/GetConfig", 403},
	} {
		if got := ask(c.method, c.path); got != c.code {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, got, c.code)
		}
	}
	if err := s.row.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = s.row.Await(t.Context())
	if got := s.http.Inventory(); len(got) != 0 {
		t.Errorf("the routes %q outlive the row", got)
	}
}
