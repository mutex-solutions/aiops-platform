// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (*kernel.Fiber, conformance.Site, *kernel.Root) {
		root := kerneltest.New(t)
		f, p := fake.New()
		return root.Plugin(p, nil), conformance.Site{Fail: f.Fail, Pass: f.Pass, Sign: f.Sign, Advance: f.Advance, Now: f.Now, Known: fake.Known, Quiet: fake.Quiet, Foreign: fake.Foreign}, root
	})
}
