// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	"github.com/mutex-solutions/aiops-platform/plugins/limiter"
	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	toolsrow "github.com/mutex-solutions/aiops-platform/plugins/tools"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// toolStateful are the rows with a schema on the way of a call of a tool, beside secrets.
var toolStateful = []kernel.Plugin{kvpostgres.Plugin, jobsqueue.Plugin, eventsoutbox.Plugin, auditchain.Plugin, limiter.Plugin}

// toolProcess is one process with the dispatcher of the tools over the real rows of sql, audit,
// limiter, secrets and pii. The tenants with their roles and the composition are fakes.
type toolProcess struct {
	*secretsSite
	fiber *kernel.Fiber
	reg   tools.Registry
	audit audit.Audit
}

func newToolProcess(t *testing.T, s *secretsSite, deadline string) *toolProcess {
	t.Helper()
	p := &toolProcess{secretsSite: s}
	kerneltest.Mount(s.root, clock.Plugin)
	s.launcher.ModulesFn = func() (linked []launch.ModuleInfo) { // whose kinds jobs-queue works
		for _, p := range toolStateful {
			linked = append(linked, moduleOf(t, p))
		}
		return linked
	}
	// The row of secrets waits for the real chain.
	if err := errors.Join(s.chain.Dispose(t.Context()), s.chain.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		plugin kernel.Plugin
		cfg    map[string]any
	}{{kvpostgres.Plugin, nil}, {jobsqueue.Plugin, nil}, {eventsoutbox.Plugin, nil}, {auditchain.Plugin, map[string]any{"sealEvery": never}}, {limiter.Plugin, nil}, {piipseudonym.Plugin, nil},
		{toolsrow.Plugin, map[string]any{"leases": map[string]any{"wait": "2s"}, "guard": map[string]any{"deadline": deadline, "rest": "50ms"}}}} {
		p.fiber = s.mount(row.plugin, row.cfg, moduleOf(t, row.plugin))
	}
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/reader", Inject: []kernel.Dep{kernel.Need(tools.Key), kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { p.reg, p.audit = tools.Key.Of(c), audit.Key.Of(c); return nil }}))
	return p
}

// records returns what the row wrote to the chain of the tenant.
func (p *toolProcess) records(t *testing.T, tenant string) (out []audit.Record) {
	t.Helper()
	page, err := p.audit.Export(tenantsfake.As(t.Context(), tenant), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if e.Plugin == toolsrow.ID {
			out = append(out, e.Record)
		}
	}
	return out
}

// TestToolsSuiteOnDSN is the guard half of the suite of tools on the row, over the real rows of all
// that it injects but the tenants.
func TestToolsSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) { // for the listeners of the hooks
		return
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		p := newToolProcess(t, newSecretsSite(t, toolStateful...), "5s")
		return conformance.Dispatcher(p.fiber, conformance.Site{Tenants: p.directory, Records: p.records}), p.root
	})
}

// heldTool answers once its test lets it, with every identifier that the scrub knows.
type heldTool struct {
	entered, release chan struct{}
}

const heldName = "held"

func (heldTool) Describe(context.Context) (*tools.ToolSpec, error) {
	return &tools.ToolSpec{Name: heldName, Description: "Reads late.", Params: json.RawMessage(`{"type":"object"}`), Effects: tools.Read}, nil
}

func (h heldTool) Invoke(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
	h.entered <- struct{}{}
	select {
	case <-h.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var body strings.Builder
	for seed := range piifake.Seeds() {
		body.WriteString("Bearer " + seed + "\n")
	}
	return &tools.InvokeResult{Body: body.String()}, nil
}

// TestToolsTwoReplicasOnDSN: a run whose harness is served by two processes has its four calls at
// once over both, one more is refused in either, and the chain of the tenant has a record of each.
func TestToolsTwoReplicasOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	one := newToolProcess(t, newSecretsSite(t, toolStateful...), "1m")
	s := one.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(s.root, rows)
	two := newToolProcess(t, s, "1m")
	h := heldTool{make(chan struct{}, 8), make(chan struct{})}
	processes := []*toolProcess{one, two}
	for _, p := range processes {
		kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/held", Inject: []kernel.Dep{kernel.Need(tools.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				return tools.Key.Of(c).Register(c, heldName, tools.Options{Pillars: []string{"incident"}}, h)
			}}))
	}
	call := func(p *toolProcess) (*tools.InvokeResult, error) {
		ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), "acme"), time.Minute)
		defer cancel()
		return p.reg.Invoke(ctx, tools.Run{ID: "r-1", Pillar: "incident", Kind: "investigate", Actor: tools.PlatformActor}, &tools.InvokeRequest{Name: heldName, Args: json.RawMessage(`{}`)})
	}
	const most = 4
	answers := make(chan string, most)
	for i := range most {
		go func() {
			r, err := call(processes[i%2])
			if err != nil {
				answers <- err.Error()
				return
			}
			answers <- string(r.Status) + " " + r.Body
		}()
		select {
		case <-h.entered:
		case <-time.After(time.Minute):
			t.Fatalf("the call %d of a run did not reach the tool: %q", i+1, <-answers)
		}
	}
	for i, p := range processes {
		if r, err := call(p); err != nil || r.Status != tools.Refused {
			t.Errorf("a fifth call of the run in the process %d = %+v, %v; want it refused", i+1, r, err)
		}
	}
	close(h.release)
	for range most {
		got := <-answers
		if !strings.HasPrefix(got, "ok ") {
			t.Errorf("a call within the limit ends as %q", got)
		}
		for seed := range piifake.Seeds() {
			if strings.Contains(got, seed) {
				t.Errorf("an answer holds the identifier %q", seed)
			}
		}
	}
	var held int
	if err := one.admin.QueryRow(t.Context(), `SELECT coalesce(sum(held), 0) FROM limiter.tenant_lease WHERE name LIKE 'tools/%'`).Scan(&held); err != nil || held != 0 {
		t.Errorf("after the calls %d places are held, %v", held, err)
	}
	var ends []string
	for _, r := range one.records(t, "acme") {
		ends = append(ends, fmt.Sprintf("%s %s %s", r.Detail["run"], r.Object, r.Detail["status"]))
	}
	slices.Sort(ends)
	if want := []string{"r-1 held ok", "r-1 held ok", "r-1 held ok", "r-1 held ok", "r-1 held refused", "r-1 held refused"}; !slices.Equal(ends, want) {
		t.Errorf("the chain of the tenant says %q, want %q", ends, want)
	}
}
