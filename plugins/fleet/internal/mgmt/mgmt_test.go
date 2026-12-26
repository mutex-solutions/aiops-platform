// SPDX-License-Identifier: Apache-2.0

package mgmt_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mutex-solutions/aiops-platform/plugins/fleet/internal/mgmt"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleetfake "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	fleetv1 "github.com/mutex-solutions/aiops-platform/sdk/remote/api/fleet/v1"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is the API with fakes around it. A request names its tenant and the role of its caller in
// the header Authorization, which stands for what http-server finds out.
type site struct {
	*testing.T
	root   *kernel.Root
	http   *httpfake.Fake
	auth   *tokensfake.Fake
	fakes  *fleetfake.Fake
	fleet  fleet.Fleet
	tokens tokens.Tokens
	log    *logs
}

type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (l *logs) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, log: &logs{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) {
		c.LogHandler = slog.NewTextHandler(s.log, &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	var p [3]kernel.Plugin
	s.http, p[0] = httpfake.New()
	s.auth, p[1] = tokensfake.New()
	s.fakes, p[2] = fleetfake.New()
	kerneltest.Mount(s.root, append(p[:], kernel.Define(kernel.Plugin{ID: "test/fleet",
		Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(tokens.Key), kernel.Need(fleet.Key), kernel.Need(kernel.LoggerKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.fleet, s.tokens = fleet.Key.Of(c), tokens.Key.Of(c)
			return mgmt.Serve(c, s.fleet)
		}}))...)
	s.http.Identify(func(r *nethttp.Request) (context.Context, bool) {
		tenant, role, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		return identities.With(tenantsfake.As(r.Context(), tenant), identitiesfake.Caller(tenant, role, true)), ok
	})
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		who, _ := identities.FromContext(ctx)
		_, role, _ := strings.Cut(who.Subject(), "#")
		return tenants.Role(role).Allows(p)
	})
	return s
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// Do is connect.HTTPClient over the fake of http.
func (s *site) Do(r *nethttp.Request) (*nethttp.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	to := httptest.NewRequestWithContext(r.Context(), r.Method, r.URL.Path, bytes.NewReader(body))
	to.Header = r.Header
	return s.http.Do(httpdef.Public, to), nil
}

// call makes a call as the client of the protocol does, in the binary form or in JSON.
func call[In, Out any](s *site, who, method string, in *In, options ...connect.ClientOption) (*connect.Response[Out], error) {
	s.Helper()
	r := connect.NewRequest(in)
	r.Header().Set("Authorization", who)
	return connect.NewClient[In, Out](s, "http://site.example"+method, options...).CallUnary(s.Context(), r)
}

// ok is call for one that has to work.
func ok[In, Out any](s *site, who, method string, in *In, options ...connect.ClientOption) *Out {
	s.Helper()
	out, err := call[In, Out](s, who, method, in, options...)
	if err != nil {
		s.Fatalf("%s: %v", method, err)
	}
	if got := out.Header().Get("Cache-Control"); got != "no-store" {
		s.Errorf("%s: Cache-Control %q", method, got)
	}
	return out.Msg
}

const (
	admin  = "acme tenant-admin"
	viewer = "acme viewer"
)

func (s *site) host(tenant, name string) string {
	s.Helper()
	got, err := s.fleet.Enrol(s.as(tenant), fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: "m-" + name, OS: "linux", Attributes: map[string]string{"env": "prod"}})
	if err != nil {
		s.Fatal(err)
	}
	return got.AgentID
}

