// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"cmp"
	"maps"
	"math"
	"regexp"
	"slices"
	"sync"
	"time"
)

// Op is one operation of the load as the ledger saw it.
type Op struct {
	ID                 string
	Scheduled, Started time.Time
	Attempts           int
	Failures           []Failure
	TimedOut           bool
	Acked              time.Time // the acknowledgement reached the load; zero for none
	Completed          time.Time // the last of its results was seen; zero while one is missing

	seen map[string]bool
}

// Failure records when an attempt failed and why.
type Failure struct {
	At    time.Time `json:"at"`
	Part  string    `json:"part"` // do or request
	Class string    `json:"class"`
	Error string    `json:"error"` // includes the part named by load
}

// Ledger is what the load knows by itself about each operation: when it was due, whether it
// was acknowledged and when its results were seen. It is held against what the stores say
// (Reconcile), so neither side can hide a loss. A call for an id that it does not hold, one
// of a cycle that is accounted for or of another run, does nothing.
type Ledger struct {
	results []string
	mu      sync.Mutex
	ops     map[string]*Op
}

// NewLedger returns an empty ledger. An operation is complete once each of results, the ways
// by which one comes back ("job", "event"), was seen for it; with none named the
// acknowledgement completes it, as for a request to HTTPServer.
func NewLedger(results ...string) *Ledger {
	return &Ledger{results: results, ops: map[string]*Op{}}
}

func (l *Ledger) with(id string, do func(*Op)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if op := l.ops[id]; op != nil {
		do(op)
	}
}

// Start records an operation that the schedule fired.
func (l *Ledger) Start(id string, scheduled, started time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ops[id] = &Op{ID: id, Scheduled: scheduled, Started: started, seen: map[string]bool{}}
}

// Attempt records that id is tried once more.
func (l *Ledger) Attempt(id string) { l.with(id, func(op *Op) { op.Attempts++ }) }

// A request may name its URL and both ends of the connection. A database dial
// may add the original host in parentheses or name a Unix socket.
var endpoint = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"]+|` +
	`(\[[\w:.%-]+\](:\d+)?|([a-f\d]{0,4}:){2,7}[a-f\d.]+(%[\w.-]+)?|` +
	`\b[\w.-]+:\d+\b|\b\d{1,3}(\.\d{1,3}){3}\b)( \([\w.:%-]+\))?|` +
	`\blookup [\w.-]+|/[^\n":]*?\.s\.PGSQL\.\d+( \([^)\n]*\))?|/[\w.@+~-]+(/[\w.@+~-]+)+`)

// Fail keeps the error without its addresses, before either report can name them.
func (l *Ledger) Fail(id string, f Failure) {
	f.Error = endpoint.ReplaceAllString(f.Error, "<address>")
	l.with(id, func(op *Op) { op.Failures = append(op.Failures, f) })
}

// TimeOut records that id is given up at its timeout. It is never taken out of the count.
func (l *Ledger) TimeOut(id string) { l.with(id, func(op *Op) { op.TimedOut = true }) }

// Ack records that the acknowledgement of id was received at at.
func (l *Ledger) Ack(id string, at time.Time) {
	l.with(id, func(op *Op) {
		op.Acked = at
		if len(l.results) == 0 {
			op.Completed = at
		}
	})
}

// Result records that a result of id was seen at at, and reports whether it is the first of
// its kind. A result may be seen before the acknowledgement arrives, or with none.
func (l *Ledger) Result(id, via string, at time.Time) (first bool) {
	l.with(id, func(op *Op) {
		if op.seen[via] || !slices.Contains(l.results, via) {
			return
		}
		op.seen[via], first = true, true
		if len(op.seen) == len(l.results) {
			op.Completed = at
		}
	})
	return first
}

// Pending counts the operations scheduled before until that are acknowledged and not
// complete, and gives the last acknowledgement among those scheduled before until.
func (l *Ledger) Pending(until time.Time) (n int, last time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, op := range l.ops {
		if !op.Scheduled.Before(until) || op.Acked.IsZero() {
			continue
		}
		if op.Acked.After(last) {
			last = op.Acked
		}
		if op.Completed.IsZero() {
			n++
		}
	}
	return n, last
}

