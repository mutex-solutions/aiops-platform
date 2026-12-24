// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/loader"
	"github.com/mutex-solutions/aiops-platform/plugins/reload"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	reloaddef "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The loader writes the origin scope on the rows of an installed artifact (ADR-064
// decision 3), and a dispatch with kernel.Unscoped reaches no listener with a scope. So
// reload must also name the audience of those rows: a row under an artifact, nested or
// created by the generation itself, hears composition/applied and reload/operation as
// often as a plain row does. The loader, the reload row and the kernel are the real ones.
func TestAnArtifactRowHearsCompositionApplied(t *testing.T) {
	var mu sync.Mutex
	heard := map[string][]string{}
	table := map[string]kernel.Plugin{}
	listener := func(id string) string {
		hear := func(what string) {
			mu.Lock()
			defer mu.Unlock()
			heard[id] = append(heard[id], what)
		}
		table[id] = kernel.Define(kernel.Plugin{ID: id,
			Hooks: []kernel.HookUse{reloaddef.Applied.Use(kernel.DefaultStage), reloaddef.Operation.Use(kernel.DefaultStage)},
			Apply: func(c *kernel.Context, _ any) error {
				reloaddef.Applied.On(c, kernel.DefaultStage, func(context.Context, composition.Applied) (any, error) {
					hear("applied")
					return nil, nil
				})
				reloaddef.Operation.On(c, kernel.DefaultStage, func(_ context.Context, r reloaddef.Result) (any, error) {
					hear("operation " + string(r.Status))
					return nil, nil
				})
				return nil
			}})
		return id
	}
	group := func(id, parent, origin string) launch.Row {
		return launch.Row{ID: id, Plugin: loaderdef.GroupPlugin, Parent: parent, Origin: origin, Enabled: true}
	}
	row := func(id, parent string) launch.Row {
		return launch.Row{ID: id, Plugin: listener("t/" + id), Parent: parent, Enabled: true}
	}
	running := []launch.Row{row("plain", ""),
		group("pack", "", "acme/pack"), row("pack:a", "pack"), group("pack:in", "pack", ""), row("pack:in:b", "pack:in")}
	added := []launch.Row{row("late", ""), group("new", "", "acme/new"), row("new:c", "new")}

	root := kerneltest.New(t)
	l, launcher := launchfake.New()
	l.RoleName = launch.RoleAll
	l.Current = launch.Composition{Digest: launch.Digest{1}, Rows: running}
	next := launch.Composition{Digest: launch.Digest{2}, Rows: slices.Concat(running, added)}
	l.ComposeFn = func(context.Context) (launch.Composition, error) { return next, nil }
	l.PlanFn = func(_ context.Context, from, to launch.Composition) (launch.Plan, error) {
		p := launch.Plan{From: from.Digest, To: to.Digest}
		for _, r := range added {
			p.Entries = append(p.Entries, launch.PlanEntry{ID: r.ID, Action: launch.ActionCreate})
		}
		return p, nil
	}
	specs := make([]loaderdef.EntrySpec, len(running))
	for i, r := range running {
		specs[i] = loaderdef.EntrySpec{ID: r.ID, Plugin: r.Plugin, Parent: r.Parent, Origin: r.Origin, Enabled: true}
	}
	var svc reloaddef.Reload
	user := kernel.Define(kernel.Plugin{ID: "t/submitter", Inject: []kernel.Dep{kernel.Need(reloaddef.Key)},
		Apply: func(c *kernel.Context, _ any) error { svc = reloaddef.Key.Of(c); return nil }})
	for _, m := range []struct {
		p   kernel.Plugin
		cfg any
	}{
		{launcher, nil}, {loader.New(), loader.Config{Rows: specs, Batch: root.Batch, Plugins: table}},
		{reload.New(), map[string]any{"queue": int64(1), "history": int64(1)}}, {user, nil},
	} {
		if err := root.Plugin(m.p, m.cfg).Await(t.Context()); err != nil {
			t.Fatalf("%s: %v", m.p.ID, err)
		}
	}
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	id, err := svc.Submit(t.Context(), reloaddef.Op{Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := svc.Await(t.Context(), id); err != nil || r.Status != reloaddef.Passed {
		t.Fatalf("the generation did not pass: %+v, %v", r, err)
	}
	mu.Lock()
	defer mu.Unlock()
	whole := []string{"operation running", "applied", "operation passed"}
	for plugin, want := range map[string][]string{
		"t/plain": whole, "t/pack:a": whole, "t/pack:in:b": whole, "t/late": whole[1:], "t/new:c": whole[1:],
	} {
		if !slices.Equal(heard[plugin], want) {
			t.Errorf("%s heard %q, want %q", plugin, heard[plugin], want)
		}
	}
}
