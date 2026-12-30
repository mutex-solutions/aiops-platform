// SPDX-License-Identifier: Apache-2.0

// Package toolsmcpfacade is the row tools-mcp-facade of the optional bundle aiops-harness-external: the
// second way by which the process of an external harness reaches the tools of its run (ADR-004). It serves
// them as MCP over Streamable HTTP at /v1/tools of the internal listener, and nothing beside them: no
// resource, no prompt, and no stream of its own.
//
// The process shows the key by which it also reaches the models. The key names its instance and tenant, a
// header names the run, and the run that agent-runs has open for that instance proves both: no argument
// that a model writes chooses a run or a tenant. Each call is one of the view of the run, so its filter, its
// caps, its scrub, its steps and its audit hold as for any harness. The row keeps nothing.
package toolsmcpfacade

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

const (
	// ID is the plugin id.
	ID = "aiops/tools-mcp-facade"
	// Path is where the tools are, and RunHeader the header that names the run.
	Path      = "/v1/tools"
	RunHeader = "X-Aiops-Run"

	version  = "0.1.0"
	maxBody  = 4 << 20
	callTime = 10 * time.Minute // of a request; the run and its tool end before
)

// Config is the row config.
type Config struct {
	// Harness is the name of the harness whose process calls. While that harness starts, its process is told
	// which tools the pillars that select it may have, by their names, descriptions and schemas.
	Harness string `json:"harness" default:"harness-external" title:"External harness" description:"Registered harness whose process may call this facade."`
}

// Plugin is the row. The permission of the route is the one that the key of an instance has.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(httpdef.Key), kernel.Need(harnesses.Key), kernel.Need(tools.Key), kernel.Need(composition.Key), kernel.Need(tenants.Key),
		kernel.Need(kernel.LoggerKey)},
	Validate: func(cfg *Config) error {
		if cfg.Harness == "" {
			return errors.New("harness is empty")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		f := &facade{c: c, harness: cfg.Harness, runs: harnesses.Key.Of(c), tools: tools.Key.Of(c), rows: composition.Key.Of(c), tenants: tenants.Key.Of(c)}
		err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Internal, Pattern: "POST " + Path, Permission: tenants.ModelsUse, Handler: f})
		if errors.Is(err, httpdef.ErrListener) { // a process of a role with no such listener
			return nil
		}
		if err == nil {
			kernel.LoggerKey.Of(c).For(c).Info("the tools of a run are served to the process of an external harness, on the internal listener", "path", Path, "harness", cfg.Harness)
		}
		return err
	},
})

type facade struct {
	c       *kernel.Context
	harness string
	runs    harnesses.Registry
	tools   tools.Registry
	rows    composition.Reader
	tenants tenants.Tenants
}

// ServeHTTP answers one message. Each is a session of its own, so nothing of a run outlives its request.
func (f *facade) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	leave, ok := f.c.Enter()
	if !ok {
		http.Error(w, "the row restarts: try again", http.StatusServiceUnavailable)
		return
	}
	defer leave()
	caller, _ := identities.FromContext(r.Context())
	h, _ := tenants.FromContext(r.Context())
	instance, ours := llm.InstanceOf(caller.Subject())
	if !ours || h.Tenant() == "" || caller.Tenant() != h.Tenant() {
		http.Error(w, "the request carries no key of an instance", http.StatusUnauthorized)
		return
	}
	of := &visit{facade: f, instance: instance, run: r.Header.Get(RunHeader)}
	if len(r.Header.Values(RunHeader)) > 1 {
		http.Error(w, "the request names two runs", http.StatusBadRequest)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(callTime))
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	s := mcp.NewServer(&mcp.Implementation{Name: "aiops-tools", Version: version}, &mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
	s.AddReceivingMiddleware(of.serve)
	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true}).ServeHTTP(w, r) // whoever calls has shown a key
}

// visit is one request, for the run that it names or "".
type visit struct {
	*facade
	instance, run string
}

// none is the answer for a run that is not open for the instance, of which nothing more is said: one that
// ended, one of another instance and an id that somebody guessed look alike.
func none() error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "no run is open for this key by that name"}
}

// said is the answer for an error that may name what is behind the platform: the tenant's rows start where
// its tree is not mounted yet, and any other error is only that the call was not answered.
func said(err error) error {
	if errors.Is(err, tenanttrees.ErrNoTree) {
		return errors.New("the rows of the tenant start: try again")
	}
	return errors.New("the call was not answered")
}

