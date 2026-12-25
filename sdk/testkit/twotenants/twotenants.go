// SPDX-License-Identifier: Apache-2.0

// Package twotenants runs the generated two-tenant test, zz_tenants_test.go, that plugingen
// writes beside every Go plugin whose scope holds process (07-c4-plugin-sdk.md section 8.1;
// ADR-065 decision 16). The generated file hands Run the fake of each definition that the
// Spec injects. A fake with a tenant-facing call embeds the log of sdk/def/internal/calllog,
// and one that holds entry points of a plugin has Drive.
package twotenants

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	durablefake "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// Fake is the fake of one definition: its plugin and its value, the first result of its New.
// Run looks up the methods of Recorder, Driver and Store, and does without those that it lacks.
type Fake struct {
	Plugin kernel.Plugin
	Fake   any
}

// Recorder is a fake with a tenant-facing call.
type Recorder interface {
	// TenantCalls returns every call so far: the tenant of its handle, the method, the tenant
	// of the entry point that it came from, "" for none, and the tenant whose text it carries,
	// when that is another one.
	TenantCalls() []struct{ Tenant, Method, Driven, Holds string }
}

// Driver is a fake that holds entry points of a plugin.
type Driver interface {
	// Drive calls each entry point of the plugin once under ctx, which carries the handle of a
	// tenant. It fails for one that it could not call, and for an answer that holds what
	// another tenant sent.
	Drive(ctx context.Context) error
}

// Store is a fake whose rows outlive the calls.
type Store interface {
	// Stored fails for a row of one tenant that holds what another one sent.
	Stored(ctx context.Context) error
}

