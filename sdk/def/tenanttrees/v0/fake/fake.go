// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the tenanttrees definition. New has a tree of each
// tenant of the fake of tenants and mounts nothing, for the test of a dispatcher, which mounts
// what is in a tree itself; NewWithRows mounts a copy of each of its rows in the tree of each
// active tenant. It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake holds which tenants have a tree.
type Fake struct {
	calllog.Log

	mu    sync.Mutex
	trees map[string]bool
}

// New returns the fake and its plugin, for which default, acme and globex have a tree.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{trees: map[string]bool{"default": true, "acme": true, "globex": true}}
	return f, provider(f, nil)
}

// NewWithRows returns the fake and its plugin, which mounts the rows, by id, in the tree of each
// active tenant that has them enabled, on a root that has the providers of tenants.
func NewWithRows(rows map[string]kernel.Plugin) (*Fake, kernel.Plugin) {
	f := &Fake{trees: map[string]bool{}}
	return f, provider(f, rows, kernel.Need(tenants.Key), kernel.Need(tenants.MintKey), kernel.Need(tenants.RootsKey))
}

func provider(f *Fake, rows map[string]kernel.Plugin, needs ...kernel.Dep) kernel.Plugin {
	return kernel.Define(kernel.Plugin{
		ID:       "aiops/tenant-trees-fake",
		Inject:   needs,
		Provides: []kernel.AnyKey{tenanttrees.Key},
		Apply: func(c *kernel.Context, _ any) error {
			if len(needs) > 0 {
				if err := f.mount(c, rows); err != nil {
					return err
				}
			}
			return tenanttrees.Key.Provide(c, view{f, c})
		},
	})
}

func (f *Fake) mount(c *kernel.Context, rows map[string]kernel.Plugin) error {
	dir, mint, roots := tenants.Key.Of(c), tenants.MintKey.Of(c), tenants.RootsKey.Of(c)
	ids, err := dir.List(c.Std())
	if err != nil {
		return err
	}
	for _, id := range ids {
		h, err := mint.Mint(id)
		if err != nil {
			return err
		}
		at, err := roots.Tree(h)
		if err != nil {
			return err
		}
		for _, row := range slices.Sorted(maps.Keys(rows)) {
			if on, err := dir.Switch(tenants.With(c.Std(), h), row); err != nil {
				return err
			} else if !on {
				continue
			}
			copied := at.Intercept(composition.Key, composition.RowInfo{ID: "@" + id + "/" + row}).Plugin(rows[row], nil)
			c.Defer("copy of "+row, func(ctx context.Context) error {
				if err := copied.Dispose(ctx); !errors.Is(err, kernel.ErrExpired) {
					return err
				}
				return nil
			})
		}
		f.Set(id, true)
	}
	return nil
}

// Set says whether the tenant has a tree.
func (f *Fake) Set(tenant string, mounted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trees[tenant] = mounted
}

// Inventory returns nothing: a caller leaves nothing behind.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f   *Fake
	act *kernel.Context
}

func (v view) Ensure(ctx context.Context) error {
	leave, ok := v.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	v.f.Add(ctx, "Ensure")
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if !v.f.trees[h.Tenant()] {
		return fmt.Errorf("%w: %q", tenanttrees.ErrNoTree, h.Tenant())
	}
	return nil
}
