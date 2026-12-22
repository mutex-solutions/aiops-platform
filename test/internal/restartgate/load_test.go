// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestOpenLoopKeepsItsSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		start, ms := time.Now().Add(time.Second), time.Millisecond
		var lags []time.Duration
		n := OpenLoop(ctx, start, 10*ms, func(i int, scheduled, started time.Time) {
			if want := start.Add(time.Duration(i) * 10 * ms); !scheduled.Equal(want) {
				t.Errorf("operation %d is scheduled at %s, want %s", i, scheduled, want)
			}
			lags = append(lags, started.Sub(scheduled))
			switch i {
			case 2:
				time.Sleep(35 * ms) // the load stalls
			case 7:
				cancel()
			}
		})
		// Those that were due in the stall are fired at once, late, and none is left out.
		if want := []time.Duration{0, 0, 0, 25 * ms, 15 * ms, 5 * ms, 0, 0}; n != 8 || !slices.Equal(lags, want) {
			t.Fatalf("fired %d, late by %v, want %v", n, lags, want)
		}
		if n := OpenLoop(ctx, time.Now(), 10*ms, func(int, time.Time, time.Time) { t.Error("an ended load fires") }); n != 0 {
			t.Fatalf("an ended load fired %d", n)
		}
	})
}

// However many attempts are offered at once, no more than the count of the gate are inside;
// the others are counted, and one whose time is up gets an error and no slot.
func TestGateHoldsItsCount(t *testing.T) {
	g := NewGate(MaxConcurrent)
	var inside, peak atomic.Int64
	var wg sync.WaitGroup
	for range 5 * MaxConcurrent {
		wg.Go(func() {
			if err := g.Acquire(context.Background()); err != nil {
				t.Error(err)
				return
			}
			defer g.Release()
			n := inside.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			time.Sleep(5 * time.Millisecond)
			inside.Add(-1)
		})
	}
	wg.Wait()
	if peak.Load() > MaxConcurrent || g.Deferred() == 0 {
		t.Fatalf("%d attempts were inside a gate of %d, %d deferred", peak.Load(), MaxConcurrent, g.Deferred())
	}
	full := NewGate(1)
	if err := full.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := full.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) || full.Deferred() != 1 {
		t.Fatalf("a full gate gives %v, %d deferred", err, full.Deferred())
	}
}

func TestClassify(t *testing.T) {
	for want, err := range map[string]error{
		"connection-refused": &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		"timeout":            fmt.Errorf("do: %w", context.DeadlineExceeded),
		"connection-reset":   os.NewSyscallError("read", syscall.ECONNRESET),
		"canceled":           context.Canceled,
		"other":              errors.New("x"),
	} {
		if got := Classify(err); got != want {
			t.Errorf("%v is %q, want %q", err, got, want)
		}
	}
}

func TestQuantileIsTheNearestRank(t *testing.T) {
	var d []time.Duration
	for i := 100; i >= 1; i-- {
		d = append(d, time.Duration(i))
	}
	for q, want := range map[float64]time.Duration{0: 1, 0.07: 7, 0.5: 50, 0.501: 51, 0.99: 99, 1: 100} {
		if got := Quantile(d, q); got != want {
			t.Errorf("quantile %v is %d, want %d", q, got, want)
		}
	}
	if d[0] != 100 || Quantile(nil, 0.5) != 0 {
		t.Error("the samples are sorted in place, or none has a quantile")
	}
}
