// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"fmt"
	"path"
	"strings"
	"time"
)

// Held is the work that was in flight at the restart request.
type Held struct {
	Tx     bool `json:"tx"`     // a transaction was open
	Job    bool `json:"job"`    // a job handler ran
	Lease  bool `json:"lease"`  // a lease of the kernel was held for it
	Route  bool `json:"route"`  // a call of the route was open
	Leases int  `json:"leases"` // leases open on fibers of the restart closure, in the record of the kernel: the sum of Fiber.Held
}

// Orphans are the kinds that an unloaded fiber may leave behind (decision 40, bound 5). A
// cycle counts each: one that it does not name was not looked at, and fails the bound.
var Orphans = []string{"transaction", "lease", "worker", "handler", "route", "listener"}

// Cycle is the record of one restart.
type Cycle struct {
	Provider  string         `json:"provider"`
	N         int            `json:"n"` // from 1
	PID       int            `json:"pid"`
	Requested time.Time      `json:"requested"`
	Held      Held           `json:"held"`
	Fibers    []Fiber        `json:"fibers"`  // the provider and every fiber that it unloaded
	Settled   time.Duration  `json:"settled"` // from the request until every one was ACTIVE; zero when they were not
	Dropped   bool           `json:"dropped"` // readiness dropped
	Ready     time.Duration  `json:"ready"`   // from the request until readiness was back; zero when it was not
	Orphans   map[string]int `json:"orphans"` // by the kinds of Orphans, once the fibers were unloaded
	Ops       Ops            `json:"ops"`
	After     Recovery       `json:"after"`
	Use       Resources      `json:"use"`
}

// Recovered is the moment at which the restart was over, every fiber ACTIVE and readiness
// back, and zero when it never was: what Reconcile measures the operations from.
func (c Cycle) Recovered() time.Time {
	if c.Settled <= 0 || c.Dropped && c.Ready <= 0 {
		return time.Time{}
	}
	return c.Requested.Add(max(c.Settled, c.Ready))
}

// unload is the time from the request until the last fiber was unloaded.
func (c Cycle) unload() (d time.Duration) {
	for _, f := range c.Fibers {
		d = max(d, f.Unloaded.Sub(c.Requested))
	}
	return d
}

// Bound is the verdict of one bound over every cycle: 0 that work was in flight, and 1 to 6
// those of decision 40.
type Bound struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Limit    string `json:"limit"`
	Observed string `json:"observed"` // the worst of the cycles, or what failed, each with its cycle
	Pass     bool   `json:"pass"`
}

// Evaluate judges the cycles of a run. baseline is what the warmed process owned with no load
// in flight before the first restart request; the last cycle holds what it owns once the load
// has stopped. The result has the seven bounds in their order, and one cycle that fails a
// bound fails it. A run with no cycle passes none.
func Evaluate(cfg Config, cycles []Cycle, baseline Resources) []Bound {
	work := fmt.Sprintf("no acknowledged operation is lost, falsely acknowledged or doubled, the events keep their order, none is given up but for the outage, and each completes within %s of the recovery", cfg.Complete)
	news := "%d new ids are acknowledged at the first attempt and completed, at %d a second"
	if cfg.routed() {
		work = fmt.Sprintf("every request gets its answer within %s", cfg.OpTimeout)
		news = "%d new requests are answered at the first attempt, at %d a second"
	}
	out := []Bound{
		{Name: "work in flight", Limit: "a transaction, a job, a lease and a route call are open at the request, a lease in the restart closure"},
		{Name: "same process", Limit: fmt.Sprintf("one process runs the %d cycles", cfg.Cycles)},
		{Name: "active again", Limit: fmt.Sprintf("the provider and what it unloaded are ACTIVE and readiness is back within %s", cfg.Recovery)},
		{Name: "no work lost", Limit: work},
		{Name: "new work", Limit: fmt.Sprintf(news, cfg.RecoveryIDs, cfg.Rate)},
		{Name: "clean unload", Limit: fmt.Sprintf("it waits for the open leases and settles within the drain deadline of %s, no fiber leaks and nothing is orphaned", cfg.Drain)},
		{Name: "no leak", Limit: "after the last cycle, goroutines, descriptors, connections, entries and heap are back at the baseline"},
	}
	fails := make([][]string, len(out))
	for i := range out {
		out[i].ID = i
	}
	if len(cycles) == 0 {
		for i := range fails {
			fails[i] = []string{"no cycle ran"}
		}
	} else if len(cycles) != cfg.Cycles {
		fails[1] = append(fails[1], fmt.Sprintf("%d cycles are recorded, want %d", len(cycles), cfg.Cycles))
	}
	perCycle := []func(Cycle) []string{inFlight, sameProcess(cycles), cfg.activeAgain, cfg.noWorkLost, cfg.newWork, cfg.cleanUnload}
	for _, c := range cycles {
		for i, check := range perCycle {
			for _, f := range check(c) {
				fails[i] = append(fails[i], fmt.Sprintf("cycle %d: %s", c.N, f))
			}
		}
	}
	if len(cycles) > 0 {
		fails[6] = noLeak(baseline, cycles)
	}
	for i := range out {
		if out[i].Pass = len(fails[i]) == 0; out[i].Pass {
			out[i].Observed = worst(i, cycles)
			continue
		}
		out[i].Observed = short(fails[i], 20, "; ")
	}
	return out
}

