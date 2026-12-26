// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// shortConfig is the run of infra-suites, 20 s a cycle, with two cycles.
func shortConfig(provider string) Config {
	c := testConfig()
	c.Provider, c.Cycles, c.Before, c.After = provider, 2, 5*time.Second, 15*time.Second
	return c
}

// load plays the 2,000 operations of the cycle n through a ledger: the provider is away from
// the request at 5 s until 1.5 s later, and what falls in that time is tried again until it
// is served or its 5 s are over. change edits the ledger and the rows before the account.
func load(cfg Config, n int, change func(*Ledger, map[string]Row)) (Cycle, []Op, map[string]Row) {
	start := t0.Add(time.Duration(n) * time.Minute)
	requested, back := start.Add(cfg.Before), start.Add(cfg.Before+1500*time.Millisecond)
	l, rows := NewLedger("job", "event"), map[string]Row{}
	if cfg.Provider == HTTPServer {
		l = NewLedger()
	}
	for i := range cfg.Arrivals() {
		id, due := fmt.Sprint("op-", i), start.Add(time.Duration(i)*cfg.Interval())
		l.Start(id, due, due.Add(time.Millisecond))
		l.Attempt(id)
		served := due
		if !due.Before(requested) && due.Before(back) {
			l.Fail(id, Failure{At: due, Part: "request", Class: "connection-refused"})
			l.Attempt(id)
			served = back
		}
		l.Ack(id, served.Add(5*time.Millisecond))
		l.Result(id, "job", served.Add(20*time.Millisecond))
		l.Result(id, "event", served.Add(40*time.Millisecond))
		if cfg.Provider != HTTPServer {
			rows[id] = wrote()
		}
	}
	if change != nil {
		change(l, rows)
	}
	at := func(ms int) time.Time { return requested.Add(time.Duration(ms) * time.Millisecond) }
	c := Cycle{Provider: cfg.Provider, N: n, PID: 4711, Requested: requested, Held: Held{Tx: true, Job: true, Lease: true, Route: true, Leases: 3},
		Fibers: []Fiber{
			{ID: 7, Plugin: "aiops-test/load", Unloading: at(1), Drained: at(200), Unloaded: at(210), Active: at(1400), Held: 2, Released: at(199)},
			{ID: 5, Plugin: "aiops/" + cfg.Provider, Unloading: at(1), Drained: at(211), Unloaded: at(230), Active: at(900), Held: 1, Released: at(210)},
		},
		Settled: 1400 * time.Millisecond, Dropped: true, Ready: 1500 * time.Millisecond,
		Orphans: map[string]int{"transaction": 0, "lease": 0, "worker": 0, "handler": 0, "route": 0, "listener": 0}, Use: owned(n + 1)}
	return c, l.Cut(start.Add(time.Hour)), rows
}

func account(cfg Config, c Cycle, ops []Op, rows map[string]Row) Cycle {
	c.Ops, c.After = Reconcile(cfg, ops, rows, c.Requested, c.Recovered())
	return c
}

// accounted keeps the account of the first cycle, which is the same for every case.
var accounted = map[string]Cycle{}

// run is two cycles, the second with the change of a case.
func run(cfg Config, ledger func(*Ledger, map[string]Row), change func(*Cycle)) []Cycle {
	first, ok := accounted[cfg.Provider]
	if !ok {
		c, ops, rows := load(cfg, 1, nil)
		first = account(cfg, c, ops, rows)
		accounted[cfg.Provider] = first
	}
	first.Use = owned(2) // a case may write to it
	second, ops2, rows2 := load(cfg, 2, ledger)
	second = account(cfg, second, ops2, rows2)
	if change != nil {
		change(&second)
	}
	return []Cycle{first, second}
}

type fault struct {
	want   string
	ledger func(*Ledger, map[string]Row)
	change func(*Cycle)
}

// catches holds each fault to the bound n alone, but for those that a fault breaks as well.
func catches(t *testing.T, n int, faults map[string]fault, also ...int) {
	t.Helper()
	for name, f := range faults {
		t.Run(name, func(t *testing.T) { failsAlone(t, shortConfig("kv-postgres"), n, f, also...) })
	}
}

