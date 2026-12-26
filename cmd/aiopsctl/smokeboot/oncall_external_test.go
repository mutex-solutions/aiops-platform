// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/oncallreplay"
	external "github.com/mutex-solutions/aiops-platform/plugins/on-call-provider-external"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// externalTree mounts the row in the tree of a tenant, over the bound views of the real secrets, with the key
// of the engine stored as the tenant's.
func (p *pagingProcess) externalTree(t *testing.T, tenant string, cfg map[string]any) {
	t.Helper()
	var roots tenants.Roots
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/roots-" + tenant, Inject: []kernel.Dep{kernel.Need(tenants.RootsKey)},
		Apply: func(c *kernel.Context, _ any) error { roots = tenants.RootsKey.Of(c); return nil }}))
	h, _ := tenants.FromContext(tenantsfake.As(t.Context(), tenant))
	at, err := roots.Tree(h)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.mounting = moduleOf(t, external.Plugin) // whose scope the views have, as the row that asks for them
	p.mu.Unlock()
	var held secrets.Secrets
	rows := make(chan *kernel.Fiber, 1)
	host := at.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/tree-" + tenant, Provides: []kernel.AnyKey{secrets.Bound, sidecars.Bound}, Apply: func(c *kernel.Context, _ any) error {
		realm := c.Isolate(secrets.Bound).Isolate(sidecars.Bound)
		realm.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/views-" + tenant, Inject: []kernel.Dep{kernel.Need(secrets.Key), kernel.Need(sidecars.Key)},
			Provides: []kernel.AnyKey{secrets.Bound, sidecars.Bound}, Apply: func(c *kernel.Context, _ any) error {
				held = secrets.Bind(c, secrets.Key.Of(c), h)
				return errors.Join(secrets.Bound.ProvideFor(c, func(*kernel.Context) secrets.Secrets { return held }),
					sidecars.Bound.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars { return sidecars.Bind(c, caller) }))
			}}), nil)
		rows <- realm.Intercept(composition.Key, composition.RowInfo{ID: "@" + tenant + "/" + external.Name}).Plugin(external.Plugin, cfg)
		return nil
	}}), nil)
	p.waitActive(host, "the tree of "+tenant)
	p.waitActive(<-rows, external.ID)
	if err := held.Put(t.Context(), external.APIKey, []byte(oncallreplay.Key)); err != nil {
		t.Fatal(err)
	}
}

