// SPDX-License-Identifier: Apache-2.0

package signalcore_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	signalcore "github.com/mutex-solutions/aiops-platform/plugins/signal-core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConfig(t *testing.T) {
	for want, cfg := range map[string]map[string]any{
		"repeat":            {"repeat": "10ms"},
		"keep":              {"keep": "1h"},
		"limits must be":    {"limits": map[string]any{"perSecond": int64(0)}},
		"limits.bytesBurst": {"limits": map[string]any{"bytesBurst": int64(1000)}},
		"guard":             {"guard": map[string]any{"inFlight": int64(0)}},
	} {
		if _, err := signalcore.Plugin.Decode(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want an error that names %s", cfg, err, want)
		}
	}
	raw, err := signalcore.Plugin.Decode(nil)
	cfg, _ := raw.(*signalcore.Config)
	if err != nil || cfg.Limits.PerSecond != 50 || cfg.Limits.Burst != 1000 || cfg.Keep != 30*24*time.Hour || cfg.Repeat >= time.Minute {
		t.Errorf("the config of a row that says nothing is %+v, %v; want 50 a second, 1,000 at once, 30 days, and a repeat below the minute of the dead-man beat", raw, err)
	}
}

// parser is a contribution whose payload is the JSON of what it says.
type parser struct {
	routes  []signals.Route
	refuses string // the family of which it reads nothing
}

func (p parser) Routes(context.Context) (*signals.RouteList, error) {
	return &signals.RouteList{Routes: p.routes}, nil
}

func (r parser) Parse(_ context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
	var p signals.Parsed
	if err := json.Unmarshal(raw.Body, &p); err != nil || r.refuses == raw.Family {
		return nil, signals.ErrPayload
	}
	return &p, nil
}

// adds mounts the sender under the name and returns a token of acme.
func (s *site) adds(name string) (*kernel.Fiber, string) {
	s.Helper()
	f := s.sender(name, parser{routes: []signals.Route{{Family: "sample", Auth: signals.Bearer(), DefaultLabelMap: signals.LabelMap{{To: "service", From: []string{"app"}}}}}})
	return f, s.token("acme")
}

func (s *site) sender(name string, p parser) *kernel.Fiber {
	s.Helper()
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/sender-" + name, Inject: []kernel.Dep{kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return signals.Key.Of(c).Register(c, name, p)
	}}), nil)
	if err := f.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	return f
}

func (s *site) token(tenant string) string {
	s.Helper()
	_, text, err := s.reg.CreateToken(s.as(tenant), "sender")
	if err != nil {
		s.Fatal(err)
	}
	return text
}

func (s *site) post(row, token string, body any) *httptest.ResponseRecorder {
	s.Helper()
	raw, ok := body.(string)
	if !ok {
		b, err := json.Marshal(body)
		if err != nil {
			s.Fatal(err)
		}
		raw = string(b)
	}
	r := httptest.NewRequest(http.MethodPost, signals.Prefix+row, strings.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	return s.do(httpdef.Public, r)
}

// takes posts a payload that has to be taken and returns the id of its group.
func (s *site) takes(row, token string, body any) (id string, repeat bool) {
	s.Helper()
	w := s.post(row, token, body)
	var out struct {
		ID        string
		Duplicate bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
		s.Fatalf("a payload is answered %d %s", w.Code, w.Body)
	}
	return out.ID, out.Duplicate
}

// works runs the job of the group, which has to end.
func (s *site) works(tenant, id string) {
	s.Helper()
	if err := s.queue.run(s.as(tenant), "ingest", id); err != nil {
		s.Fatalf("the job of the group: %v", err)
	}
}

// told returns the events of the outbox so far.
func (s *site) told() []string {
	s.Helper()
	if err := s.relay(); err != nil {
		s.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.received)
}

func alerts(ids ...string) signals.Parsed {
	var p signals.Parsed
	for _, id := range ids {
		p.Signals = append(p.Signals, signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: id, IdempotencyKey: id + "@1", Labels: map[string]string{"app": id}})
	}
	return p
}

var errDown = errors.New("the store is down")

// The payload and its job commit together or not at all, and with no commit there is no
// acknowledgement.
func TestThePayloadAndItsJobAreOneWrite(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	s.queue.fail(errDown)
	w := s.post("a", token, alerts("cart"))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || s.one("SELECT count(*) FROM raw_group") != 0 || s.one("SELECT count(*) FROM ingest_day") != 0 {
		t.Fatalf("with no queue the answer is %d with Retry-After %q, and something is stored", w.Code, w.Header().Get("Retry-After"))
	}
	s.queue.fail(nil)
	id, _ := s.takes("a", token, alerts("cart"))
	if got := s.queue.waiting("ingest"); len(got) != 1 || got[0].tenant != "acme" || string(got[0].Payload) != id {
		t.Errorf("the jobs are %+v, want one for the group %s of acme", got, id)
	}
}

