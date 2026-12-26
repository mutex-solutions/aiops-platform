// SPDX-License-Identifier: Apache-2.0

package oncallproviderexternal_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/oncallreplay"
	external "github.com/mutex-solutions/aiops-platform/plugins/on-call-provider-external"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func request(incident string) *oncallproviders.PageRequest {
	return &oncallproviders.PageRequest{IncidentID: incident, Policy: service, Key: "service:prod/shop/cart", Priority: "P1", Title: "P1: an incident on service:prod/shop/cart",
		URL: "https://aiops.example.com/v1/incidents/" + incident}
}

// says holds an error to a text, "" for no error, and to hold no key.
func says(t testing.TB, what string, err error, want string) {
	t.Helper()
	if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
		t.Errorf("%s = %v, want %q", what, err, want)
	}
	if err != nil && strings.Contains(err.Error(), oncallreplay.Key) {
		t.Errorf("%s: the error has the key: %v", what, err)
	}
}

// What the engine answers in cases that the suite does not come to, from a cassette that was written by
// hand after the schema and the source of the upstream at v0.35.0.
func TestWhatTheEngineAnswers(t *testing.T) {
	ref := oncallproviders.PageRef{IncidentID: "i-1", Ref: "7"}
	status := func(want oncallproviders.PageStatus) func(*testing.T, oncallproviders.Provider) {
		return func(t *testing.T, p oncallproviders.Provider) {
			if got, err := p.Status(as(t, "acme"), &ref); err != nil || *got != want {
				t.Errorf("Status = %+v, %v; want %+v", got, err, want)
			}
		}
	}
	fails := func(want string) func(*testing.T, oncallproviders.Provider) {
		return func(t *testing.T, p oncallproviders.Provider) {
			_, err := p.Status(as(t, "acme"), &ref)
			says(t, "Status", err, want)
		}
	}
	cases := map[string]func(*testing.T, oncallproviders.Provider){
		"who, two on the first step and one twice": func(t *testing.T, p oncallproviders.Provider) {
			got, err := p.WhoIsOnCall(as(t, "acme"), &oncallproviders.WhoRequest{Policy: service})
			want := []oncallproviders.Responder{{Subject: "u-1", Name: "Amy"}, {Subject: "u-2", Name: "Ben (Ops)"}, {Subject: "u-3", Name: "Cleo"}}
			if err != nil || !slices.Equal(got.Responders, want) {
				t.Errorf("WhoIsOnCall = %+v, %v; want %+v", got, err, want)
			}
		},
		"nobody is on call": func(t *testing.T, p oncallproviders.Provider) {
			if got, err := p.WhoIsOnCall(as(t, "acme"), &oncallproviders.WhoRequest{Policy: service}); err != nil || len(got.Responders) != 0 {
				t.Errorf("WhoIsOnCall = %+v, %v; want nobody", got, err)
			}
		},
		"another call made the alert": func(t *testing.T, p oncallproviders.Provider) {
			if got, err := p.Page(as(t, "acme"), request("i-1")); err != nil || *got != ref {
				t.Errorf("Page = %+v, %v; want %+v", got, err, ref)
			}
		},
		"the engine makes no alert": func(t *testing.T, p oncallproviders.Provider) {
			_, err := p.Page(as(t, "acme"), request("i-1"))
			says(t, "Page", err, "database is locked for switchover")
		},
		"before the first step":             status(oncallproviders.PageStatus{State: oncallproviders.PageOpen}),
		"the last step has a minute left":   status(oncallproviders.PageStatus{State: oncallproviders.PageOpen}),
		"the last step is over":             status(oncallproviders.PageStatus{State: oncallproviders.PageOpen, Unanswered: true}),
		"the steps begin again":             status(oncallproviders.PageStatus{State: oncallproviders.PageOpen}),
		"the policy repeats for ever":       status(oncallproviders.PageStatus{State: oncallproviders.PageOpen}),
		"the policy has no step":            status(oncallproviders.PageStatus{State: oncallproviders.PageOpen, Unanswered: true}),
		"acknowledged by text message":      status(oncallproviders.PageStatus{State: oncallproviders.PageAcked, By: "Ben (Ops)"}),
		"acknowledged by a person who left": status(oncallproviders.PageStatus{State: oncallproviders.PageAcked}),
		"acknowledged by another key":       status(oncallproviders.PageStatus{State: oncallproviders.PageAcked}),
		"closed by the engine":              status(oncallproviders.PageStatus{State: oncallproviders.PageResolved}),
		"the alert is of another incident":  fails("no such page"),
		"the alert is gone": func(t *testing.T, p oncallproviders.Provider) {
			if _, err := p.Status(as(t, "acme"), &ref); !errors.Is(err, oncallproviders.ErrGone) {
				t.Errorf("Status = %v, want ErrGone", err)
			}
		},
		"a status of a later version":     fails("does not know"),
		"the key is not taken":            fails("does not take the key (401)"),
		"the key is for another document": fails("operation AiopsLook not found"),
		"too many calls at once":          fails("(429): Too many concurrent requests"),
		"a proxy answers":                 fails("none of the engine"),
		"a redirect":                      fails("a redirect, and none is followed"),
	}
	cassette := oncallreplay.Load(t, "testdata/engine.cassette.jsonl")
	for _, x := range cassette {
		if cases[x.Case] == nil {
			t.Errorf("the case %q of the cassette is not tested", x.Case)
		}
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			run(t, around(t).provides(map[string]any{"endpoint": oncallreplay.Play(t, cassette, name).URL()}))
		})
	}
}

