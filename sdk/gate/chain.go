// SPDX-License-Identifier: Apache-2.0

package gate

import (
	"context"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Chain is a waterfall that its owner runs for a tenant, once for each audience of
// tenants.Tenants.Audience. It has no verdict, and the rule that a Gate holds on the side of the
// listener (ADR-065 decision 7): the audience of the rows of artifacts has the copy of such a row in
// the tree of every tenant, so a listener of another tenant's tree, one of a row that is off for the
// tenant and one that the round has had are passed over before the code of the plugin runs. The owner
// gives each round of its dispatches a context of For.
type Chain[A, R any] struct{ *kernel.Waterfall[A, R] }

// On registers fn as the On of the waterfall does.
func (w Chain[A, R]) On(c *kernel.Context, stage string, fn kernel.WaterfallListener[A, R]) {
	if c == nil || fn == nil {
		w.Waterfall.On(c, stage, fn) // which refuses both
		return
	}
	seat := new(int) // one listener, however many audiences reach it
	w.Waterfall.On(c, stage, func(ctx context.Context, a A, next kernel.Next[R]) (R, error) {
		if r, ok := ctx.Value(roundKey{}).(*round); ok {
			if _, had := r.had.LoadOrStore(seat, true); had {
				return next()
			}
		}
		if !Concerns(ctx, c) {
			return next()
		}
		return fn(ctx, a, next)
	})
}

type roundKey struct{}

// round is what a dispatch over several audiences knows.
type round struct {
	rows Tenants
	had  sync.Map // the seats that a dispatch of it reached
}

// For returns the context of one round of dispatches over the audiences of the tenant of ctx. rows
// says which rows are off for the tenant, nil for none.
func For(ctx context.Context, rows Tenants) context.Context {
	return context.WithValue(ctx, roundKey{}, &round{rows: rows})
}

// Concerns reports whether the listener of c has a say in a dispatch for the tenant of ctx: it is of
// process scope or of the tree of that tenant, and its row is not off for it, as far as a context of
// For says. A hook that gathers its listeners by itself asks it for each.
func Concerns(ctx context.Context, c *kernel.Context) bool {
	h, _ := tenants.FromContext(ctx)
	if of, ok := tenants.Scope.From(c); ok && of.Tenant() != h.Tenant() {
		return false
	}
	row, _ := composition.RowOf(c)
	r, ok := ctx.Value(roundKey{}).(*round)
	return !ok || r.rows == nil || row == "" || r.rows.Enabled(ctx, row)
}
