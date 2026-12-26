// SPDX-License-Identifier: Apache-2.0

// Package fake is the in-memory provider of the routing definition (07-c4-plugin-sdk.md section 8.1).
// A test says which pillars there are and which names receive a notice. It imports the standard
// library, sdk/kernel and definitions only.
package fake

import (
	"context"
	"slices"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	routing "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Default is the pillar of what nobody claims.
const Default = "incident"

// Fake answers as a test says, over every activation.
type Fake struct {
	calllog.Log

	mu      sync.Mutex
	pillars map[string]string // with the default channel of each
	targets map[notifiers.Class][]string
	away    error
}

// New returns the fake, which has the pillar Default alone and no target, and its plugin.
func New() (*Fake, kernel.Plugin) {
	f := &Fake{pillars: map[string]string{Default: ""}, targets: map[notifiers.Class][]string{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/routing-fake", Provides: []kernel.AnyKey{routing.Key},
		Apply: func(c *kernel.Context, _ any) error { return routing.Key.Provide(c, view{f, c}) }})
}

// Compose sets the pillars, each with its default channel.
func (f *Fake) Compose(pillars map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pillars = pillars
}

// Receive sets who receives the class, and err what Targets says beside it.
func (f *Fake) Receive(class notifiers.Class, names []string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targets[class], f.away = slices.Sorted(slices.Values(names)), err
}

// Inventory is empty: the definition registers nothing.
func (*Fake) Inventory() []string { return nil }

type view struct {
	f *Fake
	c *kernel.Context
}

func (v view) ask(ctx context.Context, method string, data string, fn func() error) error {
	v.f.AddTenant(ctx, method, []byte(data))
	leave, ok := v.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return fn()
}

func (v view) Pillar(ctx context.Context, a routing.Ask) (out routing.Route, err error) {
	err = v.ask(ctx, "Pillar", a.Explicit+a.Hint, func() error {
		out, err = routing.Choose(a, Default, func(id string) (string, bool) { channel, ok := v.f.pillars[id]; return channel, ok })
		return err
	})
	return out, err
}

func (v view) Targets(ctx context.Context, class notifiers.Class) (out []string, err error) {
	err = v.ask(ctx, "Targets", string(class), func() error {
		out = slices.Clone(v.f.targets[class])
		return v.f.away
	})
	return out, err
}
