// SPDX-License-Identifier: Apache-2.0

package concurrency

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// retentionCandidates builds each candidate with explicit bounds.
func retentionCandidates() map[string]func(Retention) Runtime {
	return map[string]func(Retention) Runtime{"reconciler": NewReconcilerWith, "graph-lock": NewGraphLockWith}
}

func retentionStatusOf(t *testing.T, r Runtime) RetentionStatus {
	t.Helper()
	reporter, ok := r.(RetentionReporter)
	if !ok {
		t.Fatal("candidate does not report RetentionStatus")
	}
	return reporter.RetentionStatus()
}

func retentionCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestRetentionDefaultsAreReported(t *testing.T) {
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			r := build(Retention{})
			defer closeRuntime(retentionCtx(t), r)
			status := retentionStatusOf(t, r)
			if status.ArchiveLimit != DefaultArchiveLimit || status.EventWindow != DefaultEventWindow || status.RecordLimit != 0 || status.RecorderOverflow {
				t.Fatalf("defaults not applied or not reported: %+v", status)
			}
		})
	}
}

// N+k disposed incarnations leave at most the documented number of records, the
// newest ones, and an expired id is distinguished from an unknown one.
func TestBoundedArchiveAndExpiredIDContract(t *testing.T) {
	const limit, extra = 8, 5
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			ctx := retentionCtx(t)
			r := build(Retention{ArchiveLimit: limit})
			defer closeRuntime(ctx, r)
			var ids []uint64
			for i := range limit + extra {
				id, err := r.Mount(ctx, Spec{ID: fmt.Sprintf("f%d", i)})
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Dispose(ctx, id); err != nil {
					t.Fatal(err)
				}
				if err := r.Settle(ctx); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
			for i := 1; i < len(ids); i++ {
				if ids[i] <= ids[i-1] {
					t.Fatalf("fiber ids are not strictly increasing: %v", ids)
				}
			}
			status := retentionStatusOf(t, r)
			if status.Archived != limit || status.ArchiveEvicted != extra {
				t.Fatalf("archive holds %d, evicted %d; want %d and %d", status.Archived, status.ArchiveEvicted, limit, extra)
			}
			// Snapshots and Inspect list exactly the newest records, all DISPOSED.
			snapshots, err := r.Snapshots(ctx)
			if err != nil {
				t.Fatal(err)
			}
			inspection, err := r.(Inspector).Inspect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for what, list := range map[string][]Snapshot{"Snapshots": snapshots, "Inspect": inspection.Fibers} {
				if len(list) != limit {
					t.Fatalf("%s lists %d fibers, want %d", what, len(list), limit)
				}
				for i, s := range list {
					if s.ID != ids[extra+i] || s.State != Disposed || s.Alive {
						t.Fatalf("%s[%d] = %+v, want the disposed record of fiber %d", what, i, s, ids[extra+i])
					}
				}
			}
			waiter := r.(Waiter)
			// Recent ids behave as before.
			if err := waiter.AwaitFiber(ctx, ids[len(ids)-1]); err != nil {
				t.Fatalf("AwaitFiber on a recent disposed fiber = %v, want nil", err)
			}
			if err := r.Dispose(ctx, ids[len(ids)-1]); err != nil {
				t.Fatalf("Dispose on a recent disposed fiber = %v", err)
			}
			// Expired ids: the startup error is gone, so success is not claimed.
			if err := waiter.AwaitFiber(ctx, ids[0]); !errors.Is(err, ErrExpired) || errors.Is(err, ErrUnknown) {
				t.Fatalf("AwaitFiber on an expired id = %v, want ErrExpired", err)
			}
			if err := r.Dispose(ctx, ids[0]); err != nil {
				t.Fatalf("Dispose on an expired id = %v, want an idempotent nil", err)
			}
			// Never-issued ids stay unknown, including 0 (the root, never a user fiber).
			for _, id := range []uint64{0, ids[len(ids)-1] + 1, ids[len(ids)-1] + 100} {
				if err := waiter.AwaitFiber(ctx, id); !errors.Is(err, ErrUnknown) {
					t.Fatalf("AwaitFiber(%d) = %v, want ErrUnknown", id, err)
				}
			}
			// A disposed fiber that is gone from the live table is not revived.
			if _, err := r.Mount(ctx, Spec{ID: "next"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The startup error of a recently disposed fiber stays joinable, and the same
// error is what an expired record replaces by ErrExpired.
func TestRetainedStartupErrorSurvivesDisposalUntilExpiry(t *testing.T) {
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			ctx := retentionCtx(t)
			r := build(Retention{ArchiveLimit: 2})
			defer closeRuntime(ctx, r)
			boom := errors.New("startup refused")
			id, err := r.Mount(ctx, Spec{ID: "failing", Apply: func(*Context) error { return boom }})
			if err != nil {
				t.Fatal(err)
			}
			waiter := r.(Waiter)
			if err := waiter.AwaitFiber(ctx, id); !errors.Is(err, boom) {
				t.Fatalf("AwaitFiber before disposal = %v, want the startup error", err)
			}
			if err := r.Dispose(ctx, id); err != nil {
				t.Fatal(err)
			}
			_ = r.Settle(ctx) // The failed activation's diagnostic may be reported here.
			// A waiter that arrives right after disposal still gets the error.
			if err := waiter.AwaitFiber(ctx, id); !errors.Is(err, boom) {
				t.Fatalf("AwaitFiber right after disposal = %v, want the retained startup error", err)
			}
			for i := range 2 {
				other, err := r.Mount(ctx, Spec{ID: fmt.Sprintf("other%d", i)})
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Dispose(ctx, other); err != nil {
					t.Fatal(err)
				}
				_ = r.Settle(ctx)
			}
			if err := waiter.AwaitFiber(ctx, id); !errors.Is(err, ErrExpired) || errors.Is(err, boom) {
				t.Fatalf("AwaitFiber after expiry = %v, want ErrExpired", err)
			}
		})
	}
}

// A waiter registered before disposal keeps the exact record alive: it gets the
// startup error even when the archive evicted the record before the waiter ran. Half the
// waiters start 100 ms late, as on a loaded machine, so that each run holds the release
// to the waiters themselves and not to a time: a release that waits for a time, as the
// 20 ms that the case once gave them, evicts the records of the late half first, and
// each of those gets ErrExpired.
func TestInFlightWaiterSurvivesArchiveEviction(t *testing.T) {
	const fibers = 40
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			ctx := retentionCtx(t)
			r := build(Retention{ArchiveLimit: 1})
			defer closeRuntime(ctx, r)
			boom := errors.New("startup refused")
			gate := newGate()
			ids := mountAll(t, ctx, r, fibers, func(i int) Spec {
				// The body fails at once; the disposer then blocks, so the fiber stays
				// UNLOADING and its waiter blocked until the whole group is released.
				return Spec{ID: fmt.Sprintf("w%d", i), Apply: func(c *Context) error {
					if err := c.Defer("hold", func(context.Context) error { <-gate; return nil }); err != nil {
						return err
					}
					return boom
				}}
			})
			// Disposal racing a load records no startup failure, so wait until every
			// failure is committed (UNLOADING behind its blocked disposer).
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
				snapshots, err := r.Snapshots(ctx)
				if err != nil {
					t.Fatal(err)
				}
				unloading := 0
				for _, s := range snapshots {
					if s.State == Unloading {
						unloading++
					}
				}
				if unloading == fibers {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("only %d of %d failed fibers reached UNLOADING", unloading, fibers)
				}
			}
			waiter := r.(Waiter)
			results := make(chan error, fibers)
			late := make(chan struct{})
			time.AfterFunc(100*time.Millisecond, func() { close(late) })
			for i, id := range ids {
				go func() {
					if i%2 == 1 {
						<-late
					}
					results <- waiter.AwaitFiber(ctx, id)
				}()
			}
			for _, id := range ids {
				if err := r.Dispose(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			// Let every waiter register before the group is released, however the
			// machine schedules them: a waiter that waits in a select inside AwaitFiber
			// has handed its request over, registered on graph-lock and queued in the
			// inbox of the reconciler's owner, which then handles it before the
			// Snapshots queued after it.
			for deadline := time.Now().Add(10 * time.Second); parked(t.Name()) < fibers; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%d of %d waiters wait in AwaitFiber", parked(t.Name()), fibers)
				}
			}
			if _, err := r.Snapshots(ctx); err != nil {
				t.Fatal(err)
			}
			close(gate)
			for range fibers {
				if err := <-results; !errors.Is(err, boom) {
					t.Fatalf("in-flight waiter = %v, want the startup error even after eviction", err)
				}
			}
			if err := r.Settle(ctx); err != nil && !errors.Is(err, boom) {
				t.Fatal(err)
			}
			if status := retentionStatusOf(t, r); status.Archived != 1 || status.ArchiveEvicted != fibers-1 {
				t.Fatalf("archive %+v, want 1 held and %d evicted", status, fibers-1)
			}
		})
	}
}

