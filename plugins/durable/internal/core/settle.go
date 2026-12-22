// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// operation follows reload/operation. Only a successful commit or restoration detaches (ADR-064
// decision 28); a failed verdict alone is no restoration. The scopes that a restored
// candidate brought are detached, though their rows may still be composed, disabled. What it
// brought is known in whichever term the verdict falls, and with none for the next one. An
// operation that begins ends the try of the loop, and until it has ended the loop leaves
// alone the rows that were slow before it, so it waits for none of those tries.
func (a *activation) operation(ctx context.Context, op reload.Result) {
	a.mu.Lock()
	a.operating = op.Status == reload.Running
	a.mu.Unlock()
	begins := op.Status == reload.Running && op.Stage == reload.StageApply
	if !begins && !op.Status.Done() {
		return
	}
	a.mu.Lock()
	if a.yield = begins; begins && a.trying != nil {
		a.trying(errYield)
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		again := a.yield || !begins && len(a.slow) != 0
		if a.yield = false; !begins {
			a.slow = nil
		}
		a.mu.Unlock()
		if again {
			a.poke(!begins)
		}
	}()
	if err := a.lock(ctx); err != nil {
		a.log.Error("durable: an operation ended before the leader could follow it", "error", err)
		return
	}
	if op.Status == reload.RolledBack {
		maps.Copy(a.undone, a.candidate)
	}
	a.candidate = map[string]bool{}
	if begins {
		slow := map[string]bool{}
		for id, f := range a.faults {
			if f.Took != 0 {
				slow[id] = true
			}
		}
		a.slowBy = time.Time{}
		a.mu.Lock()
		a.slow = slow
		a.mu.Unlock()
	}
	a.unlock()
	if op.Status == reload.RolledBack || op.Status == reload.Passed {
		a.heard(ctx, a.settle)
	}
}

// settle has the registry follow the committed generation: what a row that is mounted uses
// is active, and what no row of the composition uses is detached, as plugin remove asks.
// What only a disabled row or a row of another role uses stays as it is, since disable
// keeps (ADR-064 decisions 9 and 28; ADR-042 decision 3). It runs at the start of a term and
// after each operation, and can be repeated.
func (a *activation) settle(ctx context.Context) error {
	g, ok := a.comp.Committed(composition.ScopeProcess)
	if !ok {
		a.unsettled = false // no loader holds a tree: nothing to follow
		return nil
	}
	mounted, composed := map[string]bool{ID: true}, map[string]bool{}
	for _, row := range g.Rows {
		mounted[row.Plugin], mounted[row.Origin] = true, true
	}
	for _, row := range g.Unmounted {
		composed[row.Plugin], composed[row.Origin] = true, true
	}
	var errs []error
	keep := func(scope string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", scope, err))
		}
	}
	for _, scope := range a.memory.Scopes(StateDetached) {
		if mounted[scope] {
			keep(scope, a.memory.Attach(scope))
		}
	}
	for _, scope := range a.memory.Scopes(StateActive) {
		if !mounted[scope] && (!composed[scope] || a.undone[scope]) {
			keep(scope, a.detach(ctx, scope))
		}
	}
	if a.unsettled = len(errs) != 0; !a.unsettled {
		clear(a.undone)
	}
	return errors.Join(errs...)
}

// detach records what the registry holds of a scope detached and keeps its data. The logins
// of the site lose the roles of a detached plugin first, and a provider its rights in the
// namespace of its definition, so nothing can act as it until it
// is enabled again or purged (ADR-064 decision 28: "revokes what a generation drops").
func (a *activation) detach(ctx context.Context, scope string) error {
	if s, ok := a.memory.Schema(scope); ok && s.State == StateActive {
		if err := a.revokeRoles(ctx, scope, s.Name); err != nil {
			return err
		}
		if err := a.revokeOwned(ctx, scope); err != nil {
			return err
		}
		if err := a.memory.moveOwned(scope, StateDetached); err != nil {
			return err
		}
	}
	a.forget(scope)
	return a.memory.Detach(scope)
}

// forget has the next expansion of a scope make everything again.
func (a *activation) forget(scope string) {
	delete(a.schemata, scope)
	maps.DeleteFunc(a.expanded, func(u unit, _ bool) bool { return u.plugin == scope || u.scope == scope })
	a.createMu.Lock() // a create that runs now ends first
	defer a.createMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	for kind := range a.needed {
		delete(a.needed[kind], scope)
		delete(a.created[kind], scope)
	}
}
