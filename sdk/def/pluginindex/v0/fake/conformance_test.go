// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) { conformance.Run(t, mount) }

func mount(t *testing.T, xs []conformance.Listed) (*kernel.Root, *kernel.Fiber) {
	f, p := fake.New()
	for _, x := range xs {
		f.List(x.Name, x.IDs, x.Has...)
	}
	root := kerneltest.New(t)
	fiber := root.Plugin(p, nil)
	deftest.Active(t, fiber)
	return root, fiber
}
