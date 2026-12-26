// SPDX-License-Identifier: Apache-2.0

package readiness_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/readiness"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// In a composition with a provider of platformSql the latch waits for what reload/committer
// says, before the first event too, and stays down while it gives a reason. A composition
// with no such provider, or with no reload row, needs no committer (ADR-065 decision 9).
func TestLatchFollowsTheCommitter(t *testing.T) {
	composed := func(ids ...string) launch.Composition {
		var c launch.Composition
		for _, id := range ids {
			c.Rows = append(c.Rows, launch.Row{ID: id, Plugin: "aiops/" + id, Enabled: true})
		}
		return c
	}
	start := func(t *testing.T, ids ...string) *world {
		w := newWorld(t)
		w.launch.Modules = append(w.launch.Modules, launch.CatalogEntry{ID: "aiops/platform", Provides: []string{"platformSql"}},
			launch.CatalogEntry{ID: "aiops/reload", Provides: []string{"reload"}})
		w.launch.Current = composed(ids...)
		w.rows(kernel.Active, kernel.Active)
		if err := w.root.Plugin(readiness.New(), nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.settle()
		return w
	}
	w := start(t, "platform", "reload")
	w.wantReady(false)
	for _, s := range []struct {
		is   reload.CommitterState
		want bool
	}{
		{reload.CommitterState{Reason: "composer"}, false},
		{reload.CommitterState{Held: true}, true},
		{reload.CommitterState{Held: true, Reason: "the chain misses a verdict"}, false},
		{reload.CommitterState{Held: true}, true},
		{reload.CommitterState{Reason: "its session ended"}, false},
	} {
		if err := w.reload.Tell(t.Context(), s.is); err != nil {
			t.Fatal(err)
		}
		w.wantReady(s.want)
	}
	for _, ids := range [][]string{{"reload"}, {"platform"}} {
		w := start(t, ids...)
		w.wantReady(true)
		if err := w.reload.Tell(t.Context(), reload.CommitterState{Reason: "composer"}); err != nil {
			t.Fatal(err)
		}
		w.wantReady(true)
	}
}
