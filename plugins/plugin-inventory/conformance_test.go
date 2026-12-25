// SPDX-License-Identifier: Apache-2.0

package inventory_test

import (
	"cmp"
	"context"
	"errors"
	"testing"

	inventory "github.com/mutex-solutions/aiops-platform/plugins/plugin-inventory"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	healthconformance "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0/conformance"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	inventoryconformance "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The two suites run on the row itself, as their fakes do.
func TestInventoryConformance(t *testing.T) { inventoryconformance.Run(t, MountPlugininventory) }

func TestHealthConformance(t *testing.T) { healthconformance.Run(t, MountHealth) }

// MountHealth is the mount that step 5 of plugin check looks up by its name.
func MountHealth(t *testing.T) *healthconformance.Env {
	s := newSite(t)
	return &healthconformance.Env{Root: s.root, Provide: s.provide}
}

// MountPlugininventory is the mount that step 5 of plugin check looks up by its name.
func MountPlugininventory(t *testing.T, rows []plugininventory.Row) (*kernel.Root, *kernel.Fiber) {
	s := newSite(t)
	s.launch.Signers = map[string]string{}
	for _, r := range rows {
		s.launch.Signers[cmp.Or(r.Origin, r.Plugin)] = r.Signer
		p := kernel.Plugin{ID: r.Plugin}
		for _, k := range r.WaitsFor {
			p.Inject = append(p.Inject, kernel.Need(kernel.NewKey[int](k, 0)))
		}
		if r.Health != "" {
			p.Inject = append(p.Inject, kernel.Want(health.Key))
		}
		p.Apply = func(c *kernel.Context, _ any) error {
			if r.State == kernel.Failed {
				return errors.New(r.Reason)
			}
			for _, e := range r.Effects {
				c.Defer(e, func(context.Context) error { return nil })
			}
			if r.Health != "" {
				h := health.For(c)
				ok := func(context.Context) (health.Status, string) { return health.OK, "" }
				h.Probe("first", ok) // the most severe answer is neither the first by name nor the last
				h.Probe("most", func(context.Context) (health.Status, string) { return r.Health, "" })
				h.Probe("second", ok)
			}
			return nil
		}
		s.add(launch.Row{ID: r.ID, Plugin: r.Plugin}, r.Origin, p)
		if r.Runtime != "" {
			e := launch.CatalogEntry{ID: r.Plugin, Version: r.Version, Needs: r.WaitsFor}
			if r.Runtime == plugininventory.RuntimeRemote {
				s.launch.Installed = append(s.launch.Installed, e)
			} else {
				s.launch.Modules = append(s.launch.Modules, e)
			}
		}
	}
	f := s.provide(t)
	s.settle(t)
	return s.root, f
}

// site is a root with the fakes of what the row needs, and the rows that they tell of.
type site struct {
	root   *kernel.Root
	launch *launchfake.Launcher
	rows   *compositionfake.Reader
	fibers []mounted
}

type mounted struct {
	row composition.Row
	f   *kernel.Fiber
}

func newSite(t *testing.T, opts ...kerneltest.Option) *site {
	s := &site{root: kerneltest.New(t, opts...)}
	var lp, cp kernel.Plugin
	s.launch, lp = launchfake.New()
	s.rows, cp = compositionfake.New()
	kerneltest.Mount(s.root, lp, cp)
	return s
}

func (s *site) provide(t *testing.T) *kernel.Fiber {
	t.Helper()
	f := s.root.Plugin(inventory.Plugin, nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}

// add mounts p as the row of spec, as the loader does, and puts spec in the committed
// composition. A nil Apply mounts nothing: the row has no fiber.
func (s *site) add(spec launch.Row, origin string, p kernel.Plugin) *kernel.Fiber {
	m := mounted{row: composition.Row{ID: spec.ID, Plugin: spec.Plugin, Parent: spec.Parent, Origin: origin}}
	if p.Apply != nil {
		at := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: spec.ID})
		m.f = at.Plugin(kernel.Define(p), nil)
	}
	s.fibers = append(s.fibers, m)
	s.launch.Current.Rows = append(s.launch.Current.Rows, spec)
	return m.f
}

// settle waits for the tree and tells the fake of composition the states of the rows.
func (s *site) settle(t *testing.T) {
	t.Helper()
	_ = s.root.Settle(t.Context()) // a FAILED row is no error of the site
	if err := s.root.AwaitObservers(t.Context()); err != nil {
		t.Fatal(err)
	}
	var rows []composition.Row
	for _, m := range s.fibers {
		r := m.row
		r.State = kernel.Pending
		if m.f != nil {
			r.Fiber = m.f.ID()
			r.State, _ = m.f.State(t.Context())
			r.Registrations, _ = m.f.Effects(t.Context())
		}
		rows = append(rows, r)
	}
	s.rows.Mount(composition.ScopeProcess, rows)
}
