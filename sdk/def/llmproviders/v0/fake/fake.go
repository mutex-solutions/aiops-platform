// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the llmProviders definition. It keeps the guard of
// the contract with fixed policies: it scrubs one text, meters what a provider reports, and
// refuses every call while it is paused. Its guard has fixed limits, per tenant and row: a call may
// take one second, four calls may be in flight and others wait for their place, and three failed
// calls in a row open the breaker, which lets a trial through each 100 ms. It knows one run. It
// imports the standard library, sdk/kernel and definitions.
package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Seed is the text that the fake scrubs, and Scrubbed what a provider sees in its place.
const (
	Seed     = "alice@example.com"
	Scrubbed = "email-7q2k"
)

// The refusals of a call that is not made.
var (
	ErrUnknown  = errors.New("llmproviders fake: no provider of that name")
	ErrPaused   = errors.New("llmproviders fake: the agents are paused")
	ErrWithheld = errors.New("llmproviders fake: the call of the provider is withheld")
)

const (
	deadline   = time.Second
	inFlight   = 4
	breakAfter = 3
	rest       = 100 * time.Millisecond
)

// Registry is a recording llmproviders.Registry over the current activation of its plugin.
type Registry struct {
	calllog.Log

	mu      sync.Mutex
	cur     *activation // nil before an activation
	calls   []Call
	metered []llmproviders.Usage
	paused  bool
}

// Call is one call of a provider, as it got it: Request is a *CompletionRequest, an *EmbedRequest,
// or nil for Models.
type Call struct {
	Tenant  string // of the handle in the context of the call, "" with none
	Name    string
	Method  string
	Request any
}

type activation struct {
	f     *Registry
	c     *kernel.Context
	table map[string]*registered // guarded by f.mu
}

type registered struct {
	c *kernel.Context
	p llmproviders.Provider
	g map[string]*guard // by tenant, guarded by f.mu, of the row: the names of one activation share it
}

type guard struct {
	places chan struct{}
	failed int       // guarded by the registry's mu: the calls that failed in a row
	until  time.Time // the same: when an open breaker lets the next trial through
}

var (
	_ llmproviders.Registry = (*Registry)(nil)
	_ llmproviders.Registry = (*activation)(nil)
)

// New returns an empty registry and the plugin that provides it. Each activation starts with no
// registration and provides a value with the methods of llmproviders.Registry only.
func New() (*Registry, kernel.Plugin) {
	f := &Registry{}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/llmproviders-fake", Provides: []kernel.AnyKey{llmproviders.Key},
		Apply: func(c *kernel.Context, _ any) error {
			a := &activation{f: f, c: c, table: map[string]*registered{}}
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return llmproviders.Key.Provide(c, a)
		}})
}

// Calls returns every call of a provider so far, in order, of every activation.
func (f *Registry) Calls() []Call { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.calls) }

// Metered returns the usage that the providers reported, a call each, in order.
func (f *Registry) Metered() []llmproviders.Usage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.metered)
}

// Pause has every call refused, or no more.
func (f *Registry) Pause(on bool) { f.mu.Lock(); defer f.mu.Unlock(); f.paused = on }

// Contribution returns what is registered under name with the current activation.
func (f *Registry) Contribution(name string) (llmproviders.Provider, bool) {
	if a := f.current(); a != nil {
		if r := a.find(name); r != nil {
			return r.p, true
		}
	}
	return nil, false
}

// Dispatch returns the way in to the provider name: each call is one that the dispatcher makes.
func (f *Registry) Dispatch(name string) llmproviders.Provider { return route{f, name} }

