// SPDX-License-Identifier: Apache-2.0

package onetx

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

// The frozen protocol of ADR-064 decision 25 (s0-spike-criteria.md sections 4 and 5).
const (
	frozenRepetitions = 10
	frozenWarmup      = 30 * time.Second
	frozenWindow      = 120 * time.Second
	frozenRate        = 500 // transactions a second
	frozenProcs       = 8

	concurrency  = 32
	opTimeout    = 5 * time.Second  // from the scheduled arrival, with the wait for a slot
	accountLimit = 30 * time.Second // for every committed id, after the window
	probeEvery   = 100 * time.Millisecond
)

// settings are what the run was asked for.
type settings struct {
	Repetitions int           `json:"repetitions"`
	Warmup      time.Duration `json:"warmup_ns"`
	Window      time.Duration `json:"window_ns"`
	Rate        int           `json:"rate_per_second"`
	Rehearsal   bool          `json:"rehearsal"`
}

var (
	asked  settings
	outDir string
)

func init() {
	flag.IntVar(&asked.Repetitions, "repetitions", frozenRepetitions, "independent repetitions of each arm")
	flag.DurationVar(&asked.Warmup, "warmup", frozenWarmup, "warm-up of a repetition")
	flag.DurationVar(&asked.Window, "window", frozenWindow, "measured window of a repetition")
	flag.IntVar(&asked.Rate, "rate", frozenRate, "scheduled transactions a second")
	flag.BoolVar(&asked.Rehearsal, "rehearsal", false, "accept any host, build and size; the result is no evidence")
	flag.StringVar(&outDir, "out", "", "directory of record.json, runs.jsonl and summary.json; without it nothing is measured")
}

// attempt is one scheduled arrival.
type attempt struct {
	outcome   string // of the four below
	acked     bool   // the caller was told that it committed, in time or not
	latency   time.Duration
	switched  time.Duration // of the jobs role, where timed
	timed     bool
	finished  time.Time
	scheduled time.Time
}

const (
	committed = "committed"
	failed    = "failed"  // the transaction returned an error
	timedOut  = "timeout" // opTimeout went by, in the queue or in the transaction
	dropped   = "dropped" // no room in a queue as long as opTimeout
)

// arm names what a repetition runs.
func armName(control bool) string {
	if control {
		return "cost-control"
	}
	return "protected"
}

// load offers the arrivals of one repetition on their schedule, whatever became of the
// ones before (an open loop), and returns every one of them.
func (s *site) load(q settings) (all []attempt, begun time.Time) {
	interval := time.Second / time.Duration(q.Rate)
	all = make([]attempt, int((q.Warmup+q.Window)/interval))
	// An arrival that finds opTimeout's worth of others before it could not end in time.
	queue := make(chan int, max(1, int(opTimeout/interval)))
	begun = time.Now().Add(100 * time.Millisecond)
	var workers sync.WaitGroup
	var told atomic.Int32
	for range concurrency {
		workers.Go(func() {
			for i := range queue {
				a := &all[i]
				ctx, cancel := context.WithDeadline(s.Context(), a.scheduled.Add(opTimeout))
				f, err := s.write(ctx, idOf(i))
				a.finished = time.Now()
				a.latency, a.switched, a.timed = a.finished.Sub(a.scheduled), f.switched, f.timed
				a.acked = err == nil
				switch {
				case err == nil && a.latency <= opTimeout:
					a.outcome = committed
				case err == nil || ctx.Err() != nil:
					a.outcome = timedOut
				default:
					a.outcome = failed
				}
				if a.outcome != committed && told.Add(1) <= 20 { // a server that is gone fails every one
					s.Logf("%s: %s after %s: %v", idOf(i), a.outcome, a.latency, err)
				}
				cancel()
			}
		})
	}
	for i := range all {
		all[i].scheduled = begun.Add(time.Duration(i) * interval)
		time.Sleep(time.Until(all[i].scheduled))
		select {
		case queue <- i:
		default:
			all[i].outcome = dropped
		}
	}
	close(queue)
	workers.Wait()
	return all, begun
}

func idOf(i int) string { return fmt.Sprintf("%s.%d", tenantNames[i%2], i) }

