// SPDX-License-Identifier: Apache-2.0

package toolsmcpfacade_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	facade "github.com/mutex-solutions/aiops-platform/plugins/tools-mcp-facade"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const external = "harness-external"

// pillar is the row of a pillar that selects a harness.
func pillar(id, harness string) composition.Row {
	return composition.Row{ID: harnesses.PillarRow(id), Plugin: "core:group", State: kernel.Active, Config: map[string]any{"harness": harness, "kinds": map[string]any{"ask": map[string]any{}}}}
}

// site is the row beside the dispatcher of the fakes, with two tools of the pillar incident and a third of
// another one. A key is "<tenant>/<instance>".
type site struct {
	*testing.T
	root    *kernel.Root
	reg     harnesses.Registry
	reads   tools.Registry
	url     string
	entered chan begun
	commit  func(rows, unmounted []composition.Row)
	dir     *tenantsfake.Fake
	row     *kernel.Fiber
}

// newSite mounts the row beside the dispatcher of the fakes, or beside the one given.
func newSite(t *testing.T, other ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), entered: make(chan begun)}
	world := conformance.Around(t, s.root)
	s.dir = world.Tenants
	_, dispatcher := harnessesfake.NewOnSite()
	if len(other) > 0 {
		dispatcher = other[0]
	}
	routes, httpRow := httpfake.New()
	routes.Identify(func(r *http.Request) (context.Context, bool) {
		tenant, subject, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "/")
		tenant, of, two := strings.Cut(tenant, ":") // "acme:globex" is a caller of globex under the handle of acme
		if !two {
			of = tenant
		}
		issuer, name, ok := strings.Cut(subject, "#")
		return identities.With(tenantsfake.As(r.Context(), tenant), identitiesfake.CallerOf(of, identities.Claim{Issuer: issuer, Subject: name})), ok
	})
	routes.Permit(func(_ context.Context, p tenants.Permission) bool { return p == tenants.ModelsUse })
	kerneltest.Mount(s.root, dispatcher, httpRow)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/tools", Inject: []kernel.Dep{kernel.Need(tools.Key), kernel.Need(harnesses.Key), kernel.Need(llm.Key)}, Apply: func(c *kernel.Context, _ any) error {
		s.reg, s.reads = harnesses.Key.Of(c), tools.Key.Of(c)
		var errs []error
		for _, tenant := range []string{"acme", "globex"} {
			_, err := llm.Key.Of(c).MakeKey(tenantsfake.As(t.Context(), tenant), "one")
			errs = append(errs, err)
		}
		for name, pillar := range map[string]string{"logs": "incident", "metrics": "incident", "costs": "finops"} {
			errs = append(errs, s.reads.Register(c, name, tools.Options{Pillars: []string{pillar}}, tool(name)))
		}
		return errors.Join(errs...)
	}}))
	s.row = s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "tools-mcp-facade"}).Plugin(facade.Plugin, nil)
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.commit = func(rows, unmounted []composition.Row) {
		world.Rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: append(rows, pillar("incident", external), pillar("finops", "")), Unmounted: unmounted})
	}
	s.commit(nil, []composition.Row{{ID: external, Plugin: "aiops/harness-external", Scoped: true}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := routes.Do(httpdef.Internal, r)
		defer func() { _ = got.Body.Close() }()
		for k, v := range got.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(got.StatusCode)
		_, _ = io.Copy(w, got.Body)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL + facade.Path
	return s
}

type tool string

func (n tool) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: string(n), Description: "Reads " + string(n) + ".", Effects: tools.Read, Params: json.RawMessage(`{"type":"object","properties":{"tenant":{"type":"string"}}}`)}, nil
}

func (n tool) Invoke(ctx context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	h, _ := tenants.FromContext(ctx)
	return &tools.InvokeResult{Body: string(n) + " of " + h.Tenant()}, nil
}

// harness registers a harness of the instance one that holds each run until the test lets it go.
func (s *site) harness() {
	s.Helper()
	s.commit([]composition.Row{{ID: external, Plugin: "test/harness", State: kernel.Active}}, nil)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/harness", Inject: []kernel.Dep{kernel.Need(harnesses.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return harnesses.Key.Of(c).Register(c, external, held{s})
	}}))
}

type held struct{ *site }

// begun is a run that waits, and what lets that one go on: with one channel for all, the end of one run could
// let another one go.
type begun struct {
	id string
	on chan struct{}
}

