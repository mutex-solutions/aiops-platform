// SPDX-License-Identifier: Apache-2.0

package correlate_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/correlate"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is the row on the fakes of incidents and tenants. A test applies what the row says, as
// casefile does.
type site struct {
	t    *testing.T
	root *kernel.Root
	dir  *tenantsfake.Fake
	inc  *incidentsfake.Fake
	clk  *clockfake.Clock
	by   correlator.Correlator
}

func newSite(t *testing.T, cfg map[string]any) *site {
	t.Helper()
	s := &site{t: t, root: kerneltest.New(t)}
	var dir, inc, clk kernel.Plugin
	s.dir, dir = tenantsfake.New()
	s.inc, inc = incidentsfake.New()
	s.clk, clk = clockfake.New()
	kerneltest.Mount(s.root, dir, inc, clk)
	if err := s.root.Plugin(correlate.Plugin, cfg).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(correlator.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.by = correlator.Key.Of(c); return nil }}))
	return s
}

func (s *site) asks(tenant string, a correlator.Alert) signals.Placement {
	s.t.Helper()
	p, err := s.by.Correlate(tenantsfake.As(s.t.Context(), tenant), a)
	if err != nil {
		s.t.Fatal(err)
	}
	return p
}

// takes places the alert, applies the placement and returns both.
func (s *site) takes(tenant string, a correlator.Alert) (signals.Placement, incidentsfake.Kept) {
	s.t.Helper()
	p := s.asks(tenant, a)
	return p, s.inc.Apply(tenant, p)
}

func alert(id string, labels map[string]string) correlator.Alert {
	return correlator.Alert{Signal: signals.Stored{Signal: signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: id}, ID: id, Row: "router", Canonical: labels, Severity: "warning"}}
}

func service(name string) map[string]string { return map[string]string{"service": name} }

// over is the alert when it is well again.
func over(a correlator.Alert) correlator.Alert { a.Signal.State = signals.Resolved; return a }

// TestPriority is the table of ADR-026 decision 4, one case for each cell, and one for a foreign
// alert of each severity.
func TestPriority(t *testing.T) {
	s := newSite(t, nil)
	for kind, want := range map[string][5]string{ // critical, high, normal, low, and nothing declared
		"down":      {"P1", "P1", "P2", "P3", "P2"},
		"degraded":  {"P1", "P2", "P3", "P4", "P3"},
		"failing":   {"P2", "P2", "P3", "P4", "P3"},
		"faulty":    {"P2", "P3", "P3", "P4", "P3"},
		"saturated": {"P2", "P3", "P3", "P4", "P3"},
	} {
		for i, declared := range []string{"critical", "high", "normal", "low", ""} {
			a := alert(kind+declared, service("cart"))
			a.Signal.SignalType, a.Signal.Severity = kind, "critical" // which a rule of ours sets and nothing reads
			a.Criticality = func(r entity.Ref) string {
				if r.String() != "service://cart" {
					t.Errorf("the criticality of %s was asked", r)
				}
				return declared
			}
			if p := s.asks("acme", a); p.Priority != want[i] || !strings.Contains(p.Basis, kind) || !strings.Contains(p.Basis, declared) {
				t.Errorf("%s on an entity that is %q gives %s (%s), want %s", kind, declared, p.Priority, p.Basis, want[i])
			}
		}
	}
	for severity, want := range map[string]string{"critical": "P2", "high": "P3", "warning": "P3", "info": "P4"} {
		a := alert(severity, service("cart"))
		a.Signal.Severity, a.Criticality = severity, func(entity.Ref) string { return "critical" }
		if p := s.asks("acme", a); p.Priority != want || !strings.Contains(p.Basis, severity) {
			t.Errorf("a foreign alert of the severity %s gives %s (%s), want %s", severity, p.Priority, p.Basis, want)
		}
	}
}

