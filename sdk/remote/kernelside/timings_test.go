package kernelside

import (
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The zero Timings is the values that ADR-041 writes in the table of decision 16 and in
// decision 18 (decision 16, its last bullet; the addition of 2026-11-30 under decision
// 35): the proxy of a release passes it. A field that a caller sets, as the proxy of the
// test distribution and the tests set shorter ones, stands, and every other field takes
// its written value.
func TestTimings(t *testing.T) {
	expectfail.Run(t, "Timings resolves to no written value (ADR-041 decisions 16 and 18)", func(t testing.TB) {
		written := Timings{
			Handshake: 2 * time.Second, UpdateConfig: 2 * time.Second, Ping: 10 * time.Second, Pong: 5 * time.Second, Deactivate: 2 * time.Second,
			Budget: 30 * time.Second, FirstWait: 250 * time.Millisecond, LastWait: 5 * time.Second, Jitter: 0.2, Held: 60 * time.Second,
			Losses: 8, LossWindow: 10 * time.Minute, FirstOffer: 5 * time.Second, LastOffer: 60 * time.Second, OfferReset: 60 * time.Second,
		}
		if got := (Timings{}).Resolve(); got != written {
			t.Errorf("the zero Timings resolves to\n%+v, want\n%+v", got, written)
		}
		short := written
		short.Handshake, short.Deactivate, short.Losses = 200*time.Millisecond, 100*time.Millisecond, 3
		if got := (Timings{Handshake: 200 * time.Millisecond, Deactivate: 100 * time.Millisecond, Losses: 3}).Resolve(); got != short {
			t.Errorf("shorter Timings resolve to\n%+v, want\n%+v", got, short)
		}
	})
}
