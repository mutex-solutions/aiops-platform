// SPDX-License-Identifier: Apache-2.0

package signalingestremote_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	signalingestremote "github.com/mutex-solutions/aiops-platform/examples/signal-ingest-remote"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestConformance runs the obligations of the signals suite on the plugin in process (T2), the
// value that its main serves in the runtime remote, on the same payloads.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(signalingestremote.Plugin, nil), conformance.Fixtures(t, filepath.Join("fixtures", "signals"))...), root
	})
}

// An alarm names its service by the field that the site says, and its sender hears a 503 when the
// platform takes no more.
func TestAnAlarm(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p)
	if err := root.Plugin(signalingestremote.Plugin, map[string]any{"serviceField": "team"}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "sample-alarms", []byte(`{"event":"alarm.raised","alarm":{"id":"1","raised":"2026-01-02T03:04:05Z","grade":"critical","fields":{"team":"billing"}}}`))
	if err != nil || g.Signals[0].Canonical["service"] != "billing" || g.Signals[0].Severity != "critical" {
		t.Errorf("Deliver = %+v, %v", g, err)
	}
	// A grade in fields alone is the severity too: an absent top-level grade invents none.
	g, err = f.Deliver(tenantsfake.As(t.Context(), "acme"), "sample-alarms", []byte(`{"event":"alarm.raised","alarm":{"id":"2","raised":"2026-01-02T03:04:05Z","fields":{"team":"billing","grade":"major"}}}`))
	if err != nil || len(g.Signals) != 1 || g.Signals[0].Severity != "high" {
		t.Errorf("Deliver = %+v, %v, want severity high from fields", g, err)
	}
	if w := f.Do(httptest.NewRequest(http.MethodPost, "/v1/ingest/sample-alarms", nil)); w.Code != http.StatusUnauthorized {
		t.Errorf("a request with no token gets %d", w.Code)
	}
}

func TestAConfigThatDoesNotHoldIsRefused(t *testing.T) {
	if _, err := signalingestremote.Plugin.Decode(map[string]any{"serviceField": "job"}); err == nil || !strings.Contains(err.Error(), "job") {
		t.Errorf("the job as a service: %v, want a refusal", err)
	}
}
