// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, store *conformance.Store) *conformance.Env {
		f, p := fake.New()
		f.Load(store.Exchanges()...)
		root := kerneltest.New(t)
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		return &conformance.Env{Root: root, Provider: fiber, Calls: f.Calls}
	})
}
