// SPDX-License-Identifier: Apache-2.0

package stackprovisioning_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	stackprovisioning "github.com/mutex-solutions/aiops-platform/plugins/stack-provisioning"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	oncallfake "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	signalsfake "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	rulesOf  = "acme POST /admin/metrics/prometheus/config/v1/rules/watchdog"
	routerOf = "acme POST /admin/metrics/api/v1/alerts"
)

// routed is a site whose alert routers send to the platform, with the ingest, the on-call dispatcher and
// a provider whose monitor has an address of its own.
func routed(t *testing.T) (*site, signals.Registry, oncallproviders.Registry, *oncallfake.Fake) {
	t.Helper()
	s := newSiteWith(t, true, map[string]any{"ingest": "http://kernel:8080/v1/ingest/signal-ingest-alert-webhook", "platformHealth": "https://ops.example.com/hook"})
	for _, call := range []string{"POST /admin/metrics/prometheus/config/v1/rules/watchdog", "POST /admin/metrics/api/v1/alerts", "POST /admin/metrics/ruler/delete_tenant_config", "POST /admin/metrics/multitenant_alertmanager/delete_tenant_config"} {
		s.says(call, answer{status: 202})
	}
	_, senders := signalsfake.New()
	oncall, dispatcher := oncallfake.New()
	pager, provider := oncallfake.NewPager("pager", true, map[string][]string{"night": {"first"}})
	pager.Aim("https://monitor.example/beat")
	var reg signals.Registry
	var pages oncallproviders.Registry
	s.pages = s.root.Plugin(dispatcher, nil)
	if err := s.pages.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, senders, provider, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(signals.Key), kernel.Need(oncallproviders.Key)}, Apply: func(c *kernel.Context, _ any) error {
		reg, pages = signals.Key.Of(c), oncallproviders.Key.Of(c)
		return nil
	}}))
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, reg, pages, oncall
}

func (s *site) body(call string) string { s.mu.Lock(); defer s.mu.Unlock(); return s.bodies[call] }

// passes lets a round over the tenants go by.
func (s *site) passes() {
	s.clk.Advance(time.Minute)
	for s.clk.Pending() == 0 {
		time.Sleep(100 * time.Microsecond)
	}
}

func (s *site) senders(reg signals.Registry, tenant string) (out []string) {
	s.Helper()
	list, err := reg.Tokens(tenantsfake.As(s.Context(), tenant))
	if err != nil {
		s.Fatal(err)
	}
	for _, x := range list {
		out = append(out, x.Name)
	}
	return out
}

// The saga of a tenant gives its ruler the rule of the beat and its alert router the whole of a
// configuration: every alert to the platform, the beat by a route of its own, and the page path past the
// platform to whoever the operator named (06-c3-chatops-oncall.md section 8.3).
func TestTheAlertRouterOfATenant(t *testing.T) {
	s, reg, pages, oncall := routed(t)
	if err := s.asks(lifecycle.Create, "acme", false); err != nil {
		t.Fatal(err)
	}
	if got := s.called(); !slices.Equal(got[len(got)-2:], []string{rulesOf, routerOf}) {
		t.Errorf("the stores were asked %q", got)
	}
	if got := s.body(rulesOf); got != oncallproviders.BeatRule {
		t.Errorf("the rule is %s", got)
	}
	config := func() string {
		t.Helper()
		var in struct {
			Config string `json:"alertmanager_config"`
		}
		if err := json.Unmarshal([]byte(s.body(routerOf)), &in); err != nil {
			t.Fatal(err)
		}
		return in.Config
	}
	first := config()
	for _, part := range []string{"receiver: platform-health", `url: "https://ops.example.com/hook"`, `matchers: ['alertname="Watchdog"']`, "group_interval: 1m\n      repeat_interval: 30s", `url: "http://kernel:8080/v1/ingest/signal-ingest-alert-webhook"`, "max_alerts: 200"} {
		if !strings.Contains(first, part) {
			t.Errorf("the configuration has no %q:\n%s", part, first)
		}
	}
	if strings.Contains(first, "heartbeat") || !slices.Equal(s.senders(reg, "acme"), []string{"alert-router"}) {
		t.Errorf("the tenant has the tokens %q and the configuration\n%s", s.senders(reg, "acme"), first)
	}
	// Nothing changed, so nothing is written, by the saga or by a round; the tenants that no saga wrote for get theirs.
	if err := s.asks(lifecycle.Create, "acme", false); err != nil {
		t.Fatal(err)
	}
	s.called()
	s.passes()
	if got := s.called(); slices.Contains(got, routerOf) || !slices.Contains(got, "globex POST /admin/metrics/api/v1/alerts") {
		t.Errorf("a round asked %q; want the configuration of globex and not that of acme", got)
	}
	// A provider whose monitor takes the beat itself is one route more, with a token of its own.
	acme := tenantsfake.As(t.Context(), "acme")
	if err := pages.Bind(acme, identitiesfake.Caller("acme", "amy", true), oncallproviders.Binding{Provider: "pager", Policy: "night"}); err != nil {
		t.Fatal(err)
	}
	if err := oncall.Beat(acme); err != nil {
		t.Fatal(err)
	}
	s.passes()
	next := config()
	at, on := strings.Index(next, "- receiver: heartbeat"), strings.LastIndex(next, "    - receiver: aiops")
	if at < 0 || on < at || !strings.Contains(next[at:on], "continue: true") || !strings.Contains(next, `url: "https://monitor.example/beat"`) {
		t.Errorf("with a target of the provider the configuration is\n%s", next)
	}
	if next == first || !slices.Equal(s.senders(reg, "acme"), []string{"alert-router"}) {
		t.Errorf("after the second configuration the tenant has the tokens %q", s.senders(reg, "acme"))
	}
	// The undo of the saga takes all of it back.
	s.called()
	if err := s.asks(lifecycle.Create, "acme", true); err != nil {
		t.Fatal(err)
	}
	if got, left := s.called(), s.senders(reg, "acme"); len(got) != 2 || len(left) != 0 {
		t.Errorf("the undo asked %q and left the tokens %q", got, left)
	}
}

