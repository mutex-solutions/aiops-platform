// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/scopetest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Mount mounts the provider under test on a root of its own over an empty store that no
// other test uses, since Drained() looks at the whole of it.
type Mount func(t *testing.T) *Env

// Env is one mounted provider with what the cases need around it.
type Env struct {
	Provider *Provider
	// Consumer mounts a row of one of the plugins below, under the artifact origin or alone.
	Consumer func(t *testing.T, plugin, origin string) *Consumer
	// Purge asks the reconciler that the provider declared for the objects of scope and of
	// the tenant of ctx to be dropped.
	Purge func(ctx context.Context, scope string) error
}

// The plugins that use blob. The ID of One begins that of Two. Pack is instantiable: its
// rows mount under artifacts.
const (
	One  = "conformance/one"
	Two  = "conformance/one-more"
	Pack = "conformance/pack"
)

// Consumer is one mounted row that uses blob.
type Consumer struct {
	Context *kernel.Context
	Blob    blob.Blob
}

// Site is what surrounds a provider on a root: the rows that use it, each with its entry
// and its origin, and a durable that keeps the reconciler of blob.
type Site struct {
	root    *kernel.Root
	scopes  *scopetest.Scopes
	plugins map[string]kernel.Plugin

	once       sync.Once
	declared   chan struct{} // closed once reconciler is set
	reconciler durable.Reconciler
}

// NewSite prepares root, on which nothing else provides loader.Key.
func NewSite(t *testing.T, root *kernel.Root) *Site {
	s := &Site{root: root, scopes: scopetest.New(t, root), plugins: map[string]kernel.Plugin{}, declared: make(chan struct{})}
	for _, id := range []string{One, Two, Pack} {
		s.plugins[id] = kernel.Define(kernel.Plugin{ID: id})
	}
	return s
}

// Table answers for the rows of the site, and for any other entry as the provider own.
func (s *Site) Table(own string) func(kernel.Entry, string) (launch.ModuleInfo, bool) {
	return s.scopes.Table(own, blob.Key.Name())
}

// Consumer is Env.Consumer.
func (s *Site) Consumer(t *testing.T, plugin, origin string) *Consumer {
	t.Helper()
	c := &Consumer{}
	c.Context, c.Blob = scopetest.Mount(s.scopes, blob.Key, s.plugins[plugin], origin)
	return c
}

// Durable is a plugin that provides durable and keeps the reconciler of blob for Purge.
func (s *Site) Durable() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/durable", Provides: []kernel.AnyKey{durable.Key},
		Apply: func(c *kernel.Context, _ any) error { return durable.Key.Provide(c, recorder{s: s}) }})
}

// Purge is Env.Purge through the reconciler that Durable keeps.
func (s *Site) Purge(ctx context.Context, scope string) error {
	select {
	case <-s.declared:
		return s.reconciler(ctx, durable.OpPurge, scope)
	case <-time.After(10 * time.Second):
		return errors.New("conformance: the provider declared no reconciler of blob")
	}
}

type recorder struct {
	durable.Durable // no other method is called
	s               *Site
}

func (r recorder) Declare(_ *kernel.Context, kind durable.Kind, fn durable.Reconciler) error {
	if kind != durable.KindBlob {
		return errors.New("conformance: a provider of blob declares the kind blob")
	}
	r.s.once.Do(func() { r.s.reconciler = fn; close(r.s.declared) })
	return nil
}

// Provider is the mounted provider under test.
type Provider struct {
	root    *kernel.Root
	fiber   *kernel.Fiber
	drained *launchfake.Registration
}

// Provider mounts p with cfg and waits for it. launcher is the fake that p registers its
// Drained() with.
func (s *Site) Provider(t *testing.T, launcher *launchfake.Launcher, p kernel.Plugin, cfg any) *Provider {
	t.Helper()
	out := &Provider{root: s.root, drained: launcher.Registration()}
	out.fiber = s.root.Plugin(p, cfg)
	deftest.Active(t, out.fiber)
	return out
}

// Drained asks the function that the provider registered, also after it left.
func (p *Provider) Drained(ctx context.Context) (bool, error) { return p.drained.Drained(ctx) }

// Disposed disposes the provider and returns what Drained() answered in the disposer of its
// registration, where the launcher asks it: what the provider opened later is closed by then.
func (p *Provider) Disposed(t *testing.T) (bool, error) {
	t.Helper()
	deftest.Dispose(t, p.root, p.fiber)
	return p.drained.Disposed()
}
