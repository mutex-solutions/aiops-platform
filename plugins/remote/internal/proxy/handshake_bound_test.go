// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
)

// ADR-041 decisions 16 and 18, addition of 2026-12-14: when the deadline setup
// itself takes time, the padded handshake context must still put the kernel
// side's four fifths at the handshake wait, not past it.
func TestHandshakeBoundAfterSetupPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 100 * time.Millisecond
		const pause = budget / 2
		r := &row{side: readyEndpoint{}, cfg: &plugin.ManifestConfig{}}
		var gotDL, dialStart time.Time
		r.o.Dial = func(ctx context.Context, _ string, _ kernelside.Files) (*kernelside.Conn, error) {
			dialStart = time.Now()
			gotDL, _ = ctx.Deadline()
			return nil, context.DeadlineExceeded
		}
		now := time.Now()
		end := now.Add(budget)
		_, out, _ := r.attempt(pausedParent{context.Background(), pause}, end, end)
		if out != unanswered {
			t.Fatalf("outcome %v, want unanswered", out)
		}
		// kernelside.Dial's bound with Timings{}.Resolve().Handshake = 2s, over hctx:
		left := gotDL.Sub(dialStart)
		bound := dialStart.Add(left - left/5)
		t.Logf("end=%v dialStart=%v hctxDL=%v kernelBound=%v overrun=%v", end.Sub(now), dialStart.Sub(now), gotDL.Sub(now), bound.Sub(now), bound.Sub(end))
		if !bound.Equal(end) {
			t.Errorf("kernel-side handshake bound %v, want %v", bound.Sub(now), budget)
		}
	})
}

// ADR-041 decisions 16 and 18: the absolute handshake wait still ends the dial
// at the original deadline even when deadline setup paused, and keeps the
// DeadlineExceeded error of the context.
func TestHandshakeContextCapsAtAbsoluteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 100 * time.Millisecond
		const pause = budget / 2
		r := &row{side: readyEndpoint{}, cfg: &plugin.ManifestConfig{}}
		var dialStart time.Time
		r.o.Dial = func(ctx context.Context, _ string, _ kernelside.Files) (*kernelside.Conn, error) {
			dialStart = time.Now()
			<-ctx.Done()
			return nil, ctx.Err()
		}
		now := time.Now()
		end := now.Add(budget)
		_, out, err := r.attempt(pausedParent{context.Background(), pause}, end, end)
		if out != unanswered {
			t.Fatalf("outcome %v, want unanswered", out)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error %v, want context.DeadlineExceeded", err)
		}
		if dialStart.Sub(now) < pause {
			t.Fatalf("dial started at %v, before the setup pause of %v", dialStart.Sub(now), pause)
		}
		if elapsed := time.Since(now); elapsed != budget {
			t.Fatalf("attempt ended after %v, want the %v budget", elapsed, budget)
		}
	})
}
