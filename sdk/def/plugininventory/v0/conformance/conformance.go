// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the plugininventory definition: every mounted row is
// listed with its state, one that waits names its key and one that failed says why, and what
// is returned is a copy (03-c3-kernel.md:70; 07-c4-plugin-sdk.md section 8.2). Each case
// mounts a provider of its own.
package conformance

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts on a root of its own a provider that has rows to show, parents before
// children, and returns the root and the fiber of the provider once each row is in its State:
//   - an ACTIVE row activated once, holds the effects of Effects among its own, and has a
//     probe that answers Health where that is set;
//   - a PENDING row needs the keys of WaitsFor, which no row provides;
//   - a FAILED row returned Reason from its Apply.
//
// A row whose Runtime is remote runs a plugin that the module table does not hold.
type Mount func(t *testing.T, rows []plugininventory.Row) (*kernel.Root, *kernel.Fiber)

// Rows are the rows of every case.
func Rows() []plugininventory.Row {
	return []plugininventory.Row{
		{ID: "works", Plugin: "aiops/works", Version: "1.2.3", Runtime: plugininventory.RuntimeInproc,
			Scope: composition.ScopeProcess, State: kernel.Active, Activations: 1, Health: health.Degraded, Effects: []string{"conformance"}},
		{ID: "pack", Plugin: "core:group", Origin: "acme/pack", Signer: "sha256:pack", Scope: composition.ScopeProcess, State: kernel.Active, Activations: 1},
		{ID: "pack:waits", Plugin: "acme/waits", Version: "0.2.0", Runtime: plugininventory.RuntimeInproc, Origin: "acme/pack", Signer: "sha256:pack",
			Scope: composition.ScopeProcess, State: kernel.Pending, WaitsFor: []string{"absentOne", "absentTwo"}},
		{ID: "own", Plugin: "acme/own", Version: "1.1.0", Runtime: plugininventory.RuntimeRemote, Signer: "sha256:own",
			Scope: composition.ScopeProcess, State: kernel.Active, Activations: 1}, // a row of the operator's own, whose plugin is an installed artifact
		{ID: "far", Plugin: "acme/far", Version: "3.0.0", Runtime: plugininventory.RuntimeRemote, Origin: "acme/far", Signer: "unsigned",
			Scope: composition.ScopeProcess, State: kernel.Active, Activations: 1},
		{ID: "broken", Plugin: "aiops/broken", Version: "1.0.0", Runtime: plugininventory.RuntimeInproc,
			Scope: composition.ScopeProcess, State: kernel.Failed, Reason: "broken on purpose"},
	}
}

// Run runs the suite on the provider that mount gives.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "plugininventory", "obligations", "guard")
	use := func(t *testing.T) *user {
		u := &user{}
		u.root, u.provider = mount(t, Rows())
		_, u.c, u.inv = deftest.Consume(t, u.root, plugininventory.Key)
		return u
	}
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "plugininventory.O1 every mounted row is listed, in order", func(t *testing.T) {
			rows := use(t).list(t)
			var ids []string
			fibers := map[uint64]string{}
			for _, r := range rows {
				ids = append(ids, r.ID)
				if other := fibers[r.Fiber]; r.Fiber == 0 && r.State != kernel.Pending || other != "" {
					t.Errorf("row %s has the fiber %d, which row %q has too", r.ID, r.Fiber, other)
				}
				if r.Fiber != 0 {
					fibers[r.Fiber] = r.ID
				}
			}
			var want []string
			for _, r := range Rows() {
				want = append(want, r.ID)
			}
			if !slices.Equal(ids, want) {
				t.Errorf("List has the rows %q; want %q", ids, want)
			}
		})
		rec.Run(t, "plugininventory.O2 a pending row names its keys", func(t *testing.T) { use(t).same(t, kernel.Pending) })
		rec.Run(t, "plugininventory.O3 a failed row says why", func(t *testing.T) { use(t).same(t, kernel.Failed) })
		rec.Run(t, "plugininventory.O4 an active row has its version, runtime, signer, health and effects", func(t *testing.T) {
			use(t).same(t, kernel.Active)
		})
		rec.Run(t, "plugininventory.O5 inspect returns the listed row, or not found", func(t *testing.T) {
			u := use(t)
			for _, r := range u.list(t) {
				if got, err := u.inv.Inspect(t.Context(), r.ID); err != nil || !reflect.DeepEqual(got, r) {
					t.Errorf("Inspect(%q) = %+v, %v; want %+v", r.ID, got, err, r)
				}
			}
			if got, err := u.inv.Inspect(t.Context(), "nobody"); !errors.Is(err, plugininventory.ErrNotFound) || !reflect.DeepEqual(got, plugininventory.Row{}) {
				t.Errorf("Inspect of no row = %+v, %v; want ErrNotFound", got, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if got, err := u.inv.List(ctx); !errors.Is(err, context.Canceled) || got != nil {
				t.Errorf("List under an ended context = %+v, %v; want its error", got, err)
			}
		})
		rec.Run(t, "plugininventory.O6 what it returns is a copy the caller may keep", func(t *testing.T) {
			u := use(t)
			before := u.list(t)
			for _, r := range u.list(t) {
				for _, list := range [][]string{r.WaitsFor, r.Effects} {
					for i := range list {
						list[i] = "changed"
					}
				}
			}
			if after := u.list(t); !reflect.DeepEqual(after, before) {
				t.Errorf("after the caller changed what it got List = %+v; want %+v", after, before)
			}
		})
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "plugininventory.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) {
			u := use(t)
			deftest.Dispose(t, u.root, u.provider)
			if err := deftest.ReadError(func() { plugininventory.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("the key = %v, want ErrInactive", err)
			}
			if got, err := u.inv.List(t.Context()); !errors.Is(err, kernel.ErrInactive) || got != nil {
				t.Errorf("List = %v, %v; want ErrInactive", got, err)
			}
			if _, err := u.inv.Inspect(t.Context(), "works"); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Inspect = %v; want ErrInactive", err)
			}
		})
		rec.Run(t, "plugininventory.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[plugininventory.Inventory](use(t).inv); len(doors) > 0 {
				t.Errorf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

type user struct {
	root     *kernel.Root
	provider *kernel.Fiber
	c        *kernel.Context
	inv      plugininventory.Inventory
}

func (u *user) list(t *testing.T) []plugininventory.Row {
	t.Helper()
	rows, err := u.inv.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// same holds the listed rows that are to be in state to what Rows says of them. The fiber is
// the provider's to say, the reason may hold more than the error of the row, and the effects
// more than the one that the row was asked to hold.
func (u *user) same(t *testing.T, state kernel.State) {
	t.Helper()
	got := map[string]plugininventory.Row{}
	for _, r := range u.list(t) {
		got[r.ID] = r
	}
	for _, want := range Rows() {
		if want.State != state {
			continue
		}
		g := got[want.ID]
		if !strings.Contains(g.Reason, want.Reason) || want.Reason == "" && g.Reason != "" {
			t.Errorf("row %s has the reason %q; want %q", want.ID, g.Reason, want.Reason)
		}
		for _, e := range want.Effects {
			if !slices.Contains(g.Effects, e) {
				t.Errorf("row %s has the effects %q; want %q among them", want.ID, g.Effects, e)
			}
		}
		want.Fiber, want.Reason, want.Effects = g.Fiber, g.Reason, g.Effects
		if !reflect.DeepEqual(g, want) {
			t.Errorf("row = %+v; want %+v", g, want)
		}
	}
}