// The job of a new group is unique on it, so two requests that come at once leave one job.
func TestANewGroupsJobIsUniqueOnIt(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	id, _ := s.takes("a", token, alerts("cart"))
	if got := s.queue.waiting("ingest"); len(got) != 1 || got[0].Unique != id {
		t.Errorf("the jobs of the new group are %+v, want one unique on %s", got, id)
	}
}

// Both requests saw no group, but one job ended before the other request wrote.
func TestTwoFirstDeliveriesLeaveAJobForTheWaitingGroup(t *testing.T) {
	for name, p := range map[string]any{"read": alerts("cart"), "refused": "not JSON"} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t, nil)
			_, token := s.adds("a")
			var id string
			s.queue.onExpire = func() {
				id, _ = s.takes("a", token, p)
				s.works("acme", id)
				s.queue.runs("acme", id)
			}
			s.takes("a", token, p)
			if n := s.one("SELECT count(*) FROM raw_group WHERE id = $1 AND status = 'waiting'", id); n != 1 {
				t.Fatalf("%d groups wait, want one", n)
			}
			if got := s.queue.waiting("ingest"); len(got) != 2 || got[0].Unique != id || got[1].Unique != "" || string(got[1].Payload) != id {
				t.Errorf("the jobs are %+v, want a new job with no key beside the running one for %s", got, id)
			}
		})
	}
}

// The end of a group, its signals and their event commit together, once.
func TestTheEventOfAGroup(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	p := alerts("cart", "shop")
	p.Signals = append(p.Signals, signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: "r1", IdempotencyKey: "r1", Change: &signals.ChangeDetail{App: "x", Outcome: signals.Synced}})
	id, _ := s.takes("a", token, p)
	if got := s.told(); len(got) != 0 {
		t.Fatalf("before the job there are the events %q", got)
	}
	s.works("acme", id)
	s.works("acme", id) // a job that runs again finds nothing to do
	want := fmt.Sprintf(`acme {"group":%q,"row":"a","alerts":2,"changes":1,"findings":0,"snapshot":false}`, id)
	if got := s.told(); !slices.Equal(got, []string{want}) {
		t.Errorf("the events are %q, want %q", got, want)
	}
	if n := s.one("SELECT count(*) FROM signal WHERE group_id = $1 AND correlation_key IN ('service://cart', 'service://shop')", id); n != 2 {
		t.Errorf("%d signals have the keys of their services in the column, want 2", n)
	}
	empty, _ := s.takes("a", token, signals.Parsed{})
	s.works("acme", empty)
	if got := s.told(); len(got) != 1 {
		t.Errorf("a group that says nothing has an event: %q", got)
	}
	listing, _ := s.takes("a", token, signals.Parsed{Snapshot: &signals.Snapshot{Scope: "shop"}})
	s.works("acme", listing)
	if got := s.told(); len(got) != 2 || !strings.Contains(got[1], `"snapshot":true`) {
		t.Errorf("a listing with no finding has no event: %q", got)
	}
}

// Without a provider of correlator the routes acknowledge and the jobs wait for one.
func TestTheAcknowledgementNeedsNoCorrelator(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	if err := s.place.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.settle()
	id, _ := s.takes("a", token, alerts("cart"))
	if err := s.queue.run(s.as("acme"), "ingest", id); !errors.Is(err, errNoHandler) {
		t.Fatalf("with no correlator the job runs: %v", err)
	}
	// The one that comes back cannot tell yet, and then can.
	s.placer.Fail(errDown)
	kerneltest.Mount(s.root, s.placing)
	s.settle()
	if err := s.queue.run(s.as("acme"), "ingest", id); !errors.Is(err, errDown) || len(s.told()) != 0 {
		t.Fatalf("a job whose alert is not placed ends with %v and %d events", err, len(s.told()))
	}
	s.placer.Fail(nil)
	s.works("acme", id)
	if got := s.told(); len(got) != 1 {
		t.Errorf("the events are %q, want one", got)
	}
}

// The count that a sender left out goes to correlator once, with the criticality of the key.
func TestWhatCorrelatorIsAsked(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	if _, err := s.reg.PutMap(s.as("acme"), signals.Map{Kind: signals.Criticalities, Words: map[string]string{"service://cart": "critical"}}); err != nil {
		t.Fatal(err)
	}
	p := alerts("shop", "cart")
	p.Truncated = 40
	p.Signals = append([]signals.Signal{{Kind: signals.Finding, State: signals.Firing, SourceID: "f", IdempotencyKey: "f", Finding: &signals.FindingDetail{Rule: "r"}}}, p.Signals...)
	id, _ := s.takes("a", token, p)
	s.works("acme", id)
	asked := s.placer.Asked()
	if len(asked) != 2 || asked[0].Alert.Omitted != 40 || asked[1].Alert.Omitted != 0 || asked[0].Tenant != "acme" || asked[0].Alert.Signal.Canonical["service"] != "shop" {
		t.Fatalf("correlator was asked %+v, want each alert once, and the count once", asked)
	}
	g, err := s.reg.Group(s.as("acme"), id)
	if err != nil || g.Truncated != 40 || g.Signals[0].Placement.Key != (entity.Ref{}) || g.Signals[1].Criticality != "" || g.Signals[2].Criticality != "critical" || g.Signals[2].Placement.Priority != "P1" {
		t.Errorf("the group is %+v, %v", g, err)
	}
}