func (held) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "test/held", Version: "1", Kinds: harnesses.Kinds(), Instance: "one", Departures: []harnesses.Departure{harnesses.InstanceKey}}
}

func (h held) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	on := make(chan struct{})
	h.entered <- begun{req.Run.ID, on}
	select {
	case <-on:
	case <-ctx.Done():
		return ctx.Err()
	}
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "because", StoppedBy: harnesses.Done}})
}

// open starts a run of the tenant and returns its id and what waits for its end.
func (s *site) open(tenant string) (run string, end func() *harnesses.Result) {
	s.Helper()
	ended := make(chan *harnesses.Result, 1)
	id := harnesses.NewRunID()
	go func() {
		r, err := s.reg.Dispatch(tenantsfake.As(s.Context(), tenant), &harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "why?", Actor: conformance.Alice, Run: id})
		if err != nil {
			s.Errorf("the run of %s = %v", tenant, err)
		}
		ended <- r
	}()
	var b begun
	select {
	case b = <-s.entered:
	case r := <-ended:
		s.Fatalf("the run of %s ends as %+v", tenant, r)
	}
	return b.id, func() *harnesses.Result { close(b.on); return <-ended }
}

type keyed struct{ key, run string }

func (k keyed) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k.key)
	if k.run != "" {
		r.Header.Set(facade.RunHeader, k.run)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// client is the MCP client of a process with a key, whose requests name the run.
func (s *site) client(key, run string) *mcp.ClientSession {
	s.Helper()
	c, err := mcp.NewClient(&mcp.Implementation{Name: "process", Version: "1"}, nil).Connect(s.Context(),
		&mcp.StreamableClientTransport{Endpoint: s.url, HTTPClient: &http.Client{Transport: keyed{key, run}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		s.Fatalf("the client of %s: %v", key, err)
	}
	s.Cleanup(func() { _ = c.Close() })
	return c
}

func (s *site) list(key, run string) ([]string, error) {
	s.Helper()
	got, err := s.client(key, run).ListTools(s.Context(), nil)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, t := range got.Tools {
		if t.Description == "" || t.InputSchema == nil {
			s.Errorf("the tool %s has the description %q and the schema %v", t.Name, t.Description, t.InputSchema)
		}
		names = append(names, t.Name)
	}
	return names, nil
}

func (s *site) call(key, run, name string, args any) (string, bool, error) {
	s.Helper()
	got, err := s.client(key, run).CallTool(s.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	return got.Content[0].(*mcp.TextContent).Text, got.IsError, nil
}

var key = map[string]string{"acme": "acme/" + llm.KeyIssuer + "#one", "globex": "globex/" + llm.KeyIssuer + "#one"}

// A process that lists at its start has no run. It gets the tools of the pillars that select its harness,
// and only until that is there.
func TestTheListWhileTheHarnessStarts(t *testing.T) {
	s := newSite(t)
	if got, err := s.list(key["acme"], ""); err != nil || !slices.Equal(got, []string{"logs", "metrics"}) {
		t.Fatalf("the list at the start = %v, %v; want the tools of the pillar incident", got, err)
	}
	if got, err := s.list(key["acme"], "run-of-nobody"); err == nil {
		t.Errorf("the list for a run that is none = %v", got)
	}
	if text, _, err := s.call(key["acme"], "", "logs", nil); err == nil {
		t.Errorf("a call at the start = %q", text)
	}
	s.harness()
	if got, err := s.list(key["acme"], ""); err == nil {
		t.Errorf("the list with no run, once the harness is there = %v", got)
	}
}

// While nobody can read whether the row of the harness is on for the tenant, its process gets no list, and
// the error says the call was not answered, not what is behind the platform.
func TestTheListWhileTheDirectoryCannotRead(t *testing.T) {
	s := newSite(t)
	s.dir.Break()
	if _, err := s.list(key["acme"], ""); err == nil || !strings.Contains(err.Error(), "the call was not answered") {
		t.Errorf("the list = %v, want an error that says the call was not answered", err)
	}
}

// noTree is a dispatcher of tools whose listing asks the trees of the tenant and finds none, behind words
// of its own.
type noTree struct{ tools.Registry }

func (noTree) Specs(context.Context, tools.Run) ([]tools.ToolSpec, error) {
	return nil, fmt.Errorf("at 192.0.2.1: %w", tenanttrees.ErrNoTree)
}

// The listing of a process whose tools ask the trees of a tenant that has none: it is told the rows of the
// tenant start, and no word of what is behind the platform.
func TestTheListWhileTheTenantHasNoTree(t *testing.T) {
	s := newSite(t)
	if err := errors.Join(s.row.Dispose(s.Context()), s.root.Settle(s.Context())); err != nil { // the route of the row that left is free
		t.Fatal(err)
	}
	within := s.root.Context().Isolate(tools.Key)
	if err := within.Plugin(kernel.Define(kernel.Plugin{ID: "test/no-tree", Provides: []kernel.AnyKey{tools.Key},
		Apply: func(c *kernel.Context, _ any) error { return tools.Key.Provide(c, tools.Registry(noTree{})) }}), nil).Await(s.Context()); err != nil {
		t.Fatal(err)
	}
	row := within.Intercept(composition.Key, composition.RowInfo{ID: "tools-mcp-facade"}).Plugin(facade.Plugin, nil)
	if err := row.Await(s.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.list(key["acme"], ""); err == nil || !strings.Contains(err.Error(), "the rows of the tenant start: try again") || strings.Contains(err.Error(), "192.0.2.1") {
		t.Errorf("the list = %v, want the rows of the tenant start: try again, and no word of 192.0.2.1", err)
	}
}

// The key and the run have to belong together, and the run has to go on.
func TestTheRunOfTheKeyAndNoOther(t *testing.T) {
	s := newSite(t)
	s.harness()
	acme, endAcme := s.open("acme")
	globex, endGlobex := s.open("globex")
	for _, run := range []string{acme, ""} { // a process that cannot fill the header has one run at a time
		if got, err := s.list(key["acme"], run); err != nil || !slices.Equal(got, []string{"logs", "metrics"}) {
			t.Errorf("the list for the run %q = %v, %v", run, got, err)
		}
		if text, bad, err := s.call(key["acme"], run, "logs", map[string]any{"tenant": "globex"}); err != nil || bad || !strings.Contains(text, "logs of acme") {
			t.Errorf("a call for the run %q with an argument that names a tenant = %q, %v, %v; want it of acme", run, text, bad, err)
		}
	}
	if text, bad, err := s.call(key["globex"], globex, "logs", nil); err != nil || bad || !strings.Contains(text, "logs of globex") {
		t.Errorf("a call of the other tenant = %q, %v, %v", text, bad, err)
	}
	for what, c := range map[string][2]string{"the run of another tenant": {key["acme"], globex}, "another instance": {"acme/" + llm.KeyIssuer + "#two", acme}, "another instance and no name": {"acme/" + llm.KeyIssuer + "#two", ""}, "a guess": {key["acme"], "run-guessed"}} {
		if text, _, err := s.call(c[0], c[1], "logs", nil); err == nil || !strings.Contains(err.Error(), "no run is open for this key") {
			t.Errorf("a call for %s = %q, %v", what, text, err)
		}
	}
	if text, bad, err := s.call(key["acme"], acme, "costs", nil); err != nil || !bad || !strings.Contains(text, "no such tool") {
		t.Errorf("a call of a tool that the run is not offered = %q, %v, %v; want the refusal of the view", text, bad, err)
	}
	if r := endAcme(); r.StoppedBy != harnesses.Done {
		t.Errorf("the run ends as %+v", r)
	}
	if text, _, err := s.call(key["acme"], acme, "logs", nil); err == nil {
		t.Errorf("a call after the run = %q", text)
	}
	endGlobex()
	// The calls are steps of the run, the refused one among them.
	var steps []string
	if _, err := s.reg.Follow(tenantsfake.As(t.Context(), "acme"), acme, 0, func(w *harnesses.Written) error {
		if r := w.ToolResult; r != nil {
			steps = append(steps, fmt.Sprintf("%s %s %s", r.Result, r.Tool, r.Status))
		}
		return nil
	}); err != nil || !slices.Equal(steps, []string{"r1 logs ok", "r2 logs ok", "r3 costs refused"}) {
		t.Errorf("the results of the run are %q, %v", steps, err)
	}
}

// Whoever has no key of an instance gets nothing, and there is nothing but tools.
func TestOnlyToolsForAKeyOfAnInstance(t *testing.T) {
	s := newSite(t)
	s.harness()
	run, end := s.open("acme")
	post := func(bearer, body string, header ...string) (int, string) {
		t.Helper()
		r, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.url, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		for _, h := range header {
			r.Header.Add(facade.RunHeader, h)
		}
		got, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = got.Body.Close() }()
		b, _ := io.ReadAll(got.Body)
		return got.StatusCode, string(b)
	}
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"logs","arguments":{}}}`
	for what, bearer := range map[string]string{"no key": "", "a person": "acme/okta#amy", "a key of another tenant than the request": "acme:globex/" + llm.KeyIssuer + "#one"} {
		if code, text := post(bearer, call, run); code != http.StatusUnauthorized {
			t.Errorf("a call with %s = %d %s", what, code, text)
		}
	}
	if code, text := post(key["acme"], call, run, run); code != http.StatusBadRequest {
		t.Errorf("a call that names two runs = %d %s", code, text)
	}
	if code, text := post(key["acme"], call, run); code != http.StatusOK || !strings.Contains(text, "logs of acme") {
		t.Errorf("a call with the key = %d %s", code, text)
	}
	if code, text := post(key["acme"], strings.Replace(call, `"arguments":{}`, `"arguments":{"tenant":"`+strings.Repeat("a", 4<<20)+`"}`, 1), run); code == http.StatusOK {
		t.Errorf("a body above 4 MiB = %d %.200s", code, text)
	}
	for _, method := range []string{"resources/list", "prompts/list", "logging/setLevel", "completion/complete"} {
		if _, text := post(key["acme"], `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":{"level":"info"}}`, run); !strings.Contains(text, `"error"`) {
			t.Errorf("%s = %s, want an error", method, text)
		}
	}
	got, err := http.Get(s.url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = got.Body.Close() }()
	if got.StatusCode/100 == 2 {
		t.Errorf("a GET, for a stream of the server = %d", got.StatusCode)
	}
	end()
}

