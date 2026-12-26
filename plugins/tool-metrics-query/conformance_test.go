// SPDX-License-Identifier: Apache-2.0

package toolmetricsquery_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	toolmetricsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-metrics-query"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	corpus "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/conformance"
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
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/store", Provides: []kernel.AnyKey{metricsquery.Key},
		Apply: func(c *kernel.Context, _ any) error { return metricsquery.Key.Provide(c, metricsquery.Client(s.ask)) }}))
	s.fiber = s.root.Plugin(toolmetricsquery.Plugin, cfg)
	return s
}

func (s *stand) ask(ctx context.Context, c metricsquery.Call) (int, []byte, error) {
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
	return tools.InvokeRequest{Name: toolmetricsquery.Name, Args: json.RawMessage(args)}
}

// The two minutes of the corpus.
const span = `"from":"2025-12-22T10:40:00Z","to":"2025-12-22T10:42:00Z"`

// The obligations half of the suite of tools runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newStand(t, map[string]any{})
	return conformance.Contribution(s.fiber, conformance.World{
		Calls: []tools.InvokeRequest{
			req(`{"operation":"instant","query":"node_load1","at":"2025-12-22T10:42:00Z","limit":50}`),
			req(`{"operation":"instant","query":"node_absent","at":"2025-12-22T10:42:00Z","limit":1}`),
			req(`{"operation":"range","query":"node_load1",` + span + `,"step":60,"limit":20}`),
			req(`{"operation":"labels","match":"node_load1",` + span + `,"limit":10}`),
			req(`{"operation":"values","label":"host_name",` + span + `,"limit":10}`),
			req(`{"operation":"series","match":"node_absent",` + span + `,"limit":10}`),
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
