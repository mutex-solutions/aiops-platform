// SPDX-License-Identifier: Apache-2.0

package tenants

import (
	"context"
	"fmt"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// RowConfig is the config of a running row, which plugin.Define attaches to the context of
// Apply as an intercept of Key: the definition cannot import sdk/plugin, which reaches it
// through the definitions of durable and sql.
type RowConfig interface {
	// With returns the *C of the row with the fields of overlay, a parsed config tree, in
	// place of the committed ones, decoded and validated as every config. It refuses a field
	// that the config type does not mark tenant-writable. With no overlay it is the *C that
	// Apply received, whose Volatile fields read the values committed last.
	With(overlay map[string]any) (any, error)
}

// ConfigFor returns the function by which a row of process scope reads its config for the
// tenant of a call: the config of the row with the tenant-writable fields that the tenant
// sets (07-c4-plugin-sdk.md section 4.5). C is the config type of the plugin, which injects
// Key, and c the context of its Apply. A wrong C and a context that no plugin.Define made
// panic, which fails the fiber as a read of a key that is not declared does. A caller does
// not change the config, which other calls may share. The function returns ErrNoTenant for a
// ctx with no handle.
//
// ponytail: a config with an overlay is decoded at each call. Keep the decoded one per
// tenant when overlays arrive (S4b) and a hot path reads one.
func ConfigFor[C any](c *kernel.Context) func(context.Context) (*C, error) {
	t := Key.Of(c)
	var row RowConfig
	if chain := kernel.Intercepts[RowConfig](c, Key); len(chain) > 0 {
		row = chain[len(chain)-1]
	}
	if row == nil {
		panic(fmt.Errorf("tenants.ConfigFor[%T]: the context is not that of a plugin.Define plugin", *new(C)))
	}
	if own, err := row.With(nil); err != nil {
		panic(fmt.Errorf("tenants.ConfigFor[%T]: %w", *new(C), err))
	} else if _, ok := own.(*C); !ok {
		panic(fmt.Errorf("tenants.ConfigFor[%T]: the config of the row is a %T", *new(C), own))
	}
	entry, _ := composition.RowOf(c)
	id := RowID(entry)
	return func(ctx context.Context) (*C, error) {
		if h, _ := FromContext(ctx); h.Tenant() == "" {
			return nil, ErrNoTenant
		}
		overlay, err := t.Overlay(ctx, id)
		if err != nil {
			return nil, err
		}
		cfg, err := row.With(overlay)
		if err != nil {
			return nil, err
		}
		return cfg.(*C), nil
	}
}
