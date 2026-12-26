// SPDX-License-Identifier: Apache-2.0

package render

// Kind says how the gateway treats a route (04-c3-agent-fleet-gateway.md §4.1).
type Kind int

const (
	// Read is a query route. Its 401 and 403 stay as they are, and a token of the scope
	// admin may name several tenants.
	Read Kind = iota
	// Write is a route of the agents' writers. A 401 or 403 of the gateway is answered as
	// 503 with Retry-After, because a writer drops what a 4xx refuses.
	Write
	// Rules is a route of the rulers and the alert router.
	Rules
	// Fleet is a route of the collector API. The token is forwarded.
	Fleet
	// Auth takes no token of the gateway. No tenant header passes it.
	Auth
	// Admin is a route of the internal listener, for tokens of the admin issuer only. The
	// path loses its prefix /admin/<backend>.
	Admin
)

// Route is one line of the route table.
type Route struct {
	// Group names the route in the access log, from which the ingest SLO is counted by
	// group and response class (00-decisions.md §5.5).
	Group string
	Kind  Kind
	// Path is a path of which a segment "*" is any one segment, and "**" at its end
	// anything below.
	Path string
	// Methods are the methods that are routed; none is every method.
	Methods []string
	// Upstream is the component that answers, a key of Input.Upstreams.
	Upstream string
	// Scope is the scope that the token must hold; empty on Auth alone.
	Scope string
	// MaxBody is the largest declared body in bytes; 0 leaves the limit to the upstream. A
	// body with no declared length passes, since a 4xx at the agent is data loss.
	MaxBody int64
	// Flood puts the route behind the flood guard.
	Flood bool
}

// The components of the table. Edge is the edge role of the kernel.
const (
	MetricsWrite = "metrics-store.distributor"
	MetricsQuery = "metrics-store.query"
	MetricsRules = "metrics-store.ruler"
	Alerts       = "metrics-store.alertmanager"
	MetricsAdmin = "metrics-store.compactor"
	LogsWrite    = "logs-store.distributor"
	LogsQuery    = "logs-store.query"
	LogsAdmin    = "logs-store.compactor"
	TracesWrite  = "traces-store.distributor"
	TracesQuery  = "traces-store.query"
	ProfileWrite = "profiles-store.distributor"
	ProfileQuery = "profiles-store.query"
	Edge         = "kernel-edge"
)

const mib = 1 << 20

