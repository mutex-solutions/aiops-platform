// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mutex-solutions/aiops-platform/internal/harnessreplay"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// keyed sends each request with the key of the process and the run that it is for.
type keyed struct {
	http.RoundTripper
	key, run string
}

func (k keyed) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k.key)
	r.Header.Set(harnessreplay.RunHeader, k.run)
	return k.RoundTripper.RoundTrip(r)
}

// mcpOf is one session with /v1/tools for a run.
func mcpOf[T any](ctx context.Context, at string, client *http.Client, key, run string, do func(*mcp.ClientSession) (T, error)) (out T, err error) {
	c, err := mcp.NewClient(&mcp.Implementation{Name: "process", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: at + "/v1/tools", HTTPClient: &http.Client{Transport: keyed{client.Transport, key, run}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	return do(c)
}

// TestTheExternalHarnessOnTheBinary runs the bundle aiops-harness-external on the built binary and PostgreSQL:
// the row in the tree of the tenant, its process beside it, which reaches the models by the surface of the
// gateway and the tools by the row, and then by tools-mcp-facade with the client of the protocol. A key opens
// nothing once its run is over.
func TestTheExternalHarnessOnTheBinary(t *testing.T) {
	const entry = "aiops-default-standard"
	process := harnessreplay.New(t, "http://127.0.0.1:9", map[string]harnessreplay.Entry{entry: {Tier: "standard"}})
	model := agentsite.NewModel(t)
	o := agentsite.Options{Surface: true, Artifacts: []string{"aiops-harness-external"}, Pillar: agentsite.Pillar("        harness: harness-external\n"),
		Rows: "- {id: agent-runs, config: {cold: 5s}}\n",
		Install: func(home string) error {
			line, err := json.Marshal(map[string]any{"tableVersion": 1, "endpoints": []any{map[string]string{"name": "harness-sidecar", "address": process.Address(), "attempt": strings.Repeat("0", 32)}}})
			return errors.Join(err, os.MkdirAll(filepath.Join(home, "remote"), 0o755), os.WriteFile(filepath.Join(home, "remote", "sidecars.json"), line, 0o600))
		}}
	o.Model, o.Inserts = agentsite.Scripted(model)
	o.Inserts += agentsite.Probe
	s := agentsite.New(t, o)
	p := s.Start("", "")
	p.Ready("model", "ask-api", "@default/harness-external")
	s.Bind("default", "amy", "tenant-admin")
	s.Bind("default", "cat", "operator")

	at, client, _ := harness.Internal(t, p.Home)
	process.Set(func(x *harnessreplay.Process) { x.Models, x.Client = at+"/v1/llm", client })
	// Two calls of one answer, and then the last results as the answer.
	model.Answer(func(_ *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
		var read []string
		for _, m := range q.Messages {
			if m.Role == llmproviders.Tool && strings.HasPrefix(m.Text, "[r") {
				read = append(read, m.Text)
			}
		}
		if len(read) >= 2 {
			slices.Sort(read)
			return llmproviders.Message{Text: strings.Join(read, " | ")}
		}
		one, two := agentsite.Call("tool-probe", `{"text":"one"}`), agentsite.Call("tool-probe", `{"text":"two"}`)
		two.ToolCalls[0].ID += "-second"
		if len(read) == 1 {
			return two
		}
		one.ToolCalls = append(one.ToolCalls, two.ToolCalls...)
		return one
	})

	if r := p.Ask("default", "cat", "what does the probe say?"); r.Code == http.StatusOK && r.Result.Answer != nil || !strings.Contains(r.Body, "has no key for the models") {
		t.Fatalf("a question before the process has a key = %d %s", r.Code, r.Body)
	}
	admin := func(who, method string) (int, string) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, at+"/v1/admin/harness-keys/harness-sidecar", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+s.People.Token("default", who))
		got, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = got.Body.Close() }()
		b, _ := io.ReadAll(got.Body)
		return got.StatusCode, string(b)
	}
	if code, text := admin("cat", http.MethodPut); code != http.StatusForbidden {
		t.Errorf("an operator makes a key: %d %s", code, text)
	}
	code, text := admin("amy", http.MethodPut)
	var made struct{ Tenant, Key string }
	if err := json.Unmarshal([]byte(text), &made); code != http.StatusOK || err != nil || made.Tenant != "default" {
		t.Fatalf("an administrator makes a key: %d %s", code, text)
	}
	process.Set(func(x *harnessreplay.Process) {
		x.Entries[entry] = harnessreplay.Entry{Tier: "standard", Key: made.Key}
	})

	const want = "[r1]\ndefault says: one | [r2]\ndefault says: two"
	asks := func(way string, departures int) *agentsite.Run {
		t.Helper()
		r := p.Ask("default", "cat", "what does the probe say?")
		if r.Result.StoppedBy != harnesses.Done || r.Result.Harness != "harness-external" || r.Text() != want || len(r.Results()) != 2 || !strings.HasPrefix(r.Result.FirstRequest, "sha256:") || len(r.Result.Departures) != departures {
			t.Fatalf("a question with the tools by the %s = %d %+v, %q with %d results", way, r.Code, r.Result, r.Text(), len(r.Results()))
		}
		return r
	}
	asks("request", 5)
	if n := s.Column("SELECT count(*)::text FROM llm_gateway.llm_usage WHERE ended <> 'in flight'"); !slices.Equal(n, []string{"3"}) {
		t.Errorf("the gateway has the requests %v of the run, want 3", n)
	}

	// The other way: the process has the one MCP server.
	process.Set(func(x *harnessreplay.Process) {
		x.Toolsets = append(x.Toolsets, harnessreplay.Toolset{Name: harnessreplay.FacadeToolset, Status: "enabled"})
		x.List = func(ctx context.Context, key, run string) ([]harnessreplay.Tool, error) {
			return mcpOf(ctx, at, client, key, run, func(c *mcp.ClientSession) (out []harnessreplay.Tool, _ error) {
				got, err := c.ListTools(ctx, nil)
				if err != nil {
					return nil, err
				}
				for _, x := range got.Tools {
					params, err := json.Marshal(x.InputSchema)
					if err != nil {
						return nil, err
					}
					out = append(out, harnessreplay.Tool{Name: x.Name, Description: x.Description, Params: params})
				}
				return out, nil
			})
		}
		x.Call = func(ctx context.Context, key, run, tool string, args json.RawMessage) (string, error) {
			return mcpOf(ctx, at, client, key, run, func(c *mcp.ClientSession) (string, error) {
				got, err := c.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
				if err != nil {
					return "", err
				}
				return got.Content[0].(*mcp.TextContent).Text, nil
			})
		}
	})
	if op := p.Apply("- {id: harness-external, config: {tools: facade}}\n- {id: tools-mcp-facade, enabled: true}\n"); op == nil {
		t.Fatal("no operation")
	}
	p.Has("tools-mcp-facade", "@default/harness-external")
	r := asks("facade", 7)

	// Behind the run the key opens neither the models nor the tools.
	if got, err := process.Call(t.Context(), made.Key, r.ID, "tool-probe", json.RawMessage(`{"text":"late"}`)); err == nil || !strings.Contains(err.Error(), "no run is open for this key") {
		t.Errorf("a call of a tool behind the run = %q, %v", got, err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, at+"/v1/llm/chat/completions", strings.NewReader(`{"model":"standard","messages":[{"role":"user","content":"late"}]}`))
	req.Header.Set("Authorization", "Bearer "+made.Key)
	got, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = got.Body.Close()
	if got.StatusCode != http.StatusForbidden {
		t.Errorf("a request to a model behind the run = %d", got.StatusCode)
	}
	if code, text := admin("amy", http.MethodDelete); code != http.StatusNoContent {
		t.Errorf("the key is deleted with %d %s", code, text)
	}
	if got, err := process.Call(t.Context(), made.Key, r.ID, "tool-probe", json.RawMessage(`{"text":"late"}`)); err == nil || !strings.Contains(err.Error(), "Unauthorized") {
		t.Errorf("a call with a key that was deleted = %q, %v", got, err)
	}
	if strings.Contains(p.Output(), made.Key) {
		t.Error("the log has the key")
	}
	p.Stopped()
}
