// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"testing"
	"time"

	sidecarsfake "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A handshake that gets no answer leaves time to report the instance
// before the kernel ends Apply. The proxy and the kernel side take four
// fifths of the load deadline only once (ADR-041 decisions 16 and 18).
func TestLoadHandshakeIsBoundedByTheLoadDeadline(t *testing.T) {
	w := newWorld(t, kerneltest.WithDeadlines(time.Second, 10*time.Second, 10*time.Second))
	w.timings.Handshake = 2 * time.Second
	in := w.serve(&instance{hello: func(ctx context.Context, _ int) error {
		<-ctx.Done()
		return ctx.Err()
	}}, &w.instance, "a1")
	start := time.Now()
	f := w.mount(nil)
	until(t, "a report or a failed load", func() bool { return len(w.side.Reports()) > 0 || w.state(f) == kernel.Failed })
	d := time.Since(start)
	if got := in.hellos.Load(); got != 1 {
		t.Fatalf("the instance got %d Hello calls, want one", got)
	}
	expectfail.Run(t, "the proxy lets the kernel end Apply before it can report the unanswered handshake (ADR-041 decision 16)", func(t testing.TB) {
		if got := w.side.Reports(); len(got) != 1 || got[0] != (sidecarsfake.Report{Name: id, Attempt: "a1"}) {
			t.Fatalf("reports %v, state %s; want one report of attempt a1 before the load deadline", got, w.state(f))
		}
		if d < 700*time.Millisecond || d >= time.Second {
			t.Errorf("report after %v, want four fifths of the 1 s load deadline", d)
		}
	})
	if len(w.side.Reports()) > 0 {
		w.want(f, kernel.Pending)
		if !w.never(f, kernel.Failed) || w.snapshot(f).Error != "" {
			t.Errorf("states %v, error %q; want PENDING without a load failure", w.states(f), w.snapshot(f).Error)
		}
	}
}

// Conversely a longer load must not extend the handshake wait. A refused
// dial is retried by the proxy itself, not timed out by the transport.
func TestLoadHonoursTheShorterHandshakeWait(t *testing.T) {
	w := newWorld(t)
	w.timings.Handshake = 400 * time.Millisecond
	addr, _ := absent(t)
	w.side.Set(id, addr, "a1")
	start := time.Now()
	f := w.mount(nil)
	until(t, "the report after a refused dial", func() bool { return len(w.side.Reports()) != 0 })
	if d := time.Since(start); d < 300*time.Millisecond || d > time.Second {
		t.Errorf("reported a refused dial after %v, want the 400 ms handshake wait", d)
	}
	w.want(f, kernel.Pending)
}
