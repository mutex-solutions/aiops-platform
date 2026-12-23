// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// MaxConcurrent is how many attempts the load has in flight at most
	// (s0-spike-criteria.md section 4).
	MaxConcurrent = 32

	// Backoff is the wait between two attempts of one operation, the value of the S0 harness.
	Backoff = 100 * time.Millisecond

	// lateStart is how long after its scheduled moment an operation may start and still
	// count as offered at the rate, the reading of the S0 harness.
	lateStart = 50 * time.Millisecond
)

// OpenLoop calls fire for the operation i at start + i*interval until ctx ends, and returns
// how many it fired. What is late is fired at once: the schedule is never moved and nothing
// is left out, so a slow provider meets the whole load (s0-spike-criteria.md section 4).
// fire does not block.
func OpenLoop(ctx context.Context, start time.Time, interval time.Duration, fire func(i int, scheduled, started time.Time)) int {
	for i := 0; ; i++ {
		scheduled := start.Add(time.Duration(i) * interval)
		if wait := time.Until(scheduled); wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			return i
		}
		fire(i, scheduled, time.Now())
	}
}

// Gate holds the attempts in flight to a count. One that finds no free slot waits inside
// the timeout of its own operation, and is counted: the schedule is not moved for it.
type Gate struct {
	slots    chan struct{}
	deferred atomic.Int64
}

// NewGate returns a gate of n slots.
func NewGate(n int) *Gate { return &Gate{slots: make(chan struct{}, n)} }

// Acquire takes a slot, or returns the error of ctx.
func (g *Gate) Acquire(ctx context.Context) error {
	select {
	case g.slots <- struct{}{}:
		return nil
	default:
	}
	g.deferred.Add(1)
	select {
	case g.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release gives a slot back.
func (g *Gate) Release() { <-g.slots }

// Deferred is how many attempts found no free slot since it was asked last.
func (g *Gate) Deferred() int64 { return g.deferred.Swap(0) }

// Classify names why an attempt got no answer, for Ledger.Fail.
func Classify(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection-refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "connection-reset"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	}
	return "other"
}

// Quantile is the nearest-rank quantile q of d (s0-spike-criteria.md section 4), 0 of none.
func Quantile(d []time.Duration, q float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(d))
	// The product is rounded first: 0.07*100 is a little above 7.
	rank := int(math.Ceil(math.Round(q*float64(len(s))*1e9) / 1e9))
	return s[min(max(rank, 1), len(s))-1]
}
