// SPDX-License-Identifier: Apache-2.0

// Package probeprovider is the provider of the key probe of the test definition marked
// callback in the test distribution (ADR-063 decision 51, its note of 2026-12-05). Its
// value answers Echo with the msg that it is given, puts listeners on the chains of the
// hooks of probe, which it owns and dispatches, and implements the wire forms of the
// root package of sdk/remote, through which the proxy serves the callbacks and the
// listeners of a remote plugin (the owner answers of 2026-12-05 on group 2, answer G2-Q7,
// under ADR-041 decision 35). No shipped distribution links it.
package probeprovider

import (
	"context"
	"fmt"
	"sync"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

// ID is the plugin id.
const ID = "aiops-test/probe-provider"

// Provider is the provider of probe and the owner of its hooks, which a test
// dispatches.
type Provider struct {
	mu    sync.Mutex
	hooks map[*kernel.Event[string]]kernel.EventDispatcher[string]
}

// New returns the plugin, as the table of the test distribution holds it.
func New() kernel.Plugin {
	_, p := Dispatching()
	return p
}

// Dispatching returns the provider and its plugin, for a test that dispatches the hooks.
// Each call returns a new plugin value.
func Dispatching() (*Provider, kernel.Plugin) {
	p := &Provider{}
	return p, kernel.Define(kernel.Plugin{ID: ID, Provides: []kernel.AnyKey{probe.Key}, Apply: func(c *kernel.Context, _ any) error {
		p.mu.Lock()
		p.hooks = map[*kernel.Event[string]]kernel.EventDispatcher[string]{probe.Seen: probe.Seen.Bind(c), probe.Signed: probe.Signed.Bind(c), probe.Raw: probe.Raw.Bind(c)}
		p.mu.Unlock()
		return probe.Key.Provide(c, value{})
	}})
}

// Dispatch runs the chain of hook on msg until a listener
// answers, as a gate does, and returns that answer. A listener of a remote plugin calls
// its instance under the deadline of ctx (ADR-041 decision 16).
func (p *Provider) Dispatch(ctx context.Context, hook *kernel.Event[string], msg string) (any, error) {
	p.mu.Lock()
	d := p.hooks[hook]
	p.mu.Unlock()
	return d.Bail(ctx, kernel.Unscoped, msg)
}

// Served is the definition probe as the proxy may serve it (answers G2-QA and G2-Q7):
// its key, the hooks at each of their stages, and the value of the key, which this
// plugin provides.
func Served() aiopsremote.Callback {
	return aiopsremote.Callback{Definition: "probe", Need: kernel.Need(probe.Key), Want: kernel.Want(probe.Key),
		Hooks: []kernel.HookUse{probe.Seen.Use("early"), probe.Seen.Use("late"), probe.Signed.Use(kernel.DefaultStage), probe.Raw.Use(kernel.DefaultStage)},
		Of:    func(c *kernel.Context) any { return probe.Key.Of(c) }}
}

type value struct{}

func (value) Echo(_ context.Context, msg string) (string, error) { return msg, nil }

func (value) Listen(c *kernel.Context, hook *kernel.Event[string], stage string, fn probe.Listener) error {
	hook.On(c, stage, func(ctx context.Context, msg string) (any, error) {
		answer, err := fn(ctx, msg)
		if answer == "" {
			return nil, err // no answer lets the chain go on
		}
		return answer, err
	})
	return nil
}

// ServeCallback is the wire method of a callback of probe.
func (v value) ServeCallback(ctx context.Context, method string, payload, _ []byte) ([]byte, error) {
	return wire.ServeCallback(ctx, v, method, payload)
}

// ServeListen is the wire form of the listen method of probe, on its hooks.
func (v value) ServeListen(c *kernel.Context, hook, stage string, call func(ctx context.Context, method string, in, out any) error) error {
	for _, h := range []*kernel.Event[string]{probe.Seen, probe.Signed, probe.Raw} {
		if h.Name() == hook {
			return v.Listen(c, h, stage, wire.Listener(call))
		}
	}
	return fmt.Errorf("probe owns no hook %q", hook)
}