// What a tenant declares later changes no signal that is stored, though it is sent again.
func TestAStoredSignalKeepsItsMaps(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	id, _ := s.takes("a", token, alerts("cart"))
	s.works("acme", id)
	for _, m := range []signals.Map{{Kind: signals.Criticalities, Words: map[string]string{"service://cart": "critical"}}, {Kind: signals.Labels, Labels: signals.LabelMap{{Kind: entity.Host, From: []string{"app"}}}},
		{Kind: signals.Severities, Words: map[string]string{"x": "info"}}} {
		if _, err := s.reg.PutMap(s.as("acme"), m); err != nil {
			t.Fatal(err)
		}
	}
	p := alerts("cart", "new")
	id, _ = s.takes("a", token, p)
	s.works("acme", id)
	g, err := s.reg.Group(s.as("acme"), id)
	if err != nil {
		t.Fatal(err)
	}
	if old := g.Signals[0]; old.Criticality != "" || len(old.Entities) != 0 || len(old.Maps) != 0 || old.Group != id {
		t.Errorf("a signal that is sent again is %+v, want the labels and the declarations that it had", old)
	}
	if fresh := g.Signals[1]; !reflect.DeepEqual(fresh.Maps, map[string]int{"label": 1, "severity": 1, "criticality": 1}) || len(fresh.Entities) != 1 {
		t.Errorf("a new signal is %+v, want the version of each map", fresh)
	}
}

// An alert that still fires sends the same bytes again. Within Repeat that is a retry of the
// sender, and later it is news: the beat of the dead-man watch is such a payload each minute.
func TestAPayloadThatComesLaterIsReadAgain(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	first, _ := s.takes("a", token, alerts("beat"))
	s.works("acme", first)
	s.clk.Advance(29 * time.Second)
	if _, repeat := s.takes("a", token, alerts("beat")); !repeat || len(s.queue.waiting("ingest")) != 0 {
		t.Fatal("a payload that comes again within the repeat is read again")
	}
	for i := range 3 {
		s.clk.Advance(time.Minute)
		id, repeat := s.takes("a", token, alerts("beat"))
		if repeat || id != first {
			t.Fatalf("a payload that comes a minute later is a repeat: %v, of the group %s", repeat, id)
		}
		s.works("acme", id)
		if got := s.told(); len(got) != i+2 {
			t.Fatalf("after %d beats there are %d events", i+2, len(got))
		}
	}
	if n, m := s.one("SELECT count(*) FROM raw_group"), s.one("SELECT count(*) FROM signal"); n != 1 || m != 1 {
		t.Errorf("four beats leave %d payloads and %d signals, want one of each", n, m)
	}
}

