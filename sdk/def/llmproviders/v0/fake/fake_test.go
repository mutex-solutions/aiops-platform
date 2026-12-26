// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The generated cycle test calls New with no argument and reads Inventory (ADR-060 decision 12).
var (
	_ func() (*fake.Registry, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }      = (*fake.Registry)(nil)
)

// The fake passes the guard half, as the real dispatcher does.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		f, p := fake.New()
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Way{Call: f.Dispatch, Seed: fake.Seed, Metered: f.Metered, Pause: f.Pause}), root
	})
}