// Table returns the route table of 04-c3-agent-fleet-gateway.md §4.1. The two limits that
// the table leaves to S7 are those of the pinned distributors: 20 MiB, the default of the
// OTLP over HTTP receiver that the traces store v3.1.1 links (confighttp v0.153.0,
// max_request_body_size), and 256 MiB, the default of the profiles store v2.4.3
// (-distributor.ingestion-body-limit-mb).
//
// The Read routes are the closed list. ADR-053 owns it: a path is added there first.
func Table() []Route {
	get, post, both := []string{"GET"}, []string{"POST"}, []string{"GET", "POST"}
	var out []Route
	add := func(r Route, paths ...string) {
		for _, p := range paths {
			r.Path = p
			out = append(out, r)
		}
	}
	add(Route{Group: "metrics-write", Kind: Write, Methods: post, Upstream: MetricsWrite, Scope: "metrics:write", MaxBody: 100 * mib}, "/api/v1/push", "/otlp/v1/metrics")
	add(Route{Group: "logs-write", Kind: Write, Methods: post, Upstream: LogsWrite, Scope: "logs:write", MaxBody: 4 * mib}, "/loki/api/v1/push", "/otlp/v1/logs")
	add(Route{Group: "traces-write", Kind: Write, Methods: post, Upstream: TracesWrite, Scope: "traces:write", MaxBody: 20 * mib}, "/v1/traces")
	add(Route{Group: "profiles-write", Kind: Write, Methods: post, Upstream: ProfileWrite, Scope: "profiles:write", MaxBody: 256 * mib}, "/push.v1.PusherService/Push", "/ingest")

	add(Route{Group: "metrics-read", Methods: both, Upstream: MetricsQuery, Scope: "metrics:read"},
		"/prometheus/api/v1/query", "/prometheus/api/v1/query_range", "/prometheus/api/v1/query_exemplars", "/prometheus/api/v1/labels",
		"/prometheus/api/v1/label/*/values", "/prometheus/api/v1/series", "/prometheus/api/v1/metadata", "/prometheus/api/v1/status/buildinfo")
	add(Route{Group: "logs-read", Methods: both, Upstream: LogsQuery, Scope: "logs:read"},
		"/loki/api/v1/query", "/loki/api/v1/query_range", "/loki/api/v1/labels", "/loki/api/v1/label/*/values", "/loki/api/v1/series",
		"/loki/api/v1/patterns", "/loki/api/v1/index/stats", "/loki/api/v1/detected_fields", "/loki/api/v1/detected_field/*/values")
	add(Route{Group: "traces-read", Methods: get, Upstream: TracesQuery, Scope: "traces:read"},
		"/api/search", "/api/v2/search/tags", "/api/v2/search/tag/*/values", "/api/traces/*", "/api/v2/traces/*", "/api/metrics/query", "/api/metrics/query_range", "/api/echo")
	for _, call := range []string{"ProfileTypes", "LabelNames", "LabelValues", "SelectSeries", "SelectMergeStacktraces", "SelectHeatmap"} {
		add(Route{Group: "profiles-read", Methods: post, Upstream: ProfileQuery, Scope: "profiles:read"}, "/querier.v1.QuerierService/"+call)
	}

	add(Route{Group: "rules", Kind: Rules, Methods: get, Upstream: MetricsRules, Scope: "rules:read"}, "/prometheus/config/v1/rules", "/prometheus/config/v1/rules/**")
	add(Route{Group: "rules", Kind: Rules, Methods: []string{"POST", "DELETE"}, Upstream: MetricsRules, Scope: "rules:write"}, "/prometheus/config/v1/rules", "/prometheus/config/v1/rules/**")
	add(Route{Group: "alerts", Kind: Rules, Methods: get, Upstream: Alerts, Scope: "alerts:read"}, "/api/v1/alerts", "/alertmanager/**")
	add(Route{Group: "alerts", Kind: Rules, Methods: []string{"POST", "DELETE"}, Upstream: Alerts, Scope: "alerts:write"}, "/api/v1/alerts", "/alertmanager/**")

	add(Route{Group: "fleet", Kind: Fleet, Methods: post, Upstream: Edge, Scope: "fleet", MaxBody: 8 * mib}, "/fleet/collector.v1.CollectorService/*")
	add(Route{Group: "auth", Kind: Auth, Methods: post, Upstream: Edge, MaxBody: 64 << 10, Flood: true}, "/v1/enrol", "/oauth2/token")
	add(Route{Group: "auth", Kind: Auth, Methods: get, Upstream: Edge, MaxBody: 64 << 10}, "/.well-known/jwks.json")

	admin := func(upstream string, paths ...string) {
		add(Route{Group: "admin", Kind: Admin, Upstream: upstream, Scope: "admin"}, paths...)
	}
	admin(MetricsAdmin, "/admin/metrics/compactor/delete_tenant", "/admin/metrics/compactor/delete_tenant_status")
	// The rule of the beat and the configuration of a tenant's alert router (ADR-021). The namespace is
	// the one of the beat alone, so a token of an administrator writes no other rule.
	admin(MetricsRules, "/admin/metrics/ruler/delete_tenant_config", "/admin/metrics/prometheus/config/v1/rules/watchdog")
	admin(Alerts, "/admin/metrics/multitenant_alertmanager/delete_tenant_config", "/admin/metrics/api/v1/alerts")
	admin(MetricsWrite, "/admin/metrics/runtime_config")
	admin(LogsAdmin, "/admin/logs/loki/api/v1/delete")
	admin(LogsWrite, "/admin/logs/runtime_config")
	admin(TracesQuery, "/admin/traces/api/overrides")
	admin(ProfileWrite, "/admin/profiles/runtime_config")
	return out
}
