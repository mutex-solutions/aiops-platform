// SPDX-License-Identifier: Apache-2.0

// Package fake is the test fake of the tenants definition's group-1 surface: it
// provides tenantMint and mints handles with As, through the internal constructor
// closed to packages outside sdk/def/tenants/v0 (ADR-064 decision 7). It imports the
// standard library, sdk/kernel and its definition only.
package fake

import (
	"context"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/internal"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake is the fake provider of tenantMint.
type Fake struct{}

// Plugin provides tenantMint; it is the plugin value the generated cycle test mounts.
var Plugin = kernel.Define(kernel.Plugin{
	ID:       "aiops/tenants-fake",
	Provides: []kernel.AnyKey{tenants.Key},
	Apply:    func(c *kernel.Context, _ any) error { return tenants.ProvideMint(c) },
})

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) { return &Fake{}, Plugin }

// Inventory returns nothing: the fake registers nothing.
func (*Fake) Inventory() []string { return nil }

// As returns ctx carrying the handle of id. It is the only way a test mints a handle.
func As(ctx context.Context, id string) context.Context {
	return tenants.With(ctx, internal.New(id))
}
