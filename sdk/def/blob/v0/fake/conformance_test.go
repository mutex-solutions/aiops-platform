// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		root := kerneltest.New(t)
		site := conformance.NewSite(t, root)
		launcher, lp := launchfake.New()
		kerneltest.Mount(root, lp)
		f.Modules(site.Table("aiops/blob-fake"))
		return &conformance.Env{
			Provider: site.Provider(t, launcher, launchfake.Registers(p, blob.Key, f.Drained), nil),
			Consumer: site.Consumer,
			Purge:    func(ctx context.Context, scope string) error { return f.Reconcile(ctx, durable.OpPurge, scope) },
		}
	})
}
