// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite that a real provider passes.
func TestConformance(t *testing.T) {
	durable.Run(t, func(t *testing.T) *durable.Site {
		f, p := fake.New()
		root := kerneltest.New(t)
		mount := func() *kernel.Fiber {
			fib := root.Plugin(p, nil)
			deftest.Active(t, fib)
			return fib
		}
		rows := func(in []durable.Row) []fake.Row {
			out := make([]fake.Row, len(in))
			for i, r := range in {
				out[i] = fake.Row(r)
			}
			return out
		}
		return &durable.Site{Root: root, Provider: mount(), Successor: mount,
			Compose:   func(rs ...durable.Row) error { return f.Compose(t.Context(), rows(rs)...) },
			Candidate: func(rs ...durable.Row) error { return f.Candidate(t.Context(), rows(rs)...) }}
	})
}