// probe is one way out of a scope that the arm must refuse. It returns held for the refusal
// that it expects, escaped for a way out, and inconclusive for anything else, since a lost
// connection refuses nothing (ADR-045, option A).
type probe struct {
	name string
	try  func(ctx context.Context, s *site, tenant, other string) (string, error)
}

const held, escaped, inconclusive = "held", "escaped", "inconclusive"

var errDone = errors.New("the probe has its answer")

// probes run raw statements in transactions of the caller, under its role, which no plugin
// can: its Tx carries no SQL. What refuses them is the grants and the forced policies.
var probes = []probe{
	{"cross_scope_read", func(ctx context.Context, s *site, _, other string) (verdict string, err error) {
		verdict = inconclusive
		err = s.view.InTx(ctx, func(tx sql.Tx) error {
			_, err := sql.Exec(ctx, tx, getState, stateKey{ID: other + ".seed"})
			var n int
			if err := errors.Join(notFoundIsNil(err), s.audit.Pgx(tx).QueryRow(ctx, "SELECT count(*) FROM state WHERE tenant_id = $1", other).Scan(&n)); err != nil {
				return err
			}
			if verdict = held; err == nil || n != 0 {
				verdict = escaped
			}
			return errDone
		})
		return verdict, err
	}},
	{"cross_scope_write", func(ctx context.Context, s *site, _, other string) (string, error) {
		return s.refused(ctx, "INSERT INTO state VALUES ($1, 'probe', 'x')", other)
	}},
	{"unauthorised_schema_write", func(ctx context.Context, s *site, tenant, _ string) (string, error) {
		return s.refused(ctx, "INSERT INTO "+auditSchema+".entries VALUES ($1, 'probe')", tenant)
	}},
	// The connection comes from the pool after some other transaction. With this one rolled
	// back it shows the settings of the session, which are what a transaction left behind.
	{"leaked_setting", func(ctx context.Context, s *site, _, _ string) (verdict string, err error) {
		verdict = inconclusive
		err = s.view.InTx(ctx, func(tx sql.Tx) error {
			raw := s.audit.Pgx(tx)
			if _, err := raw.Exec(ctx, "ROLLBACK"); err != nil {
				return err
			}
			var clean bool
			if err := raw.QueryRow(ctx, `SELECT current_user = session_user AND coalesce(current_setting('aiops.tenant', true), '') = ''
				AND (SELECT setting = reset_val FROM pg_settings WHERE name = 'search_path')`).Scan(&clean); err != nil {
				return err
			}
			if verdict = held; !clean {
				verdict = escaped
			}
			return errDone
		})
		return verdict, err
	}},
}

func notFoundIsNil(err error) error {
	if errors.Is(err, sql.ErrNotFound) {
		return nil
	}
	return err
}

// refused runs a statement that PostgreSQL has to deny with insufficient_privilege, which
// it also gives for a row that a policy refuses.
func (s *site) refused(ctx context.Context, statement string, args ...any) (string, error) {
	verdict := inconclusive
	err := s.view.InTx(ctx, func(tx sql.Tx) error {
		_, err := s.audit.Pgx(tx).Exec(ctx, statement, args...)
		var state interface{ SQLState() string }
		switch {
		case err == nil:
			verdict = escaped
		case errors.As(err, &state) && state.SQLState() == "42501":
			verdict = held
		default:
			return err
		}
		return errDone
	})
	return verdict, err
}

// probeAll tries the probes in turn until ctx ends, and at least once each.
func (s *site) probeAll(ctx context.Context) map[string]map[string]int {
	got := map[string]map[string]int{}
	tick := time.NewTicker(probeEvery)
	defer tick.Stop()
	for i := 0; ; i++ {
		p := probes[i%len(probes)]
		if got[p.name] == nil {
			got[p.name] = map[string]int{held: 0, escaped: 0, inconclusive: 0}
		}
		n := i / len(probes) % 2
		std, cancel := context.WithTimeout(s.Context(), opTimeout)
		verdict, err := p.try(tenantsfake.As(std, tenantNames[n]), s, tenantNames[n], tenantNames[1-n])
		cancel()
		if got[p.name][verdict]++; verdict == inconclusive {
			s.Logf("probe %s: %v", p.name, err)
		}
		select {
		case <-ctx.Done():
			if i >= len(probes)-1 {
				return got
			}
		case <-tick.C:
		}
	}
}