// TestExternalOncallOnDSN replays the bundle aiops-oncall-external over the real rows on the way from an
// alert to a page: paging pages by an engine in memory, from the tree of each of two tenants. Each incident is
// one alert there, whatever fails on the way; what a person does with the engine, what one does with the
// platform and that nobody answers reach the other side; and the beat of the dead-man watch goes on to the
// monitor of the engine.
func TestExternalOncallOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	const service, monitor, direct = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	const href = "https://oncall.example.com/api/v2/heartbeat/"
	e := oncallreplay.New(t, external.Document)
	e.Pager(service, []string{"amy", "ben"})
	e.Watches(monitor, oncallreplay.Monitor{Href: href + monitor, Minutes: 10})
	e.Watches(direct, oncallreplay.Monitor{Href: href + direct, Minutes: 10})

	p := newPagingProcess(t, newSecretsSite(t, append(append([]kernel.Plugin{external.Plugin}, signalStateful...), pagingRows...)...))
	p.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: external.Name, Plugin: external.ID, Scoped: true, Hooks: []string{}, Registers: []string{oncallproviders.Key.Name()}}}})
	_, dial := dialerfake.New()
	_, beside := sidecarsfake.New()
	kerneltest.Mount(p.root, dial, beside)
	both, tokens := []string{"acme", "globex"}, map[string]string{}
	for _, tenant := range both {
		tokens[tenant] = p.token(t, tenant)
		p.externalTree(t, tenant, map[string]any{"endpoint": e.URL(), "heartbeat": map[string]any{"monitor": monitor, "direct": direct}})
		if err := p.calls.Bind(tenantsfake.As(t.Context(), tenant), identitiesfake.Caller(tenant, "amy", true), oncallproviders.Binding{Provider: external.Name, Policy: service}); err != nil {
			t.Fatal(err)
		}
	}
	posts := func(tenant, name string, labels ...map[string]string) {
		t.Helper()
		if code, _, _ := p.posts(t, tokens[tenant], alertsPayload(name, 0, labels...)); code != http.StatusOK {
			t.Fatalf("a payload of %s is answered %d", tenant, code)
		}
	}
	alert := func(service string) map[string]string {
		return map[string]string{"alertname": "Down", "severity": "critical", "service": service, "namespace": "shop", "cluster": "prod"}
	}
	// page returns the page of the incident on a service, once there is one.
	page := func(tenant, service string) (out oncallproviders.Page, ok bool) {
		t.Helper()
		ctx := tenantsfake.As(t.Context(), tenant)
		list, err := p.inc.List(ctx, incidents.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range list {
			if in.Key.String() == "service:prod/shop/"+service {
				pages, err := p.calls.Pages(ctx, in.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(pages) == 1 {
					return pages[0], true
				}
			}
		}
		return out, false
	}
	is := func(tenant, service string, want oncallproviders.Status) func() bool {
		return func() bool { got, ok := page(tenant, service); return ok && got.Status == want }
	}
	// turns gives the rounds of paging until ok, a minute for each.
	turns := func(what string, ok func() bool) {
		t.Helper()
		p.until(what, func() bool {
			if ok() {
				return true
			}
			p.clk.Advance(time.Minute)
			time.Sleep(50 * time.Millisecond)
			return ok()
		})
	}

	posts("acme", "beat", map[string]string{"alertname": "Watchdog", "severity": "info"})
	p.until("the beat at the monitor", func() bool { return e.Beats(monitor) == 1 })
	p.until("the target for the alert router", func() bool {
		w, err := p.calls.Watch(tenantsfake.As(t.Context(), "acme"))
		return err == nil && w.Target == href+direct
	})
	if n := e.Beats(direct); n != 0 {
		t.Errorf("the platform beats the monitor of the alert router %d times", n)
	}

	// The engine makes the alert and its answer is lost, and it refuses one call of the other tenant.
	e.Fails("AiopsPage", "drop", "no connection to the database")
	for _, tenant := range both {
		posts(tenant, "first", alert("cart"))
		p.until("the page of "+tenant, is(tenant, "cart", oncallproviders.Sent))
	}
	posts("acme", "again", alert("cart"), alert("stock"))
	p.until("the page of the second incident", is("acme", "stock", oncallproviders.Sent))
	if n := len(e.Alerts()); n != 3 {
		t.Fatalf("three incidents are %d alerts of the engine: %+v", n, e.Alerts())
	}
	of := func(tenant, service string) oncallreplay.Alert {
		t.Helper()
		got, _ := page(tenant, service)
		a, ok := e.Of(tenant + "/" + got.Incident)
		if !ok || !strings.Contains(a.Summary, "service:prod/shop/"+service) {
			t.Fatalf("the alert of %s on %s is %+v", tenant, service, a)
		}
		return a
	}
	of("globex", "cart")

	e.Answer(of("acme", "cart").Mark, oncallreplay.Acknowledged, "Ben", "Text Message (SMS)")
	turns("the answer that Ben gave to the engine", is("acme", "cart", oncallproviders.Acked))
	if got, _ := page("acme", "cart"); got.AckedBy != "Ben" || got.AckedVia != oncallproviders.ViaProvider {
		t.Errorf("the page that Ben answered is %+v", got)
	}
	theirs, _ := page("globex", "cart")
	if err := p.calls.Ack(tenantsfake.As(t.Context(), "globex"), identitiesfake.Caller("globex", "gus", true), oncallproviders.ViaAPI, theirs.Incident); err != nil {
		t.Fatal(err)
	}
	p.until("the acknowledgement at the engine", func() bool { return of("globex", "cart").Status == oncallreplay.Acknowledged })
	e.Later(11 * time.Minute)
	turns("that nobody answered", is("acme", "stock", oncallproviders.Unacknowledged))
	if got := of("acme", "stock").Rang; !slices.Equal(got, []string{"amy", "ben"}) {
		t.Errorf("the engine asked %v", got)
	}
	turns("who is on call", func() bool {
		duty, err := p.calls.WhoIsOnCall(tenantsfake.As(t.Context(), "acme"))
		return err == nil && len(duty) == 1 && duty[0].Known && len(duty[0].OnCall.Responders) == 2 && duty[0].OnCall.Responders[0].Subject == "amy"
	})
	if n := len(e.Alerts()); n != 3 {
		t.Errorf("at the end the engine has %d alerts", n)
	}

	// The engine makes the alert, its answer and the look for it are lost, and the incident ends before the next
	// attempt: the alert ends too, and nobody more is asked.
	e.Fails("AiopsPage", "drop")
	e.Fails("AiopsFind", "", "no connection to the database")
	posts("acme", "lost", alert("mail"))
	p.until("the page that is not accepted yet", func() bool {
		got, ok := page("acme", "mail")
		return ok && got.Attempts == 1 && got.Ref == ""
	})
	lost, _ := page("acme", "mail")
	if a, ok := e.Of("acme/" + lost.Incident); !ok || a.Status == oncallreplay.Closed {
		t.Fatalf("the alert whose answer was lost is %+v", a)
	}
	if code, _, _ := p.posts(t, tokens["acme"], []byte(strings.ReplaceAll(string(alertsPayload("lost", 0, alert("mail"))), `"firing"`, `"resolved"`))); code != http.StatusOK {
		t.Fatalf("the resolve is answered %d", code)
	}
	turns("the end of the alert whose answer was lost", func() bool {
		a, ok := e.Of("acme/" + lost.Incident)
		return ok && a.Status == oncallreplay.Closed
	})
	if n := len(e.Alerts()); n != 4 {
		t.Errorf("the lost page and its end are %d alerts", n-3)
	}

	// The binding names a service that the engine does not have, and is put right once seven incidents have
	// ended: their pages are over, and the next one does not wait for them.
	binds := func(policy string) {
		t.Helper()
		if err := p.calls.Bind(tenantsfake.As(t.Context(), "acme"), identitiesfake.Caller("acme", "amy", true), oncallproviders.Binding{Provider: external.Name, Policy: policy}); err != nil {
			t.Fatal(err)
		}
	}
	binds("44444444-4444-4444-8444-444444444444")
	var wrong []map[string]string
	for i := range 7 {
		wrong = append(wrong, alert(fmt.Sprint("wrong-", i)))
	}
	posts("acme", "wrong", wrong...)
	pages := func(where string) int { return p.count("paging.page WHERE policy LIKE '4444%' AND " + where) }
	p.until("seven pages that no attempt can make", func() bool { return pages("true") == 7 && pages("attempts > 0") >= 5 }) // the breaker may withhold the rest
	if code, _, _ := p.posts(t, tokens["acme"], []byte(strings.ReplaceAll(string(alertsPayload("wrong", 0, wrong...)), `"firing"`, `"resolved"`))); code != http.StatusOK {
		t.Fatalf("the resolve is answered %d", code)
	}
	p.until("their end", func() bool { return pages("NOT live AND status = 'resolved'") == 7 })
	binds(service)
	posts("acme", "right", alert("right"))
	begun := time.Now()
	p.until("the page by the right binding", is("acme", "right", oncallproviders.Sent))
	t.Logf("it went out after %s", time.Since(begun))
	if n := len(e.Alerts()); n != 5 {
		t.Errorf("at the end the engine has %d alerts, want 5", n)
	}
}
