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
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	metricsfake "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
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
	refuse atomic.Bool // the object store takes nothing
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

func newSite(t *testing.T, without ...string) *site {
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
			out.objects = refusing{out.objects, out}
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

func (s *site) deliver(t *testing.T) {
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
	if err := s.result(of, "one", load.Job, id); err != nil { // the job once more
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
		return s.Hold(ctx, 300*time.Millisecond)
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
		if err != nil || !held.Tx || !held.Job {
			t.Fatalf("Hold = %+v, %v", held, err)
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
		s.free(t)
		if time.Now().Before(held.Until) {
			t.Error("the row unloaded with its leases open")
		}
		for _, l := range held.Released() {
			if l.Released.Before(held.Until) {
				t.Errorf("the lease on fiber %d was released at %s, before %s", l.Fiber, l.Released, held.Until)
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