// One incident has one alert, whatever is lost on the way and whoever is faster.
func TestOneAlertForAnIncident(t *testing.T) {
	e := upstream(t)
	p := around(t).provides(map[string]any{"endpoint": e.URL()})
	ctx := as(t, "acme")
	e.Fails("AiopsPage", "drop")
	_, err := p.Page(ctx, request("i-1"))
	if err == nil {
		// The second look found what the lost answer had made.
		if a, _ := e.Of("acme/i-1"); a.ID != 1 {
			t.Errorf("the page after a lost answer is of the alert %+v", a)
		}
	}
	ref, err := p.Page(ctx, request("i-1"))
	must(t, err)
	e.Answer("acme/i-1", oncallreplay.Closed, "Amy", "Web")
	if again, err := p.Page(ctx, request("i-1")); err != nil || *again != *ref || len(e.Alerts()) != 1 {
		t.Errorf("a page that somebody closed is asked for again: %+v, %v, with %d alerts; want %+v and one", again, err, len(e.Alerts()), ref)
	}
	var wg sync.WaitGroup
	refs := make([]oncallproviders.PageRef, 8)
	for i := range refs {
		wg.Go(func() {
			if got, err := p.Page(ctx, request("i-2")); err != nil {
				t.Error(err)
			} else {
				refs[i] = *got
			}
		})
	}
	wg.Wait()
	if len(slices.Compact(refs)) != 1 || len(e.Alerts()) != 2 {
		t.Errorf("eight calls at once made %d alerts and the pages %v", len(e.Alerts())-1, refs)
	}
	a, _ := e.Of("acme/i-2")
	if a.Summary != request("i-2").Title || !strings.Contains(a.Details, "Key: service:prod/shop/cart") || !strings.Contains(a.Details, request("i-2").URL) || a.Service != service {
		t.Errorf("the alert says %q and %q", a.Summary, a.Details)
	}
	// The look after a failed attempt fails too: the attempt is an error, and the next one pages.
	e.Fails("AiopsPage", "no connection to the database")
	e.Fails("AiopsFind", "", "no connection to the database")
	_, err = p.Page(ctx, request("i-3"))
	says(t, "Page while the engine has no database", err, "no connection to the database")
	if _, err := p.Page(ctx, request("i-3")); err != nil || len(e.Alerts()) != 3 {
		t.Errorf("the page after that: %v, with %d alerts", err, len(e.Alerts()))
	}
}

