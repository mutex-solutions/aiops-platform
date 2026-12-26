// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/casefile"
	"github.com/mutex-solutions/aiops-platform/plugins/correlate"
	"github.com/mutex-solutions/aiops-platform/plugins/paging"
	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	stormmode "github.com/mutex-solutions/aiops-platform/plugins/storm-mode"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	oncallfake "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// pagingRows are the rows on the way from a stored signal to a page.
var pagingRows = []kernel.Plugin{casefile.Plugin, correlate.Plugin, stormmode.Plugin, paging.Plugin}

// pagingProcess is a process with the rows of the way to a page over the real rows of the stores.
type pagingProcess struct {
	*signalProcess
	inc   incidents.Incidents
	calls oncallproviders.Registry
	pager *oncallfake.Pager
}

func newPagingProcess(t *testing.T, s *secretsSite) *pagingProcess {
	t.Helper()
	s.launcher.Flags = map[string]string{"role": "all"}
	p := &pagingProcess{signalProcess: newSignalProcess(t, s, alertwebhook.Plugin, pagingRows...)}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/caller", Inject: []kernel.Dep{kernel.Need(incidents.Key), kernel.Need(oncallproviders.Key)}, Apply: func(c *kernel.Context, _ any) error {
		p.inc, p.calls = incidents.Key.Of(c), oncallproviders.Key.Of(c)
		return nil
	}}))
	return p
}

