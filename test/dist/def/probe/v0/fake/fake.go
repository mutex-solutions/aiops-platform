// SPDX-License-Identifier: Apache-2.0

// Package fake provides probe in process, for a test of a plugin that injects it: Echo
// answers with the msg it is given, and Listen puts the listener on the chain of its hook,
// which Dispatch runs. Its value also has the wire forms of the root package of sdk/remote
// through the kernel side of probe, so that the proxy serves the callbacks and the
// listeners of a remote plugin through it, as suites/runtime-remote.test does at step 4
// for a definition marked callback (ADR-044 decision 32).
package fake

import (
	"context"
	"fmt"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

// Probe is the fake provider of probe and the owner of its hooks.
type Probe struct {
	mu    sync.Mutex
	hooks map[*kernel.Event[string]]kernel.EventDispatcher[string]
}

// New returns the fake and the plugin that provides probe. Each call returns a new plugin
// value.
func New() (*Probe, kernel.Plugin) {
	f := &Probe{}
	return f, kernel.Define(kernel.Plugin{
		ID:       "aiops-test/probe-fake",
		Provides: []kernel.AnyKey{probe.Key},
		Apply: func(c *kernel.Context, _ any) error {
			f.mu.Lock()
			f.hooks = map[*kernel.Event[string]]kernel.EventDispatcher[string]{probe.Seen: probe.Seen.Bind(c), probe.Signed: probe.Signed.Bind(c), probe.Raw: probe.Raw.Bind(c)}
			f.mu.Unlock()
			return probe.Key.Provide(c, value{})
		},
	})
}

// Dispatch runs the chain of hook on msg, until a listener
// answers, as a gate does, and returns that answer.
func (f *Probe) Dispatch(ctx context.Context, hook *kernel.Event[string], msg string) (any, error) {
	f.mu.Lock()
	d := f.hooks[hook]
	f.mu.Unlock()
	return d.Bail(ctx, kernel.Unscoped, msg)
}

// Inventory is empty: a listener leaves the chain with its fiber.
func (*Probe) Inventory() []string { return nil }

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