// TestLadder is what the suite leaves open: which label of one kind counts, and what a map names.
func TestLadder(t *testing.T) {
	s := newSite(t, nil)
	ref := func(kind entity.Kind, parts ...string) entity.Ref {
		r, err := entity.New(kind, parts...)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	host, where := ref(entity.Host, "ext", "db01"), map[string]string{"cluster": "c1", "namespace": "shop"}
	with := func(more map[string]string) map[string]string {
		out := map[string]string{"cluster": "c1", "namespace": "shop"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	for want, c := range map[string]struct {
		labels map[string]string
		named  []entity.Ref
		rule   string
	}{
		// A Deployment and a StatefulSet of one name are two, and a workload with no kind is none.
		"workload:c1/shop/Deployment/web":  {with(map[string]string{"workload_kind": "Deployment", "workload": "web", "node": "n1"}), nil, "x"},
		"workload:c1/shop/StatefulSet/web": {with(map[string]string{"workload_kind": "StatefulSet", "workload": "web"}), nil, "x"},
		// One host in more than one form: the agent, the node and then what a sender calls it.
		"host:agent/acme.7f": {with(map[string]string{"fleet_collector_id": "acme.7f", "node": "n1", "host_id": "m1"}), []entity.Ref{host}, ""},
		"host:k8s/c1/n1":     {with(map[string]string{"node": "n1", "host_id": "m1"}), nil, ""},
		"host:ext/m1":        {map[string]string{"host_id": "m1"}, []entity.Ref{host}, ""},
		// What a map names, the most specific first, and for a sender that says where it is.
		"host:ext/db01":       {where, []entity.Ref{ref(entity.Cluster, "c1"), ref(entity.Namespace, "c1", "shop"), host}, ""},
		"namespace:c1/shop":   {where, []entity.Ref{ref(entity.Cluster, "c1"), ref(entity.Namespace, "c1", "shop")}, ""},
		"cluster:c1":          {where, []entity.Ref{ref(entity.Cluster, "c1")}, ""},
		"service://cart":      {nil, []entity.Ref{host, ref(entity.Service, "", "", "cart")}, ""},
		"service:c1/shop/web": {with(map[string]string{"service": "web", "workload_kind": "Deployment", "workload": "web"}), nil, ""},
		"service:prod//web":   {map[string]string{"service": "web", "env": "prod", "cluster": "c1"}, nil, ""},
		// The kinds of P2 key nothing yet, and a place alone names nothing for a foreign sender.
		"unmapped:" + correlator.Fingerprint("router", "device"): {where, []entity.Ref{ref(entity.Device, "sw-1"), ref(entity.Datastore, "orders")}, ""},
	} {
		a := alert(want, c.labels)
		if strings.HasPrefix(want, "unmapped") {
			a = alert("device", c.labels)
		}
		a.Signal.Entities, a.Signal.RuleID = c.named, c.rule
		if p := s.asks("acme", a); p.Key.String() != want {
			t.Errorf("the labels %v with the entities %v give %s, want %s", c.labels, c.named, p.Key, want)
		}
	}
}

// Rules 1 to 3: an alert that is known stays with its incident, a new one joins the incident on its
// key and else opens one, and a resolved incident takes none.
func TestRules(t *testing.T) {
	s := newSite(t, nil)
	is := func(what, want string, p signals.Placement, in incidentsfake.Kept) {
		t.Helper()
		if got := fmt.Sprint(p.Key, " ", p.Rule, " ", p.Policy, " ", in.ID); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	a, b := alert("a", service("cart")), alert("b", service("cart"))
	p, in := s.takes("acme", a)
	is("a new alert", "service://cart open automatic acme-1", p, in)
	p, in = s.takes("acme", a)
	is("the alert again", "service://cart refresh automatic acme-1", p, in)
	p, in = s.takes("acme", b)
	is("another alert of the service", "service://cart join automatic acme-1", p, in)
	p, in = s.takes("globex", b)
	is("an alert of another tenant", "service://cart open automatic globex-1", p, in)
	// The labels of a rule changed: the alert stays where it is, since no open incident gets a key.
	moved := alert("a", service("cart-v2"))
	p, in = s.takes("acme", moved)
	is("an alert whose key would be another one", "service://cart refresh automatic acme-1", p, in)
	p, in = s.takes("acme", over(a))
	is("the end of the alert", "service://cart refresh automatic acme-1", p, in)
	s.inc.Resolve("acme", "acme-1")
	p, in = s.takes("acme", over(b))
	is("the end of an alert whose incident a person resolved", "service://cart ended automatic ", p, in)
	p, in = s.takes("acme", b)
	is("the alert after that", "service://cart open automatic acme-2", p, in)
}

// An unmapped alert is never joined, and above the bound further ones join one digest incident,
// which is never investigated (row 4 of the P1 list).
func TestTheUnmappedCap(t *testing.T) {
	for _, c := range []struct {
		name string
		cfg  map[string]any
		most int
	}{{"the default", nil, 50}, {"the row", map[string]any{"openUnmapped": int64(3)}, 3}, {"the tenant", nil, 2}} {
		t.Run(c.name, func(t *testing.T) {
			s := newSite(t, c.cfg)
			if c.name == "the tenant" {
				s.dir.Put(tenants.Record{ID: "acme", Status: tenants.StatusActive}, tenants.Limits{Ingest: map[string]int64{"openUnmapped": int64(c.most)}})
			}
			for i := range c.most {
				if p, in := s.takes("acme", alert(fmt.Sprint(i), nil)); p.Rule != correlator.Open || p.Policy != "on-demand" || p.Key.String() != "unmapped:"+p.Fingerprint || len(in.Fingerprints) != 1 {
					t.Fatalf("unmapped alert %d gives %+v in %+v", i, p, in)
				}
			}
			var last incidentsfake.Kept
			for i := range 3 {
				p, in := s.takes("acme", alert(fmt.Sprint("more", i), nil))
				if p.Key.String() != "storm:unmapped" || p.Rule != correlator.Overflow || p.Policy != "never" || len(in.Fingerprints) != i+1 {
					t.Errorf("an alert above the bound gives %+v in %+v", p, in)
				}
				last = in
			}
			if p, _ := s.takes("acme", alert("0", nil)); p.Rule != correlator.Refresh || p.Key.Kind() != entity.Unmapped {
				t.Errorf("a known alert gives %+v", p)
			}
			if p, _ := s.takes("acme", alert("mapped", service("cart"))); p.Rule != correlator.Open || p.Policy != "automatic" {
				t.Errorf("an alert of a service gives %+v", p)
			}
			if p, _ := s.takes("globex", alert("x", nil)); p.Rule != correlator.Open {
				t.Errorf("the bound of one tenant holds for another: %+v", p)
			}
			s.inc.Resolve("acme", s.inc.Kept("acme")[0].ID)
			if p, _ := s.takes("acme", alert("room", nil)); p.Rule != correlator.Open {
				t.Errorf("with room again an alert gives %+v", p)
			}
			if p, in := s.takes("acme", alert("more0", nil)); p.Key.String() != "storm:unmapped" || p.Rule != correlator.Refresh || in.ID != last.ID {
				t.Errorf("an alert of the digest gives %+v in %+v", p, in)
			}
		})
	}
}

// The incidents of a payload are there once the whole of it is stored, so what the row said to open
// counts before that, for its tenant and for as long as an event may take.
func TestThePayloadThatPassesTheCap(t *testing.T) {
	s := newSite(t, map[string]any{"openUnmapped": int64(3)})
	var opens []signals.Placement
	place := func(what string, want ...string) {
		t.Helper()
		var got []string
		for i := range want {
			p := s.asks("acme", alert(fmt.Sprint(what, i), nil))
			if got = append(got, p.Rule); p.Rule == correlator.Open {
				opens = append(opens, p)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("the alerts of the payload %s give %v, want %v", what, got, want)
		}
	}
	place("a", "open", "open", "open", "unmapped-cap", "unmapped-cap")
	place("a", "open", "open", "open", "unmapped-cap") // the job runs again
	if p := s.asks("globex", alert("b", nil)); p.Rule != correlator.Open {
		t.Errorf("another tenant's alert gives %+v", p)
	}
	for _, p := range opens[:3] {
		s.inc.Apply("acme", p)
	}
	place("c", "unmapped-cap")
	s.inc.Resolve("acme", "acme-1")
	place("d", "open", "unmapped-cap")
	s.clk.Advance(time.Minute) // the payload d was never stored
	place("e", "open", "unmapped-cap")
}

// A tenant with no label map gets one new unmapped alert after the other, whose incidents are resolved
// soon. What was opened and is over counts no more, however steadily they come.
func TestATrickleOfUnmappedAlertsMeetsNoCap(t *testing.T) {
	s := newSite(t, nil)
	for i := range 200 {
		p, _ := s.takes("acme", alert(fmt.Sprint(i), nil))
		if p.Rule != correlator.Open {
			t.Fatalf("alert %d, with 2 unmapped incidents open, gives %+v", i, p)
		}
		s.clk.Advance(20 * time.Second)
		if i >= 2 {
			s.inc.Resolve("acme", fmt.Sprint("acme-", i-1))
		}
	}
}

// An alert that joins lifts its incident to the paging threshold, once, and none lowers it (row 3 of
// the P1 list). The page is of the first time that the incident meets the threshold.
func TestAJoinLiftsThePriority(t *testing.T) {
	const threshold = "P2" // the default of a binding (06-c3-chatops-oncall.md section 8.2)
	s := newSite(t, nil)
	pages, was := []string{}, ""
	for i, severity := range []string{"info", "warning", "critical", "warning", "critical", "info"} {
		a := alert(fmt.Sprint(i), map[string]string{"cluster": "c1", "node": "n1"})
		a.Signal.Severity = severity
		p, in := s.takes("acme", a)
		if want := map[bool]string{true: correlator.Open, false: correlator.Join}[i == 0]; p.Rule != want || in.ID != "acme-1" || in.Priority > was && was != "" {
			t.Errorf("alert %d gives %+v in %+v, whose priority was %s", i, p, in, was)
		}
		if meets := func(p string) bool { return p != "" && p <= threshold }; meets(in.Priority) && !meets(was) {
			pages = append(pages, p.Rule+" "+severity)
		}
		was = in.Priority
	}
	if !slices.Equal(pages, []string{"join critical"}) {
		t.Errorf("the incident first meets the threshold with %v", pages)
	}
}

// The listeners of the process, of an artifact and of the tenant's own tree are asked, the first of
// them outermost, and none of another tenant.
func TestTheAudience(t *testing.T) {
	s := newSite(t, nil)
	_, _, roots := consume(t, s.root, tenants.RootsKey)
	var heard []string
	listener := func(name string) kernel.Plugin {
		return kernel.Define(kernel.Plugin{ID: "test/" + name, Hooks: []kernel.HookUse{correlator.Correlate.Use("fold")}, Apply: func(c *kernel.Context, _ any) error {
			correlator.Correlate.On(c, "fold", func(ctx context.Context, a correlator.Placing, next kernel.Next[correlator.Place]) (correlator.Place, error) {
				heard = append(heard, name)
				return next()
			})
			return nil
		}})
	}
	for _, tenant := range []string{"acme", "globex"} {
		h, _ := tenants.FromContext(tenantsfake.As(t.Context(), tenant))
		tree, err := roots.Tree(h)
		if err != nil {
			t.Fatal(err)
		}
		if err := tree.Intercept(composition.Key, composition.RowInfo{ID: "@" + tenant + "/fold"}).Plugin(listener(tenant), nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	kerneltest.Mount(s.root, listener("process"))
	if p := s.asks("acme", alert("a", service("cart"))); p.Rule != correlator.Open || !slices.Equal(heard, []string{"process", "acme"}) {
		t.Errorf("the listeners %v were asked, and the alert gives %+v", heard, p)
	}
}

func consume[T any](t *testing.T, root *kernel.Root, k kernel.Key[T]) (*kernel.Fiber, *kernel.Context, T) {
	t.Helper()
	var at *kernel.Context
	var v T
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(k)}, Apply: func(c *kernel.Context, _ any) error { at, v = c, k.Of(c); return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f, at, v
}

// An alert is not placed by guesses while the incidents cannot be read: its job runs again.
func TestIncidentsThatCannotBeRead(t *testing.T) {
	s := newSite(t, nil)
	down := errors.New("the store is away")
	s.inc.Fail(down)
	if p, err := s.by.Correlate(tenantsfake.As(t.Context(), "acme"), alert("a", nil)); !errors.Is(err, down) || p != (signals.Placement{}) {
		t.Errorf("with no store the alert gives %+v, %v", p, err)
	}
	s.inc.Fail(nil)
	if p := s.asks("acme", alert("a", nil)); p.Rule != correlator.Open {
		t.Errorf("with the store back the alert gives %+v", p)
	}
}

func TestConfig(t *testing.T) {
	root := kerneltest.New(t)
	_, dir := tenantsfake.New()
	_, inc := incidentsfake.New()
	_, clk := clockfake.New()
	kerneltest.Mount(root, dir, inc, clk)
	if err := root.Plugin(correlate.Plugin, map[string]any{"openUnmapped": int64(0)}).Await(t.Context()); err == nil || !strings.Contains(err.Error(), "openUnmapped") {
		t.Errorf("a bound of 0: %v", err)
	}
}
