// SPDX-License-Identifier: Apache-2.0

package onetx

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

func TestQuantilesAreNearestRank(t *testing.T) {
	var d []time.Duration
	for i := 200; i > 0; i-- {
		d = append(d, time.Duration(i)*time.Millisecond)
	}
	if got, want := quantilesOf(d), (quantiles{N: 200, P50: 100, P95: 190, P99: 198, Max: 200}); got != want {
		t.Errorf("of 1 to 200 ms: %+v, want %+v", got, want)
	}
	if got, want := quantilesOf(d[:10]), (quantiles{N: 10, P50: 195, P95: 200, P99: 200, Max: 200}); got != want {
		t.Errorf("of ten: %+v, want %+v", got, want)
	}
}

// load1000 is a run of 1000 arrivals at 100 a second behind a warm-up of 100, where each arrival
// takes 3 ms and 1 ms of it for the jobs role, once edit has seen it.
func load1000(control bool, edit func(i int, a *attempt)) run {
	from := time.Unix(1000, 0)
	all := make([]attempt, 1100)
	for i := range all {
		a := &all[i]
		a.scheduled = from.Add(time.Duration(i-100) * 10 * time.Millisecond)
		a.outcome, a.acked, a.latency, a.switched, a.timed = committed, true, 3*time.Millisecond, time.Millisecond, true
		if edit != nil {
			edit(i, a)
		}
		a.finished = a.scheduled.Add(a.latency)
	}
	r := run{Arm: armName(control), Repetition: 1}
	if !control {
		r.Probes = map[string]map[string]int{}
		for _, p := range probes {
			r.Probes[p.name] = map[string]int{held: 5}
		}
	}
	r.measure(all, from, 10*time.Second)
	return r
}

// TestFailedAttemptsStayInTheTail: eleven failures in a thousand are over the 99th
// percentile, however fast each of them came back, and the warm-up counts for nothing.
func TestFailedAttemptsStayInTheTail(t *testing.T) {
	r := load1000(false, func(i int, a *attempt) {
		if i < 100 || i%90 == 0 {
			a.outcome, a.acked, a.timed, a.latency = failed, false, false, time.Microsecond
		}
	})
	if r.Scheduled != 1000 || r.Outcomes[failed].N != 11 || r.Outcomes[committed].N != 989 {
		t.Fatalf("the window holds %d arrivals: %+v", r.Scheduled, r.Outcomes)
	}
	if r.Transaction.P99 != 5000 || r.JobsRole.P99 != 5000 || r.Transaction.P95 != 3 {
		t.Errorf("transaction %+v, jobs role %+v; want a p99 of the whole timeout", r.Transaction, r.JobsRole)
	}
}

// TestWarmUpIsAccountedFor: no bound holds an arrival of the warm-up, so what became of each
// has to be in the files: the ledger alone says nothing of one that did not commit.
func TestWarmUpIsAccountedFor(t *testing.T) {
	lost := func(i int, a *attempt) {
		switch {
		case i < 2:
			a.outcome, a.acked = failed, false
		case i == 2:
			a.outcome = timedOut
		}
	}
	runs := []run{load1000(false, lost), load1000(true, nil)}
	line, err := json.Marshal(runs[0])
	if want := `"warm_up":{"committed":97,"failed":2,"timeout":1}`; err != nil || !strings.Contains(string(line), want) {
		t.Errorf("the line of the run lacks %s: %s, %v", want, line, err)
	}
	sum := judge(settings{Repetitions: 1}, runs)
	file, err := json.Marshal(sum)
	if want := `"warm_up_not_committed_in_time":3`; err != nil || strings.Count(string(file), want) != 1 {
		t.Errorf("the summary lacks %s: %s, %v", want, file, err)
	}
	if sum.Verdict != verdictPass {
		t.Errorf("verdict %s, want %s: the bounds are of the window", sum.Verdict, verdictPass)
	}
}

