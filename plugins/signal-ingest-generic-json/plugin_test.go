// SPDX-License-Identifier: Apache-2.0

package signalingestgenericjson_test

import (
	"strings"
	"testing"

	genericjson "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-generic-json"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	firing   = `{"signals":[{"id":"disk-7","startsAt":"2026-01-02T03:04:05Z","labels":{"service":"cart","severity":"high","slot":7,"spare":true},"annotations":{"summary":"disk 7 fails"},"url":"https://t.example.com/7"}],"truncated":2}`
	resolved = `{"id":"disk-7","state":"resolved","startsAt":"2026-01-02T04:04:05+01:00","endsAt":"2026-01-02T05:00:00Z"}`
	change   = `{"kind":"change","id":"deploy","targets":["workload:prod/shop/Deployment/web","service:prod/shop/cart"],"change":{"source":"ci","app":"cart","revision":"r1","outcome":"failed"}}`
)

func TestConformance(t *testing.T) { conformance.Run(t, MountSignals) }

// MountSignals is the mount that step 5 of plugin check looks up by its name.
func MountSignals(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(genericjson.Plugin, nil), conformance.Family{Firing: []byte(firing), Resolved: []byte(resolved), Truncated: []byte(firing), Omitted: 2,
		Changes: []conformance.Landed{{Body: []byte(change), Outcome: signals.Failed, Targets: []string{"workload:prod/shop/Deployment/web", "service:prod/shop/cart"}}},
		Foreign: [][]byte{[]byte(`{"alerts":[]}`), []byte(`{"id":"a","labels":{"x":{}}}`), []byte(`{"id":"a","kind":"rumour"}`), []byte(`{"kind":"change","id":"a","targets":["control:c1"],"change":{"outcome":"synced"}}`),
			[]byte(`{"signals":[{"labels":{}}]}`)}}), root
}

// A row of a pack has the id of its row in its path, and its label map after the names of the
// platform.
func TestARowOfAPack(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p)
	for id, cfg := range map[string]map[string]any{"signal-ingest-generic-json": nil, "acme-tickets": {"busy": int64(503), "noResolve": true, "labelMap": []any{map[string]any{"to": "service", "from": []any{"ci"}},
		map[string]any{"kind": "host", "from": []any{"asset"}}}}} {
		if err := root.Context().Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(genericjson.Plugin, cfg).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "acme-tickets", []byte(`{"id":"T-1","labels":{"ci":"billing","asset":"db01","namespace":"pay","P":1}}`))
	if err != nil || g.Row != "acme-tickets" || !g.Signals[0].NoResolve || g.Signals[0].Canonical["service"] != "billing" || g.Signals[0].Canonical["namespace"] != "pay" || g.Signals[0].Entities[0].String() != "host:ext/db01" || g.Signals[0].Labels["P"] != "1" {
		t.Errorf("Deliver = %+v, %v", g, err)
	}
	if _, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "generic-json", []byte(firing)); err != nil {
		t.Errorf("the row of the base has another name: %v", err)
	}
}

func TestConfig(t *testing.T) {
	for want, cfg := range map[string]map[string]any{
		"busy": {"busy": int64(500)}, "job": {"labelMap": []any{map[string]any{"to": "service", "from": []any{"job"}}}},
		"instance": {"labelMap": []any{map[string]any{"kind": "host", "from": []any{"instance"}, "stripPort": true}}},
	} {
		if _, err := genericjson.Plugin.Decode(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want an error that names %s", cfg, err, want)
		}
	}
}
