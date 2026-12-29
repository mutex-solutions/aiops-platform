// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the pii definition (07-c4-plugin-sdk.md section 8.2): a
// seeded identifier never leaves unscrubbed, pseudonyms keep correlation within a tenant and
// give none between two, and where there is no scrub there is no text. Each case mounts a
// provider of its own. The package imports the standard library, sdk/kernel, definitions and
// the fakes of pii and tenants only.
package conformance

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own.
type Mount func(t *testing.T) *Env

// Env is one mounted provider.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
}

// Run runs the suite on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "pii", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *env)
		}{
			{"pii.O1 no seeded identifier leaves, and the text around it stays", leavesNone},
			{"pii.O2 one identifier has one pseudonym in a tenant and another in the next", correlates},
			{"pii.O3 a text that is scrubbed is not scrubbed again", settles},
			{"pii.O4 a text with no identifier comes back as it was", keeps},
			{"pii.O5 the first texts of a tenant agree, whoever sends them", agrees},
			{"pii.O6 a restart keeps the pseudonyms", survives},
		} {
			rec.Run(t, c.name, func(t *testing.T) { c.run(t, on(t, mount(t))) })
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "pii.G1 with no tenant there is no text", func(t *testing.T) {
			e := on(t, mount(t))
			e.refused(t.Context(), "under no handle", pii.ErrTenantRequired)
		})
		rec.Run(t, "pii.G2 under an ended context there is no text", func(t *testing.T) {
			e := on(t, mount(t))
			ctx, cancel := context.WithCancel(as(t, "acme"))
			cancel()
			e.refused(ctx, "under an ended context", context.Canceled)
		})
		rec.Run(t, "pii.G3 after release there is no text", func(t *testing.T) {
			e := on(t, mount(t))
			deftest.Dispose(t, e.Root, e.Provider)
			e.refused(as(t, "acme"), "after the release", kernel.ErrInactive)
		})
		rec.Run(t, "pii.G4 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[pii.PII](on(t, mount(t)).pii); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

type env struct {
	*Env
	t   *testing.T
	pii pii.PII
}

func on(t *testing.T, e *Env) *env {
	t.Helper()
	_, _, v := deftest.Consume(t, e.Root, pii.Key)
	return &env{e, t, v}
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

func (e *env) scrub(tenant, text string) string {
	e.t.Helper()
	got, err := e.pii.Scrub(as(e.t, tenant), text)
	if err != nil {
		e.t.Fatalf("Scrub for %s: %v", tenant, err)
	}
	return got
}

func (e *env) refused(ctx context.Context, when string, want error) {
	e.t.Helper()
	const secret = "bob@example.org"
	for _, text := range []string{secret, "nothing to scrub", ""} {
		got, err := e.pii.Scrub(ctx, text)
		if got != "" || !errors.Is(err, want) || strings.Contains(err.Error(), secret) {
			e.t.Errorf("Scrub %s = %q, %v; want no text, and %v without the text", when, got, err, want)
		}
	}
}

// around are the places of an identifier in a text; the space alone stands for prose.
var around = [][2]string{{"", ""}, {"page ", " now"}, {"to=", "&x=1"}, {`{"v":"`, `"}`}, {"(", ")."}, {"a\n", "\nb"}, {"x: ", ", y"}, {"<", ">"}}

var pseudonym = regexp.MustCompile(`^[a-z][a-z0-9]*-[a-z2-7]{16}$`)

// written is how the text of an identifier shows it: a token stands behind its scheme.
func written(id, kind string) (before, text string) {
	if kind == "token" {
		return "Authorization: Bearer ", id
	}
	return "", id
}

// alone returns the pseudonym that the identifier has for tenant in the text before+id+after.
func (e *env) alone(tenant, before, id, kind, after string) string {
	e.t.Helper()
	scheme, id := written(id, kind)
	before += scheme
	got := e.scrub(tenant, before+id+after)
	p, opened := strings.CutPrefix(got, before)
	p, closed := strings.CutSuffix(p, after)
	if !opened || !closed || !pseudonym.MatchString(p) || !strings.HasPrefix(p, kind+"-") {
		e.t.Fatalf("Scrub of %q = %q; want %s-<16 characters> in the place of the identifier and the rest as it was", before+id+after, got, kind)
	}
	return p
}

func leavesNone(t *testing.T, e *env) {
	seeds := fake.Seeds()
	var all strings.Builder
	for _, id := range slices.Sorted(maps.Keys(seeds)) {
		for _, a := range around {
			e.alone("acme", a[0], id, seeds[id], a[1])
		}
		before, text := written(id, seeds[id])
		all.WriteString("first " + before + text + " then ")
	}
	got := e.scrub("acme", all.String()+all.String())
	for id := range seeds {
		if strings.Contains(got, id) {
			t.Errorf("%q leaves in a text that holds every identifier twice: %q", id, got)
		}
	}
}

func correlates(t *testing.T, e *env) {
	seen := map[string]string{}
	for id, kind := range fake.Seeds() {
		for _, tenant := range []string{"acme", "globex"} {
			p := e.alone(tenant, "", id, kind, "")
			if again := e.alone(tenant, "page ", id, kind, " now"); again != p {
				t.Errorf("%q is %s and then %s for %s; want one pseudonym", id, p, again, tenant)
			}
			if other, taken := seen[p]; taken {
				t.Errorf("%q for %s and %s have the one pseudonym %s", id, tenant, other, p)
			}
			seen[p] = id + " for " + tenant
		}
	}
}

func settles(t *testing.T, e *env) {
	for id, kind := range fake.Seeds() {
		for _, a := range around {
			before, text := written(id, kind)
			once := e.scrub("acme", a[0]+before+text+a[1])
			if twice := e.scrub("acme", once); twice != once {
				t.Errorf("a second scrub makes %q of %q", twice, once)
			}
		}
	}
}

func keeps(t *testing.T, e *env) {
	for _, text := range []string{"", " ", "disk full on db-1.prod.example.com:5432 at 2026-12-23T10:00:00Z, 17 of 64 GiB",
		"shop/payments v1.24.3 restarted 3 times", "nhà cung cấp ở cổng số 8"} {
		if got := e.scrub("acme", text); got != text {
			t.Errorf("Scrub of %q = %q; want it unchanged: a person on call needs the names of hosts and services", text, got)
		}
	}
}

func agrees(t *testing.T, e *env) {
	const n = 16
	got := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { got[i], errs[i] = e.pii.Scrub(as(t, "globex"), "bob@example.org") })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("first call %d failed: %v", i, err)
		}
	}
	if len(slices.Compact(got)) != 1 || got[0] == "" {
		t.Errorf("%d first calls at once gave %v; want one pseudonym", n, got)
	}
}

func survives(t *testing.T, e *env) {
	want := e.scrub("acme", "bob@example.org")
	if err := e.Provider.Update(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := e.Root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	deftest.Active(t, e.Provider)
	if got := on(t, e.Env).scrub("acme", "bob@example.org"); got != want {
		t.Errorf("after a restart the pseudonym is %s, want %s", got, want)
	}
}
