// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	sidecarsstatic "github.com/mutex-solutions/aiops-platform/plugins/sidecars-static"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/conformance"
	harnessesfake "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// lookTool is a tool that says whose run it is asked for.
type lookTool struct{}

func (lookTool) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: "look", Description: "Looks.", Effects: tools.Read, Params: json.RawMessage(`{"type":"object"}`)}, nil
}

func (lookTool) Invoke(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
	h, _ := tenants.FromContext(ctx)
	return &tools.InvokeResult{Body: "the disk of " + h.Tenant()}, nil
}

// TestARemoteHarnessRunsOnDSN: the dispatcher of the release, over its real rows of sql, limiter and jobs, runs a
// question on example/harness-remote, a process of its own behind the proxy of the release and mutual TLS (ADR-051
// decisions 9 and 14). The transcript in PostgreSQL has each step in its order, with the ids that the
// dispatcher gives the results.
func TestARemoteHarnessRunsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir, home := filepath.Join(repo, "examples", "harness-remote"), t.TempDir()
	if err := harness.RemoteExample(t, home, "t3", dir, `{"harnesses": {"version": "0.1", "suite": 1}, "llm": {"version": "0.1"}, "tools": {"version": "0.1"}}`); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	signed, err := os.ReadFile(filepath.Join(repo, "dist", "distribution.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	served, err := boot.ReadDistribution("dist/distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	p := newRunProcess(t, newSecretsSite(t, runStateful...), "all")
	p.launcher.Flags = map[string]string{"role": "all", "home": home}
	p.launcher.HandshakeFn = func(kept []byte) (launch.HandshakeEntry, error) { return boot.NewHandshake(served, kept) }
	kerneltest.Mount(p.root, sidecarsstatic.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/look", Inject: []kernel.Dep{kernel.Need(tools.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return tools.Key.Of(c).Register(c, "look", tools.Options{Pillars: []string{"incident"}}, lookTool{})
		}}))
	limits := boot.DefaultLimits().Remote()
	limits.Load = 10 * time.Second
	v, err := aiopsremote.Factory(aiopsremote.Timings{}, nil)(kept, limits, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := p.root.Context().Intercept(composition.Key, composition.RowInfo{ID: harnessesfake.Default}).Plugin(v, map[string]any{"name": harnessesfake.Default})
	p.waitActive(f, "example/harness-remote")
	p.world.Tenants.Bind("default", conformance.Alice, tenants.Viewer)
	var turn atomic.Int64
	p.world.Models.Answer(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		if turn.Add(1) == 1 {
			return out.Send(&llmproviders.Chunk{Model: r.Model, Finish: llmproviders.FinishToolCalls, ToolCalls: []llmproviders.ToolCallChunk{{ID: "c", Name: "look", Arguments: "{}"}}})
		}
		return out.Send(&llmproviders.Chunk{Model: r.Model, Text: "It is " + r.Messages[len(r.Messages)-1].Text, Finish: llmproviders.FinishStop})
	})
	as := tenantsfake.As(t.Context(), "default") // the one tenant of an instance (ADR-065 decision 5)
	r, err := p.reg.Dispatch(as, question("run-remote-0001"))
	if err != nil || r.StoppedBy != harnesses.Done || r.Version != "0.1.0" || r.Answer == nil || r.Answer.Text != "It is [r1]\nthe disk of default" {
		t.Fatalf("a run of the remote harness = %+v, %v", r, err)
	}
	var steps []string
	if _, err := p.reg.Follow(as, r.Run, 0, func(w *harnesses.Written) error {
		for name, is := range map[string]bool{"model": w.ModelCall != nil, "call": w.ToolCall != nil && w.ToolCall.Result == "r1", "result": w.ToolResult != nil && w.ToolResult.Result == "r1", "answer": w.Answer != nil} {
			if is {
				steps = append(steps, name)
			}
		}
		return nil
	}); err != nil || !slices.Equal(steps, []string{"model", "call", "result", "model", "answer"}) {
		t.Errorf("the transcript = %v, %v", steps, err)
	}
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
}
