// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite that the loader passes. It holds what the test commits:
// the rows of the setup, ACTIVE or unmounted, with the hooks their plugins declare. Each
// mounted row runs its plugin, from a context of Under when it has an origin.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, s conformance.Setup) (*kernel.Root, *kernel.Fiber) {
		f, p := fake.New()
		g := composition.Generation{Scope: composition.ScopeProcess, Uncomposed: s.Uncomposed}
		off := map[string]bool{}
		for _, r := range s.Rows {
			for _, u := range s.Plugins[r.Plugin].Hooks {
				r.Hooks = append(r.Hooks, u.Hook())
			}
			off[r.ID] = off[r.Parent] || slices.Contains(s.Disabled, r.ID) || slices.Contains(s.OtherRole, r.ID)
			if scoped := slices.Contains(s.Scoped, r.ID); off[r.ID] || scoped {
				r.State, r.Scoped = kernel.Pending, scoped && !off[r.ID]
				r.Elsewhere = !off[r.Parent] && slices.Contains(s.OtherRole, r.ID)
				g.Unmounted = append(g.Unmounted, r)
				continue
			}
			r.State = kernel.Active
			g.Rows = append(g.Rows, r)
		}
		f.Commit(g)
		root := kerneltest.New(t)
		fb := root.Plugin(p, nil)
		deftest.Active(t, fb)
		for _, r := range g.Rows {
			c := root.Context()
			if r.Origin != "" {
				var err error
				if c, err = f.Under(r.Origin); err != nil {
					t.Fatal(err)
				}
			}
			if p, ok := s.Plugins[r.Plugin]; ok {
				deftest.Active(t, c.Intercept(composition.Key, composition.RowInfo{ID: r.ID}).Plugin(p, nil))
			}
		}
		return root, fb
	})
}