// Cut takes the operations scheduled before until out of the ledger and returns them in the
// order of the schedule. The schedule runs on between cycles, so each cycle is cut, once its
// operations have timed out or are complete: a ledger that kept every one would grow for the
// whole run, and the leak accounting would read that as a leak.
func (l *Ledger) Cut(until time.Time) []Op {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Op
	kept := map[string]*Op{} // a map never gets smaller, and bound 6 would read that as a leak too
	for id, op := range l.ops {
		if op.Scheduled.Before(until) {
			out = append(out, *op)
		} else {
			kept[id] = op
		}
	}
	l.ops = kept
	slices.SortFunc(out, func(a, b Op) int { return cmp.Or(a.Scheduled.Compare(b.Scheduled), cmp.Compare(a.ID, b.ID)) })
	return out
}

// Row is what the stores hold of one id when its cycle is accounted for.
type Row struct {
	Written int             // rows that the transaction of the operation wrote: 1, or 0 when it did not commit
	Results map[string]Seen // by the names given to NewLedger
	Gone    bool            // what it wrote beside its results, a kv entry, is not there or is another one
	// Seq is the place of its event in the order of the tenant, and First the transaction that
	// wrote the result of the first delivery, which grows with time; zero for no event.
	Seq, First int64
}

// Seen is one kind of result of an id. Count is how many events or jobs brought it, which a
// transaction that emits or enqueues once leaves one of. At-least-once delivery may deliver
// that one more than once, and it stays one result.
type Seen struct{ Count, Deliveries int }

// Ops is the account of the operations of one cycle.
type Ops struct {
	Scheduled int `json:"scheduled"`
	Late      int `json:"late"` // started more than 50 ms after their moment
	Acked     int `json:"acked"`
	Completed int `json:"completed"` // of the acknowledged ones
	Overdue   int `json:"overdue"`   // acknowledged after the operation timeout

	// Of acknowledged operations.
	Lost      []string `json:"lost,omitempty"`      // written, and a result or its kv entry is missing
	FalseAcks []string `json:"falseAcks,omitempty"` // no write is there
	Slow      []string `json:"slow,omitempty"`      // completed after the limit of bound 3
	// Of the others.
	Unserved []string `json:"unserved,omitempty"` // given up while the provider was there, for which outage is no excuse
	// Of every operation.
	Reordered  []string `json:"reordered,omitempty"`  // its event was delivered first after a later one
	Duplicates []string `json:"duplicates,omitempty"` // written twice, or with two results of one kind

	// Latest is the longest that an acknowledged operation took to complete, from the
	// recovery or from its own acknowledgement, the later of the two.
	Latest time.Duration `json:"latest"`

	// Reported, and no bound.
	TimedOut    int            `json:"timedOut"`
	Retries     int            `json:"retries"`
	Failures    map[string]int `json:"failures,omitempty"`
	Unanswered  int            `json:"unanswered"`  // written with no acknowledgement: its answer was lost
	Redelivered int            `json:"redelivered"` // deliveries beyond the first
}

// Recovery is what became of the first new ids scheduled after the recovery (bound 4).
type Recovery struct {
	IDs       int           `json:"ids"`
	Acked     int           `json:"acked"`     // at the first attempt, which is the reading of the S0 harness
	Completed int           `json:"completed"` // within the limit of bound 3 of their acknowledgement
	Late      int           `json:"late"`      // started more than 50 ms after their moment
	Span      time.Duration `json:"span"`      // from the first scheduled moment to the last acknowledgement
	Retried   []Retry       `json:"retried,omitempty"`
}

// Retry names a new operation that needed another attempt.
type Retry struct {
	ID             string        `json:"id"`
	ScheduledAfter time.Duration `json:"scheduledAfter"` // from the recovery
	Failures       []Failure     `json:"failures"`
}

