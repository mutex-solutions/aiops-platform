// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, rows []plugininventory.Row) (*kernel.Root, *kernel.Fiber) {
		f, p := fake.New()
		for i := range rows {
			if rows[i].State != kernel.Pending {
				rows[i].Fiber = uint64(i + 1)
			}
		}
		f.Set(rows...)
		root := kerneltest.New(t)
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		return root, fiber
	})
}
