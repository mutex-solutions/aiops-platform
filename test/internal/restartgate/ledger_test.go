// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Unix(2000, 0)

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

func testConfig() Config {
	c := frozen
	c.Provider, c.Drain = "kv-postgres", 10*time.Second
	return c
}

// wrote is the row of an operation that committed, with one result of each kind.
func wrote() Row {
	return Row{Written: 1, Results: map[string]Seen{"job": {1, 1}, "event": {1, 1}}}
}

// complete records an operation that went well, scheduled at ms.
func complete(l *Ledger, id string, ms int) {
	l.Start(id, at(ms), at(ms))
	l.Attempt(id)
	l.Ack(id, at(ms+5))
	l.Result(id, "job", at(ms+30))
	l.Result(id, "event", at(ms+50))
}

func TestReconcileSortsEachOperation(t *testing.T) {
	l := NewLedger("job", "event")
	rows := map[string]Row{}
	for i := range 9 {
		id := fmt.Sprint("k", i)
		l.Start(id, at(i*10), at(i*10))
		l.Attempt(id)
		rows[id] = wrote()
	}
	ack := func(i, ms int) { l.Ack(fmt.Sprint("k", i), at(ms)) }
	done := func(i, ms int) {
		l.Result(fmt.Sprint("k", i), "job", at(ms-1))
		l.Result(fmt.Sprint("k", i), "event", at(ms))
	}
	ack(0, 100) // complete 50 ms after the recovery at 200, 150 ms after its acknowledgement
	done(0, 250)
	done(1, 120) // complete before the acknowledgement arrives
	ack(1, 300)
	ack(2, 100) // no event comes back
	l.Result("k2", "job", at(110))
	ack(3, 100) // no write is there
	delete(rows, "k3")
	l.Attempt("k4") // the first answer was lost; complete 31 s after the acknowledgement; its job ran three times
	l.Fail("k4", Failure{Class: "timeout"})
	ack(4, 300)
	done(4, 31300)
	rows["k4"] = Row{Written: 1, Results: map[string]Seen{"job": {1, 3}, "event": {1, 1}}}
	done(5, 400) // written, and never acknowledged
	l.TimeOut("k5")
	ack(6, 100) // two results of one kind
	done(6, 150)
	rows["k6"] = Row{Written: 1, Results: map[string]Seen{"job": {2, 2}, "event": {1, 1}}}
	ack(7, 100) // its result was seen, and is not there at the end
	done(7, 150)
	rows["k7"] = Row{Written: 1, Results: map[string]Seen{"job": {1, 1}}}
	delete(rows, "k8") // never written

	o, _ := Reconcile(testConfig(), l.Cut(at(1000)), rows, at(150), at(200))
	if o.Scheduled != 9 || o.Acked != 7 || o.Completed != 4 || o.Unanswered != 1 || o.TimedOut != 1 || o.Retries != 1 ||
		o.Failures["timeout"] != 1 || o.Redelivered != 3 || o.Late != 0 || o.Overdue != 0 {
		t.Errorf("counts %+v", o)
	}
	for what, l := range map[string][2][]string{"lost": {o.Lost, {"k2", "k7"}}, "false acknowledgements": {o.FalseAcks, {"k3"}},
		"slow": {o.Slow, {"k4"}}, "duplicates": {o.Duplicates, {"k6"}}} {
		if !slices.Equal(l[0], l[1]) {
			t.Errorf("%s: %v, want %v", what, l[0], l[1])
		}
	}
	if o.Latest != 31*time.Second {
		t.Errorf("the latest completion took %s, want the 31s of k4", o.Latest)
	}
}

// An acknowledged operation whose kv entry is gone is lost, though each of its results came.
func TestAnEntryThatIsGoneIsALoss(t *testing.T) {
	l, rows := NewLedger("job", "event"), map[string]Row{"kept": wrote(), "gone": wrote()}
	complete(l, "kept", 0)
	complete(l, "gone", 10)
	row := rows["gone"]
	row.Gone = true
	rows["gone"] = row
	if o, _ := Reconcile(testConfig(), l.Cut(at(1000)), rows, at(150), at(200)); !slices.Equal(o.Lost, []string{"gone"}) || o.Completed != 1 {
		t.Errorf("the account is %+v, want one lost", o)
	}
}