func failsAlone(t *testing.T, cfg Config, n int, f fault, also ...int) {
	t.Helper()
	bounds := Evaluate(cfg, run(cfg, f.ledger, f.change), owned(1))
	for _, b := range bounds {
		may := false
		for _, a := range also {
			may = may || a == b.ID
		}
		switch {
		case b.ID == n && (b.Pass || !strings.Contains(b.Observed, "cycle 2: ") || !strings.Contains(b.Observed, f.want) || strings.Contains(b.Observed, "cycle 1: ")):
			t.Errorf("bound %d: pass %t, observed %q, want a failure of cycle 2 that names %q", n, b.Pass, b.Observed, f.want)
		case b.ID != n && !b.Pass && !may:
			t.Errorf("bound %d fails too: %s", b.ID, b.Observed)
		}
	}
	if v := Verdict(cfg, bounds); v != "failed" {
		t.Errorf("the verdict is %q", v)
	}
}

func TestACleanRunPassesEveryBound(t *testing.T) {
	for _, provider := range []string{"kv-postgres", HTTPServer} {
		cfg := shortConfig(provider)
		text, err := json.Marshal(run(cfg, nil, nil)) // the cycles come from another process, one JSON line each
		var cycles []Cycle
		if err != nil || json.Unmarshal(text, &cycles) != nil {
			t.Fatal(err)
		}
		bounds := Evaluate(cfg, cycles, owned(1))
		if len(bounds) != 7 {
			t.Fatalf("%d bounds, want 0 to 6", len(bounds))
		}
		for i, b := range bounds {
			if b.ID != i || b.Name == "" || b.Limit == "" || b.Observed == "" || !b.Pass {
				t.Errorf("%s: bound %+v, want it to pass at %d", provider, b, i)
			}
			if strings.Contains(b.Limit+b.Observed, "%!") {
				t.Errorf("bound %d is badly formatted: %+v", i, b)
			}
		}
		if v := Verdict(cfg, bounds); v != "passed at a reduced scale: no acceptance" {
			t.Errorf("a short run is %q", v)
		}
		if v := Verdict(testConfig(), bounds); v != "passed" {
			t.Errorf("a run at the scale of the decision is %q", v)
		}
	}
}

func TestARunWithNoCyclePassesNoBound(t *testing.T) {
	for _, b := range Evaluate(testConfig(), nil, owned(1)) {
		if b.Pass {
			t.Errorf("bound %d passes with no cycle: %+v", b.ID, b)
		}
	}
	if Verdict(testConfig(), nil) != "failed" {
		t.Error("no bound is a pass")
	}
}

func TestBound0CatchesACycleWithNothingInFlight(t *testing.T) {
	catches(t, 0, map[string]fault{
		"no lease in the closure": {want: "no lease was open in the restart closure", change: func(c *Cycle) { c.Held.Leases, c.Fibers[0].Held, c.Fibers[1].Held = 0, 0, 0 }},
		"leases of no fiber":      {want: "the fibers of the closure held 1 leases at the request, and the cycle names 3", change: func(c *Cycle) { c.Fibers[0].Held = 0 }},
		"no transaction":          {want: "no transaction was open", change: func(c *Cycle) { c.Held.Tx = false }},
		"no job handler":          {want: "no job handler was open", change: func(c *Cycle) { c.Held.Job = false }},
		"no lease":                {want: "no lease was open at", change: func(c *Cycle) { c.Held.Lease = false }},
		"no route call":           {want: "no route call was open", change: func(c *Cycle) { c.Held.Route = false }},
	})
}

