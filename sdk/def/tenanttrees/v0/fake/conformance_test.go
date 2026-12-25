// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, rows []conformance.Row) *conformance.Site {
		root := kerneltest.New(t)
		comp, cp := compositionfake.New()
		dir, tp := tenantsfake.NewWithComposition()
		dir.Put(tenants.Record{ID: conformance.Suspended, Status: "suspended"}, tenants.Limits{})
		plugins := map[string]kernel.Plugin{}
		var composed, mounted []composition.Row
		for _, r := range rows {
			plugins[r.ID] = r.Plugin
			composed = append(composed, composition.Row{ID: r.ID, Plugin: r.Plugin.ID, Scoped: true, Hooks: []string{}, Registers: r.Registers})
			for _, tenant := range []string{"default", conformance.Acme, conformance.Globex} {
				if slices.Contains(r.Off, tenant) {
					dir.Disable(r.ID, tenant)
				} else {
					mounted = append(mounted, composition.Row{ID: "@" + tenant + "/" + r.ID, Plugin: r.Plugin.ID, State: kernel.Active})
				}
			}
		}
		comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: composed})
		comp.Mount(composition.ScopeProcess, mounted)
		_, p := fake.NewWithRows(plugins)
		kerneltest.Mount(root, cp, tp)
		f := root.Plugin(p, nil)
		deftest.Active(t, f)
		return &conformance.Site{Root: root, Provider: f}
	})
}