// secret gives the agent a line of secrets, and returns the secret.
func (s *site) secret(tenant, id string) string {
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

// Every method of the service is a route with a permission: who has no credential gets 401, whose
// role lacks the permission 403, and nothing else is served.
func TestEachMethodHasItsPermission(t *testing.T) {
	s := newSite(t)
	reads := []string{"ListAgents", "GetAgent", "ListPipelines", "ListRevisions"}
	var routes []string
	methods := fleetv1.File_sdk_remote_api_fleet_v1_fleet_proto.Services().ByName("FleetService").Methods()
	for i := range methods.Len() {
		name := string(methods.Get(i).Name())
		route := "/aiops.fleet.v1.FleetService/" + name
		routes = append(routes, "http:public POST "+route)
		status := func(who string) int {
			r := httptest.NewRequest("POST", route, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			if who != "" {
				r.Header.Set("Authorization", "acme "+who)
			}
			return s.http.Do(httpdef.Public, r).StatusCode
		}
		if got := status(""); got != 401 {
			t.Errorf("%s for nobody: %d", name, got)
		}
		for role, may := range map[string]bool{"tenant-admin": true, "viewer": slices.Contains(reads, name), "operator": slices.Contains(reads, name), "approver": slices.Contains(reads, name), "harness": false, "platform-admin": false} {
			if got := status(role); (got != 403) != may || got == 401 {
				t.Errorf("%s for a %s: %d, and it may: %v", name, role, got, may)
			}
		}
	}
	slices.Sort(routes)
	if got := s.http.Inventory(); !slices.Equal(got, routes) {
		t.Errorf("the routes are %q, want %q", got, routes)
	}
}

func TestTheAgentsOfATenant(t *testing.T) {
	s := newSite(t)
	var ids []string
	for i := range 5 {
		ids = append(ids, s.host("acme", fmt.Sprint("web-", i)))
	}
	slices.Sort(ids)
	theirs := s.host("globex", "db-1")
	if _, err := s.fleet.Serve(s.as("acme"), fleet.ServeRequest{AgentID: ids[0], LocalAttributes: map[string]string{"collector.os": "linux", "collector.version": "v1.21.3"},
		Status: &fleet.ConfigStatus{State: fleet.ConfigFailed, Error: "line 3"}}); err != nil {
		t.Fatal(err)
	}
	var got []*fleetv1.Agent
	for token, pages := "", 0; ; pages++ {
		page := ok[fleetv1.ListAgentsRequest, fleetv1.ListAgentsReply](s, viewer, fleetv1.FleetService_ListAgents_FullMethodName, &fleetv1.ListAgentsRequest{PageSize: 2, PageToken: token})
		if len(page.GetAgents()) > 2 || pages > 3 {
			t.Fatalf("page %d has %d agents", pages, len(page.GetAgents()))
		}
		got = append(got, page.GetAgents()...)
		if token = page.GetNextPageToken(); token == "" {
			break
		}
	}
	if len(got) != 5 {
		t.Fatalf("%d agents over all pages, want 5", len(got))
	}
	for i, a := range got {
		if a.GetId() != ids[i] {
			t.Errorf("agent %d is %s, want %s", i, a.GetId(), ids[i])
		}
	}
	one := ok[fleetv1.GetAgentRequest, fleetv1.GetAgentReply](s, viewer, fleetv1.FleetService_GetAgent_FullMethodName, &fleetv1.GetAgentRequest{Id: ids[0]}, connect.WithProtoJSON())
	a := one.GetAgent()
	if a.GetEntity() != "host:agent/"+ids[0] || a.GetKind() != "host" || a.GetConfigState() != "FAILED" || a.GetConfigError() != "line 3" || a.GetInactive() || a.GetLastSeen() == "" ||
		a.GetRemoteAttributes()["env"] != "prod" || a.GetLocalAttributes()["collector.os"] != "linux" || a.GetFacts().GetMachineId() == "" || len(one.GetLines()) != 0 {
		t.Errorf("the agent is %v", one)
	}
	if a := got[1]; a.GetLastSeen() != "" || !a.GetInactive() {
		t.Errorf("one that was never heard is %v", a)
	}
	for _, id := range []string{theirs, "acme.nobody", ""} {
		if _, err := call[fleetv1.GetAgentRequest, fleetv1.GetAgentReply](s, viewer, fleetv1.FleetService_GetAgent_FullMethodName, &fleetv1.GetAgentRequest{Id: id}); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("GetAgent(%q) = %v, want not_found", id, err)
		}
		if _, err := call[fleetv1.RevokeAgentRequest, fleetv1.RevokeAgentReply](s, admin, fleetv1.FleetService_RevokeAgent_FullMethodName, &fleetv1.RevokeAgentRequest{Id: id}); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("RevokeAgent(%q) = %v, want not_found", id, err)
		}
	}
	if left, err := s.fleet.Agents(s.as("globex"), fleet.AgentQuery{ID: theirs}); err != nil || left[0].Revoked {
		t.Errorf("the agent of the other tenant is %+v, %v", left, err)
	}
}