// What waits and what a day may store have a bound, of the row or of the tenant, and the answer to
// more is the busy one: nothing is written, and it is counted.
func TestTheQueueAndTheDayHaveABound(t *testing.T) {
	s := newSite(t, map[string]any{"limits": map[string]any{"waiting": int64(2), "bytesPerDay": int64(1 << 20)}})
	_, token := s.adds("a")
	s.takes("a", token, alerts("1"))
	id, _ := s.takes("a", token, alerts("2"))
	w := s.post("a", token, alerts("3"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" || s.one("SELECT count(*) FROM raw_group") != 2 || s.counted("aiops_ingest_shed_total", "a") != 1 {
		t.Fatalf("with two payloads waiting a third is answered %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	s.works("acme", id)
	s.takes("a", token, alerts("3"))
	// A payload that nobody could read for an hour holds up no other one.
	s.clk.Advance(61 * time.Minute)
	s.takes("a", token, alerts("4"))

	big := func(n string) signals.Parsed {
		p := alerts(n)
		p.Signals[0].Annotations = map[string]string{"text": strings.Repeat("x", 400<<10)}
		return p
	}
	s.tenants.Put(record("acme"), tenants.Limits{Ingest: map[string]int64{"waiting": 100}})
	s.takes("a", token, big("5"))
	s.takes("a", token, big("6"))
	if w := s.post("a", token, big("7")); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a payload above the bytes of the day is answered %d", w.Code)
	}
	s.tenants.Put(record("acme"), tenants.Limits{Ingest: map[string]int64{"waiting": 100, "bytesPerDay": 1 << 30}})
	s.takes("a", token, big("7"))
	s.clk.Advance(24 * time.Hour)
	s.tenants.Put(record("acme"), tenants.Limits{Ingest: map[string]int64{"waiting": 100}})
	s.takes("a", token, big("8"))
	// A replica that is asked for more than its share of the requests sheds before it reads the store.
	s.tenants.Put(record("acme"), tenants.Limits{Ingest: map[string]int64{"perSecond": 1, "burst": 1}})
	s.bucket.Advance(time.Hour)
	s.takes("a", token, alerts("9"))
	if w := s.post("a", token, alerts("10")); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Errorf("above the rate of the tenant a payload is answered %d", w.Code)
	}
}

func record(id string) tenants.Record { return tenants.Record{ID: id, Status: tenants.StatusActive} }

// A payload goes after 30 days, whether or not another one comes, and the signals stay.
func TestAPayloadIsKeptFor30Days(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	id, _ := s.takes("a", token, alerts("old"))
	s.works("acme", id)
	asked := s.queue.waiting("expire")
	if len(asked) != 1 {
		t.Fatalf("the first payload of a day asks for %d jobs to drop it, want one", len(asked))
	}
	s.clk.Advance(20 * 24 * time.Hour)
	s.takes("a", token, alerts("new"))
	s.clk.Advance(asked[0].RunAt.Sub(s.clk.Now()))
	if err := s.queue.run(s.as("acme"), "expire", ""); err != nil {
		t.Fatal(err)
	}
	if groups, days, kept := s.one("SELECT count(*) FROM raw_group"), s.one("SELECT count(*) FROM ingest_day"), s.one("SELECT count(*) FROM signal"); groups != 1 || days != 1 || kept != 1 {
		t.Errorf("after 31 days there are %d payloads, %d days and %d signals; want 1, 1 and 1", groups, days, kept)
	}
	s.works("acme", id) // a job of a payload that is gone has nothing to do
}

// Nobody gets in for a tenant that is suspended, or gone.
func TestATenantThatIsNotActive(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	r := record("acme")
	r.Status = "suspended"
	s.tenants.Put(r, tenants.Limits{})
	if w := s.post("a", token, alerts("1")); w.Code != http.StatusForbidden || s.one("SELECT count(*) FROM raw_group") != 0 {
		t.Errorf("a payload for a suspended tenant is answered %d", w.Code)
	}
}

// Two notices of one change may each name a part of what it landed on.
func TestTheTargetsOfAChangeAddUp(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	id, _ := s.takes("a", token, change(t, "namespace:prod/shop", "workload:prod/shop/Deployment/web"))
	s.works("acme", id)
	id, _ = s.takes("a", token, change(t, "namespace:prod/shop", "cluster:prod"))
	s.works("acme", id)
	g, err := s.reg.Group(s.as("acme"), id)
	if err != nil || fmt.Sprint(g.Signals[0].Targets) != "[namespace:prod/shop cluster:prod workload:prod/shop/Deployment/web]" {
		t.Errorf("the targets are %v, %v; want those of both notices", g.Signals, err)
	}
	if len(s.placer.Asked()) != 0 {
		t.Error("correlator is asked about a change")
	}
}

// One payload may list a change twice, each with a part of what it landed on.
func TestTheTargetsOfAChangeInOnePayloadAddUp(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	p := change(t, "workload:prod/shop/Deployment/web")
	p.Signals = append(p.Signals, change(t, "cluster:prod").Signals[0])
	id, _ := s.takes("a", token, p)
	s.works("acme", id)
	g, err := s.reg.Group(s.as("acme"), id)
	if err != nil || fmt.Sprint(g.Signals[0].Targets) != "[cluster:prod workload:prod/shop/Deployment/web]" {
		t.Errorf("the targets are %v, %v; want those of both notices", g.Signals, err)
	}
}

// change is one notice of the change web@r1, which landed on the targets.
func change(t *testing.T, where ...string) signals.Parsed {
	t.Helper()
	c := signals.Signal{Kind: signals.Change, State: signals.Firing, SourceID: "web", IdempotencyKey: "web@r1", Change: &signals.ChangeDetail{App: "web", Revision: "r1", Outcome: signals.Synced}}
	for _, w := range where {
		ref, err := entity.Parse(w)
		if err != nil {
			t.Fatal(err)
		}
		c.Targets = append(c.Targets, ref)
	}
	return signals.Parsed{Signals: []signals.Signal{c}}
}

// between runs fn once, in the first job that gets so far: after it has read what is stored of its
// signals and before it writes them.
func (s *site) between(fn func()) {
	var began atomic.Bool // fn runs a job that comes here too
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/between", Hooks: []kernel.HookUse{signals.Normalize.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
		signals.Normalize.On(c, kernel.DefaultStage, func(_ context.Context, _ signals.Stored, next kernel.Next[signals.Stored]) (signals.Stored, error) {
			if began.CompareAndSwap(false, true) {
				fn()
			}
			return next()
		})
		return nil
	}}))
	s.settle()
}

// ends runs the job of the group until it ends: one that finds that something came meanwhile runs
// again at once.
func (s *site) ends(tenant, id string) {
	s.Helper()
	for range 3 {
		err := s.queue.run(s.as(tenant), "ingest", id)
		if err == nil {
			return
		}
		if after, waits := jobs.Snoozed(err); !waits || after != 0 {
			s.Fatalf("the job of the group: %v", err)
		}
	}
	s.Fatal("the job of the group does not end")
}

