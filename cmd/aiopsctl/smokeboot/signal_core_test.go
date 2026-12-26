// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	limiterrow "github.com/mutex-solutions/aiops-platform/plugins/limiter"
	signalcore "github.com/mutex-solutions/aiops-platform/plugins/signal-core"
	alertwebhook "github.com/mutex-solutions/aiops-platform/plugins/signal-ingest-alert-webhook"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	correlatorfake "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// signalStateful are the rows with a schema on the way of a signal, beside secrets.
var signalStateful = []kernel.Plugin{kvpostgres.Plugin, jobsqueue.Plugin, eventsoutbox.Plugin, auditchain.Plugin, limiterrow.Plugin, signalcore.Plugin}

// signalProcess is one process with signal-core and the row of the alert router over the real rows
// of sql, kv, jobs, events, audit, secrets and limiter. The listener, the tenants, the composition
// and, where a test mounts no other, correlator are fakes.
type signalProcess struct {
	*secretsSite
	web    *httpfake.Fake
	clk    *clockfake.Clock
	placer *correlatorfake.Fake
	reg    signals.Registry

	mu   sync.Mutex
	told []string // the tenant and the group of each event that a subscriber here got
}

// newSignalProcess mounts what places the alerts, the provider of correlator with what it needs, in
// the place of the fake.
func newSignalProcess(t *testing.T, s *secretsSite, sender kernel.Plugin, placing ...kernel.Plugin) *signalProcess {
	t.Helper()
	p := &signalProcess{secretsSite: s}
	var clk, web, placer kernel.Plugin
	p.clk, clk = clockfake.NewAt(time.Now())
	p.web, web = httpfake.New()
	p.placer, placer = correlatorfake.New()
	kerneltest.Mount(s.root, clk, web)
	if len(placing) == 0 {
		kerneltest.Mount(s.root, placer)
	}
	s.launcher.ModulesFn = func() (linked []launch.ModuleInfo) { // whose kinds jobs-queue works
		for _, p := range slices.Concat(signalStateful, placing) {
			linked = append(linked, moduleOf(t, p))
		}
		return linked
	}
	if err := errors.Join(s.chain.Dispose(t.Context()), s.chain.Await(t.Context())); err != nil { // the row of secrets waits for the real chain
		t.Fatal(err)
	}
	for _, row := range []struct {
		plugin kernel.Plugin
		cfg    map[string]any
	}{{kvpostgres.Plugin, nil}, {jobsqueue.Plugin, nil}, {eventsoutbox.Plugin, nil}, {auditchain.Plugin, map[string]any{"sealEvery": never}}, {limiterrow.Plugin, nil}, {signalcore.Plugin, nil}} {
		s.mount(row.plugin, row.cfg, moduleOf(t, row.plugin))
	}
	for _, p := range placing {
		s.mount(p, nil, moduleOf(t, p))
	}
	reader := kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error { p.reg = signals.Key.Of(c); return nil }})
	kerneltest.Mount(s.root, sender, reader)
	return p
}

// newSignalSite makes the database with every schema, and the first process of the site.
func newSignalSite(t *testing.T, sender kernel.Plugin) *signalProcess {
	t.Helper()
	return newSignalProcess(t, newSecretsSite(t, signalStateful...), sender)
}

func (p *signalProcess) replica(t *testing.T, sender kernel.Plugin) *signalProcess {
	t.Helper()
	s := p.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(s.root, rows)
	return newSignalProcess(t, s, sender)
}

// subscribes counts the events that reach a subscriber in p.
func (p *signalProcess) subscribes(t *testing.T) {
	t.Helper()
	p.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/subscriber", Inject: []kernel.Dep{kernel.Need(events.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return events.Key.Of(c).Subscribe(c, signals.TopicReceived, func(ctx context.Context, e events.Event) error {
			var r signals.Received
			if err := json.Unmarshal(e.Payload, &r); err != nil {
				return err
			}
			h, _ := tenants.FromContext(ctx)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.told = append(p.told, h.Tenant()+" "+r.Group)
			return nil
		})
	}}), nil, launch.ModuleInfo{ID: "aiops-test/subscriber", Scope: "aiops-test/subscriber"})
}

func (p *signalProcess) events() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.told)
}

// posts sends a payload and returns the code and the acknowledgement.
func (p *signalProcess) posts(t *testing.T, token string, body []byte) (int, string, bool) {
	t.Helper()
	return p.postsTo(t, "alert-webhook", token, body)
}

func (p *signalProcess) postsTo(t *testing.T, row, token string, body []byte) (int, string, bool) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/ingest/"+row, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	res := p.web.Do(httpdef.Public, r)
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out struct {
		ID        string
		Duplicate bool
	}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out.ID, out.Duplicate
}