// Two tenants run the row in a tree each, on one engine, under a dispatcher: a page goes out once by the key
// of its tenant, the steps, the answers and the ends reach the incident, and no tenant acts on the page of
// another.
func TestTwoTreesUnderADispatcher(t *testing.T) {
	e := upstream(t)
	s := around(t)
	_, dir := tenantsfake.New()
	reg, dispatcher := fake.New()
	kerneltest.Mount(s.root, dir, dispatcher)
	for _, tenant := range []string{"acme", "globex"} {
		s.tree(tenant, watched(e.URL()))
	}
	if got := reg.Inventory(); !slices.Equal(got, []string{external.Name, external.Name}) {
		t.Fatalf("two trees register %q, want the id of the row for each", got)
	}
	var calls oncallproviders.Registry
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/caller", Inject: []kernel.Dep{kernel.Need(oncallproviders.Key)},
		Apply: func(c *kernel.Context, _ any) error { calls = oncallproviders.Key.Of(c); return nil }}))
	key, err := entity.New(entity.Service, "prod", "shop", "cart")
	must(t, err)
	opened := func(tenant, id string) incidents.Event {
		return incidents.Event{Incident: id, Key: key, Pillar: "incident", Priority: "P1"}
	}
	for _, tenant := range []string{"acme", "globex"} {
		must(t, calls.Bind(as(t, tenant), identitiesfake.Caller(tenant, "amy", true), oncallproviders.Binding{Provider: external.Name, Policy: service}))
		for _, id := range []string{"i-1", "i-2", "i-3"} {
			must(t, reg.Tell(as(t, tenant), incidents.TopicOpened, opened(tenant, id)))
		}
	}
	if n := len(e.Alerts()); n != 6 {
		t.Fatalf("three incidents of two tenants are %d alerts, want one for each", n)
	}
	page := func(tenant, id string) oncallproviders.Page {
		t.Helper()
		pages, err := calls.Pages(as(t, tenant), id)
		if err != nil || len(pages) != 1 {
			t.Fatalf("the pages of %s of %s are %+v, %v", id, tenant, pages, err)
		}
		return pages[0]
	}
	acme := as(t, "acme")
	// Somebody answers with the engine, somebody with the platform, and nobody at all.
	e.Answer("acme/i-1", oncallreplay.Acknowledged, "Ben", "Voice Call")
	must(t, calls.Ack(acme, identitiesfake.Caller("acme", "amy", true), oncallproviders.ViaAPI, "i-2"))
	e.Later(11 * time.Minute)
	must(t, reg.Later(acme, time.Minute))
	if p := page("acme", "i-1"); p.Status != oncallproviders.Acked || p.AckedBy != "Ben" || p.AckedVia != oncallproviders.ViaProvider {
		t.Errorf("the page that Ben answered is %+v", p)
	}
	if a, _ := e.Of("acme/i-2"); a.Status != oncallreplay.Acknowledged || !slices.Equal(a.Rang, people[:1]) {
		t.Errorf("the alert that was acknowledged with the platform is %+v", a)
	}
	if p, a := page("acme", "i-3"), first(e.Of("acme/i-3")); p.Status != oncallproviders.Unacknowledged || !slices.Equal(a.Rang, people) {
		t.Errorf("the page that nobody answered is %+v, and %v were asked", p, a.Rang)
	}
	must(t, reg.Tell(acme, incidents.TopicResolved, opened("acme", "i-1")))
	if a, theirs := first(e.Of("acme/i-1")), first(e.Of("globex/i-1")); a.Status != oncallreplay.Closed || theirs.Status == oncallreplay.Closed {
		t.Errorf("the end of the incident of acme leaves the alerts %+v and %+v", a, theirs)
	}
	// The rows of the two trees are not one another's.
	p, _ := reg.Contribution(external.Name) // that of globex, which registered last
	ref := oncallproviders.PageRef{IncidentID: "i-1", Ref: page("globex", "i-1").Ref}
	_, err = p.Status(acme, &ref)
	says(t, "a call of acme in the tree of globex", err, "another tenant")
	theirs := oncallproviders.PageRef{IncidentID: "i-2", Ref: page("acme", "i-2").Ref}
	says(t, "the page of acme for globex", p.Resolve(as(t, "globex"), &oncallproviders.PageAction{Page: theirs}), "no such page")
	// The key of one tenant that is not taken leaves the other's page alone.
	s.key("globex", "eyJ-other")
	_, err = p.Status(as(t, "globex"), &ref)
	says(t, "Status with a key that the engine does not know", err, "does not take the key")
	must(t, reg.Later(acme, time.Minute))
}

func first(a oncallreplay.Alert, _ bool) oncallreplay.Alert { return a }

