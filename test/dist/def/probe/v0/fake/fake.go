// SPDX-License-Identifier: Apache-2.0

// Package fake provides probe in process, for a test of a plugin that injects it: Echo
// answers with the msg it is given, and Listen puts the listener on the chain of its hook,
// which Dispatch runs.
package fake

import (
	"context"
	"sync"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
)

// Probe is the fake provider of probe and the owner of its two hooks.
type Probe struct {
	mu           sync.Mutex
	seen, signed kernel.EventDispatcher[string]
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
			f.seen, f.signed = probe.Seen.Bind(c), probe.Signed.Bind(c)
			f.mu.Unlock()
			return probe.Key.Provide(c, value{})
		},
	})
}

// Dispatch runs the chain of hook, probe.Seen or probe.Signed, on msg, until a listener
// answers, as a gate does, and returns that answer.
func (f *Probe) Dispatch(ctx context.Context, hook *kernel.Event[string], msg string) (any, error) {
	f.mu.Lock()
	d := f.seen
	if hook == probe.Signed {
		d = f.signed
	}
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
