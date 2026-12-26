// SPDX-License-Identifier: Apache-2.0

package signalcore_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	signalcore "github.com/mutex-solutions/aiops-platform/plugins/signal-core"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	correlatorfake "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// queue is a provider of jobs that runs nothing by itself: a test runs the job that it means, and
// reads what the attempt returned.
type queue struct {
	jobs.Jobs
	mu       sync.Mutex
	handlers map[string]jobs.Handler
	held     []held
	down     error
	onExpire func()
}

type held struct {
	tenant string
	jobs.Job
}

func (q *queue) plugin() kernel.Plugin {
	q.handlers = map[string]jobs.Handler{}
	return kernel.Define(kernel.Plugin{ID: "test/queue", Provides: []kernel.AnyKey{jobs.Key}, Apply: func(c *kernel.Context, _ any) error { return jobs.Key.Provide(c, jobs.Jobs(q)) }})
}

func (q *queue) Handle(c *kernel.Context, kind string, h jobs.Handler) error {
	return c.Effect("queue:"+kind, func() (kernel.Disposer, error) {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.handlers[kind] = h
		return func(context.Context) error { q.mu.Lock(); defer q.mu.Unlock(); delete(q.handlers, kind); return nil }, nil
	})
}

func (q *queue) EnqueueTx(tx sql.Tx, j jobs.Job) (string, error) {
	if j.Kind == "expire" && q.onExpire != nil {
		fn := q.onExpire
		q.onExpire = nil // the nested request asks for expiry too
		fn()
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.down != nil {
		return "", q.down
	}
	h := held{tx.Tenant().Tenant(), j}
	tx.AfterCommit(func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if j.Unique == "" || !slices.ContainsFunc(q.held, func(o held) bool { return o.tenant == h.tenant && o.Kind == j.Kind && o.Unique == j.Unique }) {
			q.held = append(q.held, h)
		}
	})
	return "job", nil
}

func (q *queue) fail(err error) { q.mu.Lock(); defer q.mu.Unlock(); q.down = err }

// runs puts the job of a group that was read back among those that are not final: a queue may count a
// job as one that runs for a moment after what it wrote is there.
func (q *queue) runs(tenant, id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.held = append(q.held, held{tenant, jobs.Job{Kind: "ingest", Payload: []byte(id), Unique: id}})
}

func (q *queue) waiting(kind string) (out []held) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, h := range q.held {
		if h.Kind == kind {
			out = append(out, h)
		}
	}
	return out
}

var errNoHandler = errors.New("the kind has no handler")

// run runs one attempt of a job of kind with the payload, under ctx.
func (q *queue) run(ctx context.Context, kind, payload string) error {
	q.mu.Lock()
	h := q.handlers[kind]
	q.mu.Unlock()
	if h == nil {
		return errNoHandler
	}
	err := h(ctx, jobs.Job{Kind: kind, Payload: []byte(payload)})
	if _, waits := jobs.Snoozed(err); err == nil || !waits {
		q.mu.Lock()
		defer q.mu.Unlock()
		if err == nil {
			q.held = slices.DeleteFunc(q.held, func(o held) bool {
				tenant, _ := tenants.FromContext(ctx)
				return o.tenant == tenant.Tenant() && o.Kind == kind && string(o.Payload) == payload
			})
		}
	}
	return err
}

type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logs) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// site is one process with the row over the fakes of what it needs, and a database.
type site struct {
	*testing.T
	root     *kernel.Root
	fiber    *kernel.Fiber
	http     *httpfake.Fake
	clk      *clockfake.Clock
	queue    *queue
	tenants  *tenantsfake.Fake
	secrets  *secretsfake.Fake
	bucket   *limiterfake.Fake
	placer   *correlatorfake.Fake
	place    *kernel.Fiber // of the provider of correlator
	placing  kernel.Plugin
	log      *logs
	db       driver.Driver
	limits   limiter.Limiter
	reg      signals.Registry
	audit    audit.Audit
	series   metrics.Metrics
	relay    func() error
	mu       sync.Mutex
	received []string // the tenant and the payload of each event
}