// With no endpoint the row pages with the process oncall-engine of the site: it registers once that is
// there, says when it does not answer, and comes back with it.
func TestTheProcessOfTheSite(t *testing.T) {
	e := upstream(t)
	s := around(t)
	reg, dispatcher := fake.New()
	kerneltest.Mount(s.root, dispatcher)
	row := s.bound(nil)
	must(t, row.Await(t.Context()))
	settled := func(want int, when string) {
		t.Helper()
		must(t, s.root.Settle(t.Context()))
		if got := reg.Inventory(); len(got) != want {
			t.Fatalf("%s the row registers %q, want %d", when, got, want)
		}
		if st, _ := row.State(t.Context()); st != kernel.Active {
			t.Fatalf("%s the row is %s", when, st)
		}
	}
	settled(0, "with no process")
	e.Has(service, oncallreplay.Service{})
	s.sidecars.Set(external.Instance, strings.TrimPrefix(e.URL(), "http://"), "one")
	s.sidecars.Recheck()
	settled(1, "with the process")
	p, _ := reg.Contribution(external.Name)
	if _, err := p.WhoIsOnCall(as(t, "acme"), &oncallproviders.WhoRequest{Policy: service}); err != nil {
		t.Fatal(err)
	}
	if n := len(s.sidecars.Reports()); n != 0 {
		t.Errorf("%d reports of a process that answers", n)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	must(t, l.Close()) // nobody listens there now
	s.sidecars.Set(external.Instance, l.Addr().String(), "two")
	_, err = p.WhoIsOnCall(as(t, "acme"), &oncallproviders.WhoRequest{Policy: service})
	says(t, "a call of a process that is away", err, "does not answer")
	if got := s.sidecars.Reports(); len(got) != 1 || got[0].Attempt != "two" || got[0].Name != external.Instance {
		t.Errorf("the reports are %+v", got)
	}
	settled(0, "with a process that does not answer")
	s.sidecars.Set(external.Instance, strings.TrimPrefix(e.URL(), "http://"), "three")
	s.sidecars.Recheck()
	settled(1, "with the process again")
}

// The key is that of the tenant, read for each call, and no error has it.
func TestTheKey(t *testing.T) {
	e := upstream(t)
	s := around(t)
	p := s.provides(map[string]any{"endpoint": e.URL()})
	who := func() error {
		_, err := p.WhoIsOnCall(as(t, "acme"), &oncallproviders.WhoRequest{Policy: service})
		return err
	}
	says(t, "a call", who(), "")
	e.Rekey("eyJ-second")
	says(t, "a call with the old key", who(), "has expired, was deleted")
	s.key("acme", "eyJ-second")
	says(t, "a call with the new key", who(), "")
	for _, bad := range []string{"", "a b", "eyJ-second\n"} {
		s.key("acme", bad)
		says(t, "a call with a secret that is no key", who(), "the secret api-key is no key")
	}
	s = around(t)
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no such session: "+r.Header.Get("Authorization")+strings.Repeat("x", 1000), http.StatusBadGateway)
	}))
	defer echo.Close()
	p = s.provides(map[string]any{"endpoint": echo.URL})
	err := who()
	says(t, "an answer that repeats the key", err, "[credential]")
	if len(err.Error()) > 500 {
		t.Errorf("the error has %d bytes", len(err.Error()))
	}
	s = around(t)
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: "other", Scope: "other"}, true
	})
	p = s.provides(map[string]any{"endpoint": e.URL()})
	says(t, "a call of a tenant that has no key", who(), "has no secret api-key")
}

