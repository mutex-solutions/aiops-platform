// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestValidate(t *testing.T) {
	ok := Config{RatePerMinute: -1, Workers: 10, JobTimeout: time.Minute, SoftStop: time.Second,
		KeepCompleted: time.Hour, KeepCancelled: time.Hour, KeepDiscarded: time.Hour}
	good := ok
	if err := Validate(&good); err != nil || good.RescueAfter != time.Minute+time.Hour {
		t.Errorf("Validate = %v, rescueAfter %s", err, good.RescueAfter)
	}
	for want, change := range map[string]func(*Config){
		"ratePerMinute": func(c *Config) { c.RatePerMinute = -2 },
		"workers":       func(c *Config) { c.Workers = 0 },
		"jobTimeout":    func(c *Config) { c.JobTimeout = 0 },
		"softStop":      func(c *Config) { c.SoftStop = -1 },
		"rescueAfter":   func(c *Config) { c.RescueAfter = c.JobTimeout },
		"keepDiscarded": func(c *Config) { c.KeepDiscarded = 0 },
	} {
		c := ok
		change(&c)
		if err := Validate(&c); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a bad %s: %v", want, err)
		}
	}
}

// A client is gone once its sign has not changed for a minute in which this process looked
// all the time. A look that was missed, as in an outage, says nothing of the others.
func TestAClientIsGoneAfterAMinute(t *testing.T) {
	begun := time.Now()
	var w watcher
	for _, step := range []struct {
		at   time.Duration
		sign string
		gone bool
	}{{0, "", false}, {20 * time.Second, "", false}, {40 * time.Second, "", false}, {60 * time.Second, "", true},
		{70 * time.Second, "1", false}, {90 * time.Second, "1", false}, {110 * time.Second, "1", false}, // it lives, and stops
		{131 * time.Second, "1", false}, {150 * time.Second, "1", false}, {170 * time.Second, "1", false}, {190 * time.Second, "1", false}, {191 * time.Second, "1", true}} {
		alive := sign{"alive", step.at.String()}
		if gone := w.look(begun.Add(step.at), []sign{{"c", step.sign}, alive}); (len(gone) == 1 && gone[0] == "c") != step.gone || len(gone) > 1 {
			t.Errorf("after %s the clients %q are gone, want c: %t", step.at, gone, step.gone)
		}
	}
	w.look(begun.Add(200*time.Second), nil)
	if len(w.seen) != 0 {
		t.Errorf("a client with no running job is kept: %v", w.seen)
	}
}

// Every queue class that a manifest can declare has a queue whose name the library takes
// and from which the cohort and the class can be read back.
func TestQueues(t *testing.T) {
	var declared []sd.JobKind
	for _, c := range classes() {
		declared = append(declared, sd.JobKind{Name: string(c), Class: c})
		for tenant, want := range map[string]string{"acme": "stable", "": "platform"} {
			if first, class, ok := strings.Cut(queueOf(c, tenant), "_"); !ok || first != want || class != string(c) {
				t.Errorf("the queue of %s for the tenant %q is %s", c, tenant, queueOf(c, tenant))
			}
		}
	}
	entries, err := sd.Spec{JobKinds: declared, KV: true}.Entries()
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := kindsOf(launch.ModuleInfo{ID: "acme/pager", Durable: launch.Durable{Entries: entries}})
	if err != nil || len(kinds) != 8 {
		t.Fatalf("kinds %v, %v; want one for each of the eight classes", kinds, err)
	}
	if k := kinds["ingest"]; k != (kind{"ingest", "acme__pager.ingest", sd.QueueIngest, "acme/pager"}) {
		t.Errorf("the kind is %+v", k)
	}
}

