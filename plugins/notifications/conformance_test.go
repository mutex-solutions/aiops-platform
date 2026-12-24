// SPDX-License-Identifier: Apache-2.0

package notifications_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/notifications"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

const window = time.Hour // which no case reaches but by the clock of the site

// site is one process with the row over the fakes of what it needs, and a database for its lock.
// The clock stands still.
type site struct {
	*testing.T
	root    *kernel.Root
	clk     *clockfake.Clock
	jobs    *jobsfake.Fake
	tenants *tenantsfake.Fake
	pii     *piifake.Fake
	rows    *compositionfake.Reader
	chain   *flakyChain
	fiber   *kernel.Fiber

	reg   notifiers.Registry
	audit audit.Audit

	relay func() error // of the outbox, to the subscriber below

	mu     sync.Mutex
	events []string // what a subscriber got: the topic and the payload
}

// flakyChain is a provider of audit over the fake, which refuses while down is set.
type flakyChain struct {
	audit.Audit
	mu      sync.Mutex
	down    error
	emitted func() int // how many events were written so far
	seen    []int      // that count at each record
}

func (f *flakyChain) fail(err error) { f.mu.Lock(); defer f.mu.Unlock(); f.down = err }

func (f *flakyChain) AppendTx(tx sql.Tx, r audit.Record) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return f.down
	}
	f.seen = append(f.seen, f.emitted())
	return f.Audit.AppendTx(tx, r)
}

func config(perSecond int, guard map[string]any) map[string]any {
	return map[string]any{"digest": window.String(), "pace": map[string]any{"perSecond": int64(perSecond)}, "guard": guard}
}

// newSite mounts the row with cfg, and before it more. uncommitted leaves the composition without
// a generation.
func newSite(t *testing.T, cfg map[string]any, uncommitted bool, more ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t), chain: &flakyChain{}}
	var clk, queue, tens, scrub, rows kernel.Plugin
	s.clk, clk = clockfake.New()
	s.jobs, queue = jobsfake.NewWith(s.clk.Now)
	s.tenants, tens = tenantsfake.New()
	s.pii, scrub = piifake.New()
	s.rows, rows = compositionfake.New()
	if !uncommitted {
		s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	}
	_, store := kvfake.NewWith(s.clk.Now)
	outbox, relay := eventsfake.New()
	s.chain.emitted = func() (n int) {
		for _, c := range outbox.TenantCalls() {
			if c.Method == "EmitTx" {
				n++
			}
		}
		return n
	}
	_, chain := auditfake.New()
	kerneltest.Mount(s.root, clk, queue, tens, scrub, rows, store, relay, sqlfake.For(t, notifications.Plugin).Plugin)
	inner := s.root.Context().Isolate(audit.Key) // of the fake, behind the one that refuses
	for _, p := range []kernel.Plugin{chain, kernel.Define(kernel.Plugin{ID: "test/chain", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.chain.Audit = audit.Key.Of(c); return nil }})} {
		if err := inner.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/flaky-chain", Provides: []kernel.AnyKey{audit.Key},
		Apply: func(c *kernel.Context, _ any) error { return audit.Key.Provide(c, audit.Audit(s.chain)) }}))
	kerneltest.Mount(s.root, more...)
	s.fiber = s.root.Plugin(notifications.Plugin, cfg)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(notifiers.Key), kernel.Need(audit.Key), kernel.Need(events.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			s.reg, s.audit = notifiers.Key.Of(c), audit.Key.Of(c)
			for _, topic := range []string{"notification.sent", "notification.dropped"} {
				if err := events.Key.Of(c).Subscribe(c, topic, func(ctx context.Context, e events.Event) error {
					s.mu.Lock()
					defer s.mu.Unlock()
					h, _ := tenants.FromContext(ctx)
					s.events = append(s.events, h.Tenant()+" "+e.Topic+" "+string(e.Payload))
					return nil
				}); err != nil {
					return err
				}
			}
			return nil
		}}))
	s.relay = func() error { _, err := outbox.RunDue(t.Context()); return err }
	return s
}

// The guard half of the suite runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountNotifiers) }

// MountNotifiers is the mount that step 5 of plugin check looks up by its name. The clock of the
// site runs with the real one.
func MountNotifiers(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, config(1000, map[string]any{"deadline": "5s", "inFlight": int64(8), "breakAfter": int64(5), "rest": "50ms"}), false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for last := time.Now(); t.Context().Err() == nil; time.Sleep(time.Millisecond) {
			now := time.Now()
			s.clk.Advance(now.Sub(last))
			last = now
		}
	}()
	t.Cleanup(func() { <-done })
	return conformance.Dispatcher(s.fiber, conformance.Site{Tenants: s.tenants, Elapse: func(*testing.T) { s.elapse(window) }}), s.root
}

// elapse moves the clock by d and runs each job that is due, once.
func (s *site) elapse(d time.Duration) {
	s.Helper()
	s.clk.Advance(d)
	s.runDue(time.Millisecond)
}

// runDue runs each job that is due, once, and moves the clock by step while one waits for it.
func (s *site) runDue(step time.Duration) {
	s.Helper()
	ran := make(chan error, 1)
	go func() { _, err := s.jobs.RunDue(s.Context()); ran <- err }()
	for {
		select {
		case err := <-ran:
			if err != nil {
				s.Fatal(err)
			}
			return
		case <-time.After(100 * time.Microsecond):
			if s.clk.Pending() > 0 {
				s.clk.Advance(step)
			}
		}
	}
}