// The two notices of a change may be read at once.
func TestTheTargetsOfAChangeAddUpAcrossTwoJobs(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	one, _ := s.takes("a", token, change(t, "workload:prod/shop/Deployment/web"))
	two, _ := s.takes("a", token, change(t, "workload:prod/shop/Deployment/api"))
	s.between(func() { s.ends("acme", two) })
	s.ends("acme", one)
	if g, err := s.reg.Group(s.as("acme"), one); err != nil || len(g.Signals) != 1 || len(g.Signals[0].Targets) != 2 {
		t.Errorf("the change landed on %+v, %v; want the workloads of both notices", g.Signals, err)
	}
}

// An older payload that is read late takes nothing back.
func TestAnOlderPayloadThatIsReadLate(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	older, _ := s.takes("a", token, change(t, "workload:prod/shop/Deployment/web"))
	s.clk.Advance(time.Minute)
	newer, _ := s.takes("a", token, change(t, "workload:prod/shop/Deployment/api"))
	s.ends("acme", newer)
	s.ends("acme", older)
	got, err := s.reg.Latest(s.as("acme"), "a", "web")
	if err != nil || got.Group != newer || !got.Seen.Equal(s.clk.Now()) || len(got.Targets) != 2 {
		t.Errorf("the change is %+v, %v; want the group and the time of the newer notice, and the targets of both", got, err)
	}
}

func TestEachGroupKeepsItsOwnFinding(t *testing.T) {
	for _, order := range []string{"older first", "newer first"} {
		t.Run(order, func(t *testing.T) {
			s := newSite(t, nil)
			_, token := s.adds("a")
			scan := func(result string) string {
				t.Helper()
				p := signals.Parsed{Snapshot: &signals.Snapshot{Scope: "shop", TakenAt: s.clk.Now()}, Signals: []signals.Signal{{
					Kind: signals.Finding, State: signals.Firing, SourceID: "web", IdempotencyKey: "web", Finding: &signals.FindingDetail{Result: result},
				}}}
				id, _ := s.takes("a", token, p)
				return id
			}
			first := scan("fail")
			s.clk.Advance(time.Minute)
			second := scan("error")
			if order == "older first" {
				s.ends("acme", first)
				s.ends("acme", second)
			} else {
				s.ends("acme", second)
				s.ends("acme", first)
			}
			for id, want := range map[string]string{first: "fail", second: "error"} {
				g, err := s.reg.Group(s.as("acme"), id)
				if err != nil || g.Snapshot == nil || len(g.Signals) != 1 || g.Signals[0].Finding == nil {
					t.Fatalf("the group is %+v, %v; want one finding", g, err)
				}
				if got := g.Signals[0].Finding.Result; got != want {
					t.Errorf("the scan at %v says %q, want %q", g.Snapshot.TakenAt, got, want)
				}
			}
		})
	}
}

// A sender may give neither a start nor an end. The first receipt of the resolution still counts,
// even if another job writes first, while the group and text are those of the latest delivery.
func TestARepeatedResolutionKeepsItsFirstReceipt(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	p := alerts("disk")
	p.Signals[0].State, p.Signals[0].IdempotencyKey = signals.Resolved, "disk"
	first := s.clk.Now()
	older, _ := s.takes("a", token, p)
	s.clk.Advance(time.Minute)
	p.Signals[0].Annotations = map[string]string{"note": "new"}
	newer, _ := s.takes("a", token, p)
	s.between(func() { s.ends("acme", newer) })
	s.ends("acme", older)
	check := func() {
		t.Helper()
		got, err := s.reg.Latest(s.as("acme"), "a", "disk")
		if err != nil || got.Group != newer || got.Annotations["note"] != "new" || !got.Seen.Equal(s.clk.Now()) || !got.FirstResolved.Equal(first) || !got.EndsAt.IsZero() {
			t.Errorf("the resolution is %+v, %v; first heard at %v", got, err, first)
		}
	}
	check()
	s.clk.Advance(time.Minute)
	s.takes("a", token, p)
	s.ends("acme", newer)
	check()
	s.clk.Advance(time.Minute)
	p.Signals[0].State = signals.Firing
	on, _ := s.takes("a", token, p)
	s.ends("acme", on)
	s.clk.Advance(time.Minute)
	p.Signals[0].State = signals.Resolved
	first = s.clk.Now()
	s.takes("a", token, p)
	s.ends("acme", newer)
	s.clk.Advance(time.Minute)
	s.takes("a", token, p)
	s.ends("acme", newer)
	check()
	s.clk.Advance(time.Minute)
	p.Signals[0].StartsAt, p.Signals[0].IdempotencyKey = s.clk.Now(), "disk@2"
	id, _ := s.takes("a", token, p)
	s.ends("acme", id)
	if got, err := s.reg.Latest(s.as("acme"), "a", "disk"); err != nil || got.Group != id || !got.FirstResolved.IsZero() && !got.FirstResolved.Equal(s.clk.Now()) {
		t.Errorf("the next occurrence is %+v, %v; want its own resolution", got, err)
	}
}