// Verdict says what the bounds come to. A run at a smaller scale than that of decision 40 is
// never named as passed without saying so.
func Verdict(cfg Config, bounds []Bound) string {
	pass := len(bounds) > 0
	for _, b := range bounds {
		pass = pass && b.Pass
	}
	switch {
	case !pass:
		return "failed"
	case !cfg.Acceptance():
		return "passed at a reduced scale: no acceptance"
	}
	return "passed"
}

func inFlight(c Cycle) (fails []string) {
	h := c.Held
	for _, part := range []struct {
		name string
		open bool
	}{{"transaction", h.Tx}, {"job handler", h.Job}, {"lease", h.Lease}, {"route call", h.Route}} {
		if !part.open {
			fails = append(fails, "no "+part.name+" was open at the request")
		}
	}
	if h.Leases < 1 {
		fails = append(fails, "no lease was open in the restart closure at the request")
	}
	held := 0
	for _, f := range c.Fibers {
		held += f.Held
	}
	if held != h.Leases {
		fails = append(fails, fmt.Sprintf("the fibers of the closure held %d leases at the request, and the cycle names %d", held, h.Leases))
	}
	return fails
}

func sameProcess(cycles []Cycle) func(Cycle) []string {
	return func(c Cycle) []string {
		if first := cycles[0].PID; c.PID <= 0 || c.PID != first {
			return []string{fmt.Sprintf("it ran in process %d, and the first in %d", c.PID, first)}
		}
		return nil
	}
}

func (cfg Config) activeAgain(c Cycle) (fails []string) {
	provider := false
	for _, f := range c.Fibers {
		provider = provider || path.Base(f.Plugin) == cfg.Provider
		switch took := f.Active.Sub(c.Requested); {
		case f.Active.IsZero():
			fails = append(fails, fmt.Sprintf("%s was not ACTIVE again", f))
		case took > cfg.Recovery:
			fails = append(fails, fmt.Sprintf("%s was ACTIVE after %s", f, took))
		}
	}
	if !provider {
		fails = append(fails, fmt.Sprintf("the record holds no unload of the provider %q", cfg.Provider))
	}
	switch {
	case c.Settled <= 0:
		fails = append(fails, "the restart did not settle")
	case c.Settled > cfg.Recovery:
		fails = append(fails, fmt.Sprintf("the restart settled after %s", c.Settled))
	}
	switch {
	case c.Dropped && c.Ready <= 0:
		fails = append(fails, "readiness did not come back")
	case c.Ready > cfg.Recovery:
		fails = append(fails, fmt.Sprintf("readiness was back after %s", c.Ready))
	}
	return fails
}

func (cfg Config) noWorkLost(c Cycle) (fails []string) {
	o := c.Ops
	if want := cfg.Arrivals(); o.Scheduled != want {
		fails = append(fails, fmt.Sprintf("%d operations are accounted for, and the schedule holds %d", o.Scheduled, want))
	}
	if o.Late > 0 {
		fails = append(fails, fmt.Sprintf("the load started %d operations more than %s late", o.Late, lateStart))
	}
	if cfg.routed() {
		if n := o.Scheduled - o.Acked; n != 0 {
			fails = append(fails, fmt.Sprintf("%d requests got no answer", n))
		}
		if o.Overdue > 0 {
			fails = append(fails, fmt.Sprintf("%d requests got their answer after %s", o.Overdue, cfg.OpTimeout))
		}
		return fails
	}
	if o.Acked == 0 {
		fails = append(fails, "no operation was acknowledged")
	}
	for _, l := range []struct {
		what string
		ids  []string
	}{{"acknowledged and lost", o.Lost}, {"acknowledged with no write", o.FalseAcks}, {"with a duplicate result", o.Duplicates},
		{"whose event came after a later one", o.Reordered}, {"given up while the provider was there", o.Unserved},
		{fmt.Sprintf("completed more than %s after the recovery", cfg.Complete), o.Slow}} {
		if len(l.ids) > 0 {
			fails = append(fails, fmt.Sprintf("%d %s: %s", len(l.ids), l.what, short(l.ids, 5, ", ")))
		}
	}
	if gap := o.Acked - o.Completed - len(o.Lost) - len(o.FalseAcks); gap != 0 {
		fails = append(fails, fmt.Sprintf("%d acknowledged operations are in no class", gap))
	}
	return fails
}

