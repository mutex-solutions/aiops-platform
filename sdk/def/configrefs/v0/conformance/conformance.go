// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the configrefs definition: what every provider
// of configrefs.Key and the fake must do (07-c4-plugin-sdk.md §8.2, T2 "every
// provider and the fake behave the same"). The obligations half holds a provider to
// DryRun.Check over trees of ${env:} references, which every provider resolves from
// the environment of the setup. The guard half holds it to its release and its
// method set: after the provider's release the consumer it served is released, a
// read of the key fails with kernel.ErrInactive and so does Check on the value it
// was given ("No use after release", 07-c4-plugin-sdk.md §4.3); the provided value
// has no method outside the interface. Both halves hold the registry of the same provider,
// configrefs.ResolversKey, to the references of the scheme secret (ADR-064 decision 38).
// Each obligation has an id, the first word of
// its case's name. The package imports the standard library, sdk/kernel and
// definitions only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	configrefs "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Setup is what a provider resolves from: an ${env:} reference resolves when Env
// holds its name, to the value Env holds. Every name has the prefix
// launch.EnvPrefix.
type Setup struct{ Env map[string]string }

// Mount mounts a provider of configrefs.Key that resolves as s says on a root of its
// own, and returns the root and the provider's fiber, ACTIVE. The suite mounts its
// consumers on the root and releases the provider by disposing the fiber.
type Mount func(t *testing.T, s Setup) (*kernel.Root, *kernel.Fiber)

// The environment of every case: one name holds a value, the other none.
const (
	set   = launch.EnvPrefix + "CONFORMANCE_SET"
	unset = launch.EnvPrefix + "CONFORMANCE_UNSET"
	value = "conformance-value-5e1"
)

func ref(name string) launch.Ref { return launch.Ref{Scheme: "env", Name: name} }

// resolving returns new trees whose references all resolve.
func resolving() []any {
	r := ref(set)
	return []any{
		nil, true, int64(1), 1.5, "literal", r,
		map[string]any{"a": r, "b": "literal"},
		[]any{int64(1), r},
		map[string]any{"m": map[string]any{"l": []any{r, false}}},
	}
}

// failing returns new trees that each hold one reference that does not resolve,
// beside ones that do.
func failing() []any {
	u := ref(unset)
	return []any{
		u,
		map[string]any{"a": ref(set), "b": u},
		[]any{ref(set), u},
		map[string]any{"m": []any{map[string]any{"u": u}}},
	}
}

var errDecode = errors.New("conformance: decode refused")

