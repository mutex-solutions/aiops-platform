// SPDX-License-Identifier: Apache-2.0

package toollogsquery_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	toollogsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-logs-query"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	corpus "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0/conformance"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// stand is the tool over a store that answers with the exchanges recorded from a real one, and with
// no other.
type stand struct {
	root  *kernel.Root
	fiber *kernel.Fiber
	store corpus.Store
	down  atomic.Bool
	stall atomic.Pointer[chan struct{}]
	fake  *toolsfake.Fake // the dispatcher of a test of this package
}

func newStand(t *testing.T, cfg map[string]any) *stand {
	t.Helper()
	recorded, err := corpus.ReadCorpus(corpus.CorpusFile)
	if err != nil {
		t.Fatal(err)
	}
	s := &stand{root: kerneltest.New(t)}
	s.store.Load(recorded.Exchanges...)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/store", Provides: []kernel.AnyKey{logsquery.Key},
		Apply: func(c *kernel.Context, _ any) error { return logsquery.Key.Provide(c, logsquery.Client(s.ask)) }}))
	s.fiber = s.root.Plugin(toollogsquery.Plugin, cfg)
	return s
}

func (s *stand) ask(ctx context.Context, c logsquery.Call) (int, []byte, error) {
	if hold := s.stall.Load(); hold != nil {
		select {
		case <-*hold:
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}
	if s.down.Load() {
		return 503, []byte("no ring"), nil
	}
	return s.store.Ask(ctx, c)
}

func req(args string) tools.InvokeRequest {
	return tools.InvokeRequest{Name: toollogsquery.Name, Args: json.RawMessage(args)}
}

// The minute of the corpus.
const span = `"from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:25:00Z"`

// The obligations half of the suite of tools runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newStand(t, map[string]any{})
	return conformance.Contribution(s.fiber, conformance.World{
		Calls: []tools.InvokeRequest{
			req(`{"operation":"lines","query":"{evidence=\"change\"}",` + span + `,"limit":10}`),
			req(`{"operation":"lines","query":"{evidence=\"none\"}",` + span + `,"limit":10,"oldestFirst":false}`),
			req(`{"operation":"labels",` + span + `,"limit":10}`),
			req(`{"operation":"values","label":"source","selector":"{evidence=\"change\"}",` + span + `,"limit":10}`),
			req(`{"operation":"patterns","selector":"{job=\"shop\"}",` + span + `,"limit":10}`),
		},
		Refused: refusedCalls(),
		Traffic: func() (all, writes int) { return len(s.store.Calls()), 0 }, // the definition has reads alone
		Break:   func() { s.down.Store(true) },
		Stall: func() func() {
			hold := make(chan struct{})
			s.stall.Store(&hold)
			return func() { close(hold) }
		},
	}), s.root
}

// refusedCalls fit the schema and are past a bound, or are none that the store takes.
func refusedCalls() (out []tools.InvokeRequest) {
	for args := range refusals {
		out = append(out, req(args))
	}
	return out
}