// A store that refuses the configuration leaves no token behind, and the next round makes it good.
func TestAnAlertRouterThatRefuses(t *testing.T) {
	s, reg, _, _ := routed(t)
	s.says("POST /admin/metrics/api/v1/alerts", answer{status: 400, body: "no such field"})
	if err := s.asks(lifecycle.Create, "acme", false); err == nil || !strings.Contains(err.Error(), "no such field") {
		t.Fatalf("the step = %v", err)
	}
	if left := s.senders(reg, "acme"); len(left) != 0 {
		t.Errorf("a refused configuration left the tokens %q", left)
	}
	s.says("POST /admin/metrics/api/v1/alerts", answer{status: 202})
	s.passes()
	if got := s.senders(reg, "acme"); len(got) != 1 {
		t.Errorf("after a round the tenant has the tokens %q", got)
	}
}

func TestTheConfigOfTheAlertRouter(t *testing.T) {
	for name, c := range map[string]struct {
		router map[string]any
		says   string
	}{
		"nobody named":         {map[string]any{"ingest": "http://kernel:8080/v1/ingest/x"}, "none is the word for nobody"},
		"none":                 {map[string]any{"ingest": "http://kernel:8080/v1/ingest/x", "platformHealth": "none"}, ""},
		"the kernel itself":    {map[string]any{"ingest": "https://kernel.example.com/v1/ingest/x", "platformHealth": "https://kernel.example.com/hook"}, "cannot be the kernel itself"},
		"no address":           {map[string]any{"ingest": "kernel", "platformHealth": "none"}, "no http or https address"},
		"an authority of none": {map[string]any{"ca": "x"}, "alertRouter.ca"},
	} {
		_, err := stackprovisioning.Plugin.Decode(map[string]any{"gateway": "https://gateway:8444", "ca": "", "alertRouter": c.router})
		if c.says == "" && err != nil || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: Decode = %v, want %q", name, err, c.says)
		}
	}
}

// Where the dispatcher of on-call providers is away, nobody can say that a tenant has no target any more: the
// monitor of its provider would miss the beat and page. Its alert router keeps what it has, and a tenant with
// nothing yet gets a configuration with no target.
func TestAnAlertRouterKeepsItsTargetWhilePagingIsAway(t *testing.T) {
	s, _, pages, oncall := routed(t)
	acme := tenantsfake.As(t.Context(), "acme")
	if err := errors.Join(pages.Bind(acme, identitiesfake.Caller("acme", "amy", true), oncallproviders.Binding{Provider: "pager", Policy: "night"}), oncall.Beat(acme), s.asks(lifecycle.Create, "acme", false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.body(routerOf), "https://monitor.example/beat") {
		t.Fatalf("the configuration has no target:\n%s", s.body(routerOf))
	}
	if err := errors.Join(s.pages.Dispose(t.Context()), s.pages.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	row := composition.Row{ID: "paging", Plugin: "test/paging"}
	for _, state := range []kernel.State{kernel.Pending, kernel.Loading, kernel.Failed} {
		row.State = state
		s.commits(row)
		s.called()
		s.passes()
		if got := s.called(); slices.Contains(got, routerOf) || state == kernel.Pending && !slices.Contains(got, "globex POST /admin/metrics/api/v1/alerts") {
			t.Errorf("while paging is %s a round asked %q; want nothing for acme, and at first the configuration of globex", state, got)
		}
	}
	s.commits() // nobody pages here any more
	s.passes()
	if got := s.called(); !slices.Contains(got, routerOf) || strings.Contains(s.body(routerOf), "https://monitor.example/beat") {
		t.Errorf("with no dispatcher in the composition a round asked %q, and the configuration is\n%s", got, s.body(routerOf))
	}
}