func (p *signalProcess) token(t *testing.T, tenant string) string {
	t.Helper()
	_, text, err := p.reg.CreateToken(tenantsfake.As(t.Context(), tenant), "alert router")
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// routerPayload is a payload of the alert router with n alerts of the group.
func routerPayload(group string, n int) []byte {
	var alerts []string
	for i := range n {
		alerts = append(alerts, fmt.Sprintf(`{"status":"firing","labels":{"alertname":"A","service":"%s-%d","namespace":"shop","cluster":"prod","severity":"warning"},"annotations":{"summary":"%s"},"startsAt":"2026-01-02T03:04:05Z","fingerprint":"%s-%d"}`,
			group, i, strings.Repeat("x", 100), group, i))
	}
	return []byte(`{"version":"4","truncatedAlerts":0,"alerts":[` + strings.Join(alerts, ",") + `]}`)
}

// TestSignalsTwoReplicasOnDSN: two processes take the same payloads at once, as an alert router
// behind a balancer sends them again. Each payload is kept once and read once, its signals have
// one event, two tenants see nothing of each other, and the store has no text of a token.
func TestSignalsTwoReplicasOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	one := newSignalSite(t, alertwebhook.Plugin)
	two := one.replica(t, alertwebhook.Plugin)
	one.subscribes(t)
	const payloads, alerts = 12, 5
	tokens := map[string]string{"acme": one.token(t, "acme"), "globex": two.token(t, "globex")}
	var mu sync.Mutex
	groups := map[string]bool{}
	var wg sync.WaitGroup
	for tenant, token := range tokens {
		for i := range payloads {
			for _, p := range []*signalProcess{one, two, one} {
				wg.Go(func() {
					code, id, _ := p.posts(t, token, routerPayload(fmt.Sprint("g", i), alerts))
					if code != http.StatusOK {
						t.Errorf("a payload is answered %d", code)
					}
					mu.Lock()
					defer mu.Unlock()
					groups[tenant+" "+id] = true
				})
			}
		}
	}
	wg.Wait()
	if len(groups) != 2*payloads {
		t.Fatalf("%d groups are acknowledged, want %d", len(groups), 2*payloads)
	}
	one.until("the event of each group", func() bool {
		seen := map[string]bool{}
		for _, e := range one.events() {
			seen[e] = true
		}
		return len(seen) == 2*payloads
	})
	var kept, read, stored, jobs int
	if err := one.admin.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM signal_core.raw_group), (SELECT count(*) FROM signal_core.raw_group WHERE status = 'read'),
		(SELECT count(*) FROM signal_core.signal), (SELECT count(*) FROM `+jobsTable+` WHERE kind = 'signal_core.ingest' AND state = 'completed')`).Scan(&kept, &read, &stored, &jobs); err != nil {
		t.Fatal(err)
	}
	if kept != 2*payloads || read != kept || stored != 2*payloads*alerts {
		t.Errorf("%d payloads are kept and %d read, with %d signals; want %d, %d and %d", kept, read, stored, 2*payloads, 2*payloads, 2*payloads*alerts)
	}
	for tenant := range tokens {
		s, err := two.reg.Latest(tenantsfake.As(t.Context(), tenant), "alert-webhook", "g3-2")
		if err != nil || s.Placement.Key.String() != "service:prod/shop/g3-2" {
			t.Errorf("the signal for %s is %+v, %v", tenant, s, err)
		}
	}
	if _, err := one.reg.Latest(tenantsfake.As(t.Context(), "initech"), "alert-webhook", "g3-2"); err == nil {
		t.Error("a third tenant sees a signal")
	}
	for _, query := range []string{`SELECT t::text FROM signal_core.ingest_token t`, `SELECT e::text FROM audit_chain.audit_event e`} {
		rows, err := Column(t.Context(), one.db, query)
		if err != nil || len(rows) == 0 {
			t.Fatalf("%s: %d rows, %v", query, len(rows), err)
		}
		for _, row := range rows {
			for _, token := range tokens {
				if strings.Contains(row, token) || strings.Contains(row, token[len(token)-20:]) {
					t.Errorf("a token is stored: %s", row)
				}
			}
		}
	}
}

// TestAPayloadThatComesAgainAsItsJobEndsOnDSN: the same payload comes at each moment around the end of
// its job, with the time of a repeat over. The queue counts a job as one that runs for a moment after
// what it wrote is there. Whatever the moment, the payload is read again, the subscriber can read the
// group of each event, and nothing is left waiting.
func TestAPayloadThatComesAgainAsItsJobEndsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	p := newSignalSite(t, alertwebhook.Plugin)
	var unread atomic.Int32
	p.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/subscriber", Inject: []kernel.Dep{kernel.Need(events.Key), kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error {
		reg := signals.Key.Of(c)
		return events.Key.Of(c).Subscribe(c, signals.TopicReceived, func(ctx context.Context, e events.Event) error {
			var r signals.Received
			if err := json.Unmarshal(e.Payload, &r); err != nil {
				return err
			}
			if _, err := reg.Group(ctx, r.Group); err != nil {
				unread.Add(1)
			}
			return nil
		})
	}}), nil, launch.ModuleInfo{ID: "aiops-test/subscriber", Scope: "aiops-test/subscriber"})
	token := p.token(t, "acme")
	count := func(query string) (n int) {
		t.Helper()
		if err := p.admin.QueryRow(t.Context(), query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const rounds = 12
	for i := range rounds {
		body := routerPayload(fmt.Sprint("again", i), 1)
		if code, _, _ := p.posts(t, token, body); code != http.StatusOK {
			t.Fatalf("the payload is answered %d", code)
		}
		p.until("the payload to be read", func() bool {
			return count(`SELECT count(*) FROM signal_core.raw_group WHERE status = 'read'`) > i
		})
		p.clk.Advance(31 * time.Second)
		time.Sleep(time.Duration(i%4) * 5 * time.Millisecond)
		if code, _, repeat := p.posts(t, token, body); code != http.StatusOK || repeat {
			t.Fatalf("the payload that comes again is answered %d, a repeat: %v", code, repeat)
		}
		if n := count(`SELECT count(*) FROM signal_core.raw_group WHERE status = 'waiting'`); n > 0 {
			end := time.Now().Add(10 * time.Second)
			for n > 0 && time.Now().Before(end) {
				time.Sleep(20 * time.Millisecond)
				n = count(`SELECT count(*) FROM signal_core.raw_group WHERE status = 'waiting'`)
			}
			if n > 0 {
				t.Fatalf("in round %d the payload is acknowledged and nobody reads it: %d jobs are not over", i, count(`SELECT count(*) FROM `+jobsTable+` WHERE kind = 'signal_core.ingest' AND state <> 'completed'`))
			}
		}
	}
	p.until("the events", func() bool {
		return count(`SELECT count(*) FROM events_outbox.outbox WHERE topic = 'signal.received'`) == 2*rounds
	})
	if n := unread.Load(); n != 0 {
		t.Errorf("of %d events the group of %d could not be read", 2*rounds, n)
	}
}

// stuck is a sender whose parser gives no answer while it is asked to.
type stuck struct {
	c       *kernel.Context
	entered chan struct{}
}

func (stuck) Routes(context.Context) (*signals.RouteList, error) {
	return &signals.RouteList{Routes: []signals.Route{{Family: "alert-router", Auth: signals.Bearer()}}}, nil
}

func (s stuck) Parse(ctx context.Context, _ *signals.RawGroup) (*signals.Parsed, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestSignalsAProcessThatLeavesOnDSN: the process that acknowledged a payload goes away while it is
// read. The payload was stored before the acknowledgement, so another process reads it, once.
func TestSignalsAProcessThatLeavesOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	entered := make(chan struct{}, 1)
	one := newSignalSite(t, kernel.Define(kernel.Plugin{ID: "aiops-test/stuck", Inject: []kernel.Dep{kernel.Need(signals.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return signals.Key.Of(c).Register(c, "alert-webhook", stuck{c, entered})
		}}))
	code, id, _ := one.posts(t, one.token(t, "acme"), routerPayload("g", 3))
	if code != http.StatusOK {
		t.Fatalf("the payload is answered %d", code)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("nobody reads the payload")
	}
	two := one.replica(t, alertwebhook.Plugin)
	two.subscribes(t)
	if err := one.root.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	acme := tenantsfake.As(t.Context(), "acme")
	two.until("the payload is read", func() bool { _, err := two.reg.Group(acme, id); return err == nil })
	two.until("the event of the group", func() bool { return len(two.events()) > 0 })
	g, err := two.reg.Group(acme, id)
	if err != nil || len(g.Signals) != 3 {
		t.Errorf("the group is %+v, %v", g, err)
	}
	var n int
	if err := two.admin.QueryRow(t.Context(), `SELECT count(*) FROM events_outbox.outbox WHERE topic = 'signal.received'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("the group has %d events, %v; want 1", n, err)
	}
}