// The events of a tenant come in the order of their seq (ADR-064 decision 12), whatever the
// order in which the operations were due: one whose first delivery came after that of a later
// one is out of order, and the later ones are not.
func TestAnEventThatComesAfterALaterOneIsReported(t *testing.T) {
	l, rows := NewLedger("job", "event"), map[string]Row{}
	for i, place := range [][2]int64{{2, 20}, {1, 10}, {4, 30}, {3, 31}, {0, 0}, {6, 60}, {5, 61}, {7, 59}} {
		id := fmt.Sprint("e", i)
		complete(l, id, i*10)
		row := wrote()
		row.Seq, row.First = place[0], place[1]
		rows[id] = row
	}
	o, _ := Reconcile(testConfig(), l.Cut(at(1000)), rows, at(150), at(200))
	if !slices.Equal(o.Reordered, []string{"e3", "e5", "e6"}) {
		t.Errorf("out of order are %q, want those of seq 3, 6 and 5", o.Reordered)
	}
	c := Cycle{Ops: Ops{Scheduled: testConfig().Arrivals(), Acked: 1, Completed: 1, Reordered: []string{"e3"}}}
	if fails := testConfig().noWorkLost(c); len(fails) != 1 || !strings.Contains(fails[0], "1 whose event came after a later one: e3") {
		t.Errorf("bound 3 says %q", fails)
	}
}

// An operation that is acknowledged before the recovery has the limit from the recovery on,
// and a later one from its own acknowledgement.
func TestCompletionIsMeasuredFromTheRecoveryOrTheAcknowledgement(t *testing.T) {
	for name, c := range map[string]struct{ ack, done, recovered, slow int }{
		"before the recovery, at the limit": {100, 33000, 3000, 0},
		"before the recovery, past it":      {100, 33001, 3000, 1},
		"after the recovery, at the limit":  {4900, 34900, 3000, 0},
		"after the recovery, past it":       {4900, 34901, 3000, 1},
		"with no recovery, past its own":    {100, 30101, -1, 1},
	} {
		l := NewLedger("job")
		l.Start("a", at(0), at(0))
		l.Ack("a", at(c.ack))
		l.Result("a", "job", at(c.done))
		var recovered time.Time
		if c.recovered >= 0 {
			recovered = at(c.recovered)
		}
		o, _ := Reconcile(testConfig(), l.Cut(at(1)), map[string]Row{"a": {Written: 1, Results: map[string]Seen{"job": {1, 1}}}}, at(0), recovered)
		if len(o.Slow) != c.slow {
			t.Errorf("%s: slow %v, latest %s", name, o.Slow, o.Latest)
		}
	}
}

func TestLedgerPendingAndCut(t *testing.T) {
	l := NewLedger("job", "event")
	for i := range 4 {
		l.Start(fmt.Sprint("k", i), at(100-i*10), at(100-i*10)) // the first is due last
	}
	l.Ack("k0", at(500))
	l.Ack("k1", at(105))
	l.Ack("k2", at(109))
	if !l.Result("k2", "job", at(110)) || l.Result("k2", "job", at(111)) || l.Result("k2", "mail", at(111)) || !l.Result("k2", "event", at(112)) {
		t.Error("a result is new once, and only of a kind that the ledger waits for")
	}
	if n, last := l.Pending(at(100)); n != 1 || !last.Equal(at(109)) {
		t.Errorf("before the cut %d are pending, the last acknowledged at %s", n, last)
	}
	cut := l.Cut(at(100))
	if len(cut) != 3 || cut[0].ID != "k3" || cut[2].ID != "k1" || !cut[1].Completed.Equal(at(112)) {
		t.Fatalf("cut %+v", cut)
	}
	if n, _ := l.Pending(at(1000)); n != 1 {
		t.Errorf("after the cut %d are pending, want k0 alone", n)
	}
	// What is cut, and what was never started, is not brought back by a late call.
	l.Attempt("k1")
	l.Fail("k1", Failure{Class: "eof"})
	l.TimeOut("other")
	l.Ack("other", at(1))
	if l.Result("k1", "job", at(1)) || len(l.Cut(at(1000))) != 1 || len(l.Cut(at(1000))) != 0 {
		t.Error("the ledger holds an operation that it gave away")
	}
}