func TestAResolutionRepeatedBeforeItsJobKeepsItsFirstReceipt(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	p := alerts("disk")
	p.Signals[0].State, p.Signals[0].IdempotencyKey = signals.Resolved, "disk"
	twice := func() {
		t.Helper()
		first := s.clk.Now()
		id, _ := s.takes("a", token, p)
		s.clk.Advance(time.Minute)
		s.takes("a", token, p)
		s.ends("acme", id)
		got, err := s.reg.Latest(s.as("acme"), "a", "disk")
		if err != nil || !got.Seen.Equal(s.clk.Now()) || !got.FirstResolved.Equal(first) {
			t.Errorf("the resolution is %+v, %v; first heard at %v, last at %v", got, err, first, s.clk.Now())
		}
	}
	twice()
	s.clk.Advance(time.Minute)
	p.Signals[0].State = signals.Firing
	on, _ := s.takes("a", token, p)
	s.ends("acme", on)
	s.clk.Advance(time.Minute)
	p.Signals[0].State = signals.Resolved
	twice()
}

func TestAFiringReadLateDoesNotMoveAnEndPastTheWrite(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	p := alerts("disk")
	p.Signals[0].IdempotencyKey = "disk"
	resolve := func() {
		t.Helper()
		p.Signals[0].State = signals.Resolved
		id, _ := s.takes("a", token, p)
		s.ends("acme", id)
	}
	resolve()
	s.clk.Advance(time.Minute)
	firing := s.clk.Now()
	p.Signals[0].State = signals.Firing
	on, _ := s.takes("a", token, p)
	s.clk.Advance(time.Minute)
	resolve()
	s.clk.Advance(time.Minute)
	write := s.clk.Now()
	s.clk.Advance(time.Minute)
	resolve()
	s.clk.Advance(time.Minute)
	s.ends("acme", on)
	s.clk.Advance(time.Minute)
	resolve()
	if got, err := s.reg.Latest(s.as("acme"), "a", "disk"); err != nil || !got.FirstResolved.Equal(firing) || got.FirstResolved.After(write) {
		t.Errorf("the resolution is %+v, %v; want the firing at %v, before the write at %v", got, err, firing, write)
	}
}

// A payload that comes again after Repeat is read again, also when it comes while its job runs, and
// what the group said before stays readable until then.
func TestAPayloadThatComesWhileItIsRead(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	id, _ := s.takes("a", token, alerts("beat"))
	s.between(func() {
		s.clk.Advance(31 * time.Second)
		if _, repeat := s.takes("a", token, alerts("beat")); repeat {
			t.Error("a payload that comes again after the time of a repeat is one")
		}
	})
	s.ends("acme", id)
	g, err := s.reg.Group(s.as("acme"), id)
	if err != nil || !g.Received.Equal(s.clk.Now()) || !g.Signals[0].Seen.Equal(s.clk.Now()) || len(s.queue.waiting("ingest")) != 0 {
		t.Errorf("the group is %+v, %v, with the jobs %+v; want it read as it came last", g, err, s.queue.waiting("ingest"))
	}
	// Once it was read, its event may still be on the way when it comes again.
	s.clk.Advance(31 * time.Second)
	s.takes("a", token, alerts("beat"))
	if g, err := s.reg.Group(s.as("acme"), id); err != nil || len(g.Signals) != 1 {
		t.Errorf("while the group waits to be read again it is %+v, %v; want what it said", g, err)
	}
}

// A job may end just before the payload comes again, and the queue may still count it as one that
// runs. So a group that was read has a new job, which no other one holds back.
func TestAPayloadThatComesAgainHasAJobOfItsOwn(t *testing.T) {
	{
		s := newSite(t, nil)
		_, token := s.adds("a")
		id, _ := s.takes("a", token, alerts("beat"))
		s.works("acme", id)
		s.queue.runs("acme", id)
		s.clk.Advance(31 * time.Second)
		s.takes("a", token, alerts("beat"))
		if got := s.queue.waiting("ingest"); len(got) != 2 {
			t.Errorf("beside the job that is about to end there are %+v, want one more", got)
		}
	}
	// One that waits has its job already, however often the payload comes.
	s := newSite(t, nil)
	_, token := s.adds("a")
	for range 3 {
		s.takes("a", token, alerts("beat"))
		s.clk.Advance(time.Minute)
	}
	if got := s.queue.waiting("ingest"); len(got) > 2 {
		t.Errorf("a payload that waits has %d jobs", len(got))
	}
}

