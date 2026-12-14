// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestLoss covers the case where the reconnect budget runs out first. Here
// the load deadline is shorter. A slow second Hello must not cost Activate
// any of its second, nor may it spend the entire budget (ADR-041 decision 16).
func TestReconnectActivationBound(t *testing.T) {
	w := newWorld(t, kerneltest.WithDeadlines(time.Second, 10*time.Second, 10*time.Second))
	w.timings.Handshake, w.timings.Budget = 2*time.Second, 5*time.Second
	activate := make(chan time.Time, 1)
	w.serve(&instance{
		hello: func(ctx context.Context, n int) error {
			if n == 2 {
				select {
				case <-time.After(500 * time.Millisecond):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		},
		play: func(n int, p *peer) error {
			if n == 1 {
				p.activate(nil)
				return nil // lose the first session
			}
			p.activate(nil, func() bool { activate <- time.Now(); return false })
			return p.hold()
		},
	}, &w.instance, "a1")
	f := w.mount(nil)
	w.want(f, kernel.Active)
	at := next(t, activate)
	if reason := w.failed(f); reason != "the instance of acme/echo sent no Activated by the bound of its activation" {
		t.Fatalf("the proxy failed for another reason: %s", reason)
	}
	d := time.Since(at)
	expectfail.Run(t, "on reconnect the proxy gives Activate the remaining budget alone (ADR-041 decision 16)", func(t testing.TB) {
		if d < 850*time.Millisecond || d > 1500*time.Millisecond {
			t.Errorf("the reconnect failed %v after Activate, want the full load deadline of 1 s", d)
		}
	})
}
