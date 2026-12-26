// SPDX-License-Identifier: Apache-2.0

package toolmcp_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	toolmcp "github.com/mutex-solutions/aiops-platform/plugins/tool-mcp"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// recorded is the digest of the list of a far that nobody changed, and recordedEach that of each tool.
const recorded = "sha256:c93a94fa2c2c93478e71561bacd5b7209eff12f446364a1969048377fcf70783"

var recordedEach = map[string]any{
	"delete_stream": "sha256:d4c0bb76adc6273d87eabc880b454afdaa173df5068644616c5c74307a1f4aa5",
	"field.names":   "sha256:f0b8dc70c7ea2b711f8f7a2b0fee95bdfd7115e17c8242903f526f83d814afe6",
	"query":         "sha256:c2ffc16c27d6416a48476aa5df34443dbd19a58a241d329c3b867175f5bf9275",
}

const (
	endpoint = "http://mcp.example.com/mcp"
	host     = "mcp.example.com:80"
	secret   = "logs-token"
)

// far is an MCP server for logs, on the server of the SDK, with a door before it that a test opens
// and shuts. With sessions it speaks the protocol that has them, and else the one that has none.
type far struct {
	*mcp.Server
	http     *httptest.Server
	sessions bool

	broken, stalled atomic.Bool
	release         chan struct{}

	mu       sync.Mutex
	inner    http.Handler
	asked    []request
	writes   int
	features []string // what each client said that it offers
}

// request is one that reached the server.
type request struct{ method, auth, rpc string }

var schemaOfQuery = json.RawMessage(`{"type":"object","required":["query"],"properties":{
	"query":{"type":"string","description":"The query.","minLength":1},
	"limit":{"type":["integer","null"],"minimum":1,"maximum":1000}}}`)

func newFar(t testing.TB, sessions bool) *far {
	f := &far{sessions: sessions, release: make(chan struct{})}
	f.restart()
	f.http = httptest.NewServer(http.HandlerFunc(f.door))
	t.Cleanup(func() { f.http.CloseClientConnections(); f.http.Close() })
	return f
}

// restart puts a new server behind the door, which knows no session of the one before.
func (f *far) restart(change ...func(*mcp.Server)) {
	s := mcp.NewServer(&mcp.Implementation{Name: "logs", Version: "1"}, nil)
	s.AddTool(&mcp.Tool{Name: "query", Description: "Runs a query over <all> logs.", InputSchema: schemaOfQuery,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, f.query)
	s.AddTool(&mcp.Tool{Name: "field.names", Title: "Field names", Description: "Lists the names of the fields.",
		InputSchema: json.RawMessage(`{"type":"object"}`)}, f.names)
	s.AddTool(&mcp.Tool{Name: "delete_stream", Description: "Deletes a stream.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.writes++
			return text("deleted"), nil
		})
	for _, c := range change {
		c(s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Server = s
	f.inner = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{DisableLocalhostProtection: true, Stateless: !f.sessions})
}

func (f *far) door(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	var msg struct {
		Method string
		Params struct{ Capabilities json.RawMessage }
	}
	_ = json.Unmarshal(raw, &msg)
	f.mu.Lock()
	inner := f.inner
	f.asked = append(f.asked, request{r.Method, r.Header.Get("Authorization"), msg.Method})
	if msg.Method == "initialize" {
		f.features = append(f.features, string(msg.Params.Capabilities))
	}
	f.mu.Unlock()
	switch {
	case f.broken.Load():
		http.Error(w, "the store of 192.0.2.1 is away", http.StatusBadGateway)
	case f.stalled.Load() && msg.Method == "tools/call":
		select {
		case <-f.release:
		case <-r.Context().Done():
		}
	case f.sessions && msg.Method == "server/discover":
		http.Error(w, "no such method", http.StatusBadRequest)
	default:
		inner.ServeHTTP(w, r)
	}
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func (f *far) names(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return text("host\nservice"), nil
}

// query answers by the text of the query.
func (f *far) query(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct{ Query string }
	_ = json.Unmarshal(req.Params.Arguments, &args)
	switch args.Query {
	case "forever":
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "a query needs a time range"}
	case "wrong":
		r := text("unexpected token")
		r.IsError = true
		return r, nil
	case "crash":
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "index is damaged"}
	case "mixed":
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "one"}, &mcp.ImageContent{Data: []byte("x"), MIMEType: "image/png"},
			&mcp.TextContent{Text: "two"}, &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///x", Text: "hidden"}}}}, nil
	case "nothing":
		return &mcp.CallToolResult{Content: []mcp.Content{}}, nil
	case "typed":
		return &mcp.CallToolResult{Content: []mcp.Content{}, StructuredContent: map[string]any{"lines": 3}}, nil
	case "headers":
		return nil, &jsonrpc.Error{Code: mcp.CodeHeaderMismatch, Message: "the headers are of another list"}
	case "asks":
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"password": &mcp.ElicitParams{Message: "The password?"}}, RequestState: "waits"}, nil
	case "much":
		return text(strings.Repeat("line\n", 100_000)), nil
	}
	return text("answer to " + args.Query), nil
}

