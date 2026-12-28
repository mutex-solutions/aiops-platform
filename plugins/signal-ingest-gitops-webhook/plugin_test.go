// SPDX-License-Identifier: Apache-2.0

package signalingestgitopswebhook_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gitops "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-gitops-webhook"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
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

// MountSignals is the mount that step 5 of plugin check looks up by its name. In the payloads of
// both controllers the application has another name than the workload that it changed.
func MountSignals(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	where := []string{"namespace:prod/shop", "cluster:prod"}
	changes := []conformance.Landed{
		{Body: fixture(t, "template-synced"), Outcome: signals.Synced, Targets: append([]string{"workload:prod/shop/Deployment/cart-web"}, where...)},
		{Body: fixture(t, "template-failed"), Outcome: signals.Failed, Targets: where},
		{Body: fixture(t, "event-applied"), Outcome: signals.Synced, Targets: append([]string{"workload:prod/shop/Deployment/cart-web"}, where...)},
		{Body: fixture(t, "event-unhealthy"), Outcome: signals.Degraded, Targets: where[1:]},
		{Body: fixture(t, "event-failed"), Outcome: signals.Failed, Targets: where},
		{Body: fixture(t, "pipeline"), Outcome: signals.Degraded, Targets: []string{"service:prod//orders-db", "host:ext/db01.example.com"}},
	}
	foreign := [][]byte{[]byte(`{"schema":"change/2","app":"a","source":"ci","outcome":"synced"}`), []byte(`{"schema":"change/1","source":"ci","outcome":"synced"}`), []byte(`{"schema":"change/1","source":"ci","app":"a","outcome":"done"}`)}
	return conformance.Contribution(root.Plugin(gitops.Plugin, nil), conformance.Family{Changes: changes, Foreign: foreign}, conformance.Family{Suffix: "signed", Changes: changes, Foreign: foreign}), root
}

func site(t *testing.T) (f *fake.Fake, reg signals.Registry) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, gitops.Plugin, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(signals.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = signals.Key.Of(c); return nil }}))
	return f, reg
}

// What a controller sends again for one revision and outcome is one change, whatever its text, and
// the name of the application becomes a service only by the map of a tenant.
func TestOneChange(t *testing.T) {
	f, reg := site(t)
	ctx := tenantsfake.As(t.Context(), "acme")
	first, err := f.Deliver(ctx, "gitops-webhook", fixture(t, "event-applied"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.PutMap(ctx, signals.Map{Kind: signals.Labels, Labels: signals.LabelMap{{To: "service", From: []string{"app"}}}}); err != nil {
		t.Fatal(err)
	}
	again := strings.Replace(string(fixture(t, "event-applied")), "Deployment/shop/cart-web", "Service/shop/cart-web", 1)
	second, err := f.Deliver(ctx, "gitops-webhook", []byte(again))
	if err != nil || len(second.Signals) != 1 || second.Signals[0].ID != first.Signals[0].ID {
		t.Errorf("the second part of a change is the signal %+v, want that of the first, %+v; %v", second.Signals, first.Signals, err)
	}
	for _, r := range first.Signals[0].Targets {
		if r.Kind() == entity.Service {
			t.Errorf("the name of the application is taken for the service %s", r)
		}
	}
	named, err := f.Deliver(ctx, "gitops-webhook", fixture(t, "event-failed"))
	if err != nil || !strings.Contains(strings.Join(texts(named.Signals[0].Targets), " "), "service:prod/shop/shop%2Fpodinfo") {
		t.Errorf("with a map of the tenant the change is on %v, %v", named.Signals, err)
	}
}

// One revision that goes to one environment after the other is a change in each, also when the pipeline
// names no cluster.
func TestARevisionInTwoEnvironments(t *testing.T) {
	f, _ := site(t)
	ids := map[string]string{}
	for _, env := range []string{"staging", "prod"} {
		g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "gitops-webhook", []byte(`{"schema":"change/1","source":"ci","app":"cart","revision":"r1","outcome":"synced","service":"cart","env":"`+env+`"}`))
		if err != nil || len(g.Signals) != 1 || g.Signals[0].Canonical["env"] != env || len(g.Signals[0].Targets) != 1 {
			t.Fatalf("the change in %s is %+v, %v", env, g.Signals, err)
		}
		ids[g.Signals[0].ID] = env
	}
	if len(ids) != 2 {
		t.Errorf("the changes are %v, want one in each environment", ids)
	}
}

func texts(refs []entity.Ref) (out []string) {
	for _, r := range refs {
		out = append(out, r.String())
	}
	return out
}

// An event that reports no change is taken and says nothing. The controller looks again at each interval, and
// that would give a change of last week the time of now.
func TestAnEventThatIsNoChange(t *testing.T) {
	f, _ := site(t)
	for _, body := range [][]byte{fixture(t, "event-waiting"), fixture(t, "event-succeeded"), []byte(`{"involvedObject":{"kind":"GitRepository","namespace":"n","name":"a"},"severity":"info","reason":"NewArtifact","reportingController":"source-controller"}`)} {
		if g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "gitops-webhook", body); err != nil || len(g.Signals) != 0 {
			t.Errorf("%.60s gives %+v, %v; want nothing", body, g.Signals, err)
		}
	}
}

// An object of no namespace makes a change too, of no workload.
func TestAChangeOfTheWholeCluster(t *testing.T) {
	f, _ := site(t)
	body := strings.Replace(string(fixture(t, "event-succeeded")), "Reconciliation finished in 1.2s, next run in 10m0s", "ClusterRole/reader configured", 1)
	g, err := f.Deliver(tenantsfake.As(t.Context(), "acme"), "gitops-webhook", []byte(body))
	if err != nil || len(g.Signals) != 1 || strings.Join(texts(g.Signals[0].Targets), " ") != "namespace:prod/shop cluster:prod" {
		t.Errorf("the change is %+v, %v", g.Signals, err)
	}
}

// The controller signs the body with the secret that it shares with the tenant.
func TestTheSignedRoute(t *testing.T) {
	f, reg := site(t)
	_, token, err := reg.CreateToken(tenantsfake.As(t.Context(), "acme"), "controller")
	if err != nil {
		t.Fatal(err)
	}
	f.Secret("acme", "gitops-webhook/signed", []byte("between us"))
	body := fixture(t, "event-applied")
	mac := hmac.New(sha256.New, []byte("between us"))
	mac.Write(body)
	for header, want := range map[string]int{"sha256=" + hex.EncodeToString(mac.Sum(nil)): 200, "sha256=00": 401, "": 401} {
		r := httptest.NewRequest("POST", "/v1/ingest/gitops-webhook/signed/"+token, strings.NewReader(string(body)))
		r.Header.Set("X-Signature", header)
		if w := f.Do(r); w.Code != want {
			t.Errorf("with the signature %q the answer is %d, want %d", header, w.Code, want)
		}
	}
}
