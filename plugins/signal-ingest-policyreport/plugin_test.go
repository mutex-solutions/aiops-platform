// SPDX-License-Identifier: Apache-2.0

package signalingestpolicyreport_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	policyreport "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-policyreport"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestConformance(t *testing.T) { conformance.Run(t, MountSignals) }

// MountSignals is the mount that step 5 of plugin check looks up by its name.
func MountSignals(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	odd := func(from, to string) []byte {
		return []byte(strings.Replace(string(fixture(t, "wgpolicy-fail")), from, to, 1))
	}
	return conformance.Contribution(root.Plugin(policyreport.Plugin, nil), conformance.Family{Firing: fixture(t, "wgpolicy-fail"), Resolved: fixture(t, "wgpolicy-pass"),
		Complete: fixture(t, "wgpolicy-fail"), Partial: fixture(t, "wgpolicy-partial"),
		Foreign: [][]byte{odd("findings/1", "findings/2"), odd("wgpolicy", "native"), odd(`"scanner":"kyverno"`, `"scanner":""`), odd("2026-01-02T03:00:00Z", "0001-01-01T00:00:00Z"), odd(`"result":"fail"`, `"result":"bad"`),
			[]byte(strings.Replace(string(fixture(t, "kubescape")), `"failed"`, `"odd"`, 1)), []byte(strings.Replace(string(fixture(t, "index")), `"pay"`, `7`, 1))}}), root
}

func read(t *testing.T, body []byte) signals.Group {
	t.Helper()
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, policyreport.Plugin)
	g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "policyreport", body)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func say(g signals.Group) (out []string) {
	for _, s := range g.Signals {
		out = append(out, strings.Join([]string{string(s.State), s.Finding.Rule, s.Finding.Result, s.Finding.Resource, s.Severity}, " "))
	}
	return out
}

func TestTheResultsOfEachFormat(t *testing.T) {
	for name, want := range map[string][]string{
		"wgpolicy-fail": {"firing disallow-latest-tag/require-image-tag fail shop/Deployment/cart-web warning", "firing require-run-as-nonroot/run-as-non-root fail shop/Deployment/cart-web warning"},
		"wgpolicy-pass": {"resolved disallow-latest-tag/require-image-tag pass shop/Deployment/cart-web warning", "resolved require-run-as-nonroot/run-as-non-root skip shop/Deployment/cart-web warning"},
		"openreports":   {"firing require-ns-labels/check-team fail /Namespace/shop warning", "firing require-ns-labels/check-team fail /Namespace/pay warning"},
		"kubescape": {"firing C-0016 fail shop/Deployment/cart-web warning", "resolved C-0017 pass shop/Deployment/cart-web warning", "resolved C-0018 skip shop/Deployment/cart-web warning",
			"firing C-0069 fail /Node/node-1 warning"},
	} {
		if got := say(read(t, fixture(t, name))); !reflect.DeepEqual(got, want) {
			t.Errorf("%s gives\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// The payload that names the scopes has no finding and lists all of them.
func TestTheIndex(t *testing.T) {
	g := read(t, fixture(t, "index"))
	if !g.CompleteSnapshot || len(g.Signals) != 0 || !reflect.DeepEqual(g.Snapshot.Scopes, []string{"_cluster", "pay", "shop"}) || g.Snapshot.Scope != signals.IndexScope || g.Snapshot.Cluster != "prod" {
		t.Errorf("the index gives %+v", g)
	}
}

// Two results of one rule on one resource are one finding, and the worse result stands: a pass
// beside a failure closes nothing.
func TestTheWorseOfTwoResults(t *testing.T) {
	const item = `{"metadata":{"namespace":"shop"},"scope":{"kind":"Pod","name":"a"},"results":[{"policy":"p","rule":"r","result":"X"},{"policy":"p","rule":"r","result":"Y"}]}`
	for _, c := range [][3]string{{"fail", "pass", "fail"}, {"pass", "fail", "fail"}, {"skip", "pass", "pass"}, {"error", "pass", "error"}, {"warn", "error", "error"}} {
		body := `{"schema":"findings/1","cluster":"c","scanner":"s","scope":"shop","takenAt":"2026-01-02T03:00:00Z","format":"wgpolicy","items":[` + strings.NewReplacer(`"X"`, `"`+c[0]+`"`, `"Y"`, `"`+c[1]+`"`).Replace(item) + `]}`
		if g := read(t, []byte(body)); len(g.Signals) != 1 || g.Signals[0].Finding.Result != c[2] || g.Signals[0].Finding.Resource != "shop/Pod/a" {
			t.Errorf("%s and %s are %v, want %s", c[0], c[1], say(g), c[2])
		}
	}
}