func TestBound1CatchesAnotherProcess(t *testing.T) {
	catches(t, 1, map[string]fault{
		"a replaced process": {want: "it ran in process 4712, and the first in 4711", change: func(c *Cycle) { c.PID = 4712 }},
		"no process":         {want: "it ran in process 0", change: func(c *Cycle) { c.PID = 0 }},
	})
	t.Run("a run that names no process", func(t *testing.T) {
		cfg := shortConfig("kv-postgres")
		cycles := run(cfg, nil, func(c *Cycle) { c.PID = 0 })
		if cycles[0].PID = 0; Evaluate(cfg, cycles, owned(1))[1].Pass {
			t.Error("bound 1 passes with no process to compare")
		}
	})
	t.Run("a process that ended before its last cycle", func(t *testing.T) {
		cfg := shortConfig("kv-postgres")
		b := Evaluate(cfg, run(cfg, nil, nil)[:1], owned(1))[1]
		if b.Pass || b.Observed != "1 cycles are recorded, want 2" {
			t.Errorf("%+v", b)
		}
	})
}

func TestBound2CatchesALateRecovery(t *testing.T) {
	late := 5*time.Second + time.Nanosecond
	catches(t, 2, map[string]fault{
		"a fiber that is not ACTIVE again": {want: "aiops-test/load (fiber 7) was not ACTIVE again", change: func(c *Cycle) { c.Fibers[0].Active = time.Time{} }},
		"a fiber that is late":             {want: "aiops/kv-postgres (fiber 5) was ACTIVE after 5.000000001s", change: func(c *Cycle) { c.Fibers[1].Active = c.Requested.Add(late) }},
		"no unload of the provider":        {want: `no unload of the provider "kv-postgres"`, change: func(c *Cycle) { c.Fibers, c.Held.Leases = c.Fibers[:1], 2 }},
		"a restart that does not settle":   {want: "the restart did not settle", change: func(c *Cycle) { c.Settled = 0 }},
		"a restart that settles late":      {want: "the restart settled after 5.000000001s", change: func(c *Cycle) { c.Settled = late }},
		"readiness that stays down":        {want: "readiness did not come back", change: func(c *Cycle) { c.Ready = 0 }},
		"readiness that is late":           {want: "readiness was back after 5.000000001s", change: func(c *Cycle) { c.Ready = late }},
	})
	t.Run("the limit itself passes, and so does readiness that never dropped", func(t *testing.T) {
		cfg := shortConfig("kv-postgres")
		if b := Evaluate(cfg, run(cfg, nil, func(c *Cycle) {
			c.Fibers[0].Active, c.Settled, c.Dropped, c.Ready = c.Requested.Add(5*time.Second), 5*time.Second, false, 0
		}), owned(1))[2]; !b.Pass {
			t.Errorf("%+v", b)
		}
	})
}