func newSite(t *testing.T, cfg map[string]any) *site {
	t.Helper()
	s := &site{T: t, queue: &queue{}, log: &logs{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s.log, nil) }))
	db := sqlfake.For(t, signalcore.Plugin)
	var web, clk, tens, vault, bucket, placer, rows kernel.Plugin
	s.http, web = httpfake.New()
	s.clk, clk = clockfake.New()
	s.tenants, tens = tenantsfake.New()
	s.secrets, vault = secretsfake.New()
	s.secrets.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{ID: signalcore.ID, Scope: signalcore.ID}, true
	})
	s.bucket, bucket = limiterfake.New()
	s.placer, placer = correlatorfake.New()
	s.placing = placer
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	outbox, relay := eventsfake.New()
	_, chain := auditfake.New()
	_, gauges := metricsfake.New()
	kerneltest.Mount(s.root, rows, web, clk, tens, vault, bucket, relay, chain, gauges, s.queue.plugin(), db.Plugin)
	s.place = s.root.Plugin(placer, nil)
	s.fiber = s.root.Plugin(signalcore.Plugin, cfg)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(signals.Key), kernel.Need(audit.Key), kernel.Need(events.Key), kernel.Need(limiter.Key), kernel.Need(metrics.Key), kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error {
			s.reg, s.audit, s.limits, s.series = signals.Key.Of(c), audit.Key.Of(c), limiter.Key.Of(c), metrics.Key.Of(c)
			s.db = driver.DriverKey.Of(c)
			return events.Key.Of(c).Subscribe(c, signals.TopicReceived, func(ctx context.Context, e events.Event) error {
				s.mu.Lock()
				defer s.mu.Unlock()
				h, _ := tenants.FromContext(ctx)
				s.received = append(s.received, h.Tenant()+" "+string(e.Payload))
				return nil
			})
		}}))
	s.relay = func() error { _, err := outbox.RunDue(t.Context()); return err }
	s.settle()
	return s
}

func (s *site) settle() {
	s.Helper()
	if err := s.root.Settle(s.Context()); err != nil {
		s.Fatal(err)
	}
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func (s *site) do(l httpdef.Listener, r *http.Request) *httptest.ResponseRecorder {
	res := s.http.Do(l, r)
	defer res.Body.Close()
	w := httptest.NewRecorder()
	for k, v := range res.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
	return w
}

// one adds up what the query, which reads one number, gives for each tenant.
func (s *site) one(query string, args ...any) (n int) {
	s.Helper()
	for _, tenant := range []string{"acme", "globex"} {
		n += s.count(tenant, query, args...)
	}
	return n
}

func (s *site) count(tenant, query string, args ...any) (n int) {
	s.Helper()
	if err := s.db.InTx(s.as(tenant), func(tx sql.Tx) error { return s.db.Pgx(tx).QueryRow(s.Context(), query, args...).Scan(&n) }); err != nil {
		s.Fatalf("%s: %v", query, err)
	}
	return n
}

// counted is the value of a counter for a row.
func (s *site) counted(name, row string) (n int) {
	s.Helper()
	all, err := s.series.Gather(s.Context())
	if err != nil {
		s.Fatal(err)
	}
	for _, x := range all {
		if x.Name == name && slices.ContainsFunc(x.Labels, func(a metrics.Attr) bool { return a.Key == "row" && a.Value == row }) {
			n += int(x.Value)
		}
	}
	return n
}

// The guard half of the suite runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountSignals) }

// MountSignals is the mount that step 5 of plugin check looks up by its name. The clock of the
// site moves by a quarter of a rest with each request and not else: a payload is written before its
// job calls the row, and where that took longer than a rest, every call that an open breaker got would
// be a trial.
func MountSignals(t *testing.T) (conformance.Subject, *kernel.Root) {
	const rest = 50 * time.Millisecond
	s := newSite(t, map[string]any{"guard": map[string]any{"deadline": "5s", "inFlight": int64(8), "breakAfter": int64(5), "rest": rest.String()}})
	return conformance.Dispatcher(s.fiber, conformance.Site{
		Do: func(r *http.Request) *httptest.ResponseRecorder {
			s.clk.Advance(rest / 4)
			return s.do(httpdef.Public, r)
		},
		Work:    func(ctx context.Context, group string) error { return s.queue.run(ctx, "ingest", group) },
		Busy:    s.busy,
		Secret:  func(tenant, path string, key []byte) { s.secret(tenant, path, key) },
		Disable: s.tenants.Disable,
		Shed:    func(row string) int { return s.counted("aiops_ingest_shed_total", row) },
		Held: func(tenant string) int {
			return s.count(tenant, "SELECT count(*) FROM raw_group")
		},
		Now: s.clk.Now,
	}), s.root
}

// busy takes all that the bucket of the tenant holds, or waits until it is full again.
func (s *site) busy(tenant string, busy bool) {
	s.Helper()
	if !busy {
		s.bucket.Advance(time.Hour)
		return
	}
	for ok := true; ok; {
		var err error
		if ok, err = s.limits.Allow(s.as(tenant), "signal-core/requests", limiter.Rate{Limit: 50, Per: time.Second, Burst: 1000}, 1); err != nil {
			s.Fatal(err)
		}
	}
}

func (s *site) secret(tenant, path string, key []byte) {
	s.secrets.Seed(tenant, signalcore.ID, "", "signing-key."+strings.ReplaceAll(path, "/", "."), key)
}
