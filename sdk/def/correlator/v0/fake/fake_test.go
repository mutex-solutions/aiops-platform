// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (*kernel.Fiber, *kernel.Root) {
		root := kerneltest.New(t)
		_, p := fake.New()
		return root.Plugin(p, nil), root
	})
}
