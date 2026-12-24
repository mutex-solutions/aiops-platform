// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the suite that the tenant-handle row passes.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Site {
		_, p := fake.New()
		root := kerneltest.New(t)
		f := root.Plugin(p, nil)
		deftest.Active(t, f)
		return conformance.Site{Root: root, Provider: f}
	})
}

// The fake passes the part of the suite that a directory passes.
func TestDirectoryConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) conformance.Site {
		f, p := fake.NewWithComposition()
		f.Put(tenants.Record{ID: "initech", Status: "suspended"}, tenants.Limits{Version: 1})
		reader, comp := compositionfake.New()
		root := kerneltest.New(t)
		kerneltest.Mount(root, comp)
		provider := root.Plugin(p, nil)
		deftest.Active(t, provider)
		return conformance.Site{Root: root, Provider: provider, Composition: reader, Disable: f.Disable, Break: f.Break}
	})
}
