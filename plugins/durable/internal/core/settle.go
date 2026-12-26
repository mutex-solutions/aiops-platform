// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// operation follows reload/operation. Only a successful commit or restoration detaches (ADR-064
// decision 28); a failed verdict alone is no restoration. The scopes that a restored
// candidate brought are detached, though their rows may still be composed, disabled. What it
// brought is known in whichever term or activation the verdict falls, and with none for the
// next one. An operation that begins or ends ends the try of the loop, or the first pass of a
// term, and in between the loop leaves alone the rows that were slow before it, so it waits
// for none of those tries. The rows that no pass has come to the end of, one mounted beside a
// pass among them, get bootWait together when it begins: the verdict may come before a try.
func (a *activation) operation(ctx context.Context, op reload.Result) {
	a.op.mu.Lock()
	a.op.operating = op.Status == reload.Running
	a.op.open = a.op.operating || op.Status == reload.RollbackFailed || op.Status == reload.Abandoned
	a.op.mu.Unlock()
	begins := op.Status == reload.Running && op.Stage == reload.StageApply
	if !begins && !op.Status.Done() {
		return
	}
	resume := sync.OnceFunc(a.interrupt())
	defer resume()
	if begins {
		declared := map[string]launch.ModuleInfo{}
		for id, ref := range a.schemas.Mounted() {
			declared[id] = a.declares(ref)
		}
		a.op.mu.Lock()
		a.op.declared = declared
		a.op.mu.Unlock()
	} else {
		defer func() {
			a.op.mu.Lock()
			again := len(a.op.slow) != 0
			a.op.slow, a.op.declared = nil, nil
			a.op.mu.Unlock()
			if again {
				a.poke(true)
			}
		}()
	}
	if err := a.lock(ctx); err != nil {
		a.log.Error("durable: an operation ended before the leader could follow it", "error", err)
		return
	}
	unlock := sync.OnceFunc(a.unlock)
	defer unlock() // a migrator may panic
	a.op.mu.Lock()
	if op.Status == reload.RolledBack {
		maps.Copy(a.op.undone, a.op.candidate)
	}
	clear(a.op.candidate)
	a.op.mu.Unlock()
	if begins {
		a.slowBy = time.Time{}
		_, _ = a.led(ctx, func(ctx context.Context) error {
			by := time.Now().Add(a.wait)
			ctx, cancel := context.WithDeadlineCause(ctx, by, errLater)
			defer cancel()
			return a.expand(ctx, by, true)
		})
		slow := map[string]bool{}
		for id, f := range a.faults {
			if f.Took != 0 || f.Cut { // the others left no time for it
				slow[id] = true
			}
		}
		a.op.mu.Lock()
		a.op.slow = slow
		a.op.mu.Unlock()
		resume()
	}
	unlock()
	if op.Status == reload.RolledBack || op.Status == reload.Passed {
		a.heard(ctx, a.settle)
	}
}

// inFlight says whether an operation is about to be judged.
func (f *flight) inFlight() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.operating
}

// slows adds a row to the slow ones of an operation that has begun: one that it did not
// bring, by a leader that did not know it.
func (f *flight) slows(row string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slow != nil && !f.slow[row] {
		f.slow = maps.Clone(f.slow)
		f.slow[row] = true
	}
}

// settle has the registry follow the committed generation: what a row that is mounted uses
// is active, and what no row of the composition uses is detached, as plugin remove asks.
// What only a disabled row, a row of another role or a row of a candidate uses stays as it is,
// since disable keeps and the candidate is not judged yet (ADR-064 decisions 9 and 28; ADR-042
// decision 3). It runs at the start of a term, with
// each try of the loop and after each operation, and can be repeated. From the start of an
// operation until one is committed or restored it leaves all as it is: what an operation
// brought is active, and the committed generation does not hold it.
func (a *activation) settle(ctx context.Context) error {
	a.op.mu.Lock()
	open, undone := a.op.open, maps.Clone(a.op.undone)
	a.op.mu.Unlock()
	if open {
		a.unsettled = true
		return nil
	}
	g, ok := a.comp.Committed(composition.ScopeProcess)
	if !ok {
		a.unsettled = false // no loader holds a tree: nothing to follow
		return nil
	}
	mounted, composed := map[string]bool{ID: true}, map[string]bool{}
	for _, row := range g.Rows {
		mounted[row.Plugin], mounted[row.Origin] = true, true
	}
	for _, row := range slices.Concat(g.Unmounted, a.comp.Mounted(composition.ScopeProcess)) {
		composed[row.Plugin], composed[row.Origin] = true, true
		if row.Scoped && !row.Denied { // tenant-trees mounts it, once per tenant
			mounted[row.Plugin], mounted[row.Origin] = true, true
		}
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
		if !mounted[scope] && (undone[scope] || !composed[scope] && !a.unread(g, scope)) {
			keep(scope, a.detach(ctx, scope))
		}
	}
	if a.unsettled = len(errs) != 0; !a.unsettled {
		a.op.mu.Lock()
		clear(a.op.undone)
		a.op.mu.Unlock()
	}
	return errors.Join(errs...)
}

// unread says whether a row that nobody can read may have scope: one of an installed artifact that
// did not compose, which is of its own plugin or of an instantiable one of the distribution (ADR-047
// decision 11). An instantiable plugin has neither a schema nor, by the bindings, roles, so a plugin that has them and
// no row loses its rights whatever did not compose.
func (a *activation) unread(g composition.Generation, scope string) bool {
	_, roles := a.memory.Schema(scope)
	return slices.Contains(g.Uncomposed, scope) || len(g.Uncomposed) != 0 && !roles && strings.HasPrefix(scope, "aiops/")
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
		if err := a.memory.MoveOwned(scope, StateDetached); err != nil {
			return err
		}
	}
	a.forget(scope)
	return a.memory.Detach(scope)
}

// forget has the next expansion of a scope make everything again.
func (a *activation) forget(scope string) {
	clear(a.made)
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