// Run runs the suite, each case on a provider of its own.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "configrefs", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		rec.Run(t, "configrefs.O1 a tree whose references resolve passes", func(t *testing.T) {
			dr := use(t, mount).dr
			for _, tree := range resolving() {
				if err := dr.Check(t.Context(), tree, nil); err != nil {
					t.Errorf("Check(%v) = %v", tree, err)
				}
			}
		})

		rec.Run(t, "configrefs.O2 decode gets the resolved tree and its error is the result", func(t *testing.T) {
			dr := use(t, mount).dr
			for i, tree := range resolving() {
				var got any
				err := dr.Check(t.Context(), tree, func(v any) error { got = v; return errDecode })
				if !errors.Is(err, errDecode) {
					t.Errorf("Check(%v) with a decode that refuses = %v, want its error", tree, err)
				}
				if !resolvedFrom(tree, got) {
					t.Errorf("decode of %v got %v: not the same tree with each reference resolved", tree, got)
				}
				if again := resolving()[i]; !reflect.DeepEqual(tree, again) {
					t.Errorf("Check changed the tree it was given: %v, was %v", tree, again)
				}
			}
		})

		rec.Run(t, "configrefs.O3 a reference that does not resolve fails with ErrUnresolved", func(t *testing.T) {
			dr := use(t, mount).dr
			for _, tree := range failing() {
				called := false
				err := dr.Check(t.Context(), tree, func(any) error { called = true; return nil })
				if !errors.Is(err, configrefs.ErrUnresolved) || called {
					t.Errorf("Check(%v) = %v, decode called %v; want ErrUnresolved and no decode", tree, err, called)
				}
				if err != nil && strings.Contains(err.Error(), value) {
					t.Errorf("Check(%v) names a value it read: %v", tree, err)
				}
			}
		})

		rec.Run(t, "configrefs.O4 a registered resolver answers with the row of the reference", func(t *testing.T) {
			u, s := use(t, mount), &store{}
			r := register(t, u.root, s.resolve)
			secret := launch.Ref{Scheme: "secret", Name: "held", Entry: r.entry, Origin: "acme/pack"}
			var got any
			tree := map[string]any{"a": []any{secret, "literal"}, "b": ref(set)}
			if err := u.dr.Check(t.Context(), tree, func(v any) error { got = v; return nil }); err != nil {
				t.Fatalf("Check(%v) = %v", tree, err)
			}
			if !resolvedFrom(tree, got) || got.(map[string]any)["a"].([]any)[0] != secretValue {
				t.Errorf("decode got %v, want the value of the resolver in the tree", got)
			}
			if want := (asked{r.entry, "acme/pack", "held", ""}); len(s.asked) != 1 || s.asked[0] != want {
				t.Errorf("the resolver was asked %+v, want %+v once", s.asked, want)
			}
			// The tenant is the one of the reference, whatever handle the caller's context carries
			// (ADR-065 decision 18).
			for _, tenant := range []string{"acme", ""} {
				s.asked, secret.Tenant = nil, tenants.Handle{}
				if tenant != "" {
					secret.Tenant, _ = tenants.FromContext(tenantsfake.As(t.Context(), tenant))
				}
				if err := u.dr.Check(tenantsfake.As(t.Context(), "globex"), secret, nil); err != nil || len(s.asked) != 1 || s.asked[0].tenant != tenant {
					t.Errorf("a reference of the tenant %q, checked by a caller of globex, asked for %+v, %v", tenant, s.asked, err)
				}
			}
			// A name that the scope does not hold, and a store that fails.
			for _, name := range []string{"absent", "broken"} {
				secret.Name = name
				err := u.dr.Check(t.Context(), secret, nil)
				if !errors.Is(err, configrefs.ErrUnresolved) || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), secretValue) {
					t.Errorf("Check of the name %s = %v, want ErrUnresolved, the reference and no value", name, err)
				}
			}
		})

		rec.Run(t, "configrefs.O5 a scheme has one resolver at a time", func(t *testing.T) {
			u, s := use(t, mount), &store{}
			_, any, _ := deftest.Consume(t, u.root, configrefs.ResolversKey)
			if err := u.dr.Check(t.Context(), launch.Ref{Scheme: "secret", Name: set, Entry: entryOf(t, any)}, nil); !errors.Is(err, configrefs.ErrUnresolved) {
				t.Errorf("Check before any resolver registered = %v, want ErrUnresolved", err)
			}
			first := register(t, u.root, s.resolve)
			_, c, second := deftest.Consume(t, u.root, configrefs.ResolversKey)
			if err := second.Register(c, "secret", s.resolve); !errors.Is(err, configrefs.ErrSchemeTaken) {
				t.Errorf("a second resolver: %v, want ErrSchemeTaken", err)
			}
			if got := second.Inventory(); !slices.Equal(got, []string{"secret"}) {
				t.Errorf("Inventory with a resolver = %v", got)
			}
			secret := launch.Ref{Scheme: "secret", Name: "held", Entry: first.entry}
			if err := u.dr.Check(t.Context(), secret, nil); err != nil {
				t.Errorf("Check after the refusal = %v", err)
			}
			deftest.Dispose(t, u.root, first.fiber)
			if got := second.Inventory(); len(got) != 0 {
				t.Errorf("Inventory once the fiber of the resolver ended = %v", got)
			}
			if err := u.dr.Check(t.Context(), secret, nil); !errors.Is(err, configrefs.ErrUnresolved) {
				t.Errorf("Check once the fiber of the resolver ended = %v, want ErrUnresolved", err)
			}
			if err := second.Register(c, "secret", s.resolve); err != nil {
				t.Errorf("Register once the scheme is free = %v", err)
			}
			if err := u.dr.Check(t.Context(), secret, nil); err != nil {
				t.Errorf("Check with the new resolver = %v", err)
			}
		})

		rec.Run(t, "configrefs.O6 another scheme takes no resolver", func(t *testing.T) {
			u, s := use(t, mount), &store{}
			_, c, r := deftest.Consume(t, u.root, configrefs.ResolversKey)
			for _, scheme := range []string{"env", "file", "flag", "vault", ""} {
				if err := r.Register(c, scheme, s.resolve); !errors.Is(err, configrefs.ErrScheme) {
					t.Errorf("Register of the scheme %q = %v, want ErrScheme", scheme, err)
				}
			}
			if err := r.Register(c, "secret", nil); err == nil {
				t.Error("a nil resolver was registered")
			}
			if err := u.dr.Check(t.Context(), ref(set), nil); err != nil || len(s.asked) != 0 {
				t.Errorf("Check of an env reference = %v, the resolver was asked %+v", err, s.asked)
			}
		})

		rec.Run(t, "configrefs.O7 a refused reference fails with its reason and asks no resolver", func(t *testing.T) {
			u, s := use(t, mount), &store{}
			r := register(t, u.root, s.resolve)
			for _, tc := range []struct {
				ref launch.Ref
				why string
			}{
				{launch.Ref{Scheme: "secret", Name: "held", Entry: r.entry, Refused: "the reason of the launcher"}, "the reason of the launcher"},
				{launch.Ref{Scheme: "secret", Name: "held", Origin: "acme/pack"}, "held"}, // it names no row
			} {
				err := u.dr.Check(t.Context(), []any{tc.ref}, nil)
				if !errors.Is(err, configrefs.ErrUnresolved) || !strings.Contains(err.Error(), tc.why) {
					t.Errorf("Check(%+v) = %v, want ErrUnresolved with %q", tc.ref, err, tc.why)
				}
			}
			if len(s.asked) != 0 {
				t.Errorf("the resolver was asked %+v", s.asked)
			}
		})
	})

	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "configrefs.G1 after release the key and Check fail with ErrInactive", func(t *testing.T) {
			u := use(t, mount)
			deftest.Dispose(t, u.root, u.provider)
			if err := deftest.ReadError(func() { configrefs.Key.Of(u.c) }); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("a read of the key after release = %v, want ErrInactive", err)
			}
			if err := u.dr.Check(t.Context(), ref(set), nil); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Check after release = %v, want ErrInactive", err)
			}
		})

		rec.Run(t, "configrefs.G2 no side door", func(t *testing.T) {
			if doors := deftest.SideDoors[configrefs.DryRun](use(t, mount).dr); len(doors) > 0 {
				t.Errorf("the provided value has methods outside configrefs.DryRun: %v", doors)
			}
		})

		rec.Run(t, "configrefs.G3 Register after release fails with ErrInactive", func(t *testing.T) {
			u, s := use(t, mount), &store{}
			gone, c, r := deftest.Consume(t, u.root, configrefs.ResolversKey)
			_, live, _ := deftest.Consume(t, u.root, configrefs.ResolversKey)
			if doors := deftest.SideDoors[configrefs.Resolvers](r); len(doors) > 0 {
				t.Errorf("the provided value has methods outside configrefs.Resolvers: %v", doors)
			}
			deftest.Dispose(t, u.root, gone)
			if err := r.Register(c, "secret", s.resolve); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Register for a fiber that ended = %v, want ErrInactive", err)
			}
			if err := u.dr.Check(t.Context(), launch.Ref{Scheme: "secret", Name: "held", Entry: entryOf(t, live)}, nil); !errors.Is(err, configrefs.ErrUnresolved) {
				t.Errorf("Check after the refusal = %v, want ErrUnresolved", err)
			}
			deftest.Dispose(t, u.root, u.provider)
			if err := r.Register(live, "secret", s.resolve); !errors.Is(err, kernel.ErrInactive) {
				t.Errorf("Register after the release of the provider = %v, want ErrInactive", err)
			}
		})
	})
}