// What waited for a slow store is in the ledger until its cycle is cut. A ledger that is empty
// again is small again, so that bound 6 does not take it for a leak of the process.
func TestACutLedgerGivesItsMemoryBack(t *testing.T) {
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	l, n := NewLedger("job", "event"), 0
	before := heap()
	for i := range 12_000 {
		id := fmt.Sprint(i)
		l.Start(id, at(i), at(i))
		l.Fail(id, Failure{At: at(i + 1), Part: "request", Class: "eof", Error: "EOF"})
	}
	n = len(l.Cut(at(12_000)))
	after := heap()
	if n != 12_000 || after > before+100_000 {
		t.Errorf("%d operations were cut, and the empty ledger has the heap at %d bytes, from %d", n, after, before)
	}
	runtime.KeepAlive(l)
}

func TestRecoveryIsStrictOnTheNewIDs(t *testing.T) {
	cfg := testConfig()
	cfg.RecoveryIDs = 3
	run := func(change func(*Ledger)) Recovery {
		l, rows := NewLedger("job", "event"), map[string]Row{}
		for i := range 8 {
			id := fmt.Sprint("r", i)
			complete(l, id, i*100)
			rows[id] = wrote()
		}
		if change != nil {
			change(l)
		}
		_, r := Reconcile(cfg, l.Cut(at(10000)), rows, at(250), at(300))
		return r
	}
	if got, want := run(nil), (Recovery{IDs: 3, Acked: 3, Completed: 3, Span: 205 * time.Millisecond}); !reflect.DeepEqual(got, want) {
		t.Fatalf("a clean recovery is %+v, want %+v", got, want)
	}
	if r := run(func(l *Ledger) { l.Fail("r4", Failure{Class: "503"}); l.Attempt("r4") }); r.Acked != 2 || r.Completed != 3 {
		t.Errorf("one new id needed a second attempt: %+v", r)
	}
	if r := run(func(l *Ledger) { l.Start("r5", at(500), at(551)) }); r.Late != 1 || r.Acked != 2 || r.Completed != 2 || r.IDs != 3 {
		t.Errorf("one new id is late and unanswered: %+v", r)
	}
	if r := run(func(l *Ledger) { l.Ack("r5", at(500)); l.Start("r6", at(600), at(700)) }); r.Late != 0 || r.IDs != 3 {
		t.Errorf("the fourth id counts: %+v", r)
	}
	cfg.RecoveryIDs = 9
	if r := run(nil); r.IDs != 5 {
		t.Errorf("five ids were scheduled after the recovery: %+v", r)
	}
	if _, r := Reconcile(cfg, []Op{{ID: "a", Scheduled: at(1)}}, nil, at(0), time.Time{}); !reflect.DeepEqual(r, Recovery{}) {
		t.Errorf("with no recovery no id is new: %+v", r)
	}
}