// A revocation ends the agent and every secret of it, a line ends alone, and so does the older
// secret of one (ADR-001 decision 5).
func TestARevocationEndsTheSecrets(t *testing.T) {
	s := newSite(t)
	id := s.host("acme", "web-1")
	first, second := s.secret("acme", id), s.secret("acme", id)
	newer, err := s.tokens.Reissue(t.Context(), id, second, 0)
	if err != nil {
		t.Fatal(err)
	}
	valid := func(what string, want ...string) {
		t.Helper()
		for name, secret := range map[string]string{"first": first, "second": second, "newer": newer} {
			if err := s.tokens.CheckClient(t.Context(), id, secret); (err == nil) != slices.Contains(want, name) {
				t.Errorf("%s: the %s secret: %v", what, name, err)
			}
		}
	}
	revoke := func(r *fleetv1.RevokeAgentRequest) error {
		_, err := call[fleetv1.RevokeAgentRequest, fleetv1.RevokeAgentReply](s, admin, fleetv1.FleetService_RevokeAgent_FullMethodName, r)
		return err
	}
	lines := ok[fleetv1.GetAgentRequest, fleetv1.GetAgentReply](s, viewer, fleetv1.FleetService_GetAgent_FullMethodName, &fleetv1.GetAgentRequest{Id: id}).GetLines()
	if len(lines) != 2 || lines[0].GetNumber() != 1 || lines[0].GetRotating() || !lines[1].GetRotating() || lines[1].GetNewerIssuedAt() == "" || lines[0].GetIssuedAt() == "" {
		t.Fatalf("the lines are %v", lines)
	}
	valid("before", "first", "second", "newer")
	if err := revoke(&fleetv1.RevokeAgentRequest{Id: id, Older: true}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("the older secret of no line: %v", err)
	}
	if err := revoke(&fleetv1.RevokeAgentRequest{Id: id, Line: 3}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a line that is not there: %v", err)
	}
	if err := revoke(&fleetv1.RevokeAgentRequest{Id: id, Line: 2, Older: true}); err != nil {
		t.Fatal(err)
	}
	valid("the older one of line 2 ended", "first", "newer")
	if err := revoke(&fleetv1.RevokeAgentRequest{Id: id, Line: 1}); err != nil {
		t.Fatal(err)
	}
	valid("line 1 ended", "newer")
	if got, err := s.fleet.Agents(s.as("acme"), fleet.AgentQuery{ID: id}); err != nil || got[0].Revoked {
		t.Errorf("the agent is %+v, %v", got, err)
	}
	for range 2 { // again it is nothing
		if err := revoke(&fleetv1.RevokeAgentRequest{Id: id}); err != nil {
			t.Fatal(err)
		}
	}
	valid("the agent is revoked")
	if got, err := s.fleet.Agents(s.as("acme"), fleet.AgentQuery{ID: id}); err != nil || !got[0].Revoked {
		t.Errorf("the agent is %+v, %v", got, err)
	}
}

func TestAPipelineIsPublishedAndListed(t *testing.T) {
	s := newSite(t)
	const document = `{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"base","matchers":[],"priority":1},"features":{"probe":{"enabled":true}}}`
	put := func(r *fleetv1.PutPipelineRequest) (*fleetv1.Pipeline, error) {
		got, err := call[fleetv1.PutPipelineRequest, fleetv1.PutPipelineReply](s, admin, fleetv1.FleetService_PutPipeline_FullMethodName, r)
		if err != nil {
			return nil, err
		}
		return got.Msg.GetPipeline(), nil
	}
	list := func() []*fleetv1.Pipeline {
		return ok[fleetv1.ListPipelinesRequest, fleetv1.ListPipelinesReply](s, viewer, fleetv1.FleetService_ListPipelines_FullMethodName, &fleetv1.ListPipelinesRequest{}).GetPipelines()
	}
	if p, err := put(&fleetv1.PutPipelineRequest{Document: document, ValidateOnly: true}); err != nil || p.GetName() != "base" || p.GetRevision() != 1 || len(list()) != 0 {
		t.Fatalf("a check alone: %v, %v; %d are published", p, err, len(list()))
	}
	if p, err := put(&fleetv1.PutPipelineRequest{Document: document}); err != nil || p.GetRevision() != 1 {
		t.Fatalf("published: %v, %v", p, err)
	}
	if p, err := put(&fleetv1.PutPipelineRequest{Document: document, Disabled: true}); err != nil || p.GetRevision() != 2 || !p.GetDisabled() {
		t.Fatalf("switched off: %v, %v", p, err)
	}
	all := list()
	if len(all) != 1 || all[0].GetRevision() != 2 || !all[0].GetDisabled() || !json.Valid([]byte(all[0].GetDocument())) || all[0].GetPublishedAt() == "" {
		t.Errorf("the pipelines are %v", all)
	}
	restore := func(n int32) (*fleetv1.Pipeline, error) {
		got, err := call[fleetv1.RestoreRevisionRequest, fleetv1.RestoreRevisionReply](s, admin, fleetv1.FleetService_RestoreRevision_FullMethodName, &fleetv1.RestoreRevisionRequest{Name: "base", Revision: n})
		if err != nil {
			return nil, err
		}
		return got.Msg.GetPipeline(), nil
	}
	if p, err := restore(1); err != nil || p.GetRevision() != 3 || p.GetDisabled() || p.GetOperation() != "restore" {
		t.Errorf("the restore of revision 1: %v, %v", p, err)
	}
	if _, err := restore(9); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("the restore of a revision that is not there: %v", err)
	}
	history := func(r *fleetv1.ListRevisionsRequest) (out []int32) {
		for _, p := range ok[fleetv1.ListRevisionsRequest, fleetv1.ListRevisionsReply](s, viewer, fleetv1.FleetService_ListRevisions_FullMethodName, r).GetRevisions() {
			out = append(out, p.GetRevision())
		}
		return out
	}
	if all, page := history(&fleetv1.ListRevisionsRequest{Name: "base"}), history(&fleetv1.ListRevisionsRequest{Name: "base", Before: 3, PageSize: 1}); !slices.Equal(all, []int32{3, 2, 1}) || !slices.Equal(page, []int32{2}) {
		t.Errorf("the revisions are %v, and one before the third %v", all, page)
	}
	for text, code := range map[string]connect.Code{
		`{}`: connect.CodeInvalidArgument, `no JSON`: connect.CodeInvalidArgument,
		strings.Replace(document, `"enabled":true`, `"enabled":true,"text":"fail"`, 1): connect.CodeFailedPrecondition,
	} {
		if _, err := put(&fleetv1.PutPipelineRequest{Document: text}); connect.CodeOf(err) != code {
			t.Errorf("%s: %v, want %v", text, err, code)
		}
	}
	if _, err := put(&fleetv1.PutPipelineRequest{Document: strings.Repeat("a", 1<<20)}); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("a document of a megabyte: %v", err)
	}
}