// Jobs that cannot run now come back one after the other, at half of what a queue fetches.
func TestWaitsAreSpread(t *testing.T) {
	r := &row{cfg: Config{Workers: 10}, waits: map[waiting]awaited{}}
	for i := range 100 {
		if d, want := r.wait("q", "a", 0, time.Second), time.Second+time.Duration(i)*20*time.Millisecond; d < want-100*time.Millisecond {
			t.Fatalf("the wait of job %d is %s, want about %s", i, d, want)
		}
	}
	if d := r.wait("q", "b", 0, time.Second); d > 1100*time.Millisecond {
		t.Errorf("what waits for another thing waits %s", d)
	}
	r.waits[waiting{"q", "old"}] = awaited{end: time.Now().Add(-time.Hour)}
	r.wait("q", "a", 0, 0)
	if _, kept := r.waits[waiting{"q", "old"}]; kept {
		t.Error("a wait that is over is kept")
	}
	// However many tenants wait, all together come back at half of what the queue fetches.
	r.waits = map[waiting]awaited{}
	r.wait("another", "a", 0, time.Second)
	back := map[int]int{} // by second
	for range 500 {
		for _, tenant := range []string{"a", "b", "c", "d"} {
			back[int(r.wait("q", tenant, 0, time.Minute)/time.Second)]++
		}
	}
	for at, n := range back {
		if n > 60 {
			t.Errorf("%d waiting jobs come back in second %d, and the queue fetches 100", n, at)
		}
	}
	// A bucket that gives tokens gets at least so many jobs back, and no more than the half.
	for rate, want := range map[jobs.Rate]time.Duration{1: 100 * time.Millisecond, 600: 80 * time.Millisecond, 6000: 20 * time.Millisecond} {
		r.wait("q", "busy", rate, time.Hour)
		if d := r.wait("q", "busy", rate, 0) - time.Hour; d < want-10*time.Millisecond || d > want {
			t.Errorf("beside four others the jobs of a rate of %d come back every %s, want %s", rate, d, want)
		}
		delete(r.waits, waiting{"q", "busy"})
	}
	// Those of many buckets that give tokens take no more together than those of one may.
	r.waits, back = map[waiting]awaited{}, map[int]int{}
	for range 500 {
		for i := range 8 {
			back[int(r.wait("q", fmt.Sprint("busy ", i), 600, time.Minute)/time.Second)]++
		}
	}
	for at, n := range back {
		if n > 60 {
			t.Errorf("%d jobs of 8 busy tenants come back in second %d, and 50 may", n, at)
		}
	}
}

// A process that cannot run a job leaves it to the others for longer than they need to look for
// jobs, whenever it comes anew, and withholds an old one for longer.
func TestUnownedJobsAreOffered(t *testing.T) {
	if offeredFor < river.FetchPollIntervalDefault*3/2 {
		t.Errorf("a job is offered for %s, and a poll takes up to %s and a commit some more", offeredFor, river.FetchPollIntervalDefault*11/10)
	}
	r := &row{cfg: Config{Workers: 2}, waits: map[waiting]awaited{}, offers: map[int64]offer{}}
	passes := func(d time.Duration) {
		r.waits = map[waiting]awaited{}
		for id, o := range r.offers {
			r.offers[id] = offer{o.queue, o.first.Add(-d), o.since.Add(-d)}
		}
	}
	job := func(id int64) *river.Job[envelope] {
		return &river.Job[envelope]{JobRow: &rivertype.JobRow{ID: id, Queue: "q", Kind: "c"}}
	}
	withholds := func(what string, want time.Duration) {
		t.Helper()
		if d := r.lacks(job(1), false); d < want-100*time.Millisecond || d > want {
			t.Errorf("%s the job waits %s, want %s", what, d, want)
		}
	}
	withholds("anew", 0)
	withholds("on offer", 0)
	if ids := r.offered("q"); !slices.Equal(ids, []int64{1}) || len(r.offered("other")) > 0 {
		t.Errorf("on offer are %v, want the job", ids)
	}
	passes(offeredFor)
	if ids := r.offered("q"); len(ids) > 0 {
		t.Errorf("%v are on offer after %s", ids, offeredFor)
	}
	withholds("once nobody took it", withheld)
	withholds("brought forward since", 0) // and from then on
	passes(offeredFor)
	if d := r.lacks(job(1), true); d != 0 || len(r.offered("q")) != 1 {
		t.Errorf("a job that its handler has just given back waits %s", d)
	}
	passes(2 * offeredFor)
	withholds("once another process may have had it", 0)
	passes(offeredFor + 30*time.Second)
	withholds("half a minute later", 0)
	passes(offeredFor)
	withholds("half a minute later, once nobody took it", 2*withheld)
	r.offers[1] = offer{"q", time.Now().Add(-time.Hour), time.Now().Add(-offeredFor)}
	withholds("an hour later", longest)
	passes(2 * longest)
	for id := range int64(5) {
		r.lacks(job(id+2), true)
	}
	if ids := r.offered("q"); len(ids) != 2 || len(r.offers) != 5 {
		t.Errorf("a look passes over %d jobs, want no more than the workers; %d of 5 are kept", len(ids), len(r.offers))
	}
}

