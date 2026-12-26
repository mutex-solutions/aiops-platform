// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the routing definition (07-c4-plugin-sdk.md section 8.2): the
// pillar of a turn and of an incident is the first of the list that the composition has, a person who
// names one gets that one or a refusal, and a notice goes to whoever receives its class. The package
// imports the standard library, sdk/kernel, definitions and their fakes only.
package conformance

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Env is the provider under test on its root.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	Default  string // the pillar of the config of the provider
	// Compose commits a composition with these pillars, each with its default channel.
	Compose func(pillars map[string]string)
	// Receive has notifiers of these names receive the class, for every tenant, and Away takes the
	// dispatcher of notifiers down.
	Receive func(class notifiers.Class, names ...string)
	Away    func()
}

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount func(t *testing.T) *Env) {
	t.Helper()
	start := func(t *testing.T) (*Env, routing.Routing) {
		e := mount(t)
		if err := e.Root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		deftest.Active(t, e.Provider)
		_, _, v := deftest.Consume(t, e.Root, routing.Key)
		return e, v
	}
	rec := deftest.Ran(t, "routing", "obligations")
	rec.Run(t, "pillar", func(t *testing.T) {
		e, v := start(t)
		acme := tenantsfake.As(t.Context(), "acme")
		e.Compose(map[string]string{e.Default: "ops", "change": "", "compliance": "audit"})
		all := routing.Ask{Explicit: "change", Thread: "compliance", Hint: e.Default, Channel: "change", Last: "compliance", Default: "change"}
		without := func(drop func(*routing.Ask)) routing.Ask { a := all; drop(&a); return a }
		for what, c := range map[string]struct {
			ask  routing.Ask
			want routing.Route
		}{
			"a pillar that a person names":        {all, routing.Route{Pillar: "change", By: routing.Explicit}},
			"a thread":                            {without(func(a *routing.Ask) { a.Explicit = "" }), routing.Route{Pillar: "compliance", By: routing.Thread, Channel: "audit"}},
			"an incident":                         {without(func(a *routing.Ask) { a.Explicit, a.Thread = "", "" }), routing.Route{Pillar: e.Default, By: routing.Hint, Channel: "ops"}},
			"a channel":                           {routing.Ask{Channel: "change", Last: "compliance"}, routing.Route{Pillar: "change", By: routing.Channel}},
			"a direct message":                    {routing.Ask{Last: "compliance", Default: "change"}, routing.Route{Pillar: "compliance", By: routing.Last, Channel: "audit"}},
			"an installation":                     {routing.Ask{Default: "change"}, routing.Route{Pillar: "change", By: routing.Default}},
			"nothing":                             {routing.Ask{}, routing.Route{Pillar: e.Default, By: routing.Default, Channel: "ops"}},
			"an incident of a pillar that is not": {routing.Ask{Hint: "secops"}, routing.Route{Pillar: e.Default, By: routing.Default, Channel: "ops"}},
			"a thread of a pillar that has left":  {routing.Ask{Thread: "secops", Channel: "change"}, routing.Route{Pillar: "change", By: routing.Channel}},
		} {
			if got, err := v.Pillar(acme, c.ask); err != nil || got != c.want {
				t.Errorf("routing/pillar: %s goes to %+v, %v; want %+v", what, got, err, c.want)
			}
		}
		if got, err := v.Pillar(acme, routing.Ask{Explicit: "secops", Channel: "change"}); !errors.Is(err, routing.ErrPillar) || got != (routing.Route{}) {
			t.Errorf("routing/pillar: a pillar that a person names and that is not there goes to %+v, %v; want ErrPillar", got, err)
		}
		// The pillars are those of now.
		e.Compose(map[string]string{e.Default: ""})
		if got, err := v.Pillar(acme, routing.Ask{Hint: "compliance"}); err != nil || got.Pillar != e.Default {
			t.Errorf("routing/pillar: after the pillar left it goes to %+v, %v", got, err)
		}
	})
	rec.Run(t, "targets", func(t *testing.T) {
		e, v := start(t)
		acme := tenantsfake.As(t.Context(), "acme")
		is := func(class notifiers.Class, want ...string) {
			t.Helper()
			if got, err := v.Targets(acme, class); err != nil || !slices.Equal(got, want) {
				t.Errorf("routing/targets: a notice of the class %s goes to %v, %v; want %v", class, got, err, want)
			}
		}
		is(notifiers.Incident)
		e.Receive(notifiers.Incident, "webhook", "email")
		is(notifiers.Incident, "email", "webhook")
		is(notifiers.Digest)
		e.Away()
		if _, err := v.Targets(acme, notifiers.Incident); !errors.Is(err, routing.ErrAway) {
			t.Errorf("routing/targets: with the dispatcher away: %v, want ErrAway", err)
		}
	})
	rec.Run(t, "refusals", func(t *testing.T) {
		e, v := start(t)
		each := func(what string, ctx context.Context, want error) {
			t.Helper()
			_, err := v.Pillar(ctx, routing.Ask{})
			_, err2 := v.Targets(ctx, notifiers.Incident)
			if !errors.Is(err, want) || !errors.Is(err2, want) {
				t.Errorf("routing/refusals: %s: %v and %v, want %v", what, err, err2, want)
			}
		}
		each("a call with no handle", t.Context(), tenants.ErrNoTenant)
		ended, cancel := context.WithCancel(tenantsfake.As(t.Context(), "acme"))
		cancel()
		each("a call under an ended context", ended, context.Canceled)
		deftest.Dispose(t, e.Root, e.Provider)
		each("a call after the provider was disposed", tenantsfake.As(t.Context(), "acme"), kernel.ErrInactive)
	})
}
