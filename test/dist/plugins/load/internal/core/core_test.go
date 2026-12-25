// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	eventsfake "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0/fake"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
)

// site is the work of a row on a schema of its own on PostgreSQL, with the fakes of the
// other definitions around it. without names the plugins that are not mounted.
type site struct {
	*Work
	fiber  *kernel.Fiber
	jobs   *jobsfake.Fake
	events *eventsfake.Fake
	refuse atomic.Bool                   // the object store takes nothing
	keep   atomic.Bool                   // it deletes nothing, and says that it did
	lease  atomic.Pointer[limiter.Lease] // what the limiter grants with no look at its store
	forget atomic.Bool                   // the limiter gives no lease back, and says that it did
	drop   atomic.Bool                   // the metrics drop every observation
	mute   atomic.Bool                   // their Gather fails
	sealed atomic.Bool                   // kek unwraps nothing
	mints  atomic.Bool                   // tenantMint mints nothing
}

// shut is a kek that may stop unwrapping.
type shut struct {
	kek.KEK
	s *site
}

// idle is a tenantMint that may stop minting.
type idle struct {
	of tenants.Mint
	s  *site
}

func (k shut) Unwrap(ctx context.Context, wrapped []byte) ([]byte, error) {
	if k.s.sealed.Load() {
		return nil, kek.ErrWrapped
	}
	return k.KEK.Unwrap(ctx, wrapped)
}

func (m idle) Mint(tenant string) (tenants.Handle, error) {
	if m.s.mints.Load() {
		return tenants.Handle{}, tenants.ErrNoTenant
	}
	return m.of.Mint(tenant)
}

// refusing is the view of a store that may refuse a Put.
type refusing struct {
	blob.Blob
	s *site
}

func (r refusing) Put(ctx context.Context, key string, value []byte) error {
	if r.s.refuse.Load() {
		return errors.New("the store takes nothing")
	}
	return r.Blob.Put(ctx, key, value)
}

func (r refusing) Delete(ctx context.Context, key string) error {
	if r.s.keep.Load() {
		return nil
	}
	return r.Blob.Delete(ctx, key)
}

// careless is a limiter that may grant what is used up or keep what is given back.
type careless struct {
	limiter.Limiter
	s *site
}

func (l careless) Acquire(c *kernel.Context, ctx context.Context, r limiter.Request) (limiter.Lease, error) {
	if granted := l.s.lease.Load(); granted != nil {
		return *granted, nil
	}
	lease, err := l.Limiter.Acquire(c, ctx, r)
	if err == nil && l.s.forget.Load() {
		return kept{}, nil
	}
	return lease, err
}

type kept struct{}

func (kept) Release(context.Context, int64) error { return nil }

// deaf is an instrument that may drop what it is given.
type deaf struct {
	metrics.Instrument
	s *site
}

func (d deaf) Record(ctx context.Context, v float64, values ...string) {
	if !d.s.drop.Load() {
		d.Instrument.Record(ctx, v, values...)
	}
}