// A token is in the answer to the call that makes it and in nothing that the kernel says of it.
func TestATokenIsInOneAnswerAlone(t *testing.T) {
	s := newSite(t)
	s.auth.Ready(tokens.Edge)
	made := ok[fleetv1.CreateBootstrapTokenRequest, fleetv1.CreateBootstrapTokenReply](s, admin, fleetv1.FleetService_CreateBootstrapToken_FullMethodName,
		&fleetv1.CreateBootstrapTokenRequest{TtlSeconds: 3600, MaxUses: 2, Cidr: "192.0.2.0/24", Attributes: map[string]string{"env": "prod"}})
	grant, err := s.tokens.CheckBootstrap(t.Context(), made.GetToken(), netip.MustParseAddr("192.0.2.7"))
	if err != nil || grant.ID != made.GetId() || grant.Tenant != "acme" || grant.Attributes["env"] != "prod" {
		t.Fatalf("the token gives %+v, %v", grant, err)
	}
	if _, err := s.tokens.CheckBootstrap(t.Context(), made.GetToken(), netip.MustParseAddr("198.51.100.7")); !errors.Is(err, tokens.ErrAddress) {
		t.Errorf("from another address: %v", err)
	}
	service := ok[fleetv1.CreateServiceTokenRequest, fleetv1.CreateServiceTokenReply](s, admin, fleetv1.FleetService_CreateServiceToken_FullMethodName,
		&fleetv1.CreateServiceTokenRequest{Name: "dashboards", Scopes: []string{"metrics:read"}, LifeSeconds: 7200})
	claims, err := s.tokens.Verify(t.Context(), service.GetToken(), tokens.Audience)
	if err != nil || claims.Subject != "dashboards" || claims.Tenant != "acme" || !slices.Equal(claims.Scopes, []string{"metrics:read"}) || claims.ID != service.GetId() || claims.Expires.Format(time.RFC3339) != service.GetExpiresAt() {
		t.Fatalf("the token says %+v, %v", claims, err)
	}
	theirs := "globex tenant-admin"
	if _, err := call[fleetv1.RevokeBootstrapTokenRequest, fleetv1.RevokeBootstrapTokenReply](s, theirs, fleetv1.FleetService_RevokeBootstrapToken_FullMethodName, &fleetv1.RevokeBootstrapTokenRequest{Id: made.GetId()}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("another tenant ended it: %v", err)
	}
	if _, err := call[fleetv1.RevokeServiceTokenRequest, fleetv1.RevokeServiceTokenReply](s, theirs, fleetv1.FleetService_RevokeServiceToken_FullMethodName, &fleetv1.RevokeServiceTokenRequest{Id: service.GetId()}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("another tenant ended it: %v", err)
	}
	ok[fleetv1.RevokeBootstrapTokenRequest, fleetv1.RevokeBootstrapTokenReply](s, admin, fleetv1.FleetService_RevokeBootstrapToken_FullMethodName, &fleetv1.RevokeBootstrapTokenRequest{Id: made.GetId()})
	ok[fleetv1.RevokeServiceTokenRequest, fleetv1.RevokeServiceTokenReply](s, admin, fleetv1.FleetService_RevokeServiceToken_FullMethodName, &fleetv1.RevokeServiceTokenRequest{Id: service.GetId()})
	if _, err := s.tokens.CheckBootstrap(t.Context(), made.GetToken(), netip.MustParseAddr("192.0.2.7")); !errors.Is(err, tokens.ErrRefused) {
		t.Errorf("after its end: %v", err)
	}
	if _, err := s.tokens.Verify(t.Context(), service.GetToken(), tokens.Audience); !errors.Is(err, tokens.ErrRefused) {
		t.Errorf("after its end: %v", err)
	}
	for _, secret := range []string{made.GetToken(), service.GetToken()} {
		if strings.Contains(s.log.String(), secret) {
			t.Error("the log holds a token")
		}
	}
	for name, r := range map[string]*fleetv1.CreateBootstrapTokenRequest{
		"no life":                       {MaxUses: 1},
		"no use":                        {TtlSeconds: 60},
		"a life that no time holds":     {TtlSeconds: 1 << 62, MaxUses: 1},
		"no prefix":                     {TtlSeconds: 60, MaxUses: 1, Cidr: "192.0.2.1"},
		"an attribute of the agent":     {TtlSeconds: 60, MaxUses: 1, Attributes: map[string]string{"host.name": "x"}},
		"an attribute that nobody will": {TtlSeconds: 60, MaxUses: 1, Attributes: map[string]string{"env": strings.Repeat("x", 2000)}},
	} {
		if _, err := call[fleetv1.CreateBootstrapTokenRequest, fleetv1.CreateBootstrapTokenReply](s, admin, fleetv1.FleetService_CreateBootstrapToken_FullMethodName, r); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid_argument", name, err)
		}
	}
	if _, err := call[fleetv1.CreateServiceTokenRequest, fleetv1.CreateServiceTokenReply](s, admin, fleetv1.FleetService_CreateServiceToken_FullMethodName,
		&fleetv1.CreateServiceTokenRequest{Name: "x", Scopes: []string{"admin"}}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("the scope admin: %v", err)
	}
}