// resolvedFrom reports whether out is in with each reference resolved to a string:
// the same maps, lists and literals.
func resolvedFrom(in, out any) bool {
	switch x := in.(type) {
	case launch.Ref:
		_, ok := out.(string)
		return ok
	case map[string]any:
		m, ok := out.(map[string]any)
		if !ok || len(m) != len(x) {
			return false
		}
		for k, v := range x {
			if o, ok := m[k]; !ok || !resolvedFrom(v, o) {
				return false
			}
		}
		return true
	case []any:
		l, ok := out.([]any)
		if !ok || len(l) != len(x) {
			return false
		}
		for i := range x {
			if !resolvedFrom(x[i], l[i]) {
				return false
			}
		}
		return true
	}
	return in == out
}

// user is a consumer of the dry run on a mounted provider.
type user struct {
	root     *kernel.Root
	provider *kernel.Fiber
	c        *kernel.Context
	dr       configrefs.DryRun
}

func use(t *testing.T, mount Mount) *user {
	t.Helper()
	u := &user{}
	u.root, u.provider = mount(t, Setup{Env: map[string]string{set: value}})
	_, u.c, u.dr = deftest.Consume(t, u.root, configrefs.Key)
	return u
}

// secretValue is what the store of the suite holds under "held".
const secretValue = "conformance-secret-7c4"

// asked is one call of the suite's resolver, and store the resolver with its calls. The
// cases call it from their own goroutine alone.
type asked struct {
	entry                kernel.Entry
	origin, name, tenant string
}

type store struct{ asked []asked }

func (s *store) resolve(ctx context.Context, entry kernel.Entry, origin, name string) (string, error) {
	h, _ := tenants.FromContext(ctx)
	s.asked = append(s.asked, asked{entry, origin, name, h.Tenant()})
	switch name {
	case "held":
		return secretValue, nil
	case "broken":
		return secretValue, errors.New("the store does not answer")
	}
	return secretValue, fmt.Errorf("no row: %w", configrefs.ErrUnresolved)
}

// registrant is a consumer that registered a resolver, with its own entry, which the
// cases give to a reference as that of its row.
type registrant struct {
	fiber *kernel.Fiber
	entry kernel.Entry
}

func register(t *testing.T, root *kernel.Root, r configrefs.Resolve) registrant {
	t.Helper()
	f, c, rs := deftest.Consume(t, root, configrefs.ResolversKey)
	if err := rs.Register(c, "secret", r); err != nil {
		t.Fatalf("Register = %v", err)
	}
	return registrant{f, entryOf(t, c)}
}

func entryOf(t *testing.T, c *kernel.Context) kernel.Entry {
	t.Helper()
	e, ok := kernel.EntryOf(c)
	if !ok || e == (kernel.Entry{}) {
		t.Fatal("a mounted fiber has no entry")
	}
	return e
}