// Drive calls each method of each provider once under ctx, with a prompt that names its tenant,
// and past the guard, which would count the refusals of an upstream that no test serves
// (sdk/testkit/twotenants).
func (f *Registry) Drive(ctx context.Context) error {
	var errs []error
	for _, name := range f.Inventory() {
		p, ok := f.Contribution(name)
		if !ok {
			continue // it left since
		}
		req := &llmproviders.CompletionRequest{Model: "driven", Messages: []llmproviders.Message{{Role: llmproviders.User, Text: calllog.Text(ctx)}}}
		for _, call := range []func(context.Context) (any, error){
			func(ctx context.Context) (any, error) { return p.Complete(ctx, req) },
			func(ctx context.Context) (any, error) {
				var out llmproviders.Collector
				err := p.Stream(ctx, req, &out)
				all, _ := out.Response()
				return all, err
			},
			func(ctx context.Context) (any, error) {
				return p.Embed(ctx, &llmproviders.EmbedRequest{Model: "driven", Input: []string{calllog.Text(ctx)}})
			},
			func(ctx context.Context) (any, error) { return p.Models(ctx) },
		} {
			within, cancel := calllog.Entry(ctx)
			out, err := call(within)
			cancel()
			if errors.Is(err, kernel.ErrInactive) {
				errs = append(errs, fmt.Errorf("the provider %q was not called: %w", name, err))
			}
			errs = append(errs, calllog.Check(ctx, name, fmt.Sprint(out, err)))
		}
	}
	return errors.Join(errs...)
}

func (f *Registry) current() *activation { f.mu.Lock(); defer f.mu.Unlock(); return f.cur }

// Register adds p with the current activation.
func (f *Registry) Register(c *kernel.Context, name string, p llmproviders.Provider) error {
	if a := f.current(); a != nil {
		return a.Register(c, name, p)
	}
	return kernel.ErrInactive
}

// Inventory lists the names registered with the current activation.
func (f *Registry) Inventory() []string {
	if a := f.current(); a != nil {
		return a.Inventory()
	}
	return nil
}

func (a *activation) find(name string) *registered {
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	return a.table[name]
}

func (a *activation) Register(c *kernel.Context, name string, p llmproviders.Provider) error {
	leave, ok := a.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if name == "" || p == nil {
		return llmproviders.ErrName
	}
	r := &registered{c: c, p: p, g: map[string]*guard{}}
	return c.Effect(llmproviders.Label(name), func() (kernel.Disposer, error) {
		a.f.mu.Lock()
		defer a.f.mu.Unlock()
		if a.table[name] != nil {
			return nil, fmt.Errorf("%w: %s", llmproviders.ErrName, name)
		}
		for _, o := range a.table {
			if o.c.Std() == c.Std() {
				r.g = o.g
			}
		}
		a.table[name] = r
		return func(context.Context) error {
			a.f.mu.Lock()
			defer a.f.mu.Unlock()
			delete(a.table, name)
			return nil
		}, nil
	})
}

func (a *activation) Inventory() []string {
	leave, ok := a.c.Enter()
	if !ok {
		return nil
	}
	defer leave()
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	return slices.Sorted(maps.Keys(a.table))
}

// route is the dispatcher's own call path to the provider name.
type route struct {
	f    *Registry
	name string
}

// call makes one call of the provider under the guard of its row.
func (r route) call(ctx context.Context, method string, req any, fn func(context.Context, llmproviders.Provider) (*llmproviders.Usage, error)) error {
	a := r.f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	leave, ok := a.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	to := a.find(r.name)
	if to == nil {
		return ErrUnknown
	}
	r.f.Add(ctx, method)
	h, _ := tenants.FromContext(ctx)
	g := r.f.guardOf(to, h.Tenant())
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	select {
	case g.places <- struct{}{}:
		defer func() { <-g.places }()
	case <-within.Done():
		return fmt.Errorf("%w: %w", ErrWithheld, within.Err())
	}
	done, ok := to.c.Enter()
	if !ok {
		return ErrUnknown
	}
	defer done()
	if err := r.f.admit(g, Call{Tenant: h.Tenant(), Name: r.name, Method: method, Request: req}); err != nil {
		return err
	}
	used, err := func() (used *llmproviders.Usage, err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("the provider %s panicked: %v", r.name, p)
			}
		}()
		return fn(within, to.p)
	}()
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if used != nil {
		r.f.metered = append(r.f.metered, *used)
	}
	var full *llmproviders.Overloaded
	switch {
	case err == nil || errors.As(err, &full) || errors.Is(err, llmproviders.ErrRequest):
		g.failed = 0
	case ctx.Err() == nil:
		g.failed++
		g.until = time.Now().Add(rest)
	}
	return err
}