func newSite(t testing.TB, without ...string) *site {
	t.Helper()
	db := sqlfake.New(t)
	s := Durable().Schema
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "aiops_test__load", Catalog: s.Catalog,
		Migrations: []driver.Migration{{Version: 1, Mark: driver.Expand, SQL: s.Migrations[0].SQL}}}); err != nil {
		t.Fatal(err)
	}
	out := &site{}
	root := kerneltest.New(t)
	plugins := []kernel.Plugin{db.Plugin}
	take := func(p kernel.Plugin) {
		if !slices.Contains(without, p.ID) {
			plugins = append(plugins, p)
		}
	}
	var p kernel.Plugin
	out.jobs, p = jobsfake.New()
	take(p)
	out.events, p = eventsfake.New()
	take(p)
	_, p = kvfake.New()
	take(p)
	_, p = blobfake.New()
	take(p)
	_, p = limiterfake.New()
	take(p)
	_, p = secretsfake.New()
	take(p)
	_, p = kekfake.New()
	take(p)
	_, p = httpfake.New()
	take(p)
	_, p = tenantsfake.New()
	take(p)
	_, p = metricsfake.New()
	take(p)
	_, p = durablefake.New()
	take(p)
	kerneltest.Mount(root, plugins...)
	out.fiber = root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/load", Inject: Inject(), Apply: func(c *kernel.Context, _ any) (err error) {
		out.Work, err = Mount(c, time.Minute, func() []string { return nil })
		if err == nil {
			out.objects, out.limits, out.count = refusing{out.objects, out}, careless{out.limits, out}, deaf{out.count, out}
			out.kek, out.mint = shut{out.kek, out}, idle{out.mint, out}
			gather := out.series
			out.series = func(c *kernel.Context, ctx context.Context) ([]metrics.Series, error) {
				if out.mute.Load() {
					return nil, errors.New("the metrics cannot be read")
				}
				return gather(c, ctx)
			}
		}
		return err
	}}), nil)
	if err := out.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := root.Settle(t.Context()); err != nil { // the children too
		t.Fatal(err)
	}
	if out.Work == nil {
		t.Fatal("the row is not ACTIVE")
	}
	if err := out.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *site) deliver(t testing.TB) {
	t.Helper()
	if _, err := s.jobs.RunDue(t.Context()); err != nil {
		t.Error(err)
	}
	if _, err := s.events.RunDue(t.Context()); err != nil {
		t.Error(err)
	}
}

