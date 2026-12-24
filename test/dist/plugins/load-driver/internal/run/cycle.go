// SPDX-License-Identifier: Apache-2.0

package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// sleep waits until at, or returns the error of ctx.
func sleep(ctx context.Context, at time.Time) error {
	t := time.NewTimer(time.Until(at))
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// poll calls done every step until it is true, and reports whether it was before the end.
func poll(ctx context.Context, step time.Duration, end time.Time, done func() bool) bool {
	for !done() {
		if !time.Now().Before(end) || sleep(ctx, time.Now().Add(step)) != nil {
			return false
		}
	}
	return true
}

// cycles is one run: a warm-up under load, the baseline, then the cycles on one schedule
// that runs on between them. A cycle is accounted for while the next one runs, since its
// last operations have their timeout and their time to complete after it.
func (d *Driver) cycles(ctx context.Context, cmd Command, write func(Line) error) error {
	s, err := d.suite(ctx, cmd)
	if err != nil {
		return err
	}
	defer s.close()
	if err := s.warm(ctx); err != nil {
		return fmt.Errorf("the warm-up: %w", err)
	}
	s.baseline, err = s.settled(ctx, nil)
	if err != nil {
		return fmt.Errorf("the baseline: %w", err)
	}
	if err := write(Line{Baseline: &s.baseline}); err != nil {
		return err
	}

	s.gate.Deferred() // those of the warm-up
	s.quiet.Store(false)
	start, length := time.Now().Add(cmd.Interval()), time.Duration(cmd.Arrivals())*cmd.Interval()
	var schedule sync.WaitGroup
	run, stop := context.WithCancel(ctx)
	defer schedule.Wait()
	defer stop()
	schedule.Go(func() { s.load(run, start, cmd.Cycles*cmd.Arrivals(), "op") })
	written := make(chan error, 1) // of the accounts so far, one after the other
	written <- nil
	var last Line
	for n := 1; n <= cmd.Cycles; n++ {
		begin := start.Add(time.Duration(n-1) * length)
		line, err := s.cycle(ctx, n, begin, begin.Add(length))
		if err != nil {
			return errors.Join(fmt.Errorf("cycle %d: %w", n, err), <-written)
		}
		before := <-written
		if before != nil {
			return before
		}
		schedule.Go(func() {
			err := s.account(ctx, line.Cycle, begin.Add(length))
			if err == nil && n < cmd.Cycles {
				err = write(line)
			}
			written <- err
		})
		last = line
	}
	if err := <-written; err != nil {
		return err
	}
	schedule.Wait()
	s.ops.Wait()
	if last.Cycle.Use, err = s.settled(ctx, &s.baseline); err != nil {
		return fmt.Errorf("the resources after the last cycle: %w", err)
	}
	return write(last)
}

// restart asks the loader to restart the provider in place.
func (s *suite) restart(ctx context.Context) error {
	res, err := s.d.Load.Apply(ctx, []loader.Op{{Kind: loader.OpRestart, Entry: loader.EntrySpec{ID: s.cmd.Provider}}})
	if err == nil && (len(res) != 1 || res[0].Outcome != loader.Restarted) {
		err = fmt.Errorf("the loader answers %v", res)
	}
	if err != nil {
		err = fmt.Errorf("restart %s: %w", s.cmd.Provider, err)
	}
	return err
}

// back says whether the provider and every fiber that its restart unloaded are ACTIVE again.
func (s *suite) back(requested time.Time) bool {
	fibers, _, _ := s.d.fibers(requested)
	return slices.ContainsFunc(fibers, func(f restartgate.Fiber) bool { return path.Base(f.Plugin) == s.cmd.Provider }) &&
		!slices.ContainsFunc(fibers, func(f restartgate.Fiber) bool { return f.Active.IsZero() })
}

// warm runs the load for the time before a restart and holds the operations to their end: a
// load that does not run, or that does not complete, is no load to restart anything under.
func (s *suite) warm(ctx context.Context) error {
	var err error
	if !poll(ctx, 20*time.Millisecond, time.Now().Add(s.cmd.OpTimeout), func() bool {
		var w load.Work
		if w, err = s.d.current(); err == nil {
			err = w.Prepare(ctx)
		}
		return err == nil
	}) {
		return fmt.Errorf("before the first operation: %w", err)
	}
	want := int(s.cmd.Before / s.cmd.Interval())
	s.load(ctx, time.Now(), want, "warm")
	s.ops.Wait()
	all := time.Now().Add(time.Hour)
	poll(ctx, 20*time.Millisecond, time.Now().Add(s.cmd.Complete), func() bool { n, _ := s.ledger.Pending(all); return n == 0 })
	acked, complete := 0, 0
	for _, op := range s.ledger.Cut(all) {
		if !op.Acked.IsZero() {
			acked++
		}
		if !op.Completed.IsZero() {
			complete++
		}
	}
	if acked == want && complete == want {
		return nil
	}
	return fmt.Errorf("of %d operations %d were acknowledged and %d completed; the last error: %w", want, acked, complete, s.last())
}

// cycle is one restart under load, from begin to end of the schedule. What it could not see
// is in the notes, and fails a bound.
func (s *suite) cycle(ctx context.Context, n int, begin, end time.Time) (Line, error) {
	cfg := s.cmd.Config
	c := &restartgate.Cycle{Provider: cfg.Provider, N: n, PID: os.Getpid(), Orphans: map[string]int{"lease": 0, "route": 0}}
	line := Line{Cycle: c}
	note := func(format string, args ...any) { line.Notes = append(line.Notes, fmt.Sprintf(format, args...)) }
	due := begin.Add(cfg.Before)
	if err := sleep(ctx, due.Add(-cfg.Hold)); err != nil {
		return line, err
	}
	s.d.record(true)
	defer s.d.record(false)

	// The work in flight. It is held until the request, however late that comes, and as long
	// after it as it was to be held before, or past the drain deadline where that is the fault.
	lasts := cfg.Hold
	if s.cmd.Fault == SlowDispose {
		lasts = cfg.Drain + 2*time.Second
	}
	held, err := s.hold(ctx)
	if err != nil {
		note("the work in flight: %v", err)
		held = &load.Held{Open: func() (tx, job bool) { return false, false }, End: func(time.Duration) {}, Released: func() []load.Lease { return nil }}
	}
	defer held.End(0) // where no request comes
	s.sayAnswers(true)
	defer s.sayAnswers(false)
	var old *load.Activity
	if w, err := s.d.current(); err == nil {
		old = w.Activity()
	}
	before := s.transactions(ctx)
	// Last, since a server waits for a body only so long, and with time for the server to take it.
	route, err := s.slowCall(ctx)
	if err != nil {
		note("the route call: %v", err)
	}
	defer route.end(time.Now())
	if taken := time.Now().Add(cfg.Hold / 2); taken.After(due) {
		due = taken
	}
	if err := sleep(ctx, due); err != nil {
		return line, err
	}
	workers := goroutines()
	watched, stop := context.WithCancel(ctx)
	defer stop()
	watch := s.watchReady(watched, end)

	c.Held.Tx, c.Held.Job = held.Open()
	c.Requested = time.Now()
	held.End(lasts)
	if err = s.restart(ctx); err != nil {
		return line, err
	}
	c.Held.Route = route.open()
	go route.end(c.Requested.Add(cfg.Hold))

	if !poll(ctx, 5*time.Millisecond, end, func() bool { return s.back(c.Requested) }) {
		note("the restart did not settle in the cycle")
	}
	fibers, _, _ := s.d.fibers(c.Requested)
	for _, stack := range s.orphans(ctx, c, fibers, old, workers, before) {
		note("a worker of an unloaded plugin: %s", stack)
	}
	if s.cmd.Fault == StopLater {
		dead := c.Requested.Add(cfg.After / 2)
		s.dead.Store(&dead)
	}
	if s.cmd.Fault == LeakConn {
		if conn, err := net.Dial("tcp", s.address); err == nil {
			s.leaked = append(s.leaked, conn)
		}
	}

	if err := sleep(ctx, end); err != nil {
		return line, err
	}
	var loading time.Time
	var lost bool
	c.Fibers, loading, lost = s.d.fibers(c.Requested)
	if lost {
		note("the kernel dropped events of the restart")
	}
	if w := <-watch; w.dropped {
		c.Dropped = true
		if !w.back.IsZero() {
			c.Ready = w.back.Sub(c.Requested)
		}
	}
	for _, f := range c.Fibers {
		if f.Active.IsZero() {
			c.Settled = 0
			break
		}
		c.Settled = max(c.Settled, f.Active.Sub(c.Requested))
	}
	for _, l := range held.Released() {
		i := slices.IndexFunc(c.Fibers, func(f restartgate.Fiber) bool {
			return f.ID == l.Fiber || l.Fiber == 0 && f.Plugin == loadRow
		})
		if i < 0 {
			continue // not unloaded
		}
		if after := func(t time.Time) bool { return l.Released.IsZero() || l.Released.After(t) }; after(c.Requested) {
			c.Held.Leases++
			f := &c.Fibers[i]
			f.Held++
			if f.Drained = l.Disposed; l.Released.After(f.Released) {
				f.Released = l.Released
			}
			if !f.Unloaded.IsZero() && after(f.Unloaded) {
				f.Leases++
			}
		}
	}
	c.Held.Lease = c.Held.Leases > 0
	for _, f := range c.Fibers {
		c.Orphans["lease"] += f.Leases
		if f.Plugin == loadRow && !f.Unloaded.IsZero() {
			c.Orphans["route"] = s.strayAnswers(f.Unloaded, loading)
		}
	}
	line.LeaseCost, line.Deferred = s.cost(), s.gate.Deferred()
	if c.Use, err = s.resources(ctx, false); err != nil {
		note("the resources: %v", err)
	}
	c.Orphans["listener"] = max(listeners(c.Use)-listeners(s.baseline), 0)
	return line, nil
}

// hold opens the work in flight. The load row is there: the restart before this one is over.
func (s *suite) hold(ctx context.Context) (*load.Held, error) {
	w, err := s.d.current()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cmd.OpTimeout)
	defer cancel()
	return w.Hold(ctx)
}