// parked counts the goroutines started by the test named test, whose stack holds its
// name, that wait in a select inside AwaitFiber.
func parked(test string) int {
	fn, _, _ := strings.Cut(test, "/")
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for n == len(buf) {
		buf = make([]byte, 2*len(buf))
		n = runtime.Stack(buf, true)
	}
	count := 0
	for _, g := range strings.Split(string(buf[:n]), "\n\n") {
		header, _, _ := strings.Cut(g, "\n")
		if strings.Contains(header, "[select") && strings.Contains(g, ").AwaitFiber(") && strings.Contains(g, "."+fn+".") {
			count++
		}
	}
	return count
}

func newGate() chan struct{} { return make(chan struct{}) }

func mountAll(t *testing.T, ctx context.Context, r Runtime, n int, spec func(int) Spec) []uint64 {
	t.Helper()
	ids := make([]uint64, n)
	for i := range n {
		id, err := r.Mount(ctx, spec(i))
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	return ids
}

// churn mounts and disposes n plain fibers one after the other.
func churn(t *testing.T, ctx context.Context, r Runtime, n int) {
	t.Helper()
	for i := range n {
		id, err := r.Mount(ctx, Spec{ID: fmt.Sprintf("c%d", i), Apply: func(c *Context) error { return c.Defer("x", func(context.Context) error { return nil }) }})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Dispose(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := r.Settle(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEventTailIsBoundedAndTruncationIsReported(t *testing.T) {
	const window = 16
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			ctx := retentionCtx(t)
			r := build(Retention{EventWindow: window})
			defer closeRuntime(ctx, r)
			// Short history is complete and carries no error.
			id, err := r.Mount(ctx, Spec{ID: "first"})
			if err != nil {
				t.Fatal(err)
			}
			_ = r.Settle(ctx)
			events, err := r.Events(ctx)
			if err != nil || len(events) == 0 || events[0].Sequence != 1 {
				t.Fatalf("short history = %d events, %v; want complete and nil error", len(events), err)
			}
			_ = id
			churn(t, ctx, r, 20)
			events, err = r.Events(ctx)
			if !errors.Is(err, ErrEventsTruncated) {
				t.Fatalf("Events after overflowing the tail = %v, want ErrEventsTruncated", err)
			}
			status := retentionStatusOf(t, r)
			if len(events) != window || status.Windowed != window || status.EventsTotal <= window {
				t.Fatalf("tail has %d events (status %+v), want exactly %d of %d", len(events), status, window, status.EventsTotal)
			}
			for i, e := range events {
				if e.Sequence != status.EventsTotal-uint64(window)+uint64(i)+1 {
					t.Fatalf("tail is not the contiguous newest events: %d at %d, total %d", e.Sequence, i, status.EventsTotal)
				}
			}
			if status.Recorded != 0 || status.RecorderOverflow {
				t.Fatalf("no recorder was requested: %+v", status)
			}
		})
	}
}

func TestRecorderKeepsCompleteHistory(t *testing.T) {
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			ctx := retentionCtx(t)
			r := build(Retention{EventWindow: 8, RecordLimit: 4096})
			defer closeRuntime(ctx, r)
			churn(t, ctx, r, 30)
			events, err := r.Events(ctx)
			if err != nil {
				t.Fatalf("Events with a recorder = %v", err)
			}
			if err := r.(ObserverRuntime).AwaitObservers(ctx); err != nil {
				t.Fatal(err)
			}
			status := retentionStatusOf(t, r)
			if uint64(len(events)) != status.EventsTotal || status.Recorded != len(events) || status.RecorderOverflow || len(events) <= 8 {
				t.Fatalf("recorded %d events, status %+v", len(events), status)
			}
			for i, e := range events {
				if e.Sequence != uint64(i+1) {
					t.Fatalf("recorded history has a gap: %d at %d", e.Sequence, i)
				}
			}
			if accepted := r.(ObserverRuntime).ObserverStatus().Accepted; accepted != uint64(len(events)) {
				t.Fatalf("observer queue accepted %d events, recorder holds %d", accepted, len(events))
			}
		})
	}
}

