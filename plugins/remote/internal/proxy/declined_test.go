// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A session that passed the handshake and then ends with a code that carries no reason that
// the kernel side knows, after ACTIVE or during Activate, fails the proxy at once with a
// reason that names the code, and starts no dial again (ADR-041 decision 10, its note of
// 2026-12-07 under decision 35, and decision 18; §4 (bv) K2).
func TestDeclinedSession(t *testing.T) {
	expectfail.Run(t, "§4 (bv) K2: a session code with no reason fails the proxy and names the code", func(t testing.TB) {
		for _, at := range []string{"after ACTIVE", "during Activate"} {
			w := newWorld(t)
			in := w.serve(&instance{play: func(_ int, p *peer) error {
				if at == "after ACTIVE" {
					p.activate(nil)
					return status.Error(codes.PermissionDenied, "refused")
				}
				p.await(func(f *remotev0.KernelFrame) bool { return f.GetActivate() != nil })
				return status.Error(codes.PermissionDenied, "refused")
			}}, &w.instance, "a1")
			f := w.mount(nil)
			said := w.failed(f)
			want := "the instance of acme/echo refused the session with the code PermissionDenied and no reason that the kernel knows"
			if said != want {
				t.Errorf("%s: the reason %q, want %q", at, said, want)
			}
			if in.opened.Load() != 1 {
				t.Errorf("%s: the instance opened %d sessions, want 1 and no reconnect", at, in.opened.Load())
			}
			if !w.never(f, kernel.Pending) {
				t.Errorf("%s: the states %v, want never PENDING", at, w.states(f))
			}
		}
	})
}
