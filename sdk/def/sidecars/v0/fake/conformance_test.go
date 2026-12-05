// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite that every provider of sidecars passes. A test moves it by
// calls, and it asks the kernel for the check again through Root.Notify of the key on
// the root of kerneltest, as the factory of the suite does (ADR-047 decision 67, its
// note of 2026-12-05).
func TestConformance(t *testing.T) {
	expectfail.Test(t, "the fake of sidecars is a stand-in that admits no consumer of an instance", func(t *testing.T) {
		conformance.Run(t, mountFake)
	})
}

func mountFake(t *testing.T) (*kernel.Root, *kernel.Fiber, conformance.Lines) {
	f, p := fake.New()
	root := kerneltest.New(t)
	f.Recheck = func() { _ = root.Notify(context.Background(), sidecars.Key) }
	fiber := root.Plugin(p, nil)
	deftest.Active(t, fiber)
	return root, fiber, f
}