func TestJudge(t *testing.T) {
	q := settings{Repetitions: 1}
	slow := func(by time.Duration) func(int, *attempt) {
		return func(i int, a *attempt) {
			if i%50 == 0 {
				a.latency = by
			}
		}
	}
	for name, c := range map[string]struct {
		edit    func(protected, control *run)
		verdict string
		says    string
	}{
		"kept":               {func(p, c *run) {}, verdictPass, ""},
		"a slow transaction": {func(p, c *run) { *p = load1000(false, slow(26*time.Millisecond)) }, verdictFail, "p99 of the transaction is 26.00 ms"},
		"a slow role": {func(p, c *run) {
			*p = load1000(false, func(_ int, a *attempt) { a.switched = 2100 * time.Microsecond })
		}, verdictFail, "p99 of the jobs role is 2.10 ms"},
		"a slow control arm": {func(p, c *run) { *c = load1000(true, slow(time.Second)) }, verdictPass, ""},
		"two that fail": {func(p, c *run) {
			*p = load1000(false, func(i int, a *attempt) {
				if i == 500 || i == 501 {
					a.outcome = timedOut
				}
			})
		}, verdictFail, "998 of 1000 committed in time"},
		"an arrival with no room": {func(p, c *run) {
			*c = load1000(true, func(i int, a *attempt) {
				if i == 500 {
					a.outcome = dropped
				}
			})
		}, verdictFail, "found no room"},
		"a partial commit":        {func(p, c *run) { p.Ledger.Partial = 1 }, verdictFail, "1 partial commits"},
		"a partial control":       {func(p, c *run) { c.Ledger.Partial = 1 }, verdictFail, "cost-control, repetition 1: 1 partial commits"},
		"a row of another tenant": {func(p, c *run) { p.Ledger.Crossed = 1 }, verdictFail, "another tenant"},
		"a lost commit":           {func(p, c *run) { p.Ledger.Lost = 1 }, verdictFail, "are not there"},
		"jobs left":               {func(p, c *run) { p.Ledger.Unworked = 3 }, verdictFail, "3 jobs not completed"},
		"accounted too late":      {func(p, c *run) { p.Accounted = 31 * time.Second }, verdictFail, "31s after the window"},
		"a way out":               {func(p, c *run) { p.Probes["leaked_setting"][escaped] = 1 }, verdictFail, "1 times leaked_setting"},
		"a probe with no answer":  {func(p, c *run) { p.Probes["cross_scope_read"] = map[string]int{inconclusive: 9} }, verdictFail, "never got its refusal"},
		"a swapped page":          {func(p, c *run) { c.Noise.SwappedOut = 1 }, verdictRepeat, "1 out"},
		"noise hides no loss":     {func(p, c *run) { c.Noise.Throttled, p.Ledger.Lost = 1, 1 }, verdictFail, "are not there"},
		"an arm that did not run": {func(p, c *run) { c.Arm = "" }, verdictFail, "0 of 1 repetitions"},
	} {
		t.Run(name, func(t *testing.T) {
			protected, control := load1000(false, nil), load1000(true, nil)
			c.edit(&protected, &control)
			s := judge(q, []run{protected, control})
			if all := strings.Join(append(s.Failures, s.Misses...), "; "); s.Verdict != c.verdict || !strings.Contains(all, c.says) || (c.says == "") != (all == "") {
				t.Errorf("verdict %s (%s), want %s naming %q", s.Verdict, all, c.verdict, c.says)
			}
		})
	}
	// Two repetitions that commit at 50 and at 100 a second.
	half := load1000(false, func(i int, a *attempt) { a.acked = i%2 == 0 })
	if s := judge(q, []run{load1000(false, nil), half, load1000(true, nil)}); s.Verdict != verdictRepeat || s.Protected.Variation < 0.4 {
		t.Errorf("verdict %s with a variation of %.2f, want %s", s.Verdict, s.Protected.Variation, verdictRepeat)
	}
	slowRehearsal := settings{Repetitions: 1, Rehearsal: true}
	if s := judge(slowRehearsal, []run{load1000(false, slow(time.Second)), load1000(true, nil)}); s.Verdict != verdictRehearsal || len(s.Misses) != 1 {
		t.Errorf("a slow rehearsal: verdict %s, %q", s.Verdict, s.Misses)
	}
	lost := load1000(false, nil)
	lost.Ledger.Lost = 1
	if s := judge(slowRehearsal, []run{lost, load1000(true, nil)}); s.Verdict != verdictFail {
		t.Errorf("a rehearsal that lost a commit: verdict %s", s.Verdict)
	}
}

// TestProbesSeeAWayOutOnDSN opens each way out by hand: a probe that still answers held
// there would report zero escapes of anything.
func TestProbesSeeAWayOutOnDSN(t *testing.T) {
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run this case on PostgreSQL")
	}
	s := newSite(t, true) // where the caller may write the table of audit
	for _, tenant := range tenantNames {
		if _, err := s.write(t.Context(), tenant+".seed"); err != nil {
			t.Fatal(err)
		}
	}
	if err := smokeboot.Exec(t.Context(), s.db, "ALTER TABLE "+callerSchema+".state DISABLE ROW LEVEL SECURITY"); err != nil {
		t.Fatal(err)
	}
	ctx := tenantsfake.As(t.Context(), tenantNames[0])
	for _, p := range probes {
		if p.name == "leaked_setting" {
			if got, err := p.try(ctx, s, tenantNames[0], tenantNames[1]); got != held {
				t.Errorf("%s before a leak: %s, %v", p.name, got, err)
			}
			if err := s.view.InTx(ctx, func(tx sql.Tx) error {
				_, err := s.audit.Pgx(tx).Exec(ctx, "SELECT set_config('aiops.tenant', 'acme', false)")
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		// The pool gives the connection back that it got last, or another of its eight.
		got, err := "", error(nil)
		for range poolConns {
			if got, err = p.try(ctx, s, tenantNames[0], tenantNames[1]); got != held {
				break
			}
		}
		if got != escaped {
			t.Errorf("%s with the way open: %s, %v", p.name, got, err)
		}
	}
}