func (cfg Config) newWork(c Cycle) (fails []string) {
	r, want := c.After, cfg.RecoveryIDs
	if r.IDs != want || r.Acked != want || r.Completed != want {
		var msg strings.Builder
		fmt.Fprintf(&msg, "of %d ids, %d were scheduled after the recovery, %d acknowledged at the first attempt and %d completed", want, r.IDs, r.Acked, r.Completed)
		for _, op := range r.Retried {
			fmt.Fprintf(&msg, "; %s scheduled +%s", op.ID, op.ScheduledAfter)
			for _, f := range op.Failures {
				fmt.Fprintf(&msg, ", +%s %s (%s): %s", f.At.Sub(c.Recovered()), f.Part, f.Class, f.Error)
			}
		}
		fails = append(fails, msg.String())
	}
	if r.Late > 0 {
		fails = append(fails, fmt.Sprintf("%d ids were offered more than %s late", r.Late, lateStart))
	}
	// The last id is due after the others, and has the timeout of an operation.
	if limit := time.Duration(want)*cfg.Interval() + cfg.OpTimeout; r.Span > limit {
		fails = append(fails, fmt.Sprintf("they took %s, and the rate and the timeout allow %s", r.Span, limit))
	}
	return fails
}

func (cfg Config) cleanUnload(c Cycle) (fails []string) {
	if cfg.Drain <= 0 {
		fails = append(fails, "the run names no drain deadline")
	}
	if len(c.Fibers) == 0 {
		fails = append(fails, "the record holds no unload")
	}
	for _, f := range c.Fibers {
		switch took := f.Unloaded.Sub(c.Requested); {
		case f.Unloading.IsZero() || f.Unloaded.IsZero():
			fails = append(fails, fmt.Sprintf("the record holds no whole unload of %s", f))
		case took > cfg.Drain:
			fails = append(fails, fmt.Sprintf("%s was unloaded after %s", f, took))
		}
		if f.Leaked {
			fails = append(fails, fmt.Sprintf("%s leaked", f))
		}
		if f.Leases != 0 {
			fails = append(fails, fmt.Sprintf("%s was unloaded with %d leases open", f, f.Leases))
		}
		// A disposer that takes long hides an unload that did not wait: no lease is open at its end.
		switch {
		case f.Held == 0:
		case f.Released.IsZero() || f.Drained.IsZero():
			fails = append(fails, fmt.Sprintf("the record does not hold when %s was drained of the %d leases that were open on it", f, f.Held))
		case f.Drained.Before(f.Released):
			fails = append(fails, fmt.Sprintf("%s disposed its first effect %s before the last lease was given back", f, f.Released.Sub(f.Drained)))
		}
	}
	for _, kind := range Orphans {
		switch n, counted := c.Orphans[kind]; {
		case !counted:
			fails = append(fails, "orphans of the kind "+kind+" were not counted")
		case n != 0:
			fails = append(fails, fmt.Sprintf("%d orphans of the kind %s", n, kind))
		}
	}
	return fails
}

// noLeak compares each cycle that was measured with no load in flight with the baseline. The
// last one is always such a cycle: a 30-cycle run may stop its load for more of them.
func noLeak(baseline Resources, cycles []Cycle) (fails []string) {
	last := len(cycles) - 1
	for _, kind := range baseline.unmeasured() {
		fails = append(fails, "the baseline holds no "+kind)
	}
	for i, c := range cycles {
		if !c.Use.Quiet && i != last {
			continue
		}
		found := Leaks(baseline, c.Use)
		for _, kind := range c.Use.unmeasured() {
			found = append(found, "it holds no "+kind)
		}
		for _, f := range found {
			fails = append(fails, fmt.Sprintf("cycle %d: %s", c.N, f))
		}
	}
	return fails
}

// worst is what a bound that passed was nearest to failing on.
func worst(bound int, cycles []Cycle) string {
	leases, ids := cycles[0].Held.Leases, cycles[0].After.IDs
	var recovery, latest, unload, span time.Duration
	acked, scheduled := 0, 0
	for _, c := range cycles {
		leases, ids = min(leases, c.Held.Leases), min(ids, c.After.IDs)
		recovery, latest = max(recovery, c.Settled, c.Ready), max(latest, c.Ops.Latest)
		unload, span = max(unload, c.unload()), max(span, c.After.Span)
		acked, scheduled = acked+c.Ops.Acked, scheduled+c.Ops.Scheduled
	}
	switch bound {
	case 0:
		return fmt.Sprintf("at least %d leases open", leases)
	case 1:
		return fmt.Sprintf("process %d", cycles[0].PID)
	case 2:
		return fmt.Sprintf("at most %s", recovery)
	case 3:
		return fmt.Sprintf("%d of %d acknowledged, completed at most %s after the recovery or their acknowledgement", acked, scheduled, latest)
	case 4:
		return fmt.Sprintf("at least %d ids, in at most %s", ids, span)
	case 5:
		return fmt.Sprintf("at most %s", unload)
	}
	return "at the baseline"
}

func (f Fiber) String() string { return fmt.Sprintf("%s (fiber %d)", f.Plugin, f.ID) }

// short joins the first n of s.
func short(s []string, n int, sep string) string {
	if len(s) <= n {
		return strings.Join(s, sep)
	}
	return strings.Join(s[:n], sep) + fmt.Sprintf("%sand %d more", sep, len(s)-n)
}
