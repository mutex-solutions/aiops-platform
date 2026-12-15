// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/kernelside"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

type readyEndpoint struct{}

func (readyEndpoint) Endpoint(string) (sidecars.Endpoint, error) {
	return sidecars.Endpoint{Address: "example.invalid:4321", Attempt: "a1"}, nil
}
func (readyEndpoint) Report(string, string) {}

// WithDeadline asks the parent for its deadline while preparing the dial.
// Model a pause there, after a timely endpoint lookup, on a synthetic clock.
type pausedParent struct {
	context.Context
	pause time.Duration
}

func (p pausedParent) Deadline() (time.Time, bool) {
	time.Sleep(p.pause)
	return p.Context.Deadline()
}

// ADR-041 decision 18: even a ready endpoint cannot start a dial once the
// reconnect budget expires. The extra quarter is for the handshake, not a
// grace period in which to start another dial.
func TestAttemptChecksBudgetAtDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 60 * time.Millisecond
		for _, pause := range []time.Duration{budget - time.Nanosecond, budget, budget + time.Millisecond} {
			dialled := false
			r := &row{side: readyEndpoint{}, cfg: &plugin.ManifestConfig{}}
			r.o.Dial = func(context.Context, string, kernelside.Files) (*kernelside.Conn, error) {
				dialled = true
				return nil, context.DeadlineExceeded
			}
			end := time.Now().Add(budget)
			s, out, err := r.attempt(pausedParent{context.Background(), pause}, end, end)
			if pause < budget {
				if !dialled || out != unanswered || s == nil || err != context.DeadlineExceeded {
					t.Errorf("before the bound: dialled=%t, outcome=%v, error=%v; want a dial with no answer", dialled, out, err)
				}
			} else {
				expectfail.Run(t, "attempt can exhaust its budget while preparing the dial context", func(t testing.TB) {
					if dialled || out != notReady || s != nil || err != nil {
						t.Errorf("after %v of %v: dialled=%t, outcome=%v, error=%v; want no dial or session", pause, budget, dialled, out, err)
					}
				})
			}
		}
	})
}