// The beat goes to one monitor and the address of the other one to the alert router, and what would make a
// monitor useless stops the beat or is said.
func TestHeartbeat(t *testing.T) {
	e := upstream(t)
	s := around(t)
	hb := s.provides(watched(e.URL())).(oncallproviders.Heartbeater)
	ctx := as(t, "acme")
	got, err := hb.Heartbeat(ctx)
	if err != nil || got.URL != href+direct || e.Beats(monitor) != 1 || e.Beats(direct) != 0 {
		t.Errorf("Heartbeat = %+v, %v, with %d and %d beats", got, err, e.Beats(monitor), e.Beats(direct))
	}
	e.Rekey("eyJ-second")
	if _, err = hb.Heartbeat(ctx); e.Beats(monitor) != 1 {
		t.Error("the monitor is beaten with a key by which no page can leave")
	}
	says(t, "Heartbeat with an old key", err, "does not take the key")

	odd := oncallreplay.New(t, external.Document)
	odd.Watches(monitor, oncallreplay.Monitor{Href: "http://oncall.example.com/x", Minutes: 5, Muted: "for the holidays"})
	var log bytes.Buffer
	var mu sync.Mutex
	s = around(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(locked{&mu, &log}, nil) }))
	hb = s.provides(watched(odd.URL())).(oncallproviders.Heartbeater)
	_, err = hb.Heartbeat(ctx)
	says(t, "Heartbeat with a monitor that is not there", err, "no heartbeat monitor")
	if odd.Beats(monitor) != 0 {
		t.Error("a monitor is beaten beside one that is not there")
	}
	odd.Watches(direct, oncallreplay.Monitor{Href: "http://oncall.example.com/y", Minutes: 10})
	for range 2 {
		if got, err := hb.Heartbeat(ctx); err != nil || got.URL != "" {
			t.Errorf("Heartbeat of an engine with no https address = %+v, %v", got, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"a timeout of 5 minutes", "muted", "no https address"} {
		if strings.Count(log.String(), want) != 1 {
			t.Errorf("the log says %q %d times, want once:\n%s", want, strings.Count(log.String(), want), log.String())
		}
	}
	// A row with no monitor is no Heartbeater, or a silence would be told to nobody (ADR-021 decision 4).
	if _, is := around(t).provides(map[string]any{"endpoint": e.URL()}).(oncallproviders.Heartbeater); is {
		t.Error("a row with no monitor says that it has one")
	}
}

type locked struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (l locked) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

// A call ends with its context, an answer has a bound, and a private authority is trusted where ca names it.
func TestTheConnection(t *testing.T) {
	var how atomic.Value
	how.Store("")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // or the server does not see that the client has gone
		switch how.Load() {
		case "stall":
			<-r.Context().Done()
		case "endless":
			_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20+1))
		default:
			_, _ = w.Write([]byte(`{"data":{"service":{"id":"s","onCallUsers":[]}}}`))
		}
	})
	who := func(p oncallproviders.Provider, ctx context.Context) error {
		_, err := p.WhoIsOnCall(ctx, &oncallproviders.WhoRequest{Policy: service})
		return err
	}
	plain, secure := httptest.NewServer(h), httptest.NewTLSServer(h)
	t.Cleanup(plain.Close)
	t.Cleanup(secure.Close)
	p := around(t).provides(map[string]any{"endpoint": plain.URL})
	how.Store("stall")
	ctx, cancel := context.WithTimeout(as(t, "acme"), 50*time.Millisecond)
	defer cancel()
	if err := who(p, ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call of an engine that hangs = %v", err)
	}
	how.Store("endless")
	says(t, "an endless answer", who(p, as(t, "acme")), "larger than")
	how.Store("")
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw}))
	says(t, "a private authority", who(around(t).provides(map[string]any{"endpoint": secure.URL, "ca": ca}), as(t, "acme")), "")
	says(t, "an authority that nobody named", who(around(t).provides(map[string]any{"endpoint": secure.URL}), as(t, "acme")), "certificate")
}

func TestConfig(t *testing.T) {
	const at = "https://oncall.example.com"
	hb := func(monitor, direct string) map[string]any {
		return map[string]any{"endpoint": at, "heartbeat": map[string]any{"monitor": monitor, "direct": direct}}
	}
	for _, c := range []struct {
		cfg  map[string]any
		want string
	}{
		{map[string]any{"endpoint": "oncall.example.com"}, "an http or https address with a host"},
		{map[string]any{"endpoint": "https://amy:secret@oncall.example.com"}, "no user, query or fragment"},
		{map[string]any{"endpoint": at + "?token=secret"}, "no user, query or fragment"},
		{map[string]any{"endpoint": at, "ca": "secret"}, "PEM certificates"},
		{map[string]any{"endpoint": "http://oncall.example.com", "ca": "secret"}, "for an https endpoint"},
		{map[string]any{"ca": "secret"}, "ca is for an https endpoint"},
		{hb(href+monitor, ""), "the id alone"},
		{hb("", direct), "a second monitor"},
		{hb(monitor, monitor), "a second monitor"},
	} {
		_, err := external.Plugin.Decode(c.cfg)
		says(t, c.want, err, c.want)
		if err != nil && strings.Contains(err.Error(), "secret") && !strings.Contains(err.Error(), "the key is the secret api-key") {
			t.Errorf("the error has the value: %v", err)
		}
	}
	for _, cfg := range []map[string]any{nil, {"endpoint": at + "/oncall/"}, hb(monitor, direct), hb(monitor, "")} {
		if _, err := external.Plugin.Decode(cfg); err != nil {
			t.Errorf("%v: %v", cfg, err)
		}
	}
}

// Whoever makes the key takes the document from the README.
func TestTheReadmeHasTheDocument(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil || !strings.Contains(string(b), "```graphql\n"+external.Document+"```\n") {
		t.Errorf("the README has not the document of the plugin, %v", err)
	}
	pins, err := os.ReadFile("../../tools/upstream-components.yaml")
	images := regexp.MustCompile(`docker\.io/goalert/\S+@sha256:[0-9a-f]{64}`).FindAllString(string(b), -1)
	if err != nil || len(images) == 0 || slices.ContainsFunc(images, func(ref string) bool { return !strings.Contains(string(pins), `"`+ref+`"`) }) {
		t.Errorf("the README names the images %q, and the register others, %v", images, err)
	}
}
