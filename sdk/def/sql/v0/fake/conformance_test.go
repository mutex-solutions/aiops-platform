// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The in-memory mode runs the cases that need no database. TestConformanceOnDSN of
// sdk/testkit/sqlfake runs the whole suite on the fake over PostgreSQL.
func TestConformance(t *testing.T) {
	conformance.RunInMemory(t, func(t *testing.T) (*kernel.Root, *kernel.Fiber) {
		_, p := fake.NewWith(conformance.Version)
		root := kerneltest.New(t)
		fib := root.Plugin(p, nil)
		if err := fib.Await(t.Context()); err != nil {
			t.Fatalf("provider: %v", err)
		}
		return root, fib
	})
}