// migrated is a pool on a schema of River that this provider made.
func migrated(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(sqlfake.New(t).DSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	for v := range lineVersion {
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return migrate(ctx, postgres{raw: tx}, sd.MigrationStep{Schema: schema, Role: "postgres", Version: v + 1})
		}); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

// A client takes jobs of the kinds alone that have a handler here, from the moment at which that
// comes and until it begins to leave, and leaves a job that this process offers to the others
// as it is. River itself reads its kinds once.
func TestAClientTakesWhatItCanRunOnDSN(t *testing.T) {
	pool := migrated(t)
	ctx := t.Context()
	inserts, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	const queue = "stable_deliver"
	insert := func(name string, priority int) int64 {
		k := kind{name: name, river: "one." + name, class: sd.QueueDeliver, plugin: "aiops/one"}
		res, err := inserts.Insert(ctx, envelope{kind: k.river}, &river.InsertOpts{Queue: queue, Priority: priority, Metadata: k.stamp("acme")})
		if err != nil {
			t.Fatal(err)
		}
		return res.Job.ID
	}
	idle, first, second, third := insert("idle", 1), insert("work", 2), insert("work", 3), insert("work", 4)
	r := &row{cfg: Config{Workers: 10}, offers: map[int64]offer{}}
	client := claims{riverpgxv5.New(pool), r}.GetExecutor()
	takes := func(what string, n int, want ...int64) {
		t.Helper()
		res, err := client.JobGetAvailable(ctx, &riverdriver.JobGetAvailableParams{ClientID: "this", Kind: []string{"one.idle", "one.work"},
			MaxAttemptedBy: 100, MaxToLock: n, Queue: queue, Schema: schema})
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, j := range res.Jobs {
			got = append(got, j.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: a look takes %v, want %v", what, got, want)
		}
	}
	waits := func(what string, id int64) {
		t.Helper()
		var as string
		if err := pool.QueryRow(ctx, "SELECT concat_ws(' ', state, attempt, coalesce(cardinality(attempted_by), 0)) FROM river_job WHERE id = $1", id).Scan(&as); err != nil || as != "available 0 0" {
			t.Errorf("%s: the job is %q, %v; want it as it was", what, as, err)
		}
	}
	takes("with no handler", 5)
	root := kerneltest.New(t)
	fiber := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/one", Apply: func(c *kernel.Context, _ any) error {
		return r.handlers.add(c, owned{"", "one.work"}, "work", func(context.Context, jobs.Job) error { return nil })
	}}), nil)
	if err := fiber.Await(ctx); err != nil {
		t.Fatal(err)
	}
	r.offers[first] = offer{queue: queue, since: time.Now()}
	takes("beside a job on offer", 1, second)
	waits("a job on offer", first)
	waits("a job behind the last that was asked for", third)
	r.offers[third] = offer{queue: "platform_deliver", since: time.Now()} // a job of another queue
	takes("the last one", 5, third)
	waits("a job on offer", first)
	takes("the job on offer alone", 5)
	waits("a job on offer", first)
	r.offers[first] = offer{queue: queue, since: time.Now().Add(-offeredFor)}
	takes("once the offer is over", 5, first)
	last := insert("work", 1)
	if err := fiber.Dispose(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fiber.Await(ctx); err != nil {
		t.Fatal(err)
	}
	takes("once the handler has left", 5)
	waits("a job whose handler has left", last)
	waits("a job with no handler", idle)
}