// An operation that failed after its transaction, and one whose answer was lost, are done
// again under the same id: the transaction writes once, so there is one job and one event,
// and a result that is delivered again is counted and stays one.
func TestDoIsIdempotentByID(t *testing.T) {
	s := newSite(t)
	ctx := t.Context()
	s.refuse.Store(true)
	if err := s.Do(ctx, "one"); err == nil || !strings.Contains(err.Error(), "blob") {
		t.Fatalf("an operation whose object is refused = %v", err)
	}
	s.refuse.Store(false)
	for range 2 {
		if err := s.Do(ctx, "one"); err != nil {
			t.Fatal(err)
		}
	}
	if n, held := s.events.Rows("default"), s.jobs.Held(); n != 1 || len(held) != 1 {
		t.Errorf("three attempts left %d events and the jobs %+v; want one of each", n, held)
	}
	if rows, err := s.Rows(ctx, []string{"one", "two"}); err != nil || len(rows) != 1 || rows["one"].Written != 1 || len(rows["one"].Results) != 0 {
		t.Errorf("before the deliveries the store holds %+v, %v", rows, err)
	}
	s.deliver(t)
	of := tenantsfake.As(ctx, "default")
	var id string
	if err := s.raw(of, func(tx sql.Tx) error {
		return s.drv.Pgx(tx).QueryRow(of, "SELECT source FROM results WHERE via = 'job'").Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.result(of, "one", load.Job, id, 0); err != nil { // the job once more
		t.Fatal(err)
	}
	rows, err := s.Rows(ctx, []string{"one"})
	if err != nil {
		t.Fatal(err)
	}
	job, event := rows["one"].Results[load.Job], rows["one"].Results[load.Event]
	if rows["one"].Written != 1 || job.Count != 1 || job.Deliveries != 2 || event.Count != 1 || event.Deliveries != 1 {
		t.Errorf("the store holds %+v; want one row, one result of each kind and two deliveries of the job", rows["one"])
	}
}

// cutting is a store in which a Put is the last call that its context sees.
type cutting struct {
	blob.Blob
	cut context.CancelFunc
}

func (c cutting) Put(ctx context.Context, key string, value []byte) error {
	defer c.cut()
	return c.Blob.Put(ctx, key, value)
}

// An operation that is cut short, as one of the row by itself is when the row unloads, leaves
// no object: nothing would delete it, and the provider of blob would never be drained.
func TestAnOperationCutShortLeavesNoObject(t *testing.T) {
	s := newSite(t)
	ctx, cut := context.WithCancel(t.Context())
	s.objects = cutting{s.objects, cut}
	if err := s.Do(ctx, "one"); !errors.Is(err, context.Canceled) {
		t.Errorf("the operation = %v; want the error of its context", err)
	}
	if ok, err := s.objects.Drained(t.Context()); err != nil || !ok {
		t.Errorf("Drained() = %t, %v", ok, err)
	}
}

// What a provider loses or doubles is in the account of the operation: a kv entry that is
// gone or changed, an event that was emitted twice, a job that is there twice. A secret that
// is gone fails the operation that reads it, which writes none.
func TestRowsShowWhatAProviderLoses(t *testing.T) {
	s := newSite(t)
	ctx := tenantsfake.As(t.Context(), "default")
	ids := []string{"whole", "gone", "other", "twice"}
	for _, id := range ids {
		if err := s.Do(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(s.store.Delete(ctx, "gone"), s.store.Set(ctx, "other", []byte("x"), time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.db.InTx(ctx, func(tx sql.Tx) error {
		_, err := s.queue.EnqueueTx(tx, jobs.Job{Kind: Kind, Payload: []byte("twice")})
		return errors.Join(err, s.out.EmitTx(tx, events.Event{Topic: Topic, Payload: []byte("twice")}))
	}); err != nil {
		t.Fatal(err)
	}
	s.deliver(t)
	rows, err := s.Rows(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		n := 1
		if id == "twice" {
			n = 2
		}
		if r := rows[id]; r.Written != 1 || r.Gone != (id == "gone" || id == "other") || r.Results[load.Job].Count != n || r.Results[load.Event].Count != n {
			t.Errorf("the store holds %+v of %s", r, id)
		}
	}
	if err := s.secrets.Delete(ctx, "load"); err != nil {
		t.Fatal(err)
	}
	if err := s.Do(ctx, "after"); err == nil {
		t.Error("an operation is acknowledged without its secret")
	}
}

// A provider that answers and does nothing fails the operation that finds it out: a limiter
// that grants over its limit or gives nothing back, metrics that drop what they get or cannot
// be read, a kek that unwraps nothing, which secrets asks once a minute alone, a tenantMint that
// mints nothing, and an object store that deletes nothing. One operation of ten looks at all but
// the last.
func TestAnOperationFindsAProviderThatDoesNothing(t *testing.T) {
	s := newSite(t)
	ctx := t.Context()
	if err := errors.Join(s.Do(ctx, "whole-00"), s.Do(ctx, "whole-01")); err != nil {
		t.Fatal(err)
	}
	granted := limiter.Lease(kept{})
	for name, plant := range map[string]func(on bool){
		"limiter: over the limit": func(on bool) {
			if s.lease.Store(nil); on {
				s.lease.Store(&granted)
			}
		},
		"limiter: not given back": s.forget.Store,
		"metrics: dropped":        s.drop.Store,
		"metrics: not read":       s.mute.Store,
		"kek":                     s.sealed.Store,
		"tenants":                 s.mints.Store,
		"blob":                    s.keep.Store,
	} {
		plant(true)
		part, _, _ := strings.Cut(name, ":")
		if err := s.Do(ctx, name+"-10"); err == nil || !strings.Contains(err.Error(), "load: "+part) {
			t.Errorf("%s: the operation = %v, want it failed", name, err)
		}
		plant(false)
		if err := s.Do(ctx, name+"-10"); err != nil {
			t.Errorf("%s: the operation after it = %v", name, err)
		}
	}
}

// The account has the place of each event in the order of the tenant, and the transaction of
// its first delivery.
func TestRowsHoldTheOrderOfTheEvents(t *testing.T) {
	s := newSite(t)
	ctx := t.Context()
	for _, id := range []string{"b", "a"} {
		if err := s.Do(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	s.deliver(t)
	rows, err := s.Rows(ctx, []string{"a", "b"})
	if a, b := rows["a"], rows["b"]; err != nil || b.Seq != 1 || a.Seq != 2 || b.First <= 0 || a.First <= b.First {
		t.Errorf("the rows are %+v, %v; want b before a", rows, err)
	}
}

// The cursor leaves out no result, also of a transaction that began before one that ended
// first: nothing at or after the oldest open transaction is given out.
func TestDoneLeavesNoResultOut(t *testing.T) {
	s := newSite(t)
	ctx := tenantsfake.As(t.Context(), "default")
	// one writes a result and ends its transaction when told to.
	one := func(id string) (end func()) {
		wrote, release, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		go func() {
			ended <- s.raw(ctx, func(tx sql.Tx) error {
				_, err := s.drv.Pgx(tx).Exec(ctx, `INSERT INTO results (tenant_id, id, via, source) VALUES ('default', $1, 'job', '1')`, id)
				close(wrote)
				<-release
				return err
			})
		}()
		<-wrote
		return func() {
			close(release)
			if err := <-ended; err != nil {
				t.Error(err)
			}
		}
	}
	var got []string
	var cursor int64
	read := func() {
		results, next, err := s.Done(t.Context(), cursor)
		if err != nil || next < cursor {
			t.Fatalf("Done(%d) = %v, %d, %v", cursor, results, next, err)
		}
		cursor = next
		for _, r := range results {
			got = append(got, r.ID)
		}
	}
	first, second := one("first"), one("second")
	read()
	second()
	read()
	if len(got) != 0 {
		t.Errorf("with the first transaction open Done gives %v", got)
	}
	first()
	third := one("third")
	read()
	third()
	// A transaction that is open in any database of the server holds the cursor back, and other
	// packages run on this server at the same time.
	for end := time.Now().Add(time.Minute); len(got) < 3 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		read()
	}
	read() // and none a second time
	slices.Sort(got)
	if !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Errorf("Done gave %v; want each result once", got)
	}
}

// Hold returns when the transaction, the job handler and the leases are all open, and not
// before. Where one does not open it says which and lets the others go.
func TestHoldNeedsEveryPart(t *testing.T) {
	hold := func(t *testing.T, s *site, run bool) (*load.Held, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if run {
			go func() { // the worker of the jobs
				for ctx.Err() == nil {
					_, _ = s.jobs.RunDue(ctx)
					time.Sleep(time.Millisecond)
				}
			}()
		}
		return s.Hold(ctx)
	}
	for _, c := range []struct {
		name, without, says string
		run                 bool
	}{
		{"no leader", "aiops/durable-fake", "durable", true},
		{"no telemetry", "aiops/metrics-fake", "metrics", true},
		{"no worker", "", "job handler", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSite(t, c.without)
			if held, err := hold(t, s, c.run); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("Hold = %+v, %v; want an error that names %q", held, err, c.says)
			}
			s.free(t)
		})
	}
	t.Run("every part", func(t *testing.T) {
		s := newSite(t)
		held, err := hold(t, s, true)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond) // nothing ends it but End
		if tx, job := held.Open(); !tx || !job {
			t.Errorf("held: a transaction %t, a job handler %t; want both open", tx, job)
		}
		fibers := map[uint64]bool{}
		for _, l := range held.Released() {
			if fibers[l.Fiber] = true; !l.Released.IsZero() {
				t.Errorf("a lease on fiber %d was released at %s", l.Fiber, l.Released)
			}
		}
		if len(fibers) != 3 || s.activity.Transactions.Load() != 1 || s.activity.Handlers.Load() != 1 {
			t.Errorf("held: leases on %v, %d transactions, %d handlers; want three fibers and one of each", fibers, s.activity.Transactions.Load(), s.activity.Handlers.Load())
		}
		open := 0
		sessions, _, err := s.Sessions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, one := range sessions {
			if one.Transaction != "" {
				open++
			}
		}
		if open != 1 {
			t.Errorf("the sessions are %+v; want one with a transaction", sessions)
		}
		// The unload waits for what is held.
		until := time.Now().Add(300 * time.Millisecond)
		held.End(300 * time.Millisecond)
		held.End(0)
		s.free(t)
		if tx, job := held.Open(); tx || job || time.Now().Before(until) {
			t.Error("the row unloaded with its leases open")
		}
		for _, l := range held.Released() {
			if l.Released.Before(until) {
				t.Errorf("the lease on fiber %d was released at %s, before %s", l.Fiber, l.Released, until)
			}
		}
	})
}

// free unloads the row, which takes until nothing is held.
func (s *site) free(t *testing.T) {
	t.Helper()
	if err := errors.Join(s.fiber.Dispose(t.Context()), s.fiber.Await(t.Context())); err != nil {
		t.Error(err)
	}
	if tx, handlers := s.activity.Transactions.Load(), s.activity.Handlers.Load(); tx != 0 || handlers != 0 {
		t.Errorf("the row left %d transactions and %d handlers", tx, handlers)
	}
}