// broken is a dispatcher whose run has a tool that writes, and whose calls fail behind the platform.
type broken struct{ harnesses.Registry }

func (broken) Inventory() []harnesses.Entry { return nil }

func (broken) Register(*kernel.Context, string, harnesses.Harness) error { return nil }

func (broken) Leased(context.Context, string, string) (*harnesses.Views, error) {
	return &harnesses.Views{Run: "run-1", Tools: brokenSet{}}, nil
}

// brokenSet fails, and as for a tenant whose rows start where the arguments say so.
type brokenSet struct{}

func (brokenSet) Specs() []tools.ToolSpec {
	object := json.RawMessage(`{"type":"object"}`)
	return []tools.ToolSpec{{Name: "logs", Description: "Reads.", Effects: tools.Read, Params: object}, {Name: "restart", Description: "Writes.", Effects: tools.Write, Params: object}}
}

func (brokenSet) Invoke(_ context.Context, r *tools.InvokeRequest) (*tools.InvokeResult, error) {
	if strings.Contains(string(r.Args), "starts") {
		return nil, fmt.Errorf("at 192.0.2.1: %w", tenanttrees.ErrNoTree)
	}
	return nil, errors.New("dial tcp 192.0.2.1:5432 for " + r.Name + ": refused")
}

// The row holds two things itself, whatever a dispatcher lets through: a tool that does more than read is
// neither listed nor called (ADR-004 decision 6), and an error from behind the platform keeps its words.
func TestWhatTheRowHoldsItself(t *testing.T) {
	s := newSite(t, kernel.Define(kernel.Plugin{ID: "test/broken", Provides: []kernel.AnyKey{harnesses.Key},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Provide(c, harnesses.Registry(broken{})) }}))
	if got, err := s.list(key["acme"], "run-1"); err != nil || !slices.Equal(got, []string{"logs"}) {
		t.Errorf("the list = %v, %v; want the tool that reads alone", got, err)
	}
	if text, _, err := s.call(key["acme"], "run-1", "restart", nil); err == nil || !strings.Contains(err.Error(), "does more than read") {
		t.Errorf("a call of a tool that writes = %q, %v", text, err)
	}
	if text, bad, err := s.call(key["acme"], "run-1", "logs", nil); (err == nil && !bad) || strings.Contains(fmt.Sprint(text, err), "192.0.2.1") || !strings.Contains(fmt.Sprint(text, err), "the call was not answered") {
		t.Errorf("a call that fails behind the platform = %q, %v, %v; want no word of why", text, bad, err)
	}
	if text, bad, err := s.call(key["acme"], "run-1", "logs", map[string]any{"q": "starts"}); (err == nil && !bad) || strings.Contains(fmt.Sprint(text, err), "192.0.2.1") || !strings.Contains(fmt.Sprint(text, err), "the rows of the tenant start: try again") {
		t.Errorf("a call while the rows of the tenant start = %q, %v, %v; want to be told to try again", text, bad, err)
	}
}
