// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	stackprovisioning "github.com/mutex-solutions/aiops-platform/plugins/stack-provisioning"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	gatewayfake "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The row with the leader of durable on PostgreSQL: the registry holds the four stores for the
// tenant of the site as soon as the row is mounted and for another tenant once its step is
// done, and with the row removed a purge names them until the operator has cleared each
// (ADR-042 decision 11; ADR-068 decision 30).
func TestStackProvisioningOnDSN(t *testing.T) {
	s := newSite(t)
	bare := stackprovisioning.Plugin // a copy has its entry, and this one reads no config
	bare.Decode = nil
	module := module{row: "stack-provisioning", id: stackprovisioning.ID, plugin: &bare}
	d, err := plugin.DurableModule(stackprovisioning.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	module.entries = d.Entries
	l := s.process(module)
	k := l.consume()

	stores := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/admin/traces/") || strings.HasPrefix(r.URL.Path, "/admin/profiles/") {
			w.WriteHeader(http.StatusNotFound) // no overrides
		}
	}))
	defer stores.Close()
	const host = "gateway.example.com:8444"
	var ps [5]kernel.Plugin
	_, ps[0] = gatewayfake.New()
	tk, p := tokensfake.New()
	tk.Ready(tokens.Admins)
	ps[1] = p
	dialer, p := dialerfake.New()
	dialer.Route(host, stores.Listener.Addr().String())
	ps[2] = p
	_, ps[3] = kvfake.New()
	_, ps[4] = clockfake.New()
	kerneltest.Mount(l.root, ps[:]...)
	var create kernel.EventDispatcher[lifecycle.Step]
	kerneltest.Mount(l.root, kernel.Define(kernel.Plugin{ID: "test/sagas", Provides: []kernel.AnyKey{lifecycle.Key},
		Apply: func(c *kernel.Context, _ any) error {
			create = lifecycle.Create.Bind(c)
			return lifecycle.Key.Provide(c, nil)
		}}))

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: stores.Certificate().Raw})
	row := l.root.Context().Intercept(composition.Key, composition.RowInfo{ID: module.row}).Plugin(stackprovisioning.Plugin,
		map[string]any{"gateway": "https://" + host, "ca": string(ca)})
	if st, err := row.State(t.Context()); err != nil || st != kernel.Pending {
		t.Fatalf("the row is %s, %v while nobody leads, want PENDING", st, err)
	}
	l.start()
	s.active(l.f)
	s.active(row)
	outside := func(what string, want ...string) {
		t.Helper()
		s.want(what, `SELECT concat_ws(' ', tenant, string_agg(name || ' ' || state, ' ' ORDER BY name)) FROM durable.durable_namespace WHERE kind = 'external' GROUP BY tenant ORDER BY 1`, want...)
	}
	const all = "logs-store active metrics-store active profiles-store active traces-store active"
	outside("the namespaces of a mounted row", "default "+all)
	ctx, cancel := context.WithCancel(tenantsfake.As(t.Context(), "acme"))
	defer cancel()
	if err := lifecycle.Dispatch(ctx, create, []kernel.Audience{kernel.Unscoped}, []string{module.row}, false); err != nil {
		t.Fatal(err)
	}
	outside("the namespaces after the step for acme", "acme "+all, "default "+all)

	if err := errors.Join(row.Dispose(t.Context()), row.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	l.compose()
	_, purge := k.held()
	for _, tenant := range []string{"acme", "default"} {
		if _, err := purge.Purge(t.Context(), stackprovisioning.ID, tenant); !errors.Is(err, sd.ErrNoReconciler) || !strings.Contains(err.Error(), "external [logs-store metrics-store profiles-store traces-store] of "+stackprovisioning.ID) {
			t.Errorf("Purge for %s = %v, want ErrNoReconciler naming the four", tenant, err)
		}
		if err := purge.Cleared(t.Context(), stackprovisioning.ID, tenant, "uid 7", "logs-store", "metrics-store", "profiles-store", "traces-store"); err != nil {
			t.Fatal(err)
		}
		if got, err := purge.Purge(t.Context(), stackprovisioning.ID, tenant); err != nil || slices.ContainsFunc(got, func(d sd.Dropped) bool { return d.Kind != sd.KindKV }) {
			t.Errorf("Purge for %s once each is cleared = %v, %v", tenant, got, err)
		}
	}
	const none = "logs-store purged metrics-store purged profiles-store purged traces-store purged"
	outside("the namespaces that were cleared", "acme "+none, "default "+none)
}