func TestBound3CatchesLostWork(t *testing.T) {
	due := func(i int) time.Time {
		return t0.Add(2*time.Minute + time.Duration(i)*10*time.Millisecond)
	}
	catches(t, 3, map[string]fault{
		"a lost operation, acknowledged before the restart": {want: "1 acknowledged and lost: op-3", ledger: func(l *Ledger, _ map[string]Row) {
			l.Start("op-3", due(3), due(3))
			l.Attempt("op-3")
			l.Ack("op-3", due(4))
			l.Result("op-3", "job", due(5))
		}},
		"a false acknowledgement": {want: "1 acknowledged with no write: op-499", ledger: func(_ *Ledger, rows map[string]Row) { delete(rows, "op-499") }},
		"a duplicate result": {want: "1 with a duplicate result: op-520", ledger: func(_ *Ledger, rows map[string]Row) {
			rows["op-520"] = Row{Written: 1, Results: map[string]Seen{"job": {1, 1}, "event": {2, 2}}}
		}},
		"an operation written twice": {want: "1 with a duplicate result: op-520", ledger: func(_ *Ledger, rows map[string]Row) {
			r := rows["op-520"]
			r.Written = 2
			rows["op-520"] = r
		}},
		"a completion that is late": {want: "1 completed more than 30s after the recovery: op-499", ledger: func(l *Ledger, _ map[string]Row) {
			l.Start("op-499", due(499), due(499))
			l.Attempt("op-499")
			l.Ack("op-499", due(499))
			l.Result("op-499", "job", due(500))
			l.Result("op-499", "event", due(650).Add(30*time.Second+time.Millisecond))
		}},
		"an operation that the account left out": {want: "1999 operations are accounted for, and the schedule holds 2000", change: func(c *Cycle) {
			c.Ops.Scheduled, c.Ops.Acked, c.Ops.Completed = 1999, 1999, 1999
		}},
		"a load behind its schedule": {want: "the load started 1 operations more than 50ms late", ledger: func(l *Ledger, _ map[string]Row) {
			l.Start("op-9", due(9), due(9).Add(51*time.Millisecond))
			l.Attempt("op-9")
		}},
		"an operation in no class": {want: "1 acknowledged operations are in no class", change: func(c *Cycle) { c.Ops.Completed-- }},
	})
	t.Run("a load that nothing acknowledged", func(t *testing.T) {
		failsAlone(t, shortConfig("kv-postgres"), 3, fault{want: "no operation was acknowledged", change: func(c *Cycle) { c.Ops.Acked, c.Ops.Completed = 0, 0 }})
	})
	// An operation that is given up while the provider is away is no loss for the others.
	for provider, pass := range map[string]bool{"kv-postgres": true, HTTPServer: false} {
		t.Run("an unanswered operation of "+provider, func(t *testing.T) {
			cfg := shortConfig(provider)
			b := Evaluate(cfg, run(cfg, func(l *Ledger, rows map[string]Row) {
				l.Start("op-510", due(510), due(510))
				l.Attempt("op-510")
				l.TimeOut("op-510")
				delete(rows, "op-510")
			}, nil), owned(1))[3]
			if b.Pass != pass || !pass && b.Observed != "cycle 2: 1 requests got no answer" {
				t.Errorf("%+v", b)
			}
		})
	}
	// The outage alone excuses an operation that is given up: one that the provider had time for
	// before the request or after the recovery at 6.5 s fails the bound (s0-spike-criteria.md
	// section 4: a timeout remains a failure).
	for name, c := range map[string]struct {
		op   int
		pass bool
	}{
		"before the request": {490, false}, "at the request": {500, true}, "at the end of the outage": {649, true},
		"at the recovery": {650, false}, "after the new ids": {1900, false},
	} {
		t.Run("an operation given up "+name, func(t *testing.T) {
			cfg, id := shortConfig("kv-postgres"), fmt.Sprint("op-", c.op)
			b := Evaluate(cfg, run(cfg, func(l *Ledger, rows map[string]Row) {
				l.Start(id, due(c.op), due(c.op))
				l.Attempt(id)
				l.TimeOut(id)
				delete(rows, id)
			}, nil), owned(1))[3]
			if b.Pass != c.pass || !c.pass && b.Observed != "cycle 2: 1 given up while the provider was there: "+id {
				t.Errorf("%+v", b)
			}
		})
	}
	t.Run("a request that is answered late", func(t *testing.T) {
		failsAlone(t, shortConfig(HTTPServer), 3, fault{want: "1 requests got their answer after 5s", ledger: func(l *Ledger, _ map[string]Row) {
			l.Ack("op-510", due(510).Add(5*time.Second+time.Millisecond))
		}})
	})
}

