// SPDX-License-Identifier: Apache-2.0

// Package conformance holds the two suites of the gateway definition. Run holds a provider to
// the three methods of its view. Proxy holds the gateway that a provider configures to the
// HTTP behaviour of 04-c3-agent-fleet-gateway.md §4.1, seen from outside: it names no proxy
// and reads no state of one (ADR-054 decision 15).
package conformance

import (
	"context"
	"errors"
	"testing"

	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own, with no render made and no
// replica ready.
type Mount func(t *testing.T) *Env

// Env is one mounted provider.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// SetKeys sets the ids of the signing keys that the provider reads for its next render.
	SetKeys func(kids ...string)
	// Settle returns once the render that was asked for is made, at once when none was.
	Settle func()
	// SetReplicas sets the version that each ready replica reports.
	SetReplicas func(versions ...string)
}

// Run runs the suite of the view on the provider that mount mounts.
func Run(t *testing.T, mount Mount) {
	rec := deftest.Ran(t, "gateway", "obligations", "guard")
	rec.Run(t, "obligations", func(t *testing.T) {
		for _, c := range []struct {
			name string
			run  func(*testing.T, *Env, gateway.Gateway)
		}{
			{"gateway.O1 a key has a version once a render carries it", carries},
			{"gateway.O2 the version of a key is that of the first render that carried it", first},
			{"gateway.O3 a render is published when every ready replica serves it", published},
			{"gateway.O4 a render is published when the replicas serve a later one", overtaken},
			{"gateway.O5 a call with an ended context is refused and asks for nothing", ended},
		} {
			rec.Run(t, c.name, func(t *testing.T) {
				env := mount(t)
				_, _, v := deftest.Consume(t, env.Root, gateway.Key)
				c.run(t, env, v)
			})
		}
	})
	rec.Run(t, "guard", func(t *testing.T) {
		rec.Run(t, "gateway.G1 after release the key and calls fail with ErrInactive", func(t *testing.T) { released(t, mount(t)) })
		rec.Run(t, "gateway.G2 no side door", func(t *testing.T) {
			_, _, v := deftest.Consume(t, mount(t).Root, gateway.Key)
			if doors := deftest.SideDoors[gateway.Gateway](v); len(doors) > 0 {
				t.Fatalf("provided value methods outside the definition: %v", doors)
			}
		})
	})
}

// render makes a render with the keys kids and returns the version of the last of them.
func render(t *testing.T, env *Env, v gateway.Gateway, kids ...string) string {
	t.Helper()
	env.SetKeys(kids...)
	if err := v.Render(t.Context()); err != nil {
		t.Fatal(err)
	}
	env.Settle()
	version, ok := versionOf(t, v, kids[len(kids)-1])
	if !ok || version == "" {
		t.Fatalf("Version of %s = %q, %t after a render with it", kids[len(kids)-1], version, ok)
	}
	return version
}

func versionOf(t *testing.T, v gateway.Gateway, kid string) (string, bool) {
	t.Helper()
	version, ok, err := v.Version(t.Context(), kid)
	if err != nil {
		t.Fatal(err)
	}
	return version, ok
}

func isPublished(t *testing.T, v gateway.Gateway, version string, want bool, when string) {
	t.Helper()
	if got, err := v.Published(t.Context(), version); err != nil || got != want {
		t.Errorf("Published(%q) %s = %t, %v; want %t", version, when, got, err, want)
	}
}

func carries(t *testing.T, env *Env, v gateway.Gateway) {
	env.SetKeys("k1")
	if version, ok := versionOf(t, v, "k1"); ok || version != "" {
		t.Errorf("Version before a render = %q, %t", version, ok)
	}
	render(t, env, v, "k1")
	if version, ok := versionOf(t, v, "k2"); ok || version != "" {
		t.Errorf("Version of a key that no render carried = %q, %t", version, ok)
	}
}

func first(t *testing.T, env *Env, v gateway.Gateway) {
	one := render(t, env, v, "k1")
	two := render(t, env, v, "k1", "k2")
	if one == two {
		t.Errorf("a render with another key has the version %q of the one before", one)
	}
	if got, _ := versionOf(t, v, "k1"); got != one {
		t.Errorf("Version of k1 = %q after a later render, want %q", got, one)
	}
}

func published(t *testing.T, env *Env, v gateway.Gateway) {
	isPublished(t, v, "never-made", false, "of no render")
	one := render(t, env, v, "k1")
	isPublished(t, v, one, false, "with no replica ready")
	env.SetReplicas(one)
	isPublished(t, v, one, true, "with one replica on it")
	two := render(t, env, v, "k1", "k2")
	isPublished(t, v, two, false, "with the replica on the render before")
	env.SetReplicas(two, one)
	isPublished(t, v, two, false, "with one of two replicas on it")
	env.SetReplicas(two, "never-made")
	isPublished(t, v, two, false, "with a replica on a render of nobody")
	isPublished(t, v, "never-made", false, "of no render")
	env.SetReplicas(two, two)
	isPublished(t, v, two, true, "with every replica on it")
}

// A render that comes between a key and its read-back, as that of a revoked token does, must
// not leave the key unpublished for ever.
func overtaken(t *testing.T, env *Env, v gateway.Gateway) {
	one := render(t, env, v, "k1")
	two := render(t, env, v, "k1", "k2")
	env.SetReplicas(two, one)
	isPublished(t, v, one, true, "with one replica on it and one on a later render")
}

func ended(t *testing.T, env *Env, v gateway.Gateway) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	env.SetKeys("k1")
	refused(t, v, ctx, context.Canceled)
	env.Settle()
	if _, ok := versionOf(t, v, "k1"); ok {
		t.Error("a refused Render made a render")
	}
}

func refused(t *testing.T, v gateway.Gateway, ctx context.Context, want error) {
	t.Helper()
	if err := v.Render(ctx); !errors.Is(err, want) {
		t.Errorf("Render = %v, want %v", err, want)
	}
	if ok, err := v.Published(ctx, "v"); ok || !errors.Is(err, want) {
		t.Errorf("Published = %t, %v; want %v", ok, err, want)
	}
	if version, ok, err := v.Version(ctx, "k1"); ok || version != "" || !errors.Is(err, want) {
		t.Errorf("Version = %q, %t, %v; want %v", version, ok, err, want)
	}
}

func released(t *testing.T, env *Env) {
	_, c, v := deftest.Consume(t, env.Root, gateway.Key)
	deftest.Dispose(t, env.Root, env.Provider)
	if err := deftest.ReadError(func() { gateway.Key.Of(c) }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the key = %v, want ErrInactive", err)
	}
	refused(t, v, t.Context(), kernel.ErrInactive)
}