// An alert whose end was read before its beginning is over, and opens nothing.
func TestTheEndOfAnAlertIsReadFirst(t *testing.T) {
	send := func() (s *site, firing, resolved string) {
		s = newSite(t, nil)
		_, token := s.adds("a")
		on, off := alerts("cart"), alerts("cart")
		off.Signals[0].State = signals.Resolved
		firing, _ = s.takes("a", token, on)
		s.clk.Advance(time.Minute)
		resolved, _ = s.takes("a", token, off)
		return s, firing, resolved
	}
	is := func(s *site, firing string) {
		s.Helper()
		g, err := s.reg.Group(s.as("acme"), firing)
		asked := s.placer.Asked()
		if err != nil || g.Signals[0].State != signals.Firing || asked[len(asked)-1].Alert.Signal.State != signals.Resolved {
			s.Errorf("the alert is %+v, %v, placed as %+v; want it firing, as it was sent, and placed as one that is over", g.Signals, err, asked[len(asked)-1])
		}
		if last, err := s.reg.Latest(s.as("acme"), "a", "cart"); err != nil || last.State != signals.Resolved {
			s.Errorf("the last that is known of the alert is %+v, %v", last, err)
		}
	}
	{
		s, firing, resolved := send()
		s.ends("acme", resolved)
		s.ends("acme", firing)
		is(s, firing)
		if g, _ := s.reg.Group(s.as("acme"), firing); g.Signals[0].Placement.Rule != correlator.Ended {
			t.Errorf("the alert is placed by %+v, want the rule that opens nothing", g.Signals[0].Placement)
		}
	}
	{ // or while the beginning is placed
		s, firing, resolved := send()
		s.between(func() { s.ends("acme", resolved) })
		s.ends("acme", firing)
		is(s, firing)
	}
	// One that fires again after its end is not over.
	s, firing, resolved := send()
	s.ends("acme", firing)
	s.ends("acme", resolved)
	s.clk.Advance(time.Minute)
	again, _ := s.takes("a", s.token("acme"), alerts("cart"))
	s.ends("acme", again)
	if g, err := s.reg.Group(s.as("acme"), again); err != nil || g.Signals[0].Placement.Rule == correlator.Ended {
		t.Errorf("an alert that fires again is %+v, %v", g.Signals, err)
	}
}

// A payload is of the route that it came by: one that was refused at the wrong one is read when it
// comes by the right one, at once.
func TestAPayloadThatFirstCameByAnotherRoute(t *testing.T) {
	s := newSite(t, nil)
	s.sender("a", parser{routes: []signals.Route{{Family: "sample", Auth: signals.Bearer()}, {Suffix: "other", Family: "other", Auth: signals.Bearer()}}, refuses: "sample"})
	token := s.token("acme")
	wrong, _ := s.takes("a", token, alerts("cart"))
	s.works("acme", wrong)
	right, repeat := s.takes("a/other", token, alerts("cart"))
	s.works("acme", right)
	if g, err := s.reg.Group(s.as("acme"), right); repeat || err != nil || g.Family != "other" || len(g.Signals) != 1 {
		t.Errorf("by the right route the payload is a repeat: %v, and its group is %+v, %v", repeat, g, err)
	}
}

// The count of a cut payload goes with an alert that is asked about: the beat of the dead-man watch
// belongs to no incident and to no storm.
func TestTheCountOfACutPayloadThatBeginsWithTheBeat(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	p := alerts("beat", "cart", "shop")
	p.Truncated, p.Signals[0].Labels = 40, map[string]string{"alertname": "Watchdog"}
	id, _ := s.takes("a", token, p)
	s.works("acme", id)
	var got []int
	for _, a := range s.placer.Asked() {
		got = append(got, a.Alert.Omitted)
	}
	if !slices.Equal(got, []int{0, 40, 0}) {
		t.Errorf("correlator was told of %v alerts that are left out, want 40 with the first that is no beat", got)
	}
}

// What cannot be written now or ever is refused, and does not come again a thousand times.
func TestASignalThatCannotBeWritten(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/years", Hooks: []kernel.HookUse{signals.Normalize.Use(kernel.DefaultStage)}, Apply: func(c *kernel.Context, _ any) error {
		signals.Normalize.On(c, kernel.DefaultStage, func(_ context.Context, _ signals.Stored, next kernel.Next[signals.Stored]) (signals.Stored, error) {
			v, err := next()
			v.EndsAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			return v, err
		})
		return nil
	}}))
	s.settle()
	id, _ := s.takes("a", token, alerts("cart"))
	s.works("acme", id)
	if n := s.counted("aiops_ingest_refused_total", "a"); n != 1 {
		t.Errorf("%d payloads are counted as refused, want 1", n)
	}
}

