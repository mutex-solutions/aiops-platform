// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The proxy's hard stop ends an open handshake at its handshake wait: the instance reads
// Bye with DEADLINE_EXCEEDED within Timings.Pong, and the attempt returns at its bound
// to report instead of waiting for the Bye (ADR-041 decisions 10 and 16, addition of
// 2026-12-07).
func TestHandshakeHardStopSendsBye(t *testing.T) {
	w := newWorld(t)
	w.timings.Handshake = 600 * time.Millisecond
	w.timings.Pong = 2 * time.Second
	// Simulate a delay between setting up the proxy deadline and starting
	// the dial. This puts the kernel side's four-fifths bound 40 ms after
	// the proxy's hard stop instead of racing two nearly identical timers.
	w.dialing = func() { time.Sleep(200 * time.Millisecond) }
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w.gate.verdict = func() error {
		<-release
		return nil
	}
	byes := make(chan *remotev0.Status, 1)
	w.serve(&instance{play: func(_ int, p *peer) error {
		byes <- p.bye()
		return p.hold()
	}}, &w.instance, "a1")
	f := w.mount(nil)
	var st *remotev0.Status
	select {
	case st = <-byes:
	case <-time.After(2 * time.Second):
		t.Fatal("the instance read no Bye within 2 s")
	}
	expectfail.Run(t, "the proxy handshake hard stop sends no Bye for an open handshake", func(t testing.TB) {
		if st == nil || codes.Code(st.GetCode()) != codes.DeadlineExceeded {
			t.Fatalf("the Bye of the handshake hard stop: %v, want DEADLINE_EXCEEDED", st)
		}
	})
	until(t, "a report after the handshake hard stop", func() bool { return len(w.side.Reports()) > 0 })
	w.want(f, kernel.Pending)
}