// Exceeding the recorder cap is a defined failure, never silent loss: Events and
// Close report it, the status counts what was not recorded, observers still see
// every event, and the runtime keeps working.
func TestRecorderOverflowIsExplicit(t *testing.T) {
	const limit = 20
	for name, build := range retentionCandidates() {
		t.Run(name, func(t *testing.T) {
			ctx := retentionCtx(t)
			r := build(Retention{RecordLimit: limit})
			churn(t, ctx, r, 10)
			if _, err := r.Events(ctx); !errors.Is(err, ErrRecorderOverflow) {
				t.Fatalf("Events after the cap = %v, want ErrRecorderOverflow", err)
			}
			if err := r.(ObserverRuntime).AwaitObservers(ctx); err != nil {
				t.Fatal(err)
			}
			status := retentionStatusOf(t, r)
			total := status.EventsTotal
			if !status.RecorderOverflow || status.Recorded != limit || status.RecorderDropped != total-limit || total <= limit {
				t.Fatalf("overflow not reported exactly: %+v", status)
			}
			if accepted := r.(ObserverRuntime).ObserverStatus().Accepted; accepted != total {
				t.Fatalf("observers saw %d of %d events: overflow must not lose observer events", accepted, total)
			}
			// The runtime itself is unaffected and still reports a live graph.
			id, err := r.Mount(ctx, Spec{ID: "after"})
			if err != nil {
				t.Fatalf("Mount after recorder overflow = %v", err)
			}
			if err := r.Settle(ctx); err != nil {
				t.Fatal(err)
			}
			if err := r.(Waiter).AwaitFiber(ctx, id); err != nil {
				t.Fatal(err)
			}
			if err := closeRuntime(ctx, r); !errors.Is(err, ErrRecorderOverflow) {
				t.Fatalf("Close = %v, want it to report ErrRecorderOverflow", err)
			}
		})
	}
}