// latch is what became of readiness after the request.
type latch struct {
	dropped bool
	back    time.Time // zero when it did not come back
}

// watchReady looks at readiness every millisecond until end.
func (s *suite) watchReady(ctx context.Context, end time.Time) <-chan latch {
	out := make(chan latch, 1)
	go func() {
		var l latch
		was := true
		poll(ctx, time.Millisecond, end, func() bool {
			is := s.d.Ready.IsReady()
			l.dropped = l.dropped || !is
			if is != was {
				l.back = time.Time{}
				if is {
					l.back = time.Now()
				}
			}
			was = is
			return false
		})
		out <- l
	}()
	return out
}

// account waits until the operations of a cycle, those scheduled before end, are complete or
// out of time, and holds the ledger of the driver against the store.
func (s *suite) account(ctx context.Context, c *restartgate.Cycle, end time.Time) error {
	cfg := s.cmd.Config
	if err := sleep(ctx, end.Add(cfg.OpTimeout)); err != nil {
		return err
	}
	poll(ctx, 20*time.Millisecond, time.Now().Add(cfg.Complete+cfg.OpTimeout), func() bool {
		n, last := s.ledger.Pending(end)
		if r := c.Recovered(); r.After(last) {
			last = r
		}
		return n == 0 || time.Since(last) > cfg.Complete
	})
	ops := s.ledger.Cut(end)
	ids := make([]string, len(ops))
	for i, op := range ops {
		ids[i] = op.ID
	}
	rows := map[string]restartgate.Row{}
	if !s.routed() {
		// A few at a time: a call holds a lease, and the restart of the next cycle may wait for it.
		for few := range slices.Chunk(ids, 100) {
			var err error
			read := func() bool {
				var w load.Work
				var some map[string]restartgate.Row
				if w, err = s.d.current(); err == nil {
					some, err = w.Rows(ctx, few)
				}
				maps.Copy(rows, some)
				return err == nil
			}
			// The load row may be away for that restart. The limit is that of the wait for it,
			// so it begins again with each part: all of them may take longer than that.
			if !poll(ctx, 100*time.Millisecond, time.Now().Add(cfg.Recovery+cfg.OpTimeout), read) {
				return fmt.Errorf("cycle %d: the rows of its operations: %w", c.N, err)
			}
		}
	}
	c.Ops, c.After = restartgate.Reconcile(cfg, ops, rows, c.Requested, c.Recovered())
	return nil
}

