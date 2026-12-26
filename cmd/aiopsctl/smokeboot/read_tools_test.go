// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	logsqueryhttp "github.com/mutex-solutions/aiops-platform/plugins/logs-query-http"
	metricsqueryhttp "github.com/mutex-solutions/aiops-platform/plugins/metrics-query-http"
	toollogsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-logs-query"
	toolmetricsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-metrics-query"
	tooltracesquery "github.com/mutex-solutions/aiops-platform/plugins/tool-traces-query"
	toolsrow "github.com/mutex-solutions/aiops-platform/plugins/tools"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	secretsdef "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestReadToolsOnDSN: over the real rows of the dispatcher, the secrets and the dialer, a run of each
// tenant reads the three stores with the credential that its tenant has in the scope of the row, and
// with no other. What a store says is scrubbed, a call past a bound asks no store, and the chain of
// the tenant has each call.
func TestReadToolsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	var seed string // an identifier that the scrub knows
	for seed = range piifake.Seeds() {
		break
	}
	line, _ := json.Marshal("login with Bearer " + seed)
	answers := map[string]string{
		"/prometheus/api/v1/query": `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up","job":"shop"},"value":[1766400120,"1"]}]}}`,
		"/loki/api/v1/query_range": `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"job":"shop"},"values":[["1766400060000000000",` + string(line) + `]]}]}}`,
		"/api/v2/search/tags":      `{"scopes":[{"name":"resource","tags":["service.name"]}]}`,
	}
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.URL.Path+" "+r.Header.Get("Authorization")+" "+r.Header.Get("X-Scope-OrgID"))
		_, _ = w.Write([]byte(answers[r.URL.Path]))
	}))
	defer srv.Close()
	took := func() (out []string) { // what the stores were asked since the last time
		mu.Lock()
		defer mu.Unlock()
		out, asked = asked, nil
		return out
	}

	p := newToolProcess(t, newSecretsSite(t, toolStateful...), "35s")
	store := func(prefix string) map[string]any {
		return map[string]any{"endpoint": srv.URL + prefix, "auth": map[string]any{"secret": "service-token"}}
	}
	traces := store("")
	traces["pillars"] = []any{"incident"}
	joins := map[string]any{"pillars": []any{"incident"}}
	for _, row := range []struct {
		plugin kernel.Plugin
		cfg    map[string]any
	}{{dialerguarded.Plugin, nil}, {metricsqueryhttp.Plugin, store("/prometheus")}, {logsqueryhttp.Plugin, store("")},
		{toolmetricsquery.Plugin, joins}, {toollogsquery.Plugin, joins}, {tooltracesquery.Plugin, traces}} {
		p.mount(row.plugin, row.cfg, moduleOf(t, row.plugin))
	}
	// The table of the site gives a row that it sees first the module mounted last, and the dispatcher
	// is asked for none before its first record.
	p.mu.Lock()
	p.mounting = moduleOf(t, toolsrow.Plugin)
	p.mu.Unlock()
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/operator", Inject: []kernel.Dep{kernel.Need(secretsdef.AdminKey)}, Apply: func(c *kernel.Context, _ any) error {
		for _, tenant := range []string{"acme", "globex"} {
			for _, scope := range []string{metricsqueryhttp.ID, logsqueryhttp.ID, tooltracesquery.ID} {
				if err := secretsdef.AdminKey.Of(c).Put(tenantsfake.As(t.Context(), tenant), scope, "service-token", []byte(tenant+"-"+strings.TrimPrefix(scope, "aiops/"))); err != nil {
					return err
				}
			}
		}
		return nil
	}}))

	run := tools.Run{ID: "r-1", Pillar: "incident", Kind: "investigate", Actor: tools.PlatformActor}
	const span = `"from":"2025-12-22T10:40:00Z","to":"2025-12-22T10:42:00Z","limit":5`
	calls := []struct{ tool, args, row, want string }{
		{toolmetricsquery.Name, `{"operation":"instant","query":"up","at":"2025-12-22T10:42:00Z","limit":5}`, "/prometheus/api/v1/query %s-metrics-query-http", "up{job=\"shop\"}\n  2025-12-22 10:42:00 1"},
		{toollogsquery.Name, `{"operation":"lines","query":"{job=\"shop\"}",` + span + `}`, "/loki/api/v1/query_range %s-logs-query-http", "{job=\"shop\"}\n  2025-12-22T10:41:00Z login with "},
		{tooltracesquery.Name, `{"operation":"tags",` + span + `}`, "/api/v2/search/tags %s-tool-traces-query", "resource.service.name"},
	}
	for _, tenant := range []string{"acme", "globex"} {
		ctx := tenantsfake.As(t.Context(), tenant)
		specs, err := p.reg.Specs(ctx, run)
		var names []string
		for _, s := range specs {
			names = append(names, s.Name)
		}
		if want := []string{toollogsquery.Name, toolmetricsquery.Name, tooltracesquery.Name}; err != nil || !slices.Equal(names, want) {
			t.Fatalf("a run of %s is offered %q, %v; want %q", tenant, names, err, want)
		}
		for _, c := range calls {
			r, err := p.reg.Invoke(ctx, run, &tools.InvokeRequest{Name: c.tool, Args: json.RawMessage(c.args)})
			if err != nil || r.Status != tools.OK || !strings.Contains(r.Body, c.want) || strings.Contains(r.Body, seed) || r.Reference == nil || r.Reference.Tool != c.tool {
				t.Errorf("%s for %s = %+v, %v; want %q in it, scrubbed", c.tool, tenant, r, err, c.want)
			}
			path, token, _ := strings.Cut(fmt.Sprintf(c.row, tenant), " ")
			if got, want := took(), []string{path + " Bearer " + token + " "}; !slices.Equal(got, want) {
				t.Errorf("%s for %s asked %q, want %q", c.tool, tenant, got, want)
			}
		}
		r, err := p.reg.Invoke(ctx, run, &tools.InvokeRequest{Name: toolmetricsquery.Name, Args: json.RawMessage(`{"operation":"instant","query":"up","at":"2025-12-22T10:42:00Z","limit":51}`)})
		if got := took(); err != nil || r.Status != tools.Refused || !strings.Contains(r.Body, "from 1 to 50") || len(got) != 0 {
			t.Errorf("a call past a bound = %+v, %v, and the store was asked %q", r, err, got)
		}
		var ends []string
		for _, rec := range p.records(t, tenant) {
			ends = append(ends, rec.Object+" "+rec.Detail["operation"]+" "+rec.Detail["status"])
		}
		if want := []string{"tool-metrics-query instant ok", "tool-logs-query lines ok", "tool-traces-query tags ok", "tool-metrics-query instant refused"}; !slices.Equal(ends, want) {
			t.Errorf("the chain of %s has %q, want %q", tenant, ends, want)
		}
	}
}
