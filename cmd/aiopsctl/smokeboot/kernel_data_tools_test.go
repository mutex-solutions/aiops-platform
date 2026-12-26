// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	changehub "github.com/mutex-solutions/aiops-platform/plugins/change-hub"
	contentrow "github.com/mutex-solutions/aiops-platform/plugins/content"
	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	gitopswebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-gitops-webhook"
	toolchangelookup "github.com/mutex-solutions/aiops-platform/plugins/tool-change-lookup"
	tooloncallwho "github.com/mutex-solutions/aiops-platform/plugins/tool-oncall-who"
	toolrunbookfetch "github.com/mutex-solutions/aiops-platform/plugins/tool-runbook-fetch"
	toolsrow "github.com/mutex-solutions/aiops-platform/plugins/tools"
	approvalfake "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	oncallfake "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	secretsdef "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// forge serves one repository of runbooks over TLS to whoever has the token of acme.
func forge(t *testing.T) (srv *httptest.Server, asked func() int) {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	const text = "---\nmatch: {service: cart}\n---\n# When the cart fails\n\nLook at the queue first.\n"
	if err := w.WriteHeader(&tar.Header{Name: "docs-main/runbooks/cart.md", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(text))}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	n := 0
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer token-of-acme" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(b.Bytes())
	}))
	t.Cleanup(srv.Close)
	return srv, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// TestKernelDataToolsOnDSN: over the real rows of the ledger, the incidents, the content, the on-call
