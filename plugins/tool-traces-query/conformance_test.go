// SPDX-License-Identifier: Apache-2.0

package tooltracesquery_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	tooltracesquery "github.com/mutex-solutions/aiops-platform/plugins/tool-traces-query"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// stand is the row over a store on HTTP that holds an answer for some paths and 404 for the others.
// The answers are written after the published API of the store that the default stack pins, and none
// was recorded from one.
type stand struct {
	root    *kernel.Root
	fiber   *kernel.Fiber
	secrets *secretsfake.Fake
	fake    *toolsfake.Fake // the dispatcher of a test of this package

	mu      sync.Mutex
	answers map[string]string // by path
	asked   []string          // the path with its query, and the Authorization header, of each request
	writes  int
	down    bool
	stall   chan struct{}
}

func newStand(t *testing.T, cfg map[string]any, listen func(http.Handler) *httptest.Server) *stand {
	t.Helper()
	s := &stand{root: kerneltest.New(t), answers: maps.Clone(answers)}
	srv := listen(s)
	t.Cleanup(srv.Close)
	_, dp := dialerfake.New()
	var sp kernel.Plugin
	s.secrets, sp = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: tooltracesquery.ID}, true
	})
	kerneltest.Mount(s.root, dp, sp)
	cfg = maps.Clone(cfg)
	if cfg["endpoint"] == nil {
		cfg["endpoint"] = srv.URL + "/gw/"
	}
	s.fiber = s.root.Plugin(tooltracesquery.Plugin, cfg)
	return s
}

func (s *stand) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.asked = append(s.asked, r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
	if r.Method != http.MethodGet {
		s.writes++
	}
	body, ok := s.answers[r.URL.EscapedPath()]
	down, stall := s.down, s.stall
	s.mu.Unlock()
	if stall != nil {
		select {
		case <-stall:
		case <-r.Context().Done():
			return
		}
	}
	switch {
	case down:
		w.WriteHeader(http.StatusInternalServerError)
	case !ok:
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write([]byte(body))
}

func (s *stand) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func req(args string) tools.InvokeRequest {
	return tools.InvokeRequest{Name: tooltracesquery.Name, Args: json.RawMessage(args)}
}

const span = `"from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:25:00Z"`

// The obligations half of the suite of tools runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newStand(t, map[string]any{"auth": map[string]any{"secret": "store-token"}}, httptest.NewServer)
	s.secrets.Seed("acme", tooltracesquery.ID, "", "store-token", []byte("token-of-acme")) // the tenant of the suite
	var refused []tools.InvokeRequest
	for args := range refusals {
		refused = append(refused, req(args))
	}
	return conformance.Contribution(s.fiber, conformance.World{
		Calls: []tools.InvokeRequest{
			req(`{"operation":"search","query":"{ status = error }",` + span + `,"limit":10}`),
			req(`{"operation":"trace","id":"2f3e0cee77ae5dc9c17ade3689eb2e54",` + span + `}`),
			req(`{"operation":"trace","id":"00",` + span + `}`),
			req(`{"operation":"tags",` + span + `,"limit":10}`),
			req(`{"operation":"values","tag":"resource.service.name",` + span + `,"limit":10}`),
		},
		Refused: refused,
		Traffic: func() (all, writes int) { s.mu.Lock(); defer s.mu.Unlock(); return len(s.asked), s.writes },
		Break:   func() { s.mu.Lock(); defer s.mu.Unlock(); s.down = true },
		Stall: func() func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.stall = make(chan struct{})
			return func() { close(s.stall) }
		},
	}), s.root
}