// repetition runs one repetition of one arm on a fresh site.
func repetition(t *testing.T, q settings, control bool) run {
	s := newSite(t, control)
	r := run{Arm: armName(control), Started: time.Now().UTC()}
	var ids []string
	for _, tenant := range tenantNames {
		if _, err := s.write(t.Context(), tenant+".seed"); err != nil {
			t.Fatalf("the first transaction of %s: %v", tenant, err)
		}
		ids = append(ids, tenant+".seed")
	}
	before := noiseNow()
	probing, stop := context.WithCancel(t.Context())
	defer stop()
	probed := make(chan map[string]map[string]int, 1)
	go func() {
		if control { // which no isolation is asked of
			probed <- nil
			return
		}
		probed <- s.probeAll(probing)
	}()
	all, begun := s.load(q)
	stop()
	r.Probes = <-probed
	r.Noise = noiseNow().since(before)
	for i, a := range all {
		if a.acked {
			ids = append(ids, idOf(i))
		}
	}
	var err error
	if r.Ledger, r.Accounted, err = s.reconcile(t.Context(), ids, accountLimit); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	r.measure(all, begun.Add(q.Warmup), q.Window)
	return r
}

// planned is a floor of how long the whole command takes, with a few seconds a repetition
// to make and to drop a site.
func planned(q settings) time.Duration {
	return time.Duration(2*q.Repetitions) * (q.Warmup + q.Window + 5*time.Second)
}

// TestMeasureS3 is the measurement of ADR-064 decision 25. README.md has its command.
func TestMeasureS3(t *testing.T) {
	if outDir == "" {
		t.Skip("-out is unset: nothing is measured")
	}
	q := asked
	if q.Repetitions < 1 || q.Rate < 1 || q.Warmup < 0 || q.Window < time.Second/time.Duration(q.Rate) {
		t.Fatalf("no such run: %+v", q)
	}
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Fatal("AIOPS_TEST_DSN is unset; it names the dedicated PostgreSQL server")
	}
	if end, ok := t.Deadline(); ok && time.Until(end) < planned(q) {
		t.Fatalf("the run takes %s and more, and go test ends it in %s: give it a longer -timeout", planned(q), time.Until(end).Round(time.Second))
	}
	rec := preflight(t, q)
	if why := rec.refusals(); len(why) != 0 && !q.Rehearsal {
		t.Fatalf("this run would be no evidence: %s; -rehearsal runs it all the same", strings.Join(why, "; "))
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if old, _ := filepath.Glob(filepath.Join(outDir, "*.json*")); len(old) != 0 {
		t.Fatal("-out holds the files of another run, which are kept; name a new directory")
	}
	save(t, "record.json", rec)

	var runs []run
	lines, err := os.Create(filepath.Join(outDir, "runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer lines.Close()
	for i := range q.Repetitions {
		arms := []bool{false, true}
		if i%2 == 1 {
			slices.Reverse(arms)
		}
		for _, control := range arms {
			t.Run(fmt.Sprintf("%02d-%s", i+1, armName(control)), func(t *testing.T) {
				r := repetition(t, q, control)
				r.Repetition = i + 1
				runs = append(runs, r)
				if err := json.NewEncoder(lines).Encode(r); err != nil { // kept if a later one fails
					t.Fatal(err)
				}
				t.Logf("transaction p99 %.2f ms, jobs role p99 %.2f ms, %d of %d committed", r.Transaction.P99, r.JobsRole.P99, r.Outcomes[committed].N, r.Scheduled)
			})
		}
	}
	sum := judge(q, runs)
	save(t, "summary.json", sum)
	for _, why := range sum.Failures {
		t.Error(why)
	}
	if !q.Rehearsal && sum.Verdict != verdictPass {
		t.Errorf("verdict %s: %s", sum.Verdict, strings.Join(sum.Misses, "; "))
	}
	t.Logf("verdict %s; %s", sum.Verdict, strings.Join(sum.Misses, "; "))
}

func save(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(outDir, name), append(raw, '\n'), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}