func (f *far) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// calls are the requests with the method rpc.
func (f *far) calls(rpc string) (out []request) {
	for _, r := range f.requests() {
		if r.rpc == rpc {
			out = append(out, r)
		}
	}
	return out
}

// buffer is a log that goroutines write.
type buffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// site is a row over a far, with the fakes around it.
type site struct {
	t       testing.TB
	far     *far
	root    *kernel.Root
	dialer  *dialerfake.Fake
	secrets *secretsfake.Fake
	tenants *tenantsfake.Fake
	tools   *toolsfake.Fake
	row     *kernel.Fiber
	log     *buffer
}

// config is the row config of a pack that recorded the list of a far, with what more says in place.
func config(more map[string]any) map[string]any {
	cfg := map[string]any{"endpoint": endpoint, "auth": map[string]any{"secret": secret}, "signal": "logs", "dialect": "LogsQL",
		"scopeNote": "Logs of the site", "runbook": "runbooks/host.md", "pillars": []any{"incident"}, "allow": []any{"query", "field.names"},
		"toolListDigest": recorded, "effects": "read"}
	for k, v := range more {
		if cfg[k] = v; v == nil {
			delete(cfg, k)
		}
	}
	return cfg
}

// around mounts the fakes, with a secret for the tenants acme and globex, and no dispatcher.
func around(t testing.TB, f *far) *site {
	s := &site{t: t, far: f, log: &buffer{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s.log, nil) }))
	var dp, sp, tp kernel.Plugin
	s.dialer, dp = dialerfake.New()
	s.secrets, sp = secretsfake.New()
	s.tenants, tp = tenantsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: toolmcp.ID}, true
	})
	s.seed("acme", "acme-1")
	s.seed("globex", "globex-1")
	s.dialer.Route(host, f.http.Listener.Addr().String())
	kerneltest.Mount(s.root, dp, sp, tp)
	return s
}

func (s *site) seed(tenant, value string) {
	s.secrets.Seed(tenant, toolmcp.ID, "", secret, []byte(value))
}

// open mounts the row beside the fake of tools and waits until it is loaded or FAILED.
func open(t testing.TB, f *far, cfg map[string]any) *site {
	s := around(t, f)
	var p kernel.Plugin
	s.tools, p = toolsfake.New()
	kerneltest.Mount(s.root, p)
	s.row = s.root.Plugin(toolmcp.Plugin, cfg)
	_ = s.row.Await(t.Context())
	return s
}

func (s *site) state() kernel.State {
	st, err := s.row.State(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

// offered fails the test unless the row offers the two tools.
func (s *site) offered() {
	s.t.Helper()
	if len(s.tools.Inventory()) != 2 {
		s.t.Fatalf("the row is %s and offers %q; its log is\n%s", s.state(), s.tools.Inventory(), s.log)
	}
}

// until waits for ok.
func (s *site) until(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("not seen: %s; the row is %s and its log is\n%s", what, s.state(), s.log)
		}
	}
}

// invoke calls the tool of the row as the dispatcher does, for tenant.
func (s *site) invoke(ctx context.Context, tenant, name, args string) *tools.InvokeResult {
	s.t.Helper()
	c, ok := s.tools.Contribution(name)
	if !ok {
		s.t.Fatalf("the row registers no tool %q; its log is\n%s", name, s.log)
	}
	return tools.Answer(c.Invoke(tenantsfake.As(ctx, tenant), &tools.InvokeRequest{Name: name, Args: json.RawMessage(args)}))
}

func (s *site) query(tenant, q string) *tools.InvokeResult {
	s.t.Helper()
	return s.invoke(s.t.Context(), tenant, "query", `{"query": "`+q+`"}`)
}

// The generated tests mount the row with testdata/cycle.yaml and know no server, so what it dials
// for that one endpoint is a server of this process. It is there before a test looks for goroutines
// that the row left.
func init() {
	const canned = "http://127.0.0.1:1/mcp"
	f := &far{release: make(chan struct{})}
	f.restart()
	there := httptest.NewServer(http.HandlerFunc(f.door)).URL + "/mcp"
	apply := toolmcp.Plugin.Apply
	toolmcp.Plugin.Apply = func(c *kernel.Context, cfg any) error {
		if own, ok := cfg.(*toolmcp.Config); ok && own.Endpoint == canned {
			moved := *own
			moved.Endpoint = there
			cfg = &moved
		}
		return apply(c, cfg)
	}
}