// wired is a driver that has no more than the listener of the row, on a database.
type wired struct {
	driver.Driver
	pool *pgxpool.Pool
}

type heard struct{ *pgx.Conn }

func (w wired) Listen(ctx context.Context, channel string) (driver.Listener, error) {
	c, err := pgx.ConnectConfig(ctx, w.pool.Config().ConnConfig)
	if err != nil {
		return nil, err
	}
	_, err = c.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize())
	return heard{c}, err
}

// A client looks for the jobs of a queue at its pace, and at once where a job of that queue is committed or the
// look before found as many as it could take. The pace of this one is an hour, so nothing but the notification
// that River sends with an insert shows it a job. What anybody else writes to the channel makes it look and no more.
func TestAJobRingsAtItsCommitOnDSN(t *testing.T) {
	pool := migrated(t)
	ctx, stop := context.WithCancel(t.Context())
	r := &row{cfg: Config{Workers: 10}, pace: time.Hour, drv: wired{pool: pool}, log: slog.New(slog.DiscardHandler), offers: map[int64]offer{}}
	inserts, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Schema: schema, FetchCooldown: river.FetchCooldownMin})
	if err != nil {
		t.Fatal(err)
	}
	client := claims{riverpgxv5.New(pool), r}.GetExecutor()
	root := kerneltest.New(t)
	if err := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/one", Apply: func(c *kernel.Context, _ any) error {
		return r.handlers.add(c, owned{"", "one.work"}, "work", func(context.Context, jobs.Job) error { return nil })
	}}), nil).Await(ctx); err != nil {
		t.Fatal(err)
	}
	takes := func(queue string, n int) int {
		t.Helper()
		res, err := client.JobGetAvailable(ctx, &riverdriver.JobGetAvailableParams{ClientID: "this", Kind: []string{"one.work"}, MaxAttemptedBy: 100, MaxToLock: n, Queue: queue, Schema: schema})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Jobs)
	}
	rung := func(queue string) bool { r.mu.Lock(); defer r.mu.Unlock(); return r.bells[queue].rung }
	waits := func(what, queue string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !rung(queue); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s does not ring for %s", what, queue)
			}
		}
	}
	const queue, other = "stable_ingest", "stable_deliver"
	takes(queue, 5) // the first look of each
	takes(other, 5)
	var all sync.WaitGroup
	defer all.Wait()
	defer stop()
	all.Go(func() { _ = r.listen(ctx) })
	waits("a new connection", queue)
	waits("a new connection", other)
	takes(queue, 5)
	takes(other, 5)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := kind{name: "work", river: "one.work", class: sd.QueueIngest, plugin: "aiops/one"}
	for range 3 {
		if _, err := inserts.InsertTx(ctx, tx, envelope{kind: k.river}, &river.InsertOpts{Queue: queue, Metadata: k.stamp("acme")}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if rung(queue) {
		t.Error("a job rings before its commit")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waits("a commit", queue)
	if rung(other) {
		t.Error("a job rings for another queue")
	}
	for i, want := range []int{2, 1, 0} { // the first is full, so the next look follows, and the third is none
		if got := takes(queue, 2); got != want {
			t.Errorf("look %d takes %d jobs, want %d", i, got, want)
		}
	}
	for _, say := range []string{`{"queue": "none"}`, `{"queue": ""}`, `{}`, `x`, ``, `{"queue": "` + other + `", "action": "pause"}`} {
		if _, err := pool.Exec(ctx, "SELECT pg_notify($1, $2)", doorbell, say); err != nil {
			t.Fatal(err)
		}
	}
	waits("what anybody writes", other)
	if rung(queue) || len(r.bells) != 2 {
		t.Errorf("what names no queue rings: %t, and there are %d bells", rung(queue), len(r.bells))
	}
	if got := takes(other, 5); got != 0 {
		t.Errorf("a look for nothing takes %d jobs", got)
	}
}

// Two leaders that both make the run of one minute make one job (ADR-064 decision 11).
func TestARunIsUniqueInItsMinuteOnDSN(t *testing.T) {
	ctx := t.Context()
	tx, err := migrated(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	minute := time.Now().Truncate(time.Minute).Add(time.Hour)
	for i, want := range []struct {
		at      time.Time
		skipped bool
	}{{minute, false}, {minute, true}, {minute.Add(time.Minute), false}} {
		client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{Schema: schema}) // of another process
		if err != nil {
			t.Fatal(err)
		}
		s := &schedule{id: scheduleID{"acme", "aiops/one", "nightly"}, kind: kind{name: "work", river: "one.work", class: sd.QueueReport, plugin: "aiops/one"}}
		args, opts := s.run()
		opts.ScheduledAt = want.at // which River sets for a periodic job
		got, err := client.InsertTx(ctx, tx, args, opts)
		if err != nil || got.UniqueSkippedAsDuplicate != want.skipped {
			t.Fatalf("run %d: %+v, %v; want it skipped %t", i, got, err, want.skipped)
		}
	}
}

type postgres struct {
	noPostgres
	raw pgx.Tx
}

func (p postgres) Pgx() pgx.Tx { return p.raw }

type noPostgres struct{}

func (noPostgres) Tenant() tenants.Handle { return tenants.Handle{} }
func (noPostgres) AfterCommit(func())     {}
func (noPostgres) OnRollback(func())      {}

func TestMigrateNeedsPostgres(t *testing.T) {
	var tx sql.Tx = noPostgres{}
	if err := migrate(context.Background(), tx, sd.MigrationStep{Version: 1}); err == nil {
		t.Error("the migrator took a transaction that is not of PostgreSQL")
	}
}

// The unload stops no client that a queue is about to join. River's stop holds the lock that
// such a queue takes until the last results are written, for up to a minute in an outage, and
// the row would wait for the lock past its drain deadline. Here a start that never gets a
// connection holds that lock, and the queue waits for it.
func TestAClientIsNotStoppedAsAQueueJoinsIt(t *testing.T) {
	cfg, err := pgxpool.ParseConfig("postgres://nobody@127.0.0.1/none?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	dialled := make(chan struct{})
	dials := sync.OnceFunc(func() { close(dialled) })
	cfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) { dials(); <-ctx.Done(); return nil, ctx.Err() }
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	r := &row{cfg: Config{Workers: 1, JobTimeout: time.Minute, RescueAfter: time.Hour, SoftStop: time.Second,
		KeepCompleted: time.Hour, KeepCancelled: time.Hour, KeepDiscarded: time.Hour}, log: slog.New(slog.DiscardHandler), joins: make(chan struct{}, 1)}
	r.life, r.stop = context.WithCancel(t.Context())
	workers := river.NewWorkers()
	river.AddWorkerArgs(workers, envelope{kind: cancelKind}, &worker{r: r})
	client, err := r.join(pool, workers)
	if err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	defer all.Wait()
	start, give := context.WithCancel(t.Context())
	defer give()
	all.Go(func() { _ = client.Start(start) })
	<-dialled
	std, unload := context.WithCancel(t.Context())
	defer unload()
	joined := make(chan error, 1)
	all.Go(func() { joined <- r.add(std, client, "a") })
	for len(r.joins) == 0 {
		time.Sleep(time.Millisecond)
	}
	begun := time.Now()
	unload()
	all.Go(func() { _ = r.end(std) })
	<-r.life.Done() // a queue that waits for the database ends with the client alone
	took := time.Since(begun)
	give()
	if err := <-joined; err == nil && took < joinWait { // an error is of one that came to its look at std too late
		t.Errorf("the client was stopped after %s, with a queue on its way to it", took)
	}
	if err := r.add(std, client, "b"); err == nil {
		t.Error("a queue joins the client of a row that unloads")
	}
}
