// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"cmp"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, sweepEvery time.Duration) *conformance.Env {
		var mu sync.Mutex
		at := time.Unix(1000, 0)
		f, p := fake.NewWith(func() time.Time { mu.Lock(); defer mu.Unlock(); return at })
		f.SweepEvery = cmp.Or(sweepEvery, f.SweepEvery)
		root := kerneltest.New(t)
		site := conformance.NewSite(t, root)
		launcher, lp := launchfake.New()
		kerneltest.Mount(root, lp)
		f.Modules(site.Table("aiops/kv-fake"))
		return &conformance.Env{
			Provider: site.Provider(t, launcher, launchfake.Registers(p, kv.Key, f.Drained), nil),
			Consumer: site.Consumer,
			Purge:    func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
			Advance:  func(d time.Duration) { mu.Lock(); defer mu.Unlock(); at = at.Add(d) },
			CallerRows: func(ctx context.Context) (int, error) {
				h, _ := tenants.FromContext(ctx)
				return f.Rows(h.Tenant()), nil
			},
			ReadOutside: func(context.Context) error { return errors.New("the fake holds no table of another plugin") },
		}
	})
}
