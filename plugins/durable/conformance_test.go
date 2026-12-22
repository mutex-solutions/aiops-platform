// SPDX-License-Identifier: Apache-2.0

package durable_test

import (
	"errors"
	"fmt"
	"testing"

	durable "github.com/mutex-solutions/aiops-platform/plugins/durable"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	loaderfake "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	sqlfake "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) { conformance.Run(t, MountDurable) }

// MountDurable mounts the durable leader with its fakes for the plugin's suite (plugin
// check step 5). The ledger stands for the registry, which the in-memory SQL fake does not
// keep, so the next leader gets it as well.
func MountDurable(t *testing.T) *conformance.Site {
	_, sqlP := sqlfake.New()
	lf, launchP := launchfake.New()
	comp, compP := compositionfake.New()
	_, tenantsP := tenantsfake.New()
	op, reloadP := reloadfake.New()
	tree, loaderP := loaderfake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, sqlP, launchP, compP, tenantsP, reloadP, loaderP)

	entries, infos := map[string]kernel.Entry{}, map[kernel.Entry]launch.ModuleInfo{}
	mounted := map[string]launch.MountedModule{}
	lf.MountedFn = func() map[string]launch.MountedModule { return mounted }
	lf.TableFn = func(e kernel.Entry, origin string) (launch.ModuleInfo, bool) {
		info, ok := infos[e]
		if !ok {
			return launch.ModuleInfo{ID: "conformance/registrant", Provides: []string{"kv", "blob"}}, true
		}
		if info.Scope = info.ID; origin != "" {
			info.Scope = origin
		}
		return info, true
	}
	mount := func(rows []conformance.Row) (g composition.Generation, err error) {
		g.Scope = composition.ScopeProcess
		clear(mounted)
		for _, r := range rows {
			row := composition.Row{ID: r.ID, Plugin: r.Plugin, Origin: r.Origin, State: kernel.Pending}
			if r.Unmounted {
				g.Unmounted = append(g.Unmounted, row)
				continue
			}
			if _, ok := entries[r.Plugin]; !ok {
				probe := kernel.Define(kernel.Plugin{ID: r.Plugin, Apply: func(c *kernel.Context, _ any) error { entries[r.Plugin], _ = kernel.EntryOf(c); return nil }})
				if err := kerneltest.New(t).Plugin(probe, nil).Await(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			info := launch.ModuleInfo{ID: r.Plugin}
			for _, k := range r.Kinds {
				info.Durable.Entries = append(info.Durable.Entries, map[string]any{"kind": string(k)})
			}
			infos[entries[r.Plugin]] = info
			mounted[r.ID] = launch.MountedModule{Entry: entries[r.Plugin], Origin: r.Origin}
			g.Rows = append(g.Rows, row)
		}
		err = op.Progress(t.Context(), reload.Result{Status: reload.Running, Stage: reload.StageApply})
		comp.Mount(composition.ScopeProcess, g.Rows)
		// The loader tells of a row that it adopts; one event stands for all.
		return g, errors.Join(err, tree.Create(t.Context(), loader.EntrySpec{ID: fmt.Sprintf("op-%d", len(tree.Entries())), Plugin: "test/row", Enabled: true}))
	}
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})

	mem := durable.NewMemory()
	lead := func() *kernel.Fiber {
		fib := root.Plugin(durable.NewWithMemory(mem), nil)
		if err := fib.Await(t.Context()); err != nil {
			t.Fatalf("durable provider: %v", err)
		}
		if state, err := fib.State(t.Context()); err != nil || state != kernel.Active {
			t.Fatalf("durable provider state = %s, %v; want ACTIVE", state, err)
		}
		return fib
	}
	return &conformance.Site{Root: root, Provider: lead(), Successor: lead,
		Candidate: func(rows ...conformance.Row) error { _, err := mount(rows); return err },
		Compose: func(rows ...conformance.Row) error {
			g, err := mount(rows)
			comp.Commit(g)
			return errors.Join(err, op.Progress(t.Context(), reload.Result{Status: reload.Passed}))
		}}
}