// guardOf is the guard of the row of r for tenant.
func (f *Registry) guardOf(r *registered, tenant string) *guard {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.g[tenant] == nil {
		r.g[tenant] = &guard{places: make(chan struct{}, inFlight)}
	}
	return r.g[tenant]
}

// admit records the call, or refuses it for the pause or the open breaker.
func (f *Registry) admit(g *guard, call Call) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.paused {
		return ErrPaused
	}
	if g.failed >= breakAfter && time.Now().Before(g.until) {
		return ErrWithheld
	}
	g.until = time.Now().Add(rest) // a trial holds the others back
	f.calls = append(f.calls, call)
	return nil
}

func scrub(s string) string { return strings.ReplaceAll(s, Seed, Scrubbed) }

// clean returns a copy of req with the seed out of all that a model reads.
func clean(req *llmproviders.CompletionRequest) *llmproviders.CompletionRequest {
	out := *req
	out.Messages, out.Tools, out.Stop = slices.Clone(req.Messages), slices.Clone(req.Tools), slices.Clone(req.Stop)
	for i, m := range out.Messages {
		m.Text, m.ToolCalls = scrub(m.Text), slices.Clone(m.ToolCalls)
		for j := range m.ToolCalls {
			m.ToolCalls[j].Arguments = scrub(m.ToolCalls[j].Arguments)
		}
		out.Messages[i] = m
	}
	for i := range out.Tools {
		out.Tools[i].Description, out.Tools[i].Params = scrub(out.Tools[i].Description), []byte(scrub(string(out.Tools[i].Params)))
	}
	for i := range out.Stop {
		out.Stop[i] = scrub(out.Stop[i])
	}
	if req.Answer != nil {
		out.Answer = []byte(scrub(string(req.Answer)))
	}
	return &out
}

func (r route) Complete(ctx context.Context, req *llmproviders.CompletionRequest) (resp *llmproviders.CompletionResponse, err error) {
	req = clean(req)
	err = r.call(ctx, "Complete", req, func(ctx context.Context, p llmproviders.Provider) (*llmproviders.Usage, error) {
		if resp, err = p.Complete(ctx, req); err != nil {
			return nil, err
		}
		return resp.Usage, nil
	})
	return resp, err
}

func (r route) Stream(ctx context.Context, req *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	req = clean(req)
	return r.call(ctx, "Stream", req, func(ctx context.Context, p llmproviders.Provider) (*llmproviders.Usage, error) {
		tap := &tap{to: out}
		err := p.Stream(ctx, req, tap)
		return tap.used, err
	})
}

// tap passes the chunks on and keeps the usage of the last.
type tap struct {
	to   llmproviders.ChunkSink
	used *llmproviders.Usage
}

func (t *tap) Send(k *llmproviders.Chunk) error {
	if k.Usage != nil {
		u := *k.Usage
		t.used = &u
	}
	return t.to.Send(k)
}

func (r route) Embed(ctx context.Context, req *llmproviders.EmbedRequest) (resp *llmproviders.EmbedResponse, err error) {
	in := &llmproviders.EmbedRequest{Model: req.Model, Input: slices.Clone(req.Input)}
	for i := range in.Input {
		in.Input[i] = scrub(in.Input[i])
	}
	err = r.call(ctx, "Embed", in, func(ctx context.Context, p llmproviders.Provider) (*llmproviders.Usage, error) {
		if resp, err = p.Embed(ctx, in); err != nil {
			return nil, err
		}
		return resp.Usage, nil
	})
	return resp, err
}

func (r route) Models(ctx context.Context) (list []llmproviders.Model, err error) {
	err = r.call(ctx, "Models", nil, func(ctx context.Context, p llmproviders.Provider) (*llmproviders.Usage, error) {
		list, err = p.Models(ctx)
		return nil, err
	})
	return list, err
}
