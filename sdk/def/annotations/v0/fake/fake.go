// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the annotations definition, a recording writer
// (07-c4-plugin-sdk.md section 8.1). It imports the standard library, sdk/kernel and definitions only.
package fake

import (
	"context"
	"fmt"
	"slices"
	"sync"

	annotations "github.com/mutex-solutions/aiops-platform/sdk/def/annotations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Fake keeps what is written, over every activation.
type Fake struct {
	calllog.Log

	mu   sync.Mutex
	kept map[string][]annotations.Annotation // by tenant, in the order of their first writes
	fail error
}

// New returns the fake and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{kept: map[string][]annotations.Annotation{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/annotations-fake", Provides: []kernel.AnyKey{annotations.Key},
		Apply: func(c *kernel.Context, _ any) error { return annotations.Key.Provide(c, view{f, c}) }})
}

// Written returns the annotations of the tenant, as they were given.
func (f *Fake) Written(tenant string) []annotations.Annotation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.kept[tenant])
}

// Fail has each Write return err, and nil has them work again.
func (f *Fake) Fail(err error) { f.mu.Lock(); defer f.mu.Unlock(); f.fail = err }

// Inventory is empty: the definition registers nothing.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f *Fake
	c *kernel.Context
}

func (v view) Write(ctx context.Context, a annotations.Annotation) (string, error) {
	v.f.AddTenant(ctx, "Write", []byte(a.Key), []byte(a.Text))
	leave, ok := v.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return "", tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := a.Check(); err != nil {
		return "", err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if v.f.fail != nil {
		return "", v.f.fail
	}
	a.Tags, a.Entities = slices.Clone(a.Tags), slices.Clone(a.Entities)
	all := v.f.kept[h.Tenant()]
	i := slices.IndexFunc(all, func(b annotations.Annotation) bool { return b.Key == a.Key })
	if i < 0 {
		i, all = len(all), append(all, a)
	}
	all[i] = a
	v.f.kept[h.Tenant()] = all
	return fmt.Sprint(i + 1), nil
}
