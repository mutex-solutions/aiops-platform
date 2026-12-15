// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"sync"
	"testing"
	"time"

	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// When the reconnect budget is exhausted no dial starts at or after its end, since the
// proxy reports the instance and stops dialling (ADR-041 decision 18; §4 (bv) K3).
func TestReconnectDialWithinBudget(t *testing.T) {
	for round := 0; round < 5; round++ {
		w := newWorld(t)
		addr, _ := absent(t)
		w.timings.Budget = 60 * time.Millisecond
		w.timings.FirstWait, w.timings.LastWait, w.timings.Jitter = 20*time.Millisecond, 20*time.Millisecond, 0
		lose, lost := make(chan struct{}), make(chan time.Time, 1)
		var mu sync.Mutex
		var dials []time.Time
		w.dialing = func() {
			mu.Lock()
			dials = append(dials, time.Now())
			mu.Unlock()
		}
		in := w.serve(&instance{play: func(n int, p *peer) error {
			if n != 1 {
				return p.hold()
			}
			p.activate(nil)
			<-lose
			lost <- time.Now()
			return nil
		}}, &w.instance, "a1")
		f := w.mount(nil)
		w.want(f, kernel.Active)
		w.side.Set(id, addr, "a1")
		close(lose)
		until(t, "report", func() bool { return len(w.side.Reports()) > 0 })
		at := <-lost
		mu.Lock()
		var last time.Time
		n := 0
		for _, d := range dials {
			if d.After(at) {
				n++
				if d.After(last) {
					last = d
				}
			}
		}
		mu.Unlock()
		if n == 0 {
			t.Fatalf("round %d: no dial after the loss", round)
		}
		if in.opened.Load() != 1 {
			t.Errorf("round %d: the instance opened %d sessions, want 1", round, in.opened.Load())
		}
		t.Logf("round %d: dials=%d last dial %v after loss, budget %v", round, n, last.Sub(at).Round(time.Millisecond), w.timings.Budget)
		if !last.Before(at.Add(w.timings.Budget)) {
			t.Errorf("round %d: the last of %d dials after the loss started %v after it, at or after the budget of %v", round, n, last.Sub(at), w.timings.Budget)
		}
	}
	// A lookup that ends at or after the budget is a lookup that got no answer: it must
	// not dial an instance that is already reported as not answering (ADR-041 decision 18).
	expectfail.Run(t, "the reconnect dials after the budget when Endpoint is slow", func(t testing.TB) {
		for round := 0; round < 3; round++ {
			addr, _ := absent(t)
			slow := 250 * time.Millisecond
			l := &lines{admit: true, ready: func(int) bool { return true }, slow: slow}
			w := build(t, l, nil)
			w.timings.Budget = 80 * time.Millisecond
			w.timings.FirstWait, w.timings.LastWait, w.timings.Jitter = 20*time.Millisecond, 20*time.Millisecond, 0
			lose, lost := make(chan struct{}), make(chan time.Time, 1)
			var mu sync.Mutex
			var dials []time.Time
			w.dialing = func() {
				mu.Lock()
				dials = append(dials, time.Now())
				mu.Unlock()
			}
			in := w.serve(&instance{play: func(n int, p *peer) error {
				if n != 1 {
					return p.hold()
				}
				p.activate(nil)
				<-lose
				lost <- time.Now()
				return nil
			}}, &w.instance, "a1")
			l.mu.Lock()
			l.line = sidecars.Endpoint{Address: in.addr, Attempt: "a1"}
			l.mu.Unlock()
			f := w.mount(nil)
			w.want(f, kernel.Active)
			l.mu.Lock()
			l.line = sidecars.Endpoint{Address: addr, Attempt: "a1"}
			l.mu.Unlock()
			close(lose)
			until(t, "report", func() bool { _, reports := l.count(); return reports > 0 })
			at := <-lost
			mu.Lock()
			var last time.Time
			n := 0
			for _, d := range dials {
				if d.After(at) {
					n++
					if d.After(last) {
						last = d
					}
				}
			}
			mu.Unlock()
			t.Logf("slow round %d: dials=%d last dial %v after loss, budget %v", round, n, last.Sub(at).Round(time.Millisecond), w.timings.Budget)
			if n > 0 && !last.Before(at.Add(w.timings.Budget)) {
				t.Errorf("slow round %d: the last of %d dials after the loss started %v after it, at or after the budget of %v", round, n, last.Sub(at), w.timings.Budget)
			}
		}
	})
}
