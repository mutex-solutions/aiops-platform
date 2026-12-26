// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// tool is one allow-listed tool of the server, a contribution to tools.
type tool struct {
	r    *row
	name string // that the server gives it
	spec tools.ToolSpec
}

// offer registers the tools of allow out of the recorded list.
func (r *row) offer(list []*mcp.Tool) error {
	for _, name := range r.Allow {
		var found []*mcp.Tool
		for _, t := range list {
			if t != nil && t.Name == name {
				found = append(found, t)
			}
		}
		if len(found) != 1 {
			return fmt.Errorf("allow has %q, which the tool list of the MCP server has %d times", name, len(found))
		}
		if why := writes(found[0]); why != "" && !slices.Contains(r.Reads, name) {
			return fmt.Errorf("allow has %q, and %s: a row offers tools that read, and reads names one that does all the same", name, why)
		}
		spec, err := r.spec(found[0])
		if err != nil {
			return err
		}
		if err := r.tools.Register(r.act, spec.Name, tools.Options{Pillars: r.Pillars}, &tool{r, name, spec}); err != nil {
			return fmt.Errorf("the tool %q of the MCP server: %w", name, err)
		}
	}
	return nil
}

// spec is what the tool t of the server says of itself as a tool of the platform.
func (r *row) spec(t *mcp.Tool) (tools.ToolSpec, error) {
	params, err := json.Marshal(params(t.InputSchema))
	if err != nil {
		return tools.ToolSpec{}, fmt.Errorf("the parameters of %q: %w", t.Name, err)
	}
	if len(params) > maxParams {
		return tools.ToolSpec{}, fmt.Errorf("the parameters of %q are more than %d bytes, which each request to the model would carry", t.Name, maxParams)
	}
	s := tools.ToolSpec{Name: NameOf(t.Name), Description: t.Description, Params: params, Effects: tools.Read,
		Signal: tools.Signal(r.Signal), Dialect: r.Dialect, ScopeNote: r.ScopeNote, Runbook: r.Runbook,
		// Describe answers for each tenant whether it has one.
		Prerequisites: []string{"A credential for the MCP server, in the secret that auth.secret of the row names"}}
	if own := r.Describe[t.Name]; own != "" {
		s.Description = own
	}
	if r.Auth.Secret == "" {
		s.Prerequisites = []string{"The tenant " + siteTenant + ": auth.secret of the row names no secret"}
	}
	return s, s.Check()
}

// NameOf is name with an underscore for each character that a model server does not take in the name
// of a function, such as the dot that some servers put between two words.
func NameOf(name string) string {
	return strings.Map(func(c rune) rune {
		if c == '-' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' {
			return c
		}
		return '_'
	}, name)
}

func (t *tool) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	leave, ok := t.r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if h, _ := tenants.FromContext(ctx); h.Tenant() != "" {
		if _, err := t.r.credential(ctx); err != nil {
			return nil, err
		}
	}
	s := t.spec
	return &s, ctx.Err()
}

func (t *tool) Invoke(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	leave, ok := t.r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	var args bytes.Buffer
	if err := json.Compact(&args, req.Args); err != nil {
		return &tools.InvokeResult{Status: tools.Refused, Body: "The arguments are no JSON object."}, nil
	}
	within, stop := context.WithTimeoutCause(ctx, t.r.Timeout, errSlow)
	defer stop()
	call, cancel := context.WithCancelCause(within)
	defer cancel(nil)
	defer t.r.hold(cancel)()
	call = context.WithValue(call, callKey{}, cancel)
	res, err := t.call(call, args.Bytes())
	if lost(err) && call.Err() == nil {
		// The server or the connection ended the session, so a new one is opened. It is a read, so it
		// does no harm where the server got it twice.
		res, err = t.call(call, args.Bytes())
	}
	var said *jsonrpc.Error
	switch cause := context.Cause(call); {
	case err == nil:
		return res, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(cause, errTooLarge):
		return &tools.InvokeResult{Status: tools.Failed, Body: fmt.Sprintf("The answer of the server is larger than %d bytes. Ask for less.", t.r.MaxBytes)}, nil
	case errors.Is(cause, errSlow):
		return nil, fmt.Errorf("the MCP server: %w", context.DeadlineExceeded)
	case errors.Is(cause, kernel.ErrInactive) || errors.Is(err, kernel.ErrInactive):
		return nil, kernel.ErrInactive
	case errors.As(err, &said) && said.Code == jsonrpc.CodeInvalidParams:
		return &tools.InvokeResult{Status: tools.Refused, Body: "The server refuses the call: " + said.Message}, nil
	case errors.As(err, &said) && said.Code != rejected:
		return &tools.InvokeResult{Status: tools.Failed, Body: "The server could not serve the call: " + said.Message}, nil
	}
	// The cause is for the log: it holds addresses and what a proxy said, which is no matter of a model.
	t.r.log.WarnContext(ctx, "a call of the MCP server failed", "tool", t.name, "error", err)
	return nil, tools.ErrUnavailable
}

// rejected is the code of the library for a request that its transport did not get an answer to.
const rejected = -32005

// lost reports whether err says that the session is gone.
func lost(err error) bool {
	return errors.Is(err, mcp.ErrSessionMissing) || errors.Is(err, mcp.ErrConnectionClosed)
}

// call makes the call in the session of the tenant of ctx. What it returns holds no credential.
func (t *tool) call(ctx context.Context, args json.RawMessage) (*tools.InvokeResult, error) {
	h, _ := tenants.FromContext(ctx)
	l, err := t.r.session(ctx, h)
	if err != nil {
		return nil, err
	}
	res, err := l.CallTool(ctx, &mcp.CallToolParams{Name: t.name, Arguments: args})
	if said := new(jsonrpc.Error); err != nil && (!errors.As(err, &said) || said.Code == rejected) {
		l.stale.Store(true) // the library gives a connection up for some errors, and tells of it with the next call
	}
	if err != nil {
		return nil, l.quiet(err)
	}
	out := answer(res, string(args))
	out.Body = l.hide(out.Body, out.Status == tools.OK)
	return out, nil
}

// answer is what the tool says of res: its text parts, and in a note what is left out.
func answer(res *mcp.CallToolResult, args string) *tools.InvokeResult {
	out := &tools.InvokeResult{Status: tools.OK, Reference: &tools.Reference{Query: args}}
	var parts []string
	others := map[string]int{}
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			others["picture"]++
		case *mcp.AudioContent:
			others["sound"]++
		default:
			others["resource"]++
		}
	}
	for _, kind := range []string{"picture", "sound", "resource"} {
		if n := others[kind]; n > 0 {
			out.Notes = append(out.Notes, fmt.Sprintf("[Left out, since it is no text: %d of the kind %s.]", n, kind))
		}
	}
	out.Body = strings.Join(parts, "\n")
	if out.Body == "" && res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		out.Body = string(b)
	}
	switch {
	case res.IsError:
		out.Status = tools.Failed
	case res.NeedsInput():
		out.Status, out.Body = tools.Failed, "The server asks for something in return, which a tool that reads is not given."
	}
	if out.Body == "" {
		out.Body = "The server answered with no text."
	}
	return out
}
