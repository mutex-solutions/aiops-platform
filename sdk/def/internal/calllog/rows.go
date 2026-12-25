// SPDX-License-Identifier: Apache-2.0

package calllog

import (
	"context"
	"sync"
	"sync/atomic"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Rows is what the fake of a registry gives its tenants.Table in place of tenants and composition: the
// methods that a Table calls where no generation is committed. A row is enabled for a tenant unless
// Disable or a provider of tenants on the root of the fake says otherwise. Its zero value is ready.
type Rows struct {
	tenants.Tenants
	composition.Reader

	off sync.Map // by row and tenant
	dir Followed[tenants.Tenants]
}

// Followed is what the root of a fake has under a key, with no need of the fake for it.
type Followed[T any] struct {
	on  atomic.Pointer[kernel.Fiber]
	now atomic.Pointer[T]
}

// Follow keeps the value of k while the root of c has one.
func (f *Followed[T]) Follow(c *kernel.Context, k kernel.Key[T]) {
	f.on.Store(c.When([]kernel.Dep{kernel.Need(k)}, func(w *kernel.Context) error {
		v := k.Of(w)
		f.now.Store(&v)
		w.Defer("fake:"+k.Name(), func(context.Context) error { f.now.CompareAndSwap(&v, nil); return nil })
		return nil
	}))
}

// Get returns the value, nil where the root has none. It waits for one that was just mounted.
func (f *Followed[T]) Get() *T {
	if on := f.on.Load(); on != nil {
		_ = on.Await(context.Background()) // which the deadlines of the root bound
	}
	return f.now.Load()
}

// Disable makes row not enabled for the tenant.
func (r *Rows) Disable(row, tenant string) { r.off.Store([2]string{row, tenant}, true) }

// Follow makes the provider of tenants count while the root of c has one.
func (r *Rows) Follow(c *kernel.Context) { r.dir.Follow(c, tenants.Key) }

func (r *Rows) disabled(ctx context.Context, row string) bool {
	h, _ := tenants.FromContext(ctx)
	_, off := r.off.Load([2]string{row, h.Tenant()})
	return off
}

// Enabled is tenants.Tenants.Enabled.
func (r *Rows) Enabled(ctx context.Context, row string) bool {
	t := r.dir.Get()
	return !r.disabled(ctx, row) && (t == nil || (*t).Enabled(ctx, row))
}

// Switch is tenants.Tenants.Switch.
func (r *Rows) Switch(ctx context.Context, row string) (bool, error) {
	t, off := r.dir.Get(), r.disabled(ctx, row)
	if t == nil || off {
		return !off, nil
	}
	return (*t).Switch(ctx, row)
}

// Committed is composition.Reader.Committed.
func (*Rows) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{}, false
}
