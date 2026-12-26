// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	oncallfake "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// deaf is a provider whose Page ends at its deadline alone.
type deaf struct {
	oncallproviders.Provider
	asked *atomic.Int32
}

func (d deaf) Page(ctx context.Context, _ *oncallproviders.PageRequest) (*oncallproviders.PageRef, error) {
	d.asked.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (d deaf) WhoIsOnCall(context.Context, *oncallproviders.WhoRequest) (*oncallproviders.OnCall, error) {
	return &oncallproviders.OnCall{}, nil
}

// TestAHungProviderHoldsUpNoOtherTenantOnDSN: one tenant pages by many policies of a provider that does not
// answer. The pages of another tenant, by a provider that is well, go out all the same, each sooner than one
// call of the first ends at its deadline (03-c3-kernel.md section 8.2: one tenant and one row).
func TestAHungProviderHoldsUpNoOtherTenantOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	const policies, each, deadline = 12, 2, 10 * time.Second // the default of the config
	p := newPagingProcess(t, newSecretsSite(t, append(append([]kernel.Plugin{}, signalStateful...), pagingRows...)...))
	var asked atomic.Int32
	_, well := oncallfake.NewPager("pager", false, map[string][]string{"night": {"first"}})
	kerneltest.Mount(p.root, well, kernel.Define(kernel.Plugin{ID: "aiops-test/deaf", Inject: []kernel.Dep{kernel.Need(oncallproviders.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return oncallproviders.Key.Of(c).Register(c, "deaf", deaf{asked: &asked})
	}}))
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); <-done }()
	go func() { // the clock runs with the real one, for the breakers
		defer close(done)
		for last := time.Now(); ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
			now := time.Now()
			p.clk.Advance(now.Sub(last))
			last = now
		}
	}()

	binds := func(tenant string, b oncallproviders.Binding) {
		t.Helper()
		if err := p.calls.Bind(tenantsfake.As(t.Context(), tenant), identitiesfake.Caller(tenant, "amy", true), b); err != nil {
			t.Fatal(err)
		}
	}
	posts := func(tenant, token, name string, services ...string) {
		t.Helper()
		var sets []map[string]string
		for _, s := range services {
			sets = append(sets, map[string]string{"alertname": "Down", "severity": "critical", "service": s, "namespace": "shop", "cluster": "prod"})
		}
		if code, _, _ := p.posts(t, token, alertsPayload(name, 0, sets...)); code != http.StatusOK {
			t.Fatalf("a payload of %s is answered %d", tenant, code)
		}
	}
	acme, globex := p.token(t, "acme"), p.token(t, "globex")
	binds("globex", oncallproviders.Binding{Provider: "pager", Policy: "night"})
	var services []string
	for i := range policies {
		binds("acme", oncallproviders.Binding{Match: fmt.Sprintf("service:prod/shop/s%d-*", i), Provider: "deaf", Policy: fmt.Sprint("p", i)})
		for n := range each {
			services = append(services, fmt.Sprintf("s%d-%d", i, n))
		}
	}
	posts("acme", acme, "storm", services...)
	p.until("calls that hang", func() bool { return asked.Load() >= 5 })
	theirs := tenantsfake.As(t.Context(), "globex")
	for i := range 4 {
		service := fmt.Sprint("cart-", i)
		begun := time.Now()
		posts("globex", globex, service, service)
		p.until("the page of "+service, func() bool {
			list, err := p.inc.List(theirs, incidents.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			for _, in := range list {
				if in.Key.String() == "service:prod/shop/"+service {
					pages, err := p.calls.Pages(theirs, in.ID)
					return err == nil && len(pages) == 1 && pages[0].Status == oncallproviders.Sent
				}
			}
			return false
		})
		took := time.Since(begun)
		t.Logf("the page of %s went out after %s", service, took.Round(time.Millisecond))
		if took >= deadline {
			t.Errorf("the page of %s waited %s behind a provider of another tenant", service, took.Round(time.Millisecond))
		}
	}
}
