// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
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
	// A process with no handler leaves its jobs to the others for longer than they need to
	// look, once in each round.
	if offered <= river.FetchPollIntervalDefault*11/10 {
		t.Errorf("a job is offered for %s, and a poll takes up to %s", offered, river.FetchPollIntervalDefault*11/10)
	}
	at := func(age, round time.Duration) time.Duration {
		r.waits, r.since = map[waiting]awaited{}, time.Now().Add(-round)
		return r.unowned("q", "c", time.Now().Add(-age))
	}
	for _, age := range []time.Duration{0, time.Hour} {
		if d := at(age, 0); d != 0 {
			t.Errorf("a job of %s is withheld for %s at the start of a round", age, d)
		}
	}
	if d := at(0, offered+withheld/2); d < withheld/4 || d > withheld {
		t.Errorf("a job is withheld for %s in the middle of a pause of %s", d, withheld)
	}
	// Each round costs two writes of each such job, for as long as its plugin is disabled.
	if d := at(time.Hour, offered+time.Second); d < longest-2*time.Second || d > longest {
		t.Errorf("a job that has waited for an hour is withheld for %s, want about %s", d, longest)
	}
}

// Two leaders that both make the run of one minute make one job (ADR-064 decision 11).
func TestARunIsUniqueInItsMinuteOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("AIOPS_TEST_DSN is unset")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, sqlfake.New(t).DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema+"; SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	for v := range lineVersion {
		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return migrate(ctx, postgres{raw: tx}, sd.MigrationStep{Schema: schema, Role: "postgres", Version: v + 1})
		}); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := conn.Begin(ctx)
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
