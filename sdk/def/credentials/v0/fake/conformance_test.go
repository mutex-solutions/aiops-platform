// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	changesfake "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// log keeps what a root logs.
type log struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *log) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }

func (l *log) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// The fake passes the guard half of the suite, which aiops/credential-lease has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		var said log
		root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(&said, nil) }))
		tf, tp := tenantsfake.New()
		cf, cp := changesfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp, cp)
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf, Changes: cf, Said: said.String, Sweep: func(t *testing.T, tenant string) {
			t.Helper()
			if err := f.Sweep(tenantsfake.As(t.Context(), tenant)); err != nil {
				t.Fatal(err)
			}
		}}), root
	})
}

// The mechanism of the fake passes the obligations half, with its far end and without.
func TestObligations(t *testing.T) {
	c := changes.Claims{ChangeID: "change-1", Action: "scale", Target: fake.Target("workload"), Expires: time.Now().Add(time.Minute)}
	other := c
	other.Target = fake.Target("cluster")
	for _, name := range []string{"far", "none"} {
		t.Run(name, func(t *testing.T) {
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				root := kerneltest.New(t)
				keys, p := fake.NewMechanism()
				m := root.Plugin(p, nil)
				if name == "none" {
					return conformance.Contribution(m), root
				}
				return conformance.Contribution(m, conformance.Far{Claims: c, Other: other, Use: func(_ context.Context, l credentials.Lease, _ changes.Claims) error {
					if !keys.Admits(l) {
						return errors.New("refused")
					}
					return nil
				}}), root
			})
		})
	}
}

// Alone on a root the fake refuses every token, and drives each mechanism.
func TestAlone(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	_, mech := fake.NewMechanism()
	kerneltest.Mount(root, p, mech)
	_, _, leases := deftest.Consume(t, root, credentials.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	if l, err := leases.Write(ctx, "x"); !errors.Is(err, changes.ErrToken) || l.Valid(time.Now()) || len(f.Leases()) != 0 {
		t.Errorf("Write with no ledger = %v, %v", l, err)
	}
	for _, kind := range changes.TargetKinds() {
		if changes.KindOf(fake.Target(kind)) != kind {
			t.Errorf("Target(%s) = %s", kind, fake.Target(kind))
		}
	}
	if err := f.Drive(ctx); err != nil {
		t.Error(err)
	}
}