// Reconcile accounts for the operations of one cycle, as Cut returns them, against the rows
// that the stores hold of them. requested is the moment of the restart request, and recovered
// that of the recovery (Cycle.Recovered), zero when there was none. The rows are not read for
// HTTPServer, whose answer is the whole of the operation.
func Reconcile(cfg Config, ops []Op, rows map[string]Row, requested, recovered time.Time) (Ops, Recovery) {
	out := Ops{Scheduled: len(ops), Failures: map[string]int{}}
	for _, op := range ops {
		row := rows[op.ID]
		out.Late += one(op.late())
		out.TimedOut += one(op.TimedOut)
		out.Retries += max(op.Attempts-1, 0)
		for _, f := range op.Failures {
			out.Failures[f.Class]++
		}
		twice := row.Written > 1
		for _, r := range row.Results {
			twice = twice || r.Count > 1
			out.Redelivered += max(r.Deliveries-1, 0)
		}
		if twice {
			out.Duplicates = append(out.Duplicates, op.ID)
		}
		if op.Acked.IsZero() {
			out.Unanswered += one(row.Written > 0)
			if !outage(cfg, op, requested, recovered) {
				out.Unserved = append(out.Unserved, op.ID)
			}
			continue
		}
		out.Acked++
		out.Overdue += one(op.Acked.Sub(op.Scheduled) > cfg.OpTimeout)
		if !cfg.routed() && row.Written == 0 {
			out.FalseAcks = append(out.FalseAcks, op.ID)
			continue
		}
		kept := !op.Completed.IsZero() && !row.Gone
		for via := range op.seen {
			kept = kept && row.Results[via].Count > 0
		}
		if !kept {
			out.Lost = append(out.Lost, op.ID)
			continue
		}
		out.Completed++
		from := op.Acked
		if recovered.After(from) {
			from = recovered
		}
		took := op.Completed.Sub(from)
		out.Latest = max(out.Latest, took)
		if took > cfg.Complete {
			out.Slow = append(out.Slow, op.ID)
		}
	}
	out.Reordered = reordered(ops, rows)
	return out, recovery(cfg, ops, recovered)
}

// outage says that op has the restart for its excuse: it was due between the request and the
// recovery, or its time ended between them.
func outage(cfg Config, op Op, requested, recovered time.Time) bool {
	if !recovered.IsZero() && !op.Scheduled.Before(recovered) {
		return false
	}
	end := op.Scheduled.Add(cfg.OpTimeout)
	return !op.Scheduled.Before(requested) || end.After(requested) && (recovered.IsZero() || !end.After(recovered))
}

// reordered names the operations whose event was delivered first after the event of a later
// seq, of the ones that the cycle holds, in the order of the schedule.
func reordered(ops []Op, rows map[string]Row) (ids []string) {
	placed := slices.DeleteFunc(slices.Clone(ops), func(op Op) bool { return rows[op.ID].Seq == 0 })
	slices.SortFunc(placed, func(a, b Op) int { return cmp.Compare(rows[b.ID].Seq, rows[a.ID].Seq) })
	late, first := map[string]bool{}, int64(math.MaxInt64) // the first delivery of all the later ones
	for _, op := range placed {
		late[op.ID] = rows[op.ID].First > first
		first = min(first, rows[op.ID].First)
	}
	for _, op := range ops {
		if late[op.ID] {
			ids = append(ids, op.ID)
		}
	}
	return ids
}

func recovery(cfg Config, ops []Op, recovered time.Time) (r Recovery) {
	if recovered.IsZero() {
		return r
	}
	var first, last time.Time
	for _, op := range ops {
		if r.IDs == cfg.RecoveryIDs {
			break
		}
		if op.Scheduled.Before(recovered) {
			continue
		}
		if r.IDs == 0 {
			first = op.Scheduled
		}
		r.IDs++
		r.Late += one(op.late())
		if op.Attempts > 1 && len(r.Retried) < 5 {
			r.Retried = append(r.Retried, Retry{op.ID, op.Scheduled.Sub(recovered), op.Failures})
		}
		if op.Acked.IsZero() {
			continue
		}
		if op.Acked.After(last) {
			last = op.Acked
		}
		r.Acked += one(op.Attempts == 1 && len(op.Failures) == 0)
		r.Completed += one(!op.Completed.IsZero() && op.Completed.Sub(op.Acked) <= cfg.Complete)
	}
	if !last.IsZero() {
		r.Span = last.Sub(first)
	}
	return r
}

func (op Op) late() bool { return op.Started.Sub(op.Scheduled) > lateStart }

func one(b bool) int {
	if b {
		return 1
	}
	return 0
}

func keys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
