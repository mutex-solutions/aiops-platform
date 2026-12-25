// SPDX-License-Identifier: Apache-2.0

package tenantstest

import (
	"testing"

	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// TestConformance runs the part of the suite of tenants for its directory.
func TestConformance(t *testing.T) { conformance.Run(t, MountTenants) }

// MountTenants is the mount that step 5 of plugin check looks up by its name.
func MountTenants(t *testing.T) conformance.Site {
	root := kerneltest.New(t)
	comp, p := compositionfake.New()
	kerneltest.Mount(root, p)
	var s *store
	f := root.Plugin(provider(func(opened *store) { s = opened }), map[string]any{"tenants": []any{"acme", "globex"}, "suspended": []any{"initech"}})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	with := func(fn func()) { s.mu.Lock(); defer s.mu.Unlock(); fn() }
	return conformance.Site{Root: root, Provider: f, Composition: comp, Break: func() { with(func() { s.broken = true }) },
		Disable: func(row, tenant string) { with(func() { s.off[tenant+" "+row] = true }) }}
}