// choosy is a sender whose parser gives no answer to a payload that has one of the words, and reads any
// other one. A word counts for as many payloads as it says.
type choosy struct {
	stuck
	mu    *sync.Mutex
	words map[string]int
}

func (c choosy) Parse(ctx context.Context, g *signals.RawGroup) (*signals.Parsed, error) {
	c.mu.Lock()
	hangs := false
	for word, n := range c.words {
		if n > 0 && strings.Contains(string(g.Body), word) {
			c.words[word], hangs = n-1, true
		}
	}
	c.mu.Unlock()
	if hangs {
		return c.stuck.Parse(ctx, g)
	}
	return &signals.Parsed{}, nil
}

// TestSignalsAParserThatHangsOnDSN: a parser of another process whose session stands and that answers
// nothing holds a worker for the whole of its deadline. It does so for more tenants than there are
// workers, and the alerts of another tenant, of another row, are read all the same. One that hangs for the
// payloads of one tenant alone reads those of the others, one that timed out once too, and also where it
// answers that tenant in between (ADR-047 decision 94).
func TestSignalsAParserThatHangsOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	site := func(t *testing.T, parser func(*kernel.Context) signals.Ingest) (*signalProcess, func(tenant string) string) {
		p := newSignalSite(t, alertwebhook.Plugin)
		kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/hung", Inject: []kernel.Dep{kernel.Need(signals.Key)},
			Apply: func(c *kernel.Context, _ any) error { return signals.Key.Of(c).Register(c, "hung", parser(c)) }}))
		done := make(chan struct{})
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(func() { cancel(); <-done })
		go func() { // the clock runs with the real one, for the breakers
			defer close(done)
			for last := time.Now(); ctx.Err() == nil; time.Sleep(10 * time.Millisecond) {
				now := time.Now()
				p.clk.Advance(now.Sub(last))
				last = now
			}
		}()
		return p, func(tenant string) string {
			p.directory.Put(tenants.Record{ID: tenant, Status: tenants.StatusActive}, tenants.Limits{Version: 1})
			return p.token(t, tenant)
		}
	}
	t.Run("for every tenant", func(t *testing.T) {
		p, admits := site(t, func(c *kernel.Context) signals.Ingest { return stuck{c, nil} })
		for i := range 20 {
			token := admits(fmt.Sprint("tenant-", i))
			for n := range 8 {
				if code, _, _ := p.postsTo(t, "hung", token, routerPayload(fmt.Sprint("h", n), 1)); code != http.StatusOK {
					t.Fatalf("a payload for the row that hangs is answered %d", code)
				}
			}
		}
		token, acme, longest := p.token(t, "acme"), tenantsfake.As(t.Context(), "acme"), time.Duration(0)
		for n := range 15 { // for longer than the deadline and the rest of the guard
			began := time.Now()
			code, id, _ := p.posts(t, token, routerPayload(fmt.Sprint("g", n), 1))
			if code != http.StatusOK {
				t.Fatalf("a payload is answered %d", code)
			}
			for {
				if _, err := p.reg.Group(acme, id); err == nil {
					break
				}
				if time.Since(began) > 10*time.Second {
					t.Fatalf("the alert %d of another tenant is not read within 10 s", n)
				}
				time.Sleep(10 * time.Millisecond)
			}
			longest = max(longest, time.Since(began))
			time.Sleep(2 * time.Second)
		}
		t.Logf("an alert of another tenant waited for %s at the most", longest)
	})
	t.Run("for one tenant", func(t *testing.T) {
		entered := make(chan struct{}, 40)
		mu, words := &sync.Mutex{}, map[string]int{"hostile": 1 << 30, "good-0": 1}
		left := func() bool { mu.Lock(); defer mu.Unlock(); return words["good-0"] > 0 }
		p, admits := site(t, func(c *kernel.Context) signals.Ingest { return choosy{stuck{c, entered}, mu, words} })
		evil, good := admits("evil"), admits("good")
		for n := range 40 {
			if code, _, _ := p.postsTo(t, "hung", evil, routerPayload(fmt.Sprint("hostile-", n), 1)); code != http.StatusOK {
				t.Fatalf("a payload that hangs is answered %d", code)
			}
		}
		for range 5 { // as many as open its own breaker
			<-entered
		}
		began := time.Now()
		var ids []string
		for n := range 3 {
			code, id, _ := p.postsTo(t, "hung", good, routerPayload(fmt.Sprint("good-", n), 1))
			if code != http.StatusOK {
				t.Fatalf("a payload is answered %d", code)
			}
			ids = append(ids, id)
			for n == 0 && left() { // the first one takes its time once, and no answer of the row comes meanwhile
				time.Sleep(10 * time.Millisecond)
			}
			if n == 0 {
				time.Sleep(11 * time.Second) // the deadline of the guard, and a second
			}
		}
		for n, id := range ids {
			for {
				if _, err := p.reg.Group(tenantsfake.As(t.Context(), "good"), id); err == nil {
					break
				}
				if time.Since(began) > 90*time.Second {
					t.Fatalf("the payload %d of another tenant is not read within 90 s", n)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		t.Logf("the payloads of another tenant were read after %s", time.Since(began))
	})
	// Its own breaker never opens, since the row answers it in between.
	t.Run("for a part of what one tenant sends", func(t *testing.T) {
		p, admits := site(t, func(c *kernel.Context) signals.Ingest {
			return choosy{stuck{c, nil}, &sync.Mutex{}, map[string]int{"hostile": 1 << 30}}
		})
		mixed, good := admits("mixed"), admits("good")
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		defer wg.Wait()
		defer cancel()
		wg.Go(func() {
			for n := 0; ctx.Err() == nil; n++ {
				name := "well-"
				if n%4 == 0 {
					name = "hostile-"
				}
				if code, _, _ := p.postsTo(t, "hung", mixed, routerPayload(fmt.Sprint(name, n), 1)); code != http.StatusOK {
					t.Errorf("a payload that hangs in part is answered %d", code)
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
		time.Sleep(5 * time.Second) // the row is full
		longest := time.Duration(0)
		for n := range 5 {
			began := time.Now()
			code, id, _ := p.postsTo(t, "hung", good, routerPayload(fmt.Sprint("good-", n), 1))
			if code != http.StatusOK {
				t.Fatalf("a payload is answered %d", code)
			}
			for {
				if _, err := p.reg.Group(tenantsfake.As(t.Context(), "good"), id); err == nil {
					break
				}
				if time.Since(began) > 45*time.Second { // a place is free after a deadline of 10 s, and is kept for a job that looks each 5 s
					t.Fatalf("the payload %d of another tenant is not read within 45 s", n)
				}
				time.Sleep(10 * time.Millisecond)
			}
			longest = max(longest, time.Since(began))
		}
		t.Logf("a payload of another tenant waited for %s at the most", longest)
	})
}

// TestSignalsAcknowledgementOnDSN measures the acknowledgement of a payload of 100 alerts, from
// the request to its answer with four senders at a time, against the target of 250 ms at the 99th
// percentile (03-c3-kernel.md section 6). It has the database and none of the network.
//
// Other work of the machine only makes it slower. So the best of five rounds is held to the target,
// and before each payload its sender has the database commit one row: where the 99th percentile of
// that alone is over 25 ms, a tenth of the target, the round says nothing of the row. An
// acknowledgement that is slow by itself leaves the commit as it is, and fails.
func TestSignalsAcknowledgementOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	p := newSignalSite(t, alertwebhook.Plugin)
	token := p.token(t, "acme")
	if _, err := p.admin.Exec(t.Context(), "CREATE TABLE public.yardstick (n int)"); err != nil {
		t.Fatal(err)
	}
	const rounds, senders, each = 5, 4, 50
	judged := false
	for round := range rounds {
		var mu sync.Mutex
		var took, commits []time.Duration
		var wg sync.WaitGroup
		for s := range senders {
			wg.Go(func() {
				for i := range each {
					body := routerPayload(fmt.Sprintf("r%d-s%d-%d", round, s, i), 100)
					began := time.Now()
					if _, err := p.admin.Exec(t.Context(), "INSERT INTO public.yardstick VALUES (1)"); err != nil {
						t.Error(err)
					}
					committed := time.Now()
					code, _, _ := p.posts(t, token, body)
					d := time.Since(committed)
					if code != http.StatusOK {
						t.Errorf("a payload is answered %d", code)
					}
					mu.Lock()
					took, commits = append(took, d), append(commits, committed.Sub(began))
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		slices.Sort(took)
		slices.Sort(commits)
		p50, p99, commit := took[len(took)/2], took[len(took)*99/100], commits[len(commits)*99/100]
		t.Logf("the acknowledgement of %d payloads of 100 alerts: p50 %s, p99 %s; the p99 of a commit: %s", len(took), p50, p99, commit)
		if p99 <= 250*time.Millisecond || t.Failed() {
			return
		}
		judged = judged || commit <= 25*time.Millisecond
	}
	if judged {
		t.Fatalf("the p99 of the acknowledgement is over 250ms in each of %d rounds", rounds)
	}
	t.Logf("NOT JUDGED: the machine was too slow in each of %d rounds", rounds)
}
