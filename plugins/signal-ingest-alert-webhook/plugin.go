// SPDX-License-Identifier: Apache-2.0

// Package signalingestalertwebhook is the row signal-ingest-alert-webhook of aiops-datasources: the
// contribution to signals that reads the webhooks of an alert router, in version 4 of its format,
// and of the alerting of a dashboard server, in version 1 of the format that it derives from it
// (05-c3-pillars.md section 3; 06-c3-chatops-oncall.md section 8). It reads and does nothing else:
// signal-core takes the request and asks for the job.
//
// The alert router posts to /v1/ingest/<row> with the token of the tenant. The dashboard server
// posts to /v1/ingest/<row>/dashboard with the token, and signs: its contact point has the secret
// that the tenant keeps for signal-core under signing-key.<row>.dashboard, and names TimeHeader as
// the header of its timestamp.
package signalingestalertwebhook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the row registers under.
const (
	ID   = "aiops/signal-ingest-alert-webhook"
	Name = "alert-webhook"
)

// The header of the signature is the one that the dashboard server uses unless it is told
// otherwise. It sends the time only in a header that its contact point names.
const (
	SignatureHeader = "X-Grafana-Alerting-Signature"
	TimeHeader      = "X-Alerting-Timestamp"
)

// The families, and the version of the format of each.
const (
	router    = "alert-router"
	dashboard = "dashboard-alerting"

	routerVersion    = "4"
	dashboardVersion = "1"
)

// labels is the map of both families: the names of the platform, which its own rules use, and those
// that exporters and collectors give to the same things.
func labels() signals.LabelMap {
	return append(signals.SameNames(),
		signals.Rule{To: "service", From: []string{"service", "service_name", "app_kubernetes_io_name", "app.kubernetes.io/name", "label_app_kubernetes_io_name"}},
		signals.Rule{To: "component", From: []string{"component", "app_kubernetes_io_component", "app.kubernetes.io/component"}},
		signals.Rule{To: "resource", From: []string{"pod", "instance", "k8s_pod_name"}},
		signals.Rule{To: "cluster", From: []string{"cluster", "k8s_cluster_name", "k8s.cluster.name"}},
		signals.Rule{To: "namespace", From: []string{"namespace", "k8s_namespace_name", "k8s.namespace.name"}},
		signals.Rule{To: "node", From: []string{"node", "k8s_node_name", "k8s.node.name"}},
		signals.Rule{To: "env", From: []string{"env", "environment", "deployment_environment", "deployment_environment_name", "deployment.environment.name"}},
		signals.Rule{To: "host_name", From: []string{"host_name", "host.name"}},
		signals.Rule{To: "host_id", From: []string{"host_id", "host.id"}},
	)
}

// Config is the row config, which has none: the formats and the headers are those of the senders.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{signals.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return signals.Key.Of(c).Register(c, Name, signals.Reader(c, &signals.RouteList{Routes: []signals.Route{
			{Family: router, Auth: signals.Bearer(), DefaultLabelMap: labels()},
			{Suffix: "dashboard", Family: dashboard, Auth: signals.HMAC(signals.Signature{Header: SignatureHeader, TimeHeader: TimeHeader, Window: 5 * time.Minute}), DefaultLabelMap: labels()},
		}}, parse))
	},
})

// payload is what both senders post; the second one adds the fields from OrgID on.
type payload struct {
	Version         string  `json:"version"`
	TruncatedAlerts int     `json:"truncatedAlerts"`
	Alerts          []alert `json:"alerts"`
	OrgID           int64   `json:"orgId"`
}

type alert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
	PanelURL     string            `json:"panelURL"`
	DashboardURL string            `json:"dashboardURL"`
}

func parse(raw *signals.RawGroup) (*signals.Parsed, error) {
	var p payload
	if err := signals.Decode(raw.Body, &p); err != nil {
		return nil, err
	}
	want := routerVersion
	if raw.Family == dashboard {
		want = dashboardVersion
	}
	if p.Version != want {
		return nil, fmt.Errorf("%w: its version is not %q, that of the family %s", signals.ErrPayload, want, raw.Family)
	}
	out := &signals.Parsed{Truncated: p.TruncatedAlerts}
	for i, a := range p.Alerts {
		s := signals.Signal{Kind: signals.Alert, State: signals.State(a.Status), SourceID: a.Fingerprint, Labels: a.Labels, Annotations: a.Annotations, StartsAt: a.StartsAt.UTC(), URL: a.GeneratorURL}
		switch s.State {
		case signals.Firing: // its endsAt is when the router would give it up
		case signals.Resolved:
			s.EndsAt = a.EndsAt.UTC()
		default:
			return nil, fmt.Errorf("%w: alerts[%d] neither fires nor is resolved", signals.ErrPayload, i)
		}
		if s.SourceID == "" {
			s.SourceID = fingerprint(a.Labels)
		}
		if raw.Family == dashboard { // an organisation has rules of its own, which may have the labels of another's
			s.SourceID = fmt.Sprintf("%d/%s", p.OrgID, s.SourceID)
			if at := slices.IndexFunc([]string{a.PanelURL, a.DashboardURL}, func(u string) bool { return u != "" }); at >= 0 {
				s.URL = []string{a.PanelURL, a.DashboardURL}[at]
			}
		}
		// The time is the start of the alert, so each time that it fires is one occurrence.
		s.IdempotencyKey = s.SourceID + "@" + s.StartsAt.Format(time.RFC3339Nano)
		out.Signals = append(out.Signals, s)
	}
	return out, nil
}

// fingerprint is the id of an alert whose sender gives none: the labels are its identity.
func fingerprint(labels map[string]string) string {
	b, _ := json.Marshal(labels) // with sorted keys
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}