func TestBound4CatchesNewWorkThatIsNotServed(t *testing.T) {
	due := func(i int) time.Time {
		return t0.Add(2*time.Minute + time.Duration(i)*10*time.Millisecond)
	}
	catches(t, 4, map[string]fault{
		"a second attempt": {want: "of 1000 ids, 1000 were scheduled after the recovery, 999 acknowledged at the first attempt and 1000 completed", ledger: func(l *Ledger, _ map[string]Row) {
			l.Fail("op-700", Failure{At: due(700), Part: "request", Class: "503"})
			l.Attempt("op-700")
		}},
		"a second attempt after no failure": {want: "999 acknowledged at the first attempt and 1000", ledger: func(l *Ledger, _ map[string]Row) { l.Attempt("op-700") }},
		"too few ids":                       {want: "999 were scheduled", change: func(c *Cycle) { c.After.IDs = 999 }},
		"no recovery":                       {want: "0 were scheduled", change: func(c *Cycle) { c.After = Recovery{} }},
		"a rate not kept":                   {want: "they took 15.001s, and the rate and the timeout allow 15s", change: func(c *Cycle) { c.After.Span = 15001 * time.Millisecond }},
		"ids offered late":                  {want: "1 ids were offered more than 50ms late", change: func(c *Cycle) { c.After.Late = 1 }},
		"an id not in time":                 {want: "999 completed", change: func(c *Cycle) { c.After.Completed = 999 }},
	})
	catches(t, 4, map[string]fault{ // which bound 3 sees too
		"an id with no answer": {want: "999 acknowledged at the first attempt and 999 completed", ledger: func(l *Ledger, rows map[string]Row) {
			l.Start("op-1649", due(1649), due(1649))
			l.Attempt("op-1649")
			delete(rows, "op-1649")
		}},
	}, 3)
	t.Run("a request with a second attempt", func(t *testing.T) {
		failsAlone(t, shortConfig(HTTPServer), 4, fault{want: "999 acknowledged at the first attempt", ledger: func(l *Ledger, _ map[string]Row) { l.Fail("op-700", Failure{Class: "eof"}) }})
	})
}

func TestBound4NamesEachFailedAttemptOfNewWork(t *testing.T) {
	cfg := shortConfig("events-outbox")
	back := t0.Add(2*time.Minute + 6500*time.Millisecond)
	cycles := run(cfg, func(l *Ledger, _ map[string]Row) {
		l.Fail("op-651", Failure{At: back.Add(12 * time.Millisecond), Part: "do", Class: "other", Error: "load: transaction: events.outbox: closed"})
		l.Attempt("op-651")
		l.Fail("op-651", Failure{At: back.Add(115 * time.Millisecond), Part: "request", Class: "eof", Error: `Post "http://example.test:9999/a/b": read tcp 127.0.0.1:4567->[::1]:9999: EOF`})
		l.Attempt("op-651")
		l.Ack("op-651", back.Add(220*time.Millisecond))
	}, nil)
	text, err := json.Marshal(cycles)
	var got []Cycle
	if err != nil || json.Unmarshal(text, &got) != nil {
		t.Fatal("the cycles did not round trip")
	}
	b := Evaluate(cfg, got, owned(1))[4]
	for _, want := range []string{"cycle 2:", "999 acknowledged", "op-651 scheduled +10ms",
		"+12ms do (other): load: transaction: events.outbox: closed", `+115ms request (eof): Post "<address>": read tcp <address>-><address>: EOF`} {
		if b.Pass || !strings.Contains(b.Observed, want) {
			t.Errorf("bound 4 lacks %q: %+v", want, b)
		}
	}
	for _, address := range []string{"example.test", "/a/b", "127.0.0.1", "4567", "::1", "9999"} {
		if strings.Contains(string(text), address) || strings.Contains(b.Observed, address) {
			t.Errorf("the cycle or bound 4 names %q", address)
		}
	}
}