// TestPagingOnDSN: two processes read the alerts of two tenants. With no provider each incident at the
// threshold says once that none is bound. With one, each incident of the tenant that bound it is paged
// once, whichever process took its alerts, an acknowledgement in one process ends the page in the other,
// and the tenant with no policy pages nobody. The beat of the dead-man watch comes by the same way and
// opens no incident.
func TestPagingOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	first := newSecretsSite(t, append(append([]kernel.Plugin{}, signalStateful...), pagingRows...)...)
	one := newPagingProcess(t, first)
	other := one.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(other.root, rows)
	other.rows = comp
	two := newPagingProcess(t, other)
	both := []*pagingProcess{one, two}

	tenants := []string{"acme", "globex"}
	tokens := map[string]string{}
	for _, tenant := range tenants {
		tokens[tenant] = one.token(t, tenant)
	}
	posts := func(p *pagingProcess, tenant, name string, sets ...map[string]string) {
		if code, _, _ := p.posts(t, tokens[tenant], alertsPayload(name, 0, sets...)); code != http.StatusOK {
			t.Errorf("a payload of %s is answered %d", tenant, code)
		}
	}
	alert := func(name, service, severity string) map[string]string {
		return map[string]string{"alertname": name, "severity": severity, "service": service, "namespace": "shop", "cluster": "prod"}
	}
	list := func(tenant string) (out []incidents.Record) {
		t.Helper()
		out, err := two.inc.List(tenantsfake.As(t.Context(), tenant), incidents.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	notes := func(tenant, id string) (out []string) {
		t.Helper()
		lines, err := one.inc.Timeline(tenantsfake.As(t.Context(), tenant), id, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			if l.Kind == incidents.KindNote {
				out = append(out, l.Text)
			}
		}
		return out
	}
	on := func(tenant, service string) (id string) {
		for _, r := range list(tenant) {
			if r.Key.String() == "service:prod/shop/"+service {
				id = r.ID
			}
		}
		return id
	}

	// No provider.
	posts(one, "acme", "p0", alert("A", "s0", "critical"), map[string]string{"alertname": "Watchdog", "severity": "info"})
	one.until("the line on the incident", func() bool { id := on("acme", "s0"); return id != "" && len(notes("acme", id)) == 1 })
	posts(two, "acme", "p1", alert("B", "s0", "critical"))
	one.until("the second alert", func() bool { all := list("acme"); return len(all) == 1 && all[0].Total == 2 })
	if got := notes("acme", on("acme", "s0")); len(got) != 1 || got[0] != oncallproviders.SaysNoProvider {
		t.Errorf("with no provider the timeline says %q, want %q once", got, oncallproviders.SaysNoProvider)
	}
	acme, amy := tenantsfake.As(t.Context(), "acme"), identitiesfake.Caller("acme", "amy", true)
	one.until("the beat", func() bool { w, err := two.calls.Watch(acme); return err == nil && !w.Beat.IsZero() && !w.Missed })
	if w, err := one.calls.Watch(tenantsfake.As(t.Context(), "globex")); err != nil || !w.Beat.IsZero() {
		t.Errorf("the other tenant has the beat %+v, %v", w, err)
	}

	// A provider in each process, bound by one tenant.
	for _, p := range both {
		pager, plugin := oncallfake.NewPager("pager", false, map[string][]string{"night": {"first", "second"}})
		kerneltest.Mount(p.root, plugin)
		p.pager = pager
	}
	if err := one.calls.Bind(acme, amy, oncallproviders.Binding{Provider: "pager", Policy: "night"}); err != nil {
		t.Fatal(err)
	}
	const services, payloads = 4, 12
	var wg sync.WaitGroup
	for i := range payloads {
		for _, tenant := range tenants {
			wg.Go(func() {
				var sets []map[string]string
				for s := range services {
					sets = append(sets, alert(fmt.Sprint("A", i), fmt.Sprint("t", s), []string{"critical", "warning"}[i%2]))
				}
				posts(both[i%2], tenant, fmt.Sprint("q", i), sets...)
			})
		}
	}
	wg.Wait()
	asked := func(tenant, id string) int {
		_, a := one.pager.Asked(tenant, id)
		_, b := two.pager.Asked(tenant, id)
		return a + b
	}
	for s := range services {
		service := fmt.Sprint("t", s)
		one.until("the page of "+service, func() bool {
			id := on("acme", service)
			return id != "" && asked("acme", id) > 0 && len(notes("acme", id)) > 0
		})
		one.until("the line of "+service, func() bool { id := on("globex", service); return id != "" && len(notes("globex", id)) > 0 })
	}
	one.until("every alert to join", func() bool {
		n := 0
		for _, r := range list("acme") {
			n += r.Total
		}
		return n == 2+payloads*services
	})
	for s := range services {
		id, theirs := on("acme", fmt.Sprint("t", s)), on("globex", fmt.Sprint("t", s))
		if n, got := asked("acme", id), notes("acme", id); n != 1 || len(got) != 1 || !strings.HasPrefix(got[0], "One page is out") {
			t.Errorf("the incident %s was paged %d times, and says %q", id, n, got)
		}
		if n, got := asked("globex", theirs), notes("globex", theirs); n != 0 || len(got) != 1 || got[0] != oncallproviders.SaysNoPolicy {
			t.Errorf("the incident %s of the tenant with no policy was paged %d times, and says %q", theirs, n, got)
		}
	}
	// An acknowledgement is in the store, so either process takes it, and the jobs tell a provider.
	id := on("acme", "t0")
	if err := two.calls.Ack(acme, amy, oncallproviders.ViaAPI, id); err != nil {
		t.Fatal(err)
	}
	pages, err := one.calls.Pages(acme, id)
	if err != nil || len(pages) != 1 || pages[0].Status != oncallproviders.Acked || pages[0].AckedBy != amy.Subject() {
		t.Errorf("the page is %+v, %v", pages, err)
	}
	if err := one.calls.Ack(tenantsfake.As(t.Context(), "globex"), identitiesfake.Caller("globex", "eve", true), oncallproviders.ViaAPI, id); err == nil {
		t.Error("a tenant acknowledges the page of another one")
	}
	// Every table has rows of both tenants or of the one that wrote them, and no incident of the beat.
	var rowsOf int
	if err := one.admin.QueryRow(t.Context(), `SELECT count(*) FROM paging.page WHERE tenant_id <> 'acme'`).Scan(&rowsOf); err != nil || rowsOf != 0 {
		t.Errorf("the tenant with no policy has %d pages, %v", rowsOf, err)
	}
	for _, r := range list("acme") {
		if strings.Contains(r.Title, "Watchdog") {
			t.Errorf("the beat opened the incident %+v", r)
		}
	}
}