func (v *visit) serve(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch q := req.(type) {
		case *mcp.ListToolsRequest:
			return v.list(ctx)
		case *mcp.CallToolRequest:
			return v.call(ctx, q.Params.Name, q.Params.Arguments)
		}
		switch method {
		case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "server/discover":
			return next(ctx, method, req)
		}
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "only tools are served here"}
	}
}

// list returns the tools of the run, or, while the harness starts, those that its pillars may have.
func (v *visit) list(ctx context.Context) (mcp.Result, error) {
	var specs []tools.ToolSpec
	views, err := v.runs.Leased(ctx, v.instance, v.run)
	switch {
	case err == nil:
		specs = views.Tools.Specs()
	case errors.Is(err, harnesses.ErrEnded):
		on := false
		if v.run == "" {
			if on, err = v.starts(ctx); err != nil {
				return nil, said(err)
			}
		}
		if !on {
			return nil, none()
		}
		if specs, err = v.may(ctx); err != nil {
			return nil, said(err)
		}
	default:
		return nil, said(err)
	}
	out := &mcp.ListToolsResult{Tools: []*mcp.Tool{}}
	for _, s := range specs {
		if s.Effects == tools.Read {
			out.Tools = append(out.Tools, &mcp.Tool{Name: s.Name, Description: s.Description, InputSchema: s.Params, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}})
		}
	}
	return out, nil
}

func (v *visit) call(ctx context.Context, name string, args json.RawMessage) (mcp.Result, error) {
	views, err := v.runs.Leased(ctx, v.instance, v.run)
	if err != nil {
		if errors.Is(err, harnesses.ErrEnded) {
			return nil, none()
		}
		return nil, said(err)
	}
	if slices.ContainsFunc(views.Tools.Specs(), func(s tools.ToolSpec) bool { return s.Name == name && s.Effects != tools.Read }) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "the tool does more than read"}
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	r, err := views.Tools.Invoke(ctx, &tools.InvokeRequest{Name: name, Args: args})
	switch {
	case errors.Is(err, harnesses.ErrEnded):
		return nil, none()
	case errors.Is(err, harnesses.ErrStep):
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "a call needs the name of a tool and one JSON object"}
	case err != nil:
		return nil, said(err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: r.Body}}, IsError: r.Status != tools.OK}, nil
}

// starts reports whether the row of the harness is on for the tenant and has not registered yet.
func (v *visit) starts(ctx context.Context) (bool, error) {
	h, _ := tenants.FromContext(ctx)
	if slices.ContainsFunc(v.runs.Inventory(), func(e harnesses.Entry) bool {
		return e.Name == v.harness && (e.Tenant == "" || e.Tenant == h.Tenant())
	}) {
		return false, nil
	}
	g, _ := v.rows.Committed(composition.ScopeProcess)
	is := func(r composition.Row) bool { return r.ID == v.harness && !r.Denied }
	if !slices.ContainsFunc(g.Rows, is) && !slices.ContainsFunc(g.Unmounted, func(r composition.Row) bool { return is(r) && r.Scoped }) {
		return false, nil
	}
	return v.tenants.Switch(ctx, v.harness)
}

// may returns the read tools of the pillars that select the harness, sorted by name.
func (v *visit) may(ctx context.Context) (out []tools.ToolSpec, _ error) {
	g, _ := v.rows.Committed(composition.ScopeProcess)
	for _, r := range g.Rows {
		agent, ok := strings.CutPrefix(r.ID, harnesses.PillarRow(""))
		if !ok || r.State != kernel.Active {
			continue
		}
		for _, kind := range harnesses.Kinds() {
			p, _, err := harnesses.PillarOf(g, agent, kind)
			if err != nil || p.Harness != v.harness {
				continue
			}
			specs, err := v.tools.Specs(ctx, tools.Run{ID: "listing", Pillar: agent, Kind: string(kind), Actor: tools.PlatformActor, Tools: p.Tools})
			if err != nil {
				return nil, err
			}
			out = append(out, specs...)
		}
	}
	slices.SortFunc(out, func(a, b tools.ToolSpec) int { return cmp.Compare(a.Name, b.Name) })
	return slices.CompactFunc(out, func(a, b tools.ToolSpec) bool { return a.Name == b.Name }), nil
}
