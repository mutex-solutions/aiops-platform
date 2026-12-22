// SPDX-License-Identifier: Apache-2.0

package kvtest

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The provider runs as it does in the test distribution, but for its clock, which the suite
// moves, and how often it sweeps.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, sweepEvery time.Duration) *conformance.Env {
		var mu sync.Mutex
		at := time.Unix(1000, 0)
		s := newStore(func() time.Time { mu.Lock(); defer mu.Unlock(); return at })
		env := mount(t, kerneltest.New(t), provider(func() *store { return s }, cmp.Or(sweepEvery, time.Minute)))
		env.Advance = func(d time.Duration) { mu.Lock(); defer mu.Unlock(); at = at.Add(d) }
		env.CallerRows = func(ctx context.Context) (n int, err error) {
			h, _ := tenants.FromContext(ctx)
			s.mu.Lock()
			defer s.mu.Unlock()
			for k := range s.entries {
				if k.tenant == h.Tenant() {
					n++
				}
			}
			return n, nil
		}
		return env
	})
}

func mount(t *testing.T, root *kernel.Root, p kernel.Plugin) *conformance.Env {
	lf, lp := launchfake.New()
	site := conformance.NewSite(t, root)
	lf.TableFn = site.Table(ID)
	kerneltest.Mount(root, lp, site.Durable())
	return &conformance.Env{Provider: site.Provider(t, lf, p, nil), Consumer: site.Consumer, Purge: site.Purge,
		ReadOutside: func(context.Context) error { return errors.New("the store holds no table of another plugin") }}
}

// The row says what durable dispatched to it, and of a create that it holds nothing for it.
func TestReconcilerLogsTheDispatch(t *testing.T) {
	var out bytes.Buffer
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(&out, nil) }))
	env := mount(t, root, Plugin)
	if err := env.Purge(tenantsfake.As(t.Context(), "tenant-a"), "acme/a"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{Dispatched, "op=purge", "scope=acme/a", "tenant=tenant-a"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the log holds no %q:\n%s", want, out.String())
		}
	}
}
