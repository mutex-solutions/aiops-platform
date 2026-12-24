// SPDX-License-Identifier: Apache-2.0

package telemetry_test

import (
	"cmp"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/telemetry"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	metricsconformance "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/conformance"
	tracerconformance "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The two suites run on the row itself, as their fakes do.
func TestMetricsConformance(t *testing.T) { metricsconformance.Run(t, MountMetrics) }

func TestTracerConformance(t *testing.T) { tracerconformance.Run(t, MountTracer) }

// MountMetrics is the mount that step 5 of plugin check looks up by its name.
func MountMetrics(t *testing.T) *metricsconformance.Env {
	s := newSite(t, false)
	return &metricsconformance.Env{Root: s.root, Provide: s.provide, Plugin: s.plugin}
}

// MountTracer is the mount that step 5 of plugin check looks up by its name.
func MountTracer(t *testing.T) *tracerconformance.Env {
	s := newSite(t, false)
	return &tracerconformance.Env{Root: s.root, Provide: s.provide, Plugin: s.plugin}
}

// site is a root with the launch keys, whose module table holds an entry once it was asked
// for it, unless the entry is that of the root, which no module has.
type site struct {
	root *kernel.Root
	host kernel.Entry

	mu     sync.Mutex
	ids    []kernel.Entry
	remote map[string]string // the id of the remote plugin of an artifact, by the artifact
}

func newSite(t *testing.T, off bool, opts ...kerneltest.Option) *site {
	s := &site{root: kerneltest.New(t, opts...)}
	s.host, _ = kernel.EntryOf(s.root.Context())
	lf, lp := launchfake.New()
	lf.TableFn = s.lookup
	lf.Switches = map[string]bool{launch.TelemetryDisabled: off}
	kerneltest.Mount(s.root, lp)
	return s
}

func (s *site) plugin(entry kernel.Entry) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.ids, entry)
	if i < 0 {
		i = len(s.ids)
		s.ids = append(s.ids, entry)
	}
	return fmt.Sprintf("test/plugin-%d", i+1)
}

func (s *site) lookup(entry kernel.Entry, origin string) (launch.ModuleInfo, bool) {
	if entry == s.host {
		return launch.ModuleInfo{}, false
	}
	id := cmp.Or(s.remote[origin], s.plugin(entry))
	return launch.ModuleInfo{ID: id, Scope: cmp.Or(origin, id)}, true
}

func (s *site) provide(t *testing.T) *kernel.Fiber {
	t.Helper()
	f := s.root.Plugin(telemetry.Plugin, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}
