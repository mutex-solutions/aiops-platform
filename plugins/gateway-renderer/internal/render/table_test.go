// SPDX-License-Identifier: Apache-2.0

package render

import (
	"net/http"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
)

// contract is the route table of 04-c3-agent-fleet-gateway.md §4.1 as the suite holds the
// gateway to it, written apart from Table, with a value in the place of each "*".
func contract() (out conformance.Table) {
	add := func(kind conformance.Kind, upstream, scope string, limit int64, calls ...string) {
		for _, c := range calls {
			method, path, _ := strings.Cut(c, " ")
			out.Routes = append(out.Routes, conformance.Route{Kind: kind, Method: method, Path: path, Upstream: upstream, Scope: scope, Limit: limit})
		}
	}
	out.Steering = http.Header{"X-Envoy-Retry-On": {"retriable-status-codes"}, "X-Envoy-Retriable-Status-Codes": {"429"}, "X-Envoy-Max-Retries": {"5"},
		"X-Envoy-Upstream-Rq-Timeout-Ms": {"300"}, "X-Envoy-Internal": {"true"}}
	const kib, mib = 1 << 10, 1 << 20
	add(conformance.Write, "metrics-store.distributor", "metrics:write", 100*mib, "POST /api/v1/push", "POST /otlp/v1/metrics")
	add(conformance.Write, "logs-store.distributor", "logs:write", 4*mib, "POST /loki/api/v1/push", "POST /otlp/v1/logs")
	add(conformance.Write, "traces-store.distributor", "traces:write", 20*mib, "POST /v1/traces")
	add(conformance.Write, "profiles-store.distributor", "profiles:write", 256*mib, "POST /push.v1.PusherService/Push", "POST /ingest")
	add(conformance.Read, "metrics-store.query", "metrics:read", 0, "GET /prometheus/api/v1/query?query=up", "POST /prometheus/api/v1/query_range", "POST /prometheus/api/v1/query_exemplars",
		"GET /prometheus/api/v1/labels", "GET /prometheus/api/v1/label/job/values", "POST /prometheus/api/v1/series", "GET /prometheus/api/v1/metadata", "GET /prometheus/api/v1/status/buildinfo")
	add(conformance.Read, "logs-store.query", "logs:read", 0, "GET /loki/api/v1/query", "GET /loki/api/v1/query_range?query=%7Bjob%3D%22a%22%7D", "GET /loki/api/v1/labels", "GET /loki/api/v1/label/job/values",
		"POST /loki/api/v1/series", "GET /loki/api/v1/patterns", "GET /loki/api/v1/index/stats", "GET /loki/api/v1/detected_fields", "GET /loki/api/v1/detected_field/level/values")
	add(conformance.Read, "traces-store.query", "traces:read", 0, "GET /api/search", "GET /api/v2/search/tags", "GET /api/v2/search/tag/resource.service.name/values", "GET /api/traces/0af7651916cd43dd8448eb211c80319c",
		"GET /api/v2/traces/0af7651916cd43dd8448eb211c80319c", "GET /api/metrics/query", "GET /api/metrics/query_range", "GET /api/echo")
	for _, call := range []string{"ProfileTypes", "LabelNames", "LabelValues", "SelectSeries", "SelectMergeStacktraces", "SelectHeatmap"} {
		add(conformance.Read, "profiles-store.query", "profiles:read", 0, "POST /querier.v1.QuerierService/"+call)
	}
	add(conformance.Rules, "metrics-store.ruler", "rules:read", 0, "GET /prometheus/config/v1/rules", "GET /prometheus/config/v1/rules/hosts/basics")
	add(conformance.Rules, "metrics-store.ruler", "rules:write", 0, "POST /prometheus/config/v1/rules/hosts", "DELETE /prometheus/config/v1/rules/hosts/basics")
	add(conformance.Rules, "metrics-store.alertmanager", "alerts:read", 0, "GET /api/v1/alerts", "GET /alertmanager/api/v2/alerts")
	add(conformance.Rules, "metrics-store.alertmanager", "alerts:write", 0, "POST /api/v1/alerts", "DELETE /api/v1/alerts", "POST /alertmanager/api/v2/silences")
	add(conformance.Fleet, "kernel-edge", "fleet", 8*mib, "POST /fleet/collector.v1.CollectorService/GetConfig", "POST /fleet/collector.v1.CollectorService/RegisterCollector", "POST /fleet/collector.v1.CollectorService/UnregisterCollector")
	add(conformance.Auth, "kernel-edge", "", 64*kib, "POST /v1/enrol", "POST /oauth2/token", "GET /.well-known/jwks.json")
	add(conformance.Admin, "metrics-store.compactor", "admin", 0, "POST /admin/metrics/compactor/delete_tenant", "GET /admin/metrics/compactor/delete_tenant_status")
	add(conformance.Admin, "metrics-store.ruler", "admin", 0, "POST /admin/metrics/ruler/delete_tenant_config")
	add(conformance.Admin, "metrics-store.alertmanager", "admin", 0, "POST /admin/metrics/multitenant_alertmanager/delete_tenant_config", "POST /admin/metrics/api/v1/alerts")
	add(conformance.Admin, "metrics-store.ruler", "admin", 0, "POST /admin/metrics/prometheus/config/v1/rules/watchdog")
	add(conformance.Admin, "metrics-store.distributor", "admin", 0, "GET /admin/metrics/runtime_config")
	add(conformance.Admin, "logs-store.compactor", "admin", 0, "DELETE /admin/logs/loki/api/v1/delete?request_id=1")
	add(conformance.Admin, "logs-store.distributor", "admin", 0, "GET /admin/logs/runtime_config")
	add(conformance.Admin, "traces-store.query", "admin", 0, "GET /admin/traces/api/overrides")
	add(conformance.Admin, "profiles-store.distributor", "admin", 0, "GET /admin/profiles/runtime_config")

	routes := out.Routes
	out.Routes = nil
	add("", "", "", 0, // outside the closed list, on the wrong method, or on the way to another path
		"POST /prometheus/api/v1/admin/tsdb/delete_series", "GET /prometheus/api/v1/query/x", "GET /prometheus/api/v1/label/a/b/values", "DELETE /prometheus/api/v1/query",
		"GET /prometheus/api/v1/rules", "POST /loki/api/v1/delete", "GET /loki/api/v1/tail", "GET /loki/api/v1/index/volume", "POST /querier.v1.QuerierService/Diff", "GET /api/search/../v1/push", "GET /api/traces/..%2f..%2fcompactor",
		"GET /prometheus/api/v1/label/..%2F..%2Fadmin/values", "GET /prometheus/api/v1/label/%2e%2e/%2e%2e/rules", "GET /prometheus/config/v1/rulesX",
		"POST /", "GET /index.html", "GET /ui/", "GET /querier.v1.QuerierService/Other", "POST /compactor/delete_tenant", "GET /runtime_config", "GET /api/overrides")
	out.Routes, out.Outside = routes, out.Routes
	return out
}