// providers, the secrets, the dialer and the dispatcher, a run of each tenant reads the changes of its
// own incident and namespace, the runbooks of the bundles and those of its own repository, read with its
// own secret, and who is on call where a provider is there for the tenant. Nothing of another tenant
// is in an answer, and each call is on the chain of the tenant.
func TestKernelDataToolsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	stateful := append(append([]kernel.Plugin{}, pagingRows...), changehub.New())
	s := newSecretsSite(t, append(append([]kernel.Plugin{}, signalStateful...), stateful...)...)
	s.launcher.Flags = map[string]string{"role": "all"}
	s.launcher.Carry(launch.Carried{Owner: "aiops-datasources", Files: map[string][]byte{"runbooks/host.md": []byte("# Host runbook\n\nAsk first what changed.\n")}})
	_, floor := approvalfake.New()
	kerneltest.Mount(s.root, floor)
	p := newSignalProcess(t, s, alertwebhook.Plugin, stateful...)
	srv, asked := forge(t)
	tenants := []string{"acme", "globex"}
	for _, tenant := range tenants { // both name the repository, and one has the credential for it
		s.directory.Bind(tenant, tenant+"#viewer", "viewer")
		sources, err := json.Marshal(map[string]any{"sources": []any{map[string]any{"name": "docs", "archive": srv.URL + "/main.tar.gz", "directory": "runbooks", "pages": "https://git.example.com/docs/main/",
			"auth": map[string]any{"secret": "forge"}, "ca": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))}}})
		if err != nil {
			t.Fatal(err)
		}
		s.directory.Config("", tenant, string(sources))
	}
	var reg tools.Registry
	var calls oncallproviders.Registry
	var inc incidents.Incidents
	for _, plugin := range []kernel.Plugin{piipseudonym.Plugin, toolsrow.Plugin, dialerguarded.Plugin, contentrow.Plugin, toolchangelookup.Plugin, toolrunbookfetch.Plugin, tooloncallwho.Plugin} {
		s.mount(plugin, nil, moduleOf(t, plugin))
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/operator", Inject: []kernel.Dep{kernel.Need(secretsdef.AdminKey), kernel.Need(tools.Key), kernel.Need(oncallproviders.Key), kernel.Need(incidents.Key)}, Apply: func(c *kernel.Context, _ any) error {
		reg, calls, inc = tools.Key.Of(c), oncallproviders.Key.Of(c), incidents.Key.Of(c)
		return secretsdef.AdminKey.Of(c).Put(tenantsfake.As(t.Context(), "acme"), contentrow.ID, "forge", []byte("token-of-acme"))
	}}))
	const pipeline = "signal-ingest-gitops-webhook"
	if err := errors.Join(s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: pipeline}).Plugin(gitopswebhook.Plugin, nil).Await(t.Context()), s.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}

	names := []string{toolchangelookup.Name, toolrunbookfetch.Name, tooloncallwho.Name}
	run := func(tenant, subject string) tools.Run {
		return tools.Run{ID: "r-1", Pillar: "incident", Kind: "investigate", Actor: tools.PlatformActor, Tools: names, Subject: subject}
	}
	offered := func(tenant string) (out []string) {
		t.Helper()
		specs, err := reg.Specs(tenantsfake.As(t.Context(), tenant), run(tenant, ""))
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range specs {
			out = append(out, x.Name)
		}
		return out
	}
	call := func(tenant, subject, name, args string) *tools.InvokeResult {
		t.Helper()
		r, err := reg.Invoke(tenantsfake.As(t.Context(), tenant), run(tenant, subject), &tools.InvokeRequest{Name: name, Args: json.RawMessage(args)})
		if err != nil {
			t.Fatalf("%s for %s: %v", name, tenant, err)
		}
		return r
	}
	for _, tenant := range tenants {
		if got, want := offered(tenant), []string{toolchangelookup.Name, toolrunbookfetch.Name}; !slices.Equal(got, want) {
			t.Errorf("with no on-call provider a run of %s is offered %q, want %q", tenant, got, want)
		}
	}

	// The ledger and the incidents.
	post := func(path, token string, body []byte) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		res := p.web.Do(httpdef.Public, r)
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s is answered %d", path, res.StatusCode)
		}
	}
	subjects := map[string]string{}
	for _, tenant := range tenants {
		token := p.token(t, tenant)
		post("/v1/ingest/"+pipeline, token, []byte(`{"schema":"change/1","source":"pipeline","app":"of-`+tenant+`","revision":"1.8.2","outcome":"synced","cluster":"prod","namespace":"shop","service":"cart","at":"2026-01-02T03:00:00Z"}`))
		p.until("the change of "+tenant, func() bool {
			var n int
			return p.admin.QueryRow(t.Context(), "SELECT count(*) FROM change_hub.external_change WHERE tenant_id = $1", tenant).Scan(&n) == nil && n == 1
		})
		post("/v1/ingest/alert-webhook", token, alertsPayload("cart", 0, map[string]string{"alertname": "HighErrorRate", "severity": "warning", "service": "cart", "namespace": "shop", "cluster": "prod"}))
		p.until("the incident of "+tenant, func() bool {
			all, err := inc.List(tenantsfake.As(t.Context(), tenant), incidents.Filter{})
			if err == nil && len(all) == 1 {
				subjects[tenant] = incidents.Subject(all[0].ID)
			}
			return subjects[tenant] != ""
		})
	}
	const namespace = `{"operation":"namespace","cluster":"prod","namespace":"shop","from":"2026-01-02T00:00:00Z","to":"2026-01-03T00:00:00Z","limit":10}`
	for i, tenant := range tenants {
		other := tenants[1-i]
		for args, match := range map[string]string{`{"operation":"incident"}`: ": same key, by pipeline", namespace: ": by pipeline"} {
			r := call(tenant, subjects[tenant], toolchangelookup.Name, args)
			if r.Status != tools.OK || !strings.Contains(r.Body, match) || !strings.Contains(r.Body, "of-"+tenant+" at the revision 1.8.2") || strings.Contains(r.Body, "of-"+other) {
				t.Errorf("%s for %s is %s\n%s", args, tenant, r.Status, r.Body)
			}
		}
		id, _ := incidents.OfSubject(subjects[other])
		if r := call(tenant, "", toolchangelookup.Name, `{"operation":"incident","incident":"`+id+`"}`); r.Status != tools.Refused {
			t.Errorf("the incident of %s is read for %s: %s\n%s", other, tenant, r.Status, r.Body)
		}
	}

	// The runbooks.
	const matches = `{"operation":"match","labels":{"service":"cart"}}`
	if r := call("acme", "", toolrunbookfetch.Name, matches); r.Status != tools.OK || !strings.Contains(r.Body, "\nsource:docs/runbooks/cart.md: When the cart fails (for service=cart)\n") {
		t.Errorf("the runbooks of acme are %s\n%s", r.Status, r.Body)
	}
	if r := call("acme", "", toolrunbookfetch.Name, `{"operation":"read","name":"https://git.example.com/docs/main/runbooks/cart.md"}`); r.Status != tools.OK || !strings.Contains(r.Body, "Look at the queue first.") || r.Reference.Link != "https://git.example.com/docs/main/runbooks/cart.md" {
		t.Errorf("the runbook of acme is %s\n%s", r.Status, r.Body)
	}
	before := asked()
	if r := call("acme", "", toolrunbookfetch.Name, `{"operation":"read","name":"`+srv.URL+`/elsewhere.md"}`); r.Status != tools.Refused || asked() != before {
		t.Errorf("an address outside the sources is %s, and the forge was asked %d times more", r.Status, asked()-before)
	}
	if r := call("globex", "", toolrunbookfetch.Name, matches); strings.Contains(r.Body, "When the cart fails") || !strings.Contains(r.Body, "Not looked at: the runbooks of the source docs cannot be read") {
		t.Errorf("a tenant with no credential gets %s\n%s", r.Status, r.Body)
	}
	for _, tenant := range tenants {
		if r := call(tenant, "", toolrunbookfetch.Name, `{"operation":"read","name":"runbooks/host.md"}`); r.Status != tools.OK || !strings.Contains(r.Body, "Ask first what changed.") {
			t.Errorf("the host runbook for %s is %s\n%s", tenant, r.Status, r.Body)
		}
	}

	// Who is on call, once a provider is there, and for the tenant that has it alone.
	_, pager := oncallfake.NewPager("pager", false, map[string][]string{"night": {"ada", "grace"}})
	s.directory.Disable("pager", "globex")
	if err := errors.Join(s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "pager"}).Plugin(pager, nil).Await(t.Context()), s.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if got := offered("acme"); !slices.Contains(got, tooloncallwho.Name) {
		t.Errorf("with a provider a run of acme is offered %q", got)
	}
	if got := offered("globex"); slices.Contains(got, tooloncallwho.Name) {
		t.Errorf("a tenant for which the provider is off is offered %q", got)
	}
	if err := calls.Bind(tenantsfake.As(t.Context(), "acme"), identitiesfake.Caller("acme", "amy", true), oncallproviders.Binding{Provider: "pager", Policy: "night"}); err != nil {
		t.Fatal(err)
	}
	p.clk.Advance(oncallproviders.Refresh)
	var who *tools.InvokeResult
	p.until("the cache of who is on call", func() bool {
		who = call("acme", "", tooloncallwho.Name, `{}`)
		return who.Status == tools.OK && strings.Contains(who.Body, "ada")
	})
	if !strings.Contains(who.Body, "everything else: ada") || !strings.Contains(who.Body, "by night of pager") {
		t.Errorf("who is on call is\n%s", who.Body)
	}
}
