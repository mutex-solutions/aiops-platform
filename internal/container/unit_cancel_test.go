// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"net/netip"
	"slices"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Cancellation can end the read that checks a successful pull or attach. It
// must not also cancel the cleanup (ADR-061 decision 54; ADR-047 decision 36).
func TestUnitUndoesWorkAfterCancellation(t *testing.T) {
	marked := expectfail.Set{
		"pull":  "image removal uses the cancelled pull context",
		"start": "network disconnect uses the cancelled start context",
	}
	for _, action := range []string{"pull", "start"} {
		t.Run(action, func(t *testing.T) {
			marked.Run(t, action, func(t testing.TB) {
				w := newWorld(t)
				kernel := w.kernel("aiops-kernel")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := Runtime{
					UID:   func(int) (int, error) { return w.uid, nil },
					Addrs: func() ([]netip.Addr, error) { return nil, nil },
					Exec: func(run context.Context, cmd Cmd) ([]byte, error) {
						if err := run.Err(); err != nil {
							return nil, err
						}
						out, err := w.exec(run, cmd)
						if err == nil && (cmd.Args[0] == "pull" || slices.Equal(cmd.Args, []string{"network", "connect", caseUnit, kernel.name})) {
							cancel()
						}
						return out, err
					},
				}
				_, err := r.Unit(ctx, launch.UnitRequest{Action: action, ID: caseID, Home: w.home})
				if err == nil || ctx.Err() == nil {
					t.Fatalf("expected cancellation after %s, got %v; commands: %q", action, err, w.calls)
				}
				if action == "pull" && w.held {
					t.Error("the image pulled by the cancelled command is still held")
				}
				if action == "start" && (slices.Contains(kernel.networks, caseUnit) || w.box(caseUnit) != nil) {
					t.Errorf("cancelled start left kernel networks %q, instance present: %t", kernel.networks, w.box(caseUnit) != nil)
				}
			})
		})
	}
}
