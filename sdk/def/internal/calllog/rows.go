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

// Rows is what the fake of a registry gives its tenants.Table in place of tenants and
// composition, with the methods that a Table calls where no generation is committed, and none
// is. A row is enabled for a tenant unless Disable or a provider of tenants on the root of the
// fake says otherwise. So a test needs neither provider. Its zero value is ready.
type Rows struct {
	tenants.Tenants
	composition.Reader

	mu  sync.Mutex
	off map[[2]string]bool // by row and tenant
	now atomic.Pointer[tenants.Tenants]
}

// Disable makes row not enabled for the tenant.
func (r *Rows) Disable(row, tenant string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.off == nil {
		r.off = map[[2]string]bool{}
	}
	r.off[[2]string{row, tenant}] = true
}

// Follow makes the provider of tenants count while the root of c has one.
func (r *Rows) Follow(c *kernel.Context) {
	c.When([]kernel.Dep{kernel.Need(tenants.Key)}, func(w *kernel.Context) error {
		t := tenants.Key.Of(w)
		r.now.Store(&t)
		w.Defer("fake:tenants", func(context.Context) error { r.now.CompareAndSwap(&t, nil); return nil })
		return nil
	})
}

// Enabled is tenants.Tenants.Enabled.
func (r *Rows) Enabled(ctx context.Context, row string) bool {
	h, _ := tenants.FromContext(ctx)
	r.mu.Lock()
	off := r.off[[2]string{row, h.Tenant()}]
	r.mu.Unlock()
	t := r.now.Load()
	return !off && (t == nil || (*t).Enabled(ctx, row))
}

// Committed is composition.Reader.Committed.
func (*Rows) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{}, false
}