// waiting lists the jobs that have not ended.
func (s *site) waiting() (out []jobsfake.Held) {
	for _, j := range s.jobs.Held() {
		if j.State == jobsfake.Waiting {
			out = append(out, j)
		}
	}
	return out
}

// message is one that a notifier delivered.
type message struct {
	tenant, id string
	n          notifiers.Notification
}

// sink is a notifier that delivers each key of a tenant once, unless do fails.
type sink struct {
	fiber *kernel.Fiber
	can   notifiers.Capabilities
	ids   string // what each id begins with

	mu    sync.Mutex
	do    func(context.Context, notifiers.Notification) error
	calls int
	got   []message
}

func (k *sink) does(do func(context.Context, notifiers.Notification) error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.do = do
}

func (k *sink) Capabilities() notifiers.Capabilities { return k.can }

func (k *sink) Send(ctx context.Context, n notifiers.Notification) (string, error) {
	k.mu.Lock()
	k.calls++
	do := k.do
	k.mu.Unlock()
	if do != nil {
		if err := do(ctx, n); err != nil {
			return "", err
		}
	}
	h, _ := tenants.FromContext(ctx)
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, m := range k.got {
		if m.tenant == h.Tenant() && m.n.DedupeKey == n.DedupeKey {
			return m.id, nil
		}
	}
	m := message{h.Tenant(), fmt.Sprintf("%sm-%d", k.ids, len(k.got)+1), n}
	k.got = append(k.got, m)
	return m.id, nil
}

func (k *sink) sent() []message { k.mu.Lock(); defer k.mu.Unlock(); return slices.Clone(k.got) }

func (k *sink) called() int { k.mu.Lock(); defer k.mu.Unlock(); return k.calls }

// adds mounts a notifier as the row id, "" for none.
func (s *site) adds(name, id string, can notifiers.Capabilities) *sink {
	s.Helper()
	k := &sink{can: can}
	p := kernel.Define(kernel.Plugin{ID: "test/notifier-" + name, Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return notifiers.Key.Of(c).Register(c, name, notifiers.Options{Receives: notifiers.Classes()}, k)
		}})
	at := s.root.Context()
	if id != "" {
		at = at.Intercept(composition.Key, composition.RowInfo{ID: id})
	}
	k.fiber = at.Plugin(p, nil)
	if err := k.fiber.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	return k
}

// listens mounts a listener of the gate as the row id.
func (s *site) listens(id string, fn func(context.Context, notifiers.PreSendRequest) (notifiers.SendVerdict, error)) {
	s.Helper()
	p := kernel.Define(kernel.Plugin{ID: "test/listener", Hooks: []kernel.HookUse{notifiers.PreSend.Use("window")},
		Apply: func(c *kernel.Context, _ any) error { notifiers.PreSend.On(c, "window", fn); return nil }})
	if err := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(p, nil).Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

// notifies fails the test unless n is taken, and returns the id of its delivery.
func (s *site) notifies(tenant string, n notifiers.Notification) string {
	s.Helper()
	id, err := s.reg.Notify(s.as(tenant), n)
	if err != nil {
		s.Fatalf("Notify of %q for %s: %v", n.DedupeKey, tenant, err)
	}
	return id
}

// records returns the chain of tenant, one line for each record, and fails the test unless the
// outbox says the same.
func (s *site) records(tenant string) (out []string) {
	s.Helper()
	page, err := s.audit.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	var twin []string
	for _, e := range page.Events {
		line := e.Action + " " + e.Object
		for _, k := range slices.Sorted(maps.Keys(e.Detail)) {
			line += " " + k + "=" + e.Detail[k]
		}
		out = append(out, line)
		raw, err := json.Marshal(map[string]any{"object": e.Object, "detail": e.Detail})
		if err != nil {
			s.Fatal(err)
		}
		twin = append(twin, tenant+" "+e.Action+" "+string(raw))
	}
	if err := s.relay(); err != nil {
		s.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var told []string
	for _, e := range s.events {
		if at, rest, _ := strings.Cut(e, " "); at == tenant {
			topic, payload, _ := strings.Cut(rest, " ")
			var v map[string]any
			if err := json.Unmarshal([]byte(payload), &v); err != nil {
				s.Fatal(err)
			}
			raw, _ := json.Marshal(v)
			told = append(told, tenant+" "+topic+" "+string(raw))
		}
	}
	if slices.Sort(told); !slices.Equal(told, slices.Sorted(slices.Values(twin))) {
		s.Errorf("the outbox of %s says %q, and its chain %q", tenant, told, twin)
	}
	return out
}

var able = notifiers.Capabilities{Threads: true, Updates: true, Actions: true, Direct: true}

func notice(target, incident, key string) notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: target, IncidentKey: incident, Severity: "P2", DedupeKey: key,
		Title: "title of " + key, Body: "body of " + key, Fields: []notifiers.Field{{Name: "region", Value: "north of " + key}},
		Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}}}
}

func page(target, key string) notifiers.Notification {
	n := notice(target, "service:billing", key)
	n.Class, n.Kind, n.Recipient = notifiers.Page, "step-1", &notifiers.Recipient{Subject: "alice", Address: "bob@example.org"}
	return n
}

var errDown = errors.New("the far end is down")
