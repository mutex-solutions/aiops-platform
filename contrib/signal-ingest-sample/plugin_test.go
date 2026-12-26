// SPDX-License-Identifier: Apache-2.0

package signalingestsample_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	plug "github.com/mutex-solutions/aiops-platform/contrib/signal-ingest-sample"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestConformance runs the obligations of the signals suite on the plugin (T2). Each
// failed obligation prints one line that starts with its id.
func TestConformance(t *testing.T) { conformance.Run(t, MountSignals) }

// MountSignals is the mount that step 5 of plugin check looks up by its name: the plugin with the
// payloads of fixtures/signals.
func MountSignals(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(plug.Plugin, nil), conformance.Fixtures(t, filepath.Join("fixtures", "signals"))...), root
}

// An alarm lands on its service with the severity that its sender gave it, its end is that of the same
// alarm, and the route asks for a 503 while the platform takes no more, since the sender repeats after nothing
// else.
func TestAnAlarm(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, plug.Plugin)
	starts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for file, want := range map[string]struct {
		state signals.State
		ends  time.Time
	}{
		"raised.json":  {signals.Firing, time.Time{}},
		"cleared.json": {signals.Resolved, time.Date(2026, 1, 2, 3, 20, 0, 0, time.UTC)},
	} {
		b, err := os.ReadFile(filepath.Join("fixtures", "signals", file))
		if err != nil {
			t.Fatal(err)
		}
		g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "signal-ingest-sample", b)
		if err != nil || len(g.Signals) != 1 || g.Signals[0].State != want.state || g.Signals[0].SourceID != "42" || g.Signals[0].Canonical["service"] != "cart" || g.Signals[0].Severity != "high" || !g.Signals[0].StartsAt.Equal(starts) || !g.Signals[0].EndsAt.Equal(want.ends) || g.Signals[0].IdempotencyKey != "42@2026-01-02T03:04:05Z" {
			t.Errorf("%s is read as %+v, %v", file, g, err)
		}
	}
	in, _ := f.Contribution("signal-ingest-sample")
	if list, err := in.Routes(t.Context()); err != nil || len(list.Routes) != 1 || list.Routes[0].Busy != signals.Busy503 {
		t.Errorf("the routes are %+v, %v, want one that answers 503 while the platform takes no more", list, err)
	}
}
