// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the correlator definition (07-c4-plugin-sdk.md section 8.2):
// the labels of an alert give the key of the first rung of the ladder that holds, the priority
// only rises with what is declared, and the listeners of the hook choose the key and no more. The
// package imports the standard library, sdk/kernel, definitions and the fake of tenants only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"testing"

	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// node is the first part of a host that is a node of a cluster.
var node = entity.HostForms()[2]

// Mount mounts the implementation under test, for which no incident is open, on a root of its own
// and returns its fiber and the root. Run calls it once per case.
type Mount func(t *testing.T) (*kernel.Fiber, *kernel.Root)

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	rec := deftest.Ran(t, "correlator", "obligations", "guard")
	for name, run := range map[string]func(t *testing.T, c correlator.Correlator, f *kernel.Fiber, r *kernel.Root){
		"ladder": func(t *testing.T, c correlator.Correlator, _ *kernel.Fiber, _ *kernel.Root) {
			for _, a := range []struct {
				labels map[string]string
				want   string
			}{
				{map[string]string{"service": "payments", "env": "prod", "cluster": "c1", "namespace": "shop", "workload_kind": "Deployment", "workload": "web"}, "service:prod/shop/payments"},
				{map[string]string{"service": "payments", "cluster": "c1"}, "service:c1//payments"},
				{map[string]string{"cluster": "c1", "namespace": "shop", "workload_kind": "Deployment", "workload": "web"}, "workload:c1/shop/Deployment/web"},
				{map[string]string{"fleet_collector_id": "acme.7f3c"}, "host:agent/acme.7f3c"},
				{map[string]string{"cluster": "c1", "node": "n1"}, "host:" + node + "/c1/n1"},
				{map[string]string{"host_id": "db01"}, "host:ext/db01"},
				{map[string]string{"rule_id": "x", "cluster": "c1", "namespace": "shop"}, "namespace:c1/shop"},
				{map[string]string{"rule_id": "x", "cluster": "c1"}, "cluster:c1"},
			} {
				asked := alert(a.want, a.labels)
				asked.Signal.RuleID = a.labels["rule_id"]
				got, err := c.Correlate(as(t), asked)
				if err != nil || got.Key.String() != a.want || got.Rule == "" || got.Priority == "" || got.Fingerprint == "" {
					t.Errorf("correlator/ladder: the labels %v give %+v, %v; want the key %s", a.labels, got, err, a.want)
				}
			}
		},
		"unmapped": func(t *testing.T, c correlator.Correlator, _ *kernel.Fiber, _ *kernel.Root) {
			// Nothing names the alert: neither its job nor its name is an identity, and where it is
			// says not what it is about.
			seen := map[entity.Ref]bool{}
			for i, labels := range []map[string]string{{"component": "x"}, {"component": "x"}, {"cluster": "c1", "namespace": "shop"}, {"host_name": "db01"}} {
				a := alert(string(rune('a'+i)), labels)
				a.Signal.Labels = map[string]string{"job": "node", "alertname": "A"}
				got, err := c.Correlate(as(t), a)
				if err != nil || got.Key.Kind() != entity.Unmapped || seen[got.Key] || got.Policy != "on-demand" {
					t.Errorf("correlator/unmapped: an alert with the labels %v gives %+v, %v; want a key of its own, on demand", labels, got, err)
				}
				seen[got.Key] = true
			}
		},
		"no-incident": func(t *testing.T, c correlator.Correlator, _ *kernel.Fiber, _ *kernel.Root) {
			beat := alert("w", map[string]string{"service": "cart"})
			beat.Signal.Labels = map[string]string{"alertname": "Watchdog"}
			if got, err := c.Correlate(as(t), beat); err != nil || got.Key != (entity.Ref{}) {
				t.Errorf("correlator/no-incident: the beat of the dead-man watch gives %+v, %v; want no key", got, err)
			}
			over := alert("o", map[string]string{"service": "cart"})
			over.Signal.State = signals.Resolved
			if got, err := c.Correlate(as(t), over); err != nil || got.Key.String() != "service://cart" || got.Rule != correlator.Ended {
				t.Errorf("correlator/no-incident: an alert that is over and that nobody has gives %+v, %v; want its key and the rule %s", got, err, correlator.Ended)
			}
		},
		"priority": func(t *testing.T, c correlator.Correlator, _ *kernel.Fiber, _ *kernel.Root) {
			// A higher criticality never lowers it, and neither does a graver severity.
			rises := func(what string, each []string, ask func(string) correlator.Alert) {
				last := ""
				for _, word := range slices.Backward(each) {
					got, err := c.Correlate(as(t), ask(word))
					if err != nil || !slices.Contains([]string{"P1", "P2", "P3", "P4"}, got.Priority) || got.Basis == "" || correlator.Higher(got.Priority, last) != got.Priority {
						t.Errorf("correlator/priority: %s %s gives %+v, %v, after %s", what, word, got, err, last)
					}
					last = got.Priority
				}
			}
			for _, kind := range signals.SignalTypes() {
				rises(kind+" on an entity that is", signals.CriticalityWords(), func(word string) correlator.Alert {
					a := alert(kind+word, map[string]string{"service": kind + word})
					a.Signal.SignalType, a.Criticality = kind, func(entity.Ref) string { return word }
					return a
				})
			}
			rises("no type and the severity", signals.SeverityWords(), func(word string) correlator.Alert {
				a := alert(word, map[string]string{"service": word})
				a.Signal.Severity = word
				return a
			})
		},
		"hook": func(t *testing.T, c correlator.Correlator, _ *kernel.Fiber, r *kernel.Root) {
			storm, _ := entity.New(entity.Storm, "now")
			var saw []correlator.Placing
			failing := errors.New("the listener cannot tell")
			listen := func(stage string, fn kernel.WaterfallListener[correlator.Placing, correlator.Place]) {
				deftest.Active(t, r.Plugin(deftest.Plugin("conformance/"+stage, nil, nil, []kernel.HookUse{correlator.Correlate.Use(stage)},
					func(c *kernel.Context) error { correlator.Correlate.On(c, stage, fn); return nil }), nil))
			}
			listen("fold", func(_ context.Context, a correlator.Placing, next kernel.Next[correlator.Place]) (correlator.Place, error) {
				saw = append(saw, a)
				return next()
			})
			listen("storm", func(_ context.Context, a correlator.Placing, next kernel.Next[correlator.Place]) (correlator.Place, error) {
				switch a.Signal.SourceID {
				case "joins":
					return correlator.Place{Key: storm, Rule: correlator.Storm}, nil
				case "fails":
					return correlator.Place{}, failing
				case "nowhere":
					return correlator.Place{}, nil
				}
				return next()
			})
			labels := map[string]string{"service": "cart"}
			calm, err := c.Correlate(as(t), alert("calm", labels))
			got, err2 := c.Correlate(as(t), alert("joins", labels))
			if err != nil || err2 != nil || len(saw) != 1 || saw[0].Key != calm.Key || saw[0].Holder != (entity.Ref{}) || calm.Key.String() != "service://cart" {
				t.Fatalf("correlator/hook: the later stage saw %+v; the alerts give %+v, %v and %+v, %v", saw, calm, err, got, err2)
			}
			if got.Key != storm || got.Rule != correlator.Storm || got.Policy != "never" || got.Priority != calm.Priority || got.Fingerprint == calm.Fingerprint {
				t.Errorf("correlator/hook: a listener that answers %s gives %+v; want its key and its rule, and the priority of the alert", storm, got)
			}
			if _, err := c.Correlate(as(t), alert("fails", labels)); !errors.Is(err, failing) {
				t.Errorf("correlator/hook: a listener that fails gives %v", err)
			}
			if got, err := c.Correlate(as(t), alert("nowhere", labels)); err == nil {
				t.Errorf("correlator/hook: a listener took the alert from every incident: %+v", got)
			}
		},
		"refusals": func(t *testing.T, c correlator.Correlator, f *kernel.Fiber, r *kernel.Root) {
			if _, err := c.Correlate(t.Context(), alert("a", nil)); !errors.Is(err, tenants.ErrNoTenant) {
				t.Errorf("correlator/refusals: a call with no handle: %v, want tenants.ErrNoTenant", err)
			}
			ended, cancel := context.WithCancel(as(t))
			cancel()
			if _, err := c.Correlate(ended, alert("a", nil)); !errors.Is(err, context.Canceled) {
				t.Errorf("correlator/refusals: a call under an ended context: %v", err)
			}
			deftest.Dispose(t, r, f)
			if _, err := c.Correlate(as(t), alert("a", nil)); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("correlator/refusals: a call after the provider was disposed: %v, want kernel.ErrInactive", err)
			}
		},
	} {
		rec.Run(t, name, func(t *testing.T) {
			f, root := mount(t)
			if err := root.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			deftest.Active(t, f)
			_, _, c := deftest.Consume(t, root, correlator.Key)
			run(t, c, f, root)
		})
	}
}

func as(t *testing.T) context.Context { return tenantsfake.As(t.Context(), "acme") }

func alert(source string, labels map[string]string) correlator.Alert {
	return correlator.Alert{Signal: signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: source, IdempotencyKey: source}, ID: source, Row: "sender",
		Canonical: labels, Severity: "warning", Pillar: "incident"}, Criticality: func(entity.Ref) string { return "" }}
}