// What the caller can do nothing about is in the log and not in the answer.
func TestAFailureIsForTheLog(t *testing.T) {
	s := newSite(t)
	s.fakes.Outage(true)
	_, err := call[fleetv1.ListAgentsRequest, fleetv1.ListAgentsReply](s, viewer, fleetv1.FleetService_ListAgents_FullMethodName, &fleetv1.ListAgentsRequest{})
	if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), "database") {
		t.Errorf("the answer is %v", err)
	}
	if !strings.Contains(s.log.String(), fleetfake.ErrDown.Error()) {
		t.Errorf("the log lacks the reason:\n%s", s.log)
	}
	if _, err := call[fleetv1.CreateServiceTokenRequest, fleetv1.CreateServiceTokenReply](s, admin, fleetv1.FleetService_CreateServiceToken_FullMethodName,
		&fleetv1.CreateServiceTokenRequest{Name: "x", Scopes: []string{"metrics:read"}}); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("with no key that signs: %v", err)
	}
}

type closed struct{}

func (closed) Handle(*kernel.Context, httpdef.Route) error { return httpdef.ErrListener }

// A process with no public listener, that of another role, runs the row and serves no API.
func TestAnotherRoleServesNoAPI(t *testing.T) {
	root := kerneltest.New(t)
	_, p := tokensfake.New()
	_, f := fleetfake.New()
	kerneltest.Mount(root, p, f, kernel.Define(kernel.Plugin{ID: "test/http", Provides: []kernel.AnyKey{httpdef.Key},
		Apply: func(c *kernel.Context, _ any) error { return httpdef.Key.Provide(c, closed{}) }}))
	if err := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/fleet", Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(tokens.Key), kernel.Need(fleet.Key), kernel.Need(kernel.LoggerKey)},
		Apply: func(c *kernel.Context, _ any) error { return mgmt.Serve(c, fleet.Key.Of(c)) }}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
}