// Neither a token nor a payload gets into a log, whatever goes wrong.
func TestALogSaysNothingOfARequest(t *testing.T) {
	s := newSite(t, nil)
	_, token := s.adds("a")
	id, _ := s.takes("a", token, `"SECRET"`)
	s.works("acme", id)
	s.queue.fail(errDown)
	r := httptest.NewRequest(http.MethodPost, signals.Prefix+"a/"+token, strings.NewReader("SECRET"))
	if w := s.do(httpdef.Public, r); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("the answer is %d", w.Code)
	}
	if got := s.log.String(); strings.Contains(got, "SECRET") || strings.Contains(got, token) || !strings.Contains(got, "is refused") || !strings.Contains(got, "cannot be taken now") {
		t.Errorf("the log says %s", got)
	}
	if n := s.counted("aiops_ingest_refused_total", "a"); n != 1 {
		t.Errorf("%d payloads are counted as refused, want 1", n)
	}
}

// The job of a row that is away waits, and takes no attempt.
func TestAJobWaitsForItsRow(t *testing.T) {
	s := newSite(t, nil)
	f, token := s.adds("a")
	id, _ := s.takes("a", token, alerts("cart"))
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.settle()
	err := s.queue.run(s.as("acme"), "ingest", id)
	if _, waits := jobs.Snoozed(err); !waits {
		t.Fatalf("the job of a row that is away ends with %v, want a snooze", err)
	}
	if w := s.post("a", token, alerts("x")); w.Code == http.StatusOK {
		t.Errorf("the route of a row that is away answers %d", w.Code)
	}
	s.adds("a")
	s.works("acme", id)
}

func TestTheRoutesOfAnOperator(t *testing.T) {
	s := newSite(t, nil)
	s.adds("a")
	allowed := true
	s.http.Identify(func(r *http.Request) (context.Context, bool) { return s.as("acme"), r.Header.Get("X-Who") != "" })
	s.http.Permit(func(_ context.Context, p tenants.Permission) bool { return allowed && p == tenants.SecretsWrite })
	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, "/v1/admin/signals/"+path, strings.NewReader(body))
		r.Header.Set("X-Who", "ann")
		w := s.do(httpdef.Internal, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	code, made := call("POST", "tokens", `{"name":"alert router"}`)
	token, _ := made["token"].(string)
	if code != http.StatusCreated || token == "" || made["name"] != "alert router" {
		t.Fatalf("POST tokens = %d %v", code, made)
	}
	s.takes("a", token, alerts("cart"))
	if code, out := call("GET", "tokens", ""); code != 200 || strings.Contains(fmt.Sprint(out), token) || !strings.Contains(fmt.Sprint(out), "alert router") {
		t.Errorf("GET tokens = %d %v", code, out)
	}
	if code, _ := call("DELETE", "tokens/"+made["id"].(string), ""); code != http.StatusNoContent {
		t.Errorf("DELETE of a token = %d", code)
	}
	if w := s.post("a", token, alerts("cart")); w.Code != http.StatusUnauthorized {
		t.Errorf("a token that is deleted is answered %d", w.Code)
	}
	if code, out := call("PUT", "maps/label?row=a", `{"version":0,"labels":[{"kind":"host","from":["instance"],"stripPort":true}]}`); code != 200 || out["version"] != 1.0 {
		t.Errorf("PUT of a label map = %d %v", code, out)
	}
	if code, out := call("GET", "maps/label?row=a", ""); code != 200 || out["version"] != 1.0 || out["row"] != "a" {
		t.Errorf("GET of a label map = %d %v", code, out)
	}
	for what, c := range map[string]struct {
		method, path, body string
		want               int
	}{
		"a token with no name":     {"POST", "tokens", `{}`, 400},
		"a body of another shape":  {"POST", "tokens", `{"nome":"x"}`, 400},
		"a token of nobody":        {"DELETE", "tokens/x", "", 404},
		"job as a service":         {"PUT", "maps/label", `{"labels":[{"to":"service","from":["job"]}]}`, 400},
		"instance for every row":   {"PUT", "maps/label", `{"labels":[{"kind":"host","from":["instance"],"stripPort":true}]}`, 400},
		"an old version":           {"PUT", "maps/label?row=a", `{"version":0,"labels":[]}`, 409},
		"a kind that is no map":    {"GET", "maps/colour", "", 400},
		"a severity of no meaning": {"PUT", "maps/severity", `{"words":{"P1":"red"}}`, 400},
	} {
		if code, out := call(c.method, c.path, c.body); code != c.want || out["error"] == nil {
			t.Errorf("%s: %d %v, want %d", what, code, out, c.want)
		}
	}
	allowed = false
	if code, _ := call("GET", "tokens", ""); code != http.StatusForbidden {
		t.Errorf("a subject without the permission gets %d", code)
	}
	page, err := s.audit.Export(s.as("acme"), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range page.Events {
		said = append(said, e.Action+" "+e.Object)
		if strings.Contains(fmt.Sprint(e), token) {
			t.Errorf("a record holds the token: %+v", e)
		}
	}
	if want := []string{"ingest_token.created", "ingest_token.created", "ingest_token.deleted", "signal_map.written label/a"}; len(said) != 4 || !strings.HasPrefix(said[1], want[1]) || !strings.HasPrefix(said[2], want[2]) || said[3] != want[3] {
		t.Errorf("the chain says %q, want %q", said, want)
	}
}
