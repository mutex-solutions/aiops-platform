package kernelside

import (
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The zero Timings is the values that ADR-041 writes in the table of decision 16 and the
// reconnect values of decision 18 (decision 16, its last bullet; the addition of
// 2026-11-30 under decision 35, and the waits of the offers taken out by that of
// 2026-12-05): the proxy of a release passes it. A field that a caller sets, as the proxy of the
// test distribution and the tests set shorter ones, stands, and every other field takes
// its written value.
func TestTimings(t *testing.T) {
	written := Timings{
		Handshake: 2 * time.Second, UpdateConfig: 2 * time.Second, Ping: 10 * time.Second, Pong: 5 * time.Second, Deactivate: 2 * time.Second,
		Budget: 30 * time.Second, FirstWait: 250 * time.Millisecond, LastWait: 5 * time.Second, Jitter: 0.2, Held: 60 * time.Second,
		Losses: 8, LossWindow: 10 * time.Minute,
	}
	if got := (Timings{}).Resolve(); got != written {
		t.Errorf("the zero Timings resolves to\n%+v, want\n%+v", got, written)
	}
	short := written
	short.Handshake, short.Deactivate, short.Losses = 200*time.Millisecond, 100*time.Millisecond, 3
	if got := (Timings{Handshake: 200 * time.Millisecond, Deactivate: 100 * time.Millisecond, Losses: 3}).Resolve(); got != short {
		t.Errorf("shorter Timings resolve to\n%+v, want\n%+v", got, short)
	}
	// A field below zero takes its written value, as a zero field does: a negative Ping
	// reaches the ticker of the liveness check, which panics on a goroutine that nothing
	// recovers.
	expectfail.Run(t, "Resolve keeps a field below zero", func(t testing.TB) {
		if got := (Timings{Ping: -time.Second, Pong: -1, Budget: -time.Minute, Jitter: -0.5, Losses: -1}).Resolve(); got != written {
			t.Errorf("Timings below zero resolve to\n%+v, want\n%+v", got, written)
		}
	})
}
