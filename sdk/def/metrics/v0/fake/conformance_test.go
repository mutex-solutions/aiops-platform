// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		f, p := fake.New()
		root := kerneltest.New(t)
		return &conformance.Env{Root: root, Plugin: f.Plugin, Provide: func(t *testing.T) *kernel.Fiber {
			t.Helper()
			fiber := root.Plugin(p, nil)
			deftest.Active(t, fiber)
			return fiber
		}}
	})
}