func TestBound5CatchesAnUncleanUnload(t *testing.T) {
	faults := map[string]fault{
		"a leaked fiber":           {want: "aiops/kv-postgres (fiber 5) leaked", change: func(c *Cycle) { c.Fibers[1].Leaked = true }},
		"a lease that is left":     {want: "aiops-test/load (fiber 7) was unloaded with 2 leases open", change: func(c *Cycle) { c.Fibers[0].Leases = 2 }},
		"an unload past the drain": {want: "aiops-test/load (fiber 7) was unloaded after 10.000000001s", change: func(c *Cycle) { c.Fibers[0].Unloaded = c.Requested.Add(10*time.Second + 1) }},
		"an unload that did not wait": {want: "aiops-test/load (fiber 7) disposed its first effect 198ms before the last lease was given back", change: func(c *Cycle) {
			c.Fibers[0].Drained, c.Fibers[1].Drained = c.Requested.Add(time.Millisecond), c.Requested.Add(time.Millisecond)
		}},
		"no drain in the record":     {want: "does not hold when aiops-test/load (fiber 7) was drained of the 2 leases", change: func(c *Cycle) { c.Fibers[0].Drained = time.Time{} }},
		"no release in the record":   {want: "does not hold when aiops/kv-postgres (fiber 5) was drained of the 1 leases", change: func(c *Cycle) { c.Fibers[1].Released = time.Time{} }},
		"an unload that is not over": {want: "no whole unload of aiops-test/load (fiber 7)", change: func(c *Cycle) { c.Fibers[0].Unloaded = time.Time{} }},
	}
	for _, kind := range Orphans {
		faults["an orphan of the kind "+kind] = fault{want: "1 orphans of the kind " + kind, change: func(c *Cycle) { c.Orphans[kind] = 1 }}
		faults["a kind that nobody counted, "+kind] = fault{want: "orphans of the kind " + kind + " were not counted", change: func(c *Cycle) { delete(c.Orphans, kind) }}
	}
	catches(t, 5, faults)
	t.Run("a record with no fiber", func(t *testing.T) {
		failsAlone(t, shortConfig("kv-postgres"), 5, fault{want: "the record holds no unload", change: func(c *Cycle) { c.Fibers = nil }}, 0, 2)
	})
	t.Run("a run with no drain deadline", func(t *testing.T) {
		cfg := shortConfig("kv-postgres")
		cycles := run(cfg, nil, nil)
		if cfg.Drain = 0; Evaluate(cfg, cycles, owned(1))[5].Pass {
			t.Error("bound 5 passes with no deadline to hold")
		}
	})
}

func TestBound6CatchesALeak(t *testing.T) {
	faults := map[string]fault{
		"a last reading under load": {want: "the reading was taken with work in flight", change: func(c *Cycle) { c.Use.Quiet = false }},
	}
	for name, l := range leaks {
		faults[name] = fault{want: l.want, change: func(c *Cycle) { l.plant(&c.Use) }}
	}
	for kind, drop := range map[string]func(*Resources){"goroutines": func(r *Resources) { r.Goroutines = nil }, "descriptors": func(r *Resources) { r.FDs = nil },
		"sessions": func(r *Resources) { r.Sessions = nil }, "entries": func(r *Resources) { r.Entries = nil }, "heap": func(r *Resources) { r.Heap = 0 },
		"generation of an owner": func(r *Resources) { // each count is of nobody in particular
			r.Live = nil
			for _, counts := range [][]Count{r.Goroutines, r.Sessions, r.Entries} {
				for i := range counts {
					counts[i].Generation = 0
				}
			}
		},
		// A new pool that is smaller leaves room under the baseline for two sessions of the old one.
		"generation of the sessions of sql-postgres": func(r *Resources) {
			r.Sessions, r.FDs[2].Count = []Count{{"sql-postgres", 0, "idle", 3}, {"driver", 0, "active", 1}}, 4
		}} {
		faults["a reading with no "+kind] = fault{want: "it holds no " + kind, change: func(c *Cycle) { drop(&c.Use) }}
	}
	catches(t, 6, faults)

	cfg := shortConfig("kv-postgres")
	cycles := run(cfg, nil, nil)
	if b := Evaluate(cfg, cycles, Resources{Quiet: true})[6]; b.Pass || !strings.Contains(b.Observed, "the baseline holds no goroutines; the baseline holds no descriptors") {
		t.Errorf("a baseline that measured nothing: %+v", b)
	}
	// A reading under load is for the report alone, and a quiet one before the last counts.
	leaks["a goroutine that stays"].plant(&cycles[0].Use)
	if b := Evaluate(cfg, cycles, owned(1))[6]; b.Pass || !strings.Contains(b.Observed, "cycle 1: ") {
		t.Errorf("a leak that a later cycle hides: %+v", b)
	}
	if cycles[0].Use.Quiet = false; !Evaluate(cfg, cycles, owned(1))[6].Pass {
		t.Error("a reading under load is held to the baseline")
	}
}
