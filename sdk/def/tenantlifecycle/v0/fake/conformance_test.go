// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, tenants []string, listeners []kernel.Plugin) *conformance.Site {
		root := kerneltest.New(t)
		f, p := fake.New()
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		for _, l := range listeners {
			deftest.Active(t, root.Context().Intercept(composition.Key, composition.RowInfo{ID: l.ID}).Plugin(l, nil))
		}
		return &conformance.Site{Root: root, Provider: fiber, Settle: func(t *testing.T) {
			for _, id := range tenants {
				_ = f.Make(tenantsfake.As(t.Context(), id)) // Status has the error
			}
		}}
	})
}