// orphans counts what the unloaded fibers left, once all of them are back. What a call that
// just ended still has is gone within a second.
func (s *suite) orphans(ctx context.Context, c *restartgate.Cycle, fibers []restartgate.Fiber, old *load.Activity, workers map[string]string, before map[string]bool) (left []string) {
	var frames []string // what a goroutine of an unloaded plugin has in its stack
	for _, f := range fibers {
		// A child unloads alone when its key alone leaves, and the row and its workers stay.
		if name := path.Base(f.Plugin); name != "when" {
			frames = append(frames, "/plugins/"+name+".", "/plugins/"+name+"/")
		}
	}
	for id, stack := range workers {
		// A goroutine of the driver is in one plugin or another while it calls.
		if strings.Contains(stack, "/plugins/load-driver/") || !slices.ContainsFunc(frames, func(f string) bool { return strings.Contains(stack, f) }) {
			delete(workers, id)
		}
	}
	unloaded := func() bool { // the load row has another activation now
		w, err := s.d.current()
		return old != nil && err == nil && w.Activity() != old
	}
	count := func() bool {
		now, tx := goroutines(), s.transactions(ctx)
		left, c.Orphans["transaction"], c.Orphans["handler"] = nil, 0, 0
		for id := range workers {
			if stack, ok := now[id]; ok {
				left = append(left, stack)
			}
		}
		c.Orphans["worker"] = len(left)
		for id := range before {
			if tx == nil || tx[id] {
				c.Orphans["transaction"]++
			}
		}
		if unloaded() {
			c.Orphans["transaction"] += int(old.Transactions.Load())
			c.Orphans["handler"] = int(old.Handlers.Load())
		}
		return c.Orphans["worker"]+c.Orphans["transaction"]+c.Orphans["handler"] == 0
	}
	poll(ctx, 50*time.Millisecond, time.Now().Add(time.Second), count)
	return left
}