// Run mounts p with config on a kerneltest root beside the fakes, waits for each When of p,
// drives every entry point that the fakes hold as the tenant acme, drives them again as
// globex, and disposes p. It adds the fake of durable where fakes has none, since a plugin
// declares its kinds in a When on a key that its Spec does not list. It fails tb when:
//   - a call of p carries no handle, at any time;
//   - an entry point driven as one tenant makes a call under another one, or one that p
//     minted itself, but for the reserved id of the platform, which is no tenant;
//   - a call is under globex before anything was driven as globex, but one that p, which
//     injects tenantMint, makes by itself;
//   - p makes a call less often under globex than under acme: it goes on under acme, or keeps
//     something of acme that it takes for globex's. What a p that injects tenantMint calls with
//     no entry point is left out, since it may come between the two;
//   - an answer, a call or a stored row for one tenant holds what the other one sent;
//   - p has no entry point and calls something under a tenant. A p that injects tenantMint may
//     act by itself for a tenant that it mints: that is what the binding of the key admits;
//   - a registry that Spec.Registers lists has a fake with no Drive, or holds nothing of p.
func Run(tb testing.TB, p kernel.Plugin, config any, fakes ...Fake) {
	tb.Helper()
	const a, b = "acme", "globex"
	ctx, root := tb.Context(), kerneltest.New(tb)
	provides := func(p kernel.Plugin, key string, major int) bool {
		return slices.ContainsFunc(p.Provides, func(k kernel.AnyKey) bool { return k.Name() == key && k.Major() == major })
	}
	registry := func(p kernel.Plugin) bool { return provides(p, durable.Key.Name(), durable.Key.Major()) }
	if !registry(p) && !slices.ContainsFunc(fakes, func(f Fake) bool { return registry(f.Plugin) }) {
		f, plugin := durablefake.New()
		fakes = append(slices.Clone(fakes), Fake{Plugin: plugin, Fake: f})
	}
	for _, f := range fakes {
		if r, ok := f.Fake.(interface{ Commit(composition.Generation) }); ok {
			r.Commit(composition.Generation{Scope: composition.ScopeProcess}) // no process runs without one
		}
		kerneltest.Mount(root, f.Plugin)
	}
	if tb.Failed() {
		tb.Fatalf("two tenants: a fake did not activate")
	}
	g, err := plugin.Generate(p)
	if err != nil {
		tb.Fatalf("two tenants: %v", err)
	}
	mints := slices.ContainsFunc(p.Inject, func(d kernel.Dep) bool { return d.Key().Name() == tenants.MintKey.Name() })

	// calls returns the calls of now in each fake that records them.
	calls := func() [][]struct{ Tenant, Method, Driven, Holds string } {
		out := make([][]struct{ Tenant, Method, Driven, Holds string }, len(fakes))
		for i, f := range fakes {
			if r, ok := f.Fake.(Recorder); ok {
				out[i] = r.TenantCalls()
			}
		}
		return out
	}
	drive := func(tenant string) {
		for _, f := range fakes {
			if d, ok := f.Fake.(Driver); ok {
				if err := d.Drive(tenantsfake.As(ctx, tenant)); err != nil {
					tb.Errorf("two tenants: %s driven as %s by %s: %v", p.ID, tenant, f.Plugin.ID, err)
				}
			}
		}
	}
	fiber := root.Plugin(p, config)
	err = fiber.Await(ctx)
	if st, serr := fiber.State(ctx); err != nil || serr != nil || st != kernel.Active {
		tb.Fatalf("two tenants: %s is %s, want ACTIVE (await: %v, state: %v)", p.ID, st, err, serr)
	}
	if err := root.Settle(ctx); err != nil { // the body of each When has run
		tb.Fatalf("two tenants: %s does not settle: %v", p.ID, err)
	}
	for _, r := range g.Registers {
		for _, f := range fakes {
			if !provides(f.Plugin, r.Key, r.Major) {
				continue
			}
			if _, ok := f.Fake.(Driver); !ok {
				tb.Errorf("two tenants: the fake %s of the registry %s has no Drive, so nothing drives what %s registers", f.Plugin.ID, r.Key, p.ID)
			}
			if i, ok := f.Fake.(interface{ Inventory() []string }); ok && len(i.Inventory()) == 0 {
				tb.Errorf("two tenants: %s lists the registry %s and registered nothing there, so nothing of it was driven", p.ID, r.Key)
			}
		}
	}
	drive(a)
	first := calls()
	drive(b)
	if err := fiber.Dispose(ctx); err != nil {
		tb.Errorf("two tenants: dispose: %v", err)
	}
	_ = fiber.Await(ctx) // the fiber is disposed; Await waits for its cleanup

	for _, f := range fakes {
		if s, ok := f.Fake.(Store); ok {
			if err := s.Stored(ctx); err != nil {
				tb.Errorf("two tenants: %s: %v", p.ID, err)
			}
		}
	}

	reports := map[string]bool{} // each once, however often the plugin does it
	for i, all := range calls() {
		under := map[string]map[string]int{} // by method, then tenant
		for n, c := range all {
			what := fmt.Sprintf("called %s of %s under %s", c.Method, fakes[i].Plugin.ID, c.Tenant)
			switch {
			case c.Tenant == "":
				reports[what+"no tenant"] = true
			case c.Driven != "" && c.Driven != c.Tenant && !(mints && c.Tenant == tenants.Platform):
				reports[what+" while it was driven as "+c.Driven] = true
			case c.Holds != "":
				reports[what+" with what "+c.Holds+" sent"] = true
			case c.Tenant == b && n < len(first[i]) && !(mints && c.Driven == ""):
				reports[what+" before anything was driven as "+b] = true
			case c.Tenant != a && c.Tenant != b && !mints:
				reports[what+" with no entry point driven as it"] = true
			}
			// A call that joins a transaction does not say whether an entry point made it, so it counts.
			if mints && c.Driven == "" && (c.Method == "InTx" || !strings.HasSuffix(c.Method, "Tx")) {
				continue
			}
			if under[c.Method] == nil {
				under[c.Method] = map[string]int{}
			}
			under[c.Method][c.Tenant]++
		}
		// Both passes send the same, so whatever is left out for globex was kept of acme.
		for method, n := range under {
			if n[b] < n[a] {
				reports[fmt.Sprintf("called %s of %s %d times under %s and %d under %s: it goes on under %s, or keeps what is of one tenant for all",
					method, fakes[i].Plugin.ID, n[a], a, n[b], b, a)] = true
			}
		}
	}
	for _, r := range slices.Sorted(maps.Keys(reports)) {
		tb.Errorf("two tenants: %s %s", p.ID, r)
	}
}