func TestFailuresKeepTheReasonWithoutTheAddress(t *testing.T) {
	l := NewLedger()
	l.Start("op", at(0), at(0))
	for _, text := range []string{
		"load: transaction: dial unix /run/pg/.s.PGSQL.5432: refused",
		"load: transaction: /tmp/pg cluster/.s.PGSQL.5432 (/tmp/pg cluster): dial error: dial unix /tmp/pg cluster/.s.PGSQL.5432: refused",
		"load: transaction: 192.0.2.3:5432 (db.example.test): refused",
		"load: transaction: [fe80::1%eth0]:5432: refused",
		"load: transaction: 2001:db8::beef: refused",
		"load: transaction: dial tcp: lookup db.example.test on 192.0.2.3:53: refused",
		"load: transaction: dial tcp: lookup db-local: refused",
	} {
		l.Attempt("op")
		l.Fail("op", Failure{Part: "do", Error: text})
	}
	for _, f := range l.Cut(at(1))[0].Failures {
		if !strings.HasPrefix(f.Error, "load: transaction:") || !strings.HasSuffix(f.Error, ": refused") || !strings.Contains(f.Error, "<address>") {
			t.Errorf("the reason is lost: %q", f.Error)
		}
		for _, private := range []string{"/run", "5432", "db.example.test", "192.0.2.3", "fe80", "eth0", "db-local", "db8", "beef", "cluster", "PGSQL"} {
			if strings.Contains(f.Error, private) {
				t.Errorf("the error names %q", private)
			}
		}
	}
	// A path before the socket does not take the reason between them.
	other := NewLedger()
	other.Start("op", at(0), at(0))
	other.Fail("op", Failure{Part: "do", Error: "load: transaction: open /var/data/log.txt: permission denied: dial unix /tmp/pg cluster/.s.PGSQL.5432: refused"})
	if got := other.Cut(at(1))[0].Failures[0].Error; !strings.Contains(got, "permission denied") || strings.Contains(got, "cluster") || strings.Contains(got, "PGSQL") || strings.Contains(got, "5432") {
		t.Errorf("the reason or the address is lost: %q", got)
	}
}

func TestRecoveryNamesTheFirstFiveRetriesInScheduleOrder(t *testing.T) {
	l := NewLedger()
	for i := 7; i >= 0; i-- {
		id := fmt.Sprint("r", i)
		l.Start(id, at(i), at(i+2)) // r0 started after the recovery but was due before it
		l.Attempt(id)
		if i != 2 {
			l.Fail(id, Failure{At: at(i + 3), Part: "do", Class: "other", Error: "load: transaction: closed"})
			l.Attempt(id)
		}
		if i == 1 {
			l.Fail(id, Failure{At: at(105), Part: "request", Class: "eof", Error: "EOF"})
			l.Attempt(id)
		}
		l.Ack(id, at(i+210))
	}
	ops := l.Cut(at(8))
	if ops[2].Failures != nil {
		t.Error("an operation served at once has a failure list")
	}
	o, r := Reconcile(testConfig(), ops, nil, at(0), at(1))
	if o.Failures["other"] != 7 || o.Failures["eof"] != 1 || r.Acked != 1 || r.Completed != 7 || len(r.Retried) != 5 {
		t.Fatalf("failures %v, recovery %+v", o.Failures, r)
	}
	for i, n := range []int{1, 3, 4, 5, 6} {
		got := r.Retried[i]
		if got.ID != fmt.Sprint("r", n) || got.ScheduledAfter != at(n).Sub(at(1)) || !slices.Equal(got.Failures, ops[n].Failures) {
			t.Errorf("retry %d: %+v, want r%d with all its failures", i, got, n)
		}
	}
	cfg := testConfig()
	cfg.RecoveryIDs = 2
	if _, r := Reconcile(cfg, ops, nil, at(0), at(1)); len(r.Retried) != 1 || len(r.Retried[0].Failures) != 2 {
		t.Errorf("of the first two ids only r1 needed retries: %+v", r)
	}
}

// An operation is excused while the provider is away, and where its time ended meanwhile.
func TestTheOutageExcusesWhatItCutOff(t *testing.T) {
	for name, c := range map[string]struct {
		due, recovered int
		want           bool
	}{
		"over before the request":          {900, 9000, false},
		"its time ended in the outage":     {5500, 10500, true},
		"it had time after the recovery":   {5501, 10500, false},
		"due at the request":               {6000, 6500, true},
		"due at the recovery":              {6500, 6500, false},
		"cut off, with no recovery":        {5500, -1, true},
		"over before it, with no recovery": {900, -1, false},
	} {
		var recovered time.Time
		if c.recovered >= 0 {
			recovered = at(c.recovered)
		}
		if got := outage(testConfig(), Op{Scheduled: at(c.due)}, at(6000), recovered); got != c.want {
			t.Errorf("%s: excused %t", name, got)
		}
	}
}
