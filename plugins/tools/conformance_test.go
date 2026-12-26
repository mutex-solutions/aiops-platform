// SPDX-License-Identifier: Apache-2.0

package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	toolsrow "github.com/mutex-solutions/aiops-platform/plugins/tools"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const alice = "test#alice" // a viewer of acme and globex

// site is one process with the row over the fakes of what it needs.
type site struct {
	*testing.T
	root    *kernel.Root
	clk     *clockfake.Clock
	leases  *limiterfake.Fake
	tenants *tenantsfake.Fake
	pii     *piifake.Fake
	rows    *compositionfake.Reader
	fiber   *kernel.Fiber
	down    atomic.Pointer[error] // of the audit chain

	reg   tools.Registry
	audit audit.Audit
}

// chain is a provider of audit over the fake, which refuses while down is set.
type chain struct {
	audit.Audit
	s *site
}

func (c chain) Append(ctx context.Context, r audit.Record) error {
	if err := c.s.down.Load(); err != nil {
		return *err
	}
	return c.Audit.Append(ctx, r)
}

// newSite mounts the row with cfg, beside a peer that shares its leases, or none. uncommitted leaves
// the composition without a generation, and authz is a provider of that key in place of the fake.
func newSite(t *testing.T, cfg map[string]any, peer *site, uncommitted bool, authz ...kernel.Plugin) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t)}
	var clk, leases, tens, scrub, rows kernel.Plugin
	s.clk, clk = clockfake.New()
	if s.leases, leases = limiterfake.New(); peer != nil {
		s.leases, leases = peer.leases.Peer()
	}
	if s.tenants, tens = tenantsfake.New(); len(authz) > 0 {
		s.tenants, tens = tenantsfake.NewFor(authz[0])
	}
	s.pii, scrub = piifake.New()
	s.rows, rows = compositionfake.New()
	if !uncommitted {
		s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	}
	kerneltest.Mount(s.root, append(authz, clk, leases, tens, scrub, rows)...)
	for _, tenant := range []string{"acme", "globex"} {
		s.tenants.Bind(tenant, alice, tenants.Viewer)
	}
	_, inner := auditfake.New()
	behind := s.root.Context().Isolate(audit.Key) // of the fake, behind the one that refuses
	for _, p := range []kernel.Plugin{inner, kernel.Define(kernel.Plugin{ID: "test/chain", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.audit = audit.Key.Of(c); return nil }})} {
		if err := behind.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/flaky-chain", Provides: []kernel.AnyKey{audit.Key},
		Apply: func(c *kernel.Context, _ any) error { return audit.Key.Provide(c, audit.Audit(chain{s.audit, s})) }}))
	s.fiber = s.root.Plugin(toolsrow.Plugin, cfg)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(tools.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.reg = tools.Key.Of(c); return nil }}))
	return s
}

// The guard half of the suite runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name. The clock of the site runs
// with the real one.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, map[string]any{"leases": map[string]any{"wait": "2s"}, "guard": map[string]any{"deadline": "5s", "rest": "50ms"}}, nil, false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for last := time.Now(); t.Context().Err() == nil; time.Sleep(time.Millisecond) {
			now := time.Now()
			s.clk.Advance(now.Sub(last))
			last = now
		}
	}()
	t.Cleanup(func() { <-done })
	return conformance.Dispatcher(s.fiber, conformance.Site{Tenants: s.tenants, ScrubFails: s.pii.Fail, Records: func(_ *testing.T, tenant string) []audit.Record {
		return s.records(tenant)
	}}), s.root
}

func (s *site) records(tenant string) (out []audit.Record) {
	s.Helper()
	page, err := s.audit.Export(s.as(tenant), 0, audit.MaxPage)
	if err != nil {
		s.Fatal(err)
	}
	for _, e := range page.Events {
		out = append(out, e.Record)
	}
	return out
}

func (s *site) as(tenant string) context.Context { return tenantsfake.As(s.Context(), tenant) }

func runOf(id string) tools.Run {
	return tools.Run{ID: id, Pillar: "incident", Kind: "investigate", Actor: alice}
}

// probe is a tool with the operation read, which answers as do does.
type probe struct {
	spec *tools.ToolSpec
	mu   sync.Mutex
	do   func(context.Context) (*tools.InvokeResult, error)
	made int
}

func (p *probe) does(do func(context.Context) (*tools.InvokeResult, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.do = do
}

func (p *probe) called() int { p.mu.Lock(); defer p.mu.Unlock(); return p.made }

func (p *probe) Describe(context.Context) (*tools.ToolSpec, error) { return p.spec, nil }

func (p *probe) Invoke(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
	p.mu.Lock()
	p.made++
	do := p.do
	p.mu.Unlock()
	if do == nil {
		return &tools.InvokeResult{Body: "read"}, nil
	}
	return do(ctx)
}

// adds mounts a tool of the pillar incident as the row id, "" for none.
func (s *site) adds(name, id string) *probe {
	s.Helper()
	p := &probe{spec: &tools.ToolSpec{Name: name, Description: "Reads.", Params: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`), Effects: tools.Read}}
	at := s.root.Context()
	if id != "" {
		at = at.Intercept(composition.Key, composition.RowInfo{ID: id})
	}
	if err := at.Plugin(kernel.Define(kernel.Plugin{ID: "test/tool-" + name, Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		return tools.Key.Of(c).Register(c, name, tools.Options{Pillars: []string{"incident"}}, p)
	}}), nil).Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	return p
}

func (s *site) invoke(ctx context.Context, run, name string) (*tools.InvokeResult, error) {
	return s.reg.Invoke(ctx, runOf(run), &tools.InvokeRequest{Name: name, Args: json.RawMessage(`{"q":"SECRET"}`)})
}

// ends fails the test unless a call for acme ends as want.
func (s *site) ends(run, name string, want tools.Status) *tools.InvokeResult {
	s.Helper()
	r, err := s.invoke(s.as("acme"), run, name)
	if err != nil || r.Status != want {
		s.Fatalf("the call of %s = %+v, %v; want %s", name, r, err, want)
	}
	return r
}

// line is a record as text, its detail sorted.
func line(r audit.Record) string {
	out := fmt.Sprintf("%s %s %s", r.Actor, r.Action, r.Object)
	for _, k := range slices.Sorted(maps.Keys(r.Detail)) {
		out += " " + k + "=" + r.Detail[k]
	}
	return out
}
