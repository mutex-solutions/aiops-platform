// SPDX-License-Identifier: Apache-2.0

// Package fake is the recording dispatcher of the tools definition (07-c4-plugin-sdk.md section
// 8.1): it keeps the rules that a dispatcher owes, records every call and every audit record, and
// keeps every tool readable. It scrubs what the fake of pii knows. Its limits are fixed: four calls
// of a run and eight of a tenant at once, for which a call waits 200 ms, one second for a call, and
// the breaker of the guard of the fakes. It imports the standard library, sdk/kernel and
// definitions only.
package fake

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/callguard"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/calllog"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	perRun    = 4
	perTenant = 8
	patience  = 200 * time.Millisecond // of a call that finds its run or its tenant at the limit
	deadline  = time.Second
)

// Called is one recorded call of a tool: what it was given for Tenant, and what it answered.
type Called struct {
	Tenant  string
	Request tools.InvokeRequest
	Result  *tools.InvokeResult
	Err     error
}

// Fake records what its plugin does, over every activation. Its own methods act on the current one.
type Fake struct {
	calllog.Log
	pii *piifake.Fake

	mu       sync.Mutex
	cur      *activation
	tools    map[string]tools.Tool // by name, those that have left included
	disabled map[[2]string]bool    // by row and tenant
	denied   map[[2]string]bool    // by actor and permission
	calls    []Called
	records  map[string][]audit.Record // by tenant
	held     map[string]int            // the calls in flight, by run and by tenant
	scrub    error                     // of every scrub
}

// Plugin is the plugin of a fake that no test reaches.
var _, Plugin = New()

// New returns the fake and its plugin, which needs no other definition: every row is enabled for
// each tenant and every actor may read, but where Disable and Deny say otherwise.
func New() (*Fake, kernel.Plugin) { return dispatcher() }

// NewWithTenants is New for a root that has a provider of tenants and authz, which say what is
// enabled, whom a hook reaches and what an actor may do, as for a real dispatcher.
func NewWithTenants() (*Fake, kernel.Plugin) {
	return dispatcher(kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey))
}

func dispatcher(needs ...kernel.Dep) (*Fake, kernel.Plugin) {
	scrub, _ := piifake.New()
	f := &Fake{pii: scrub, tools: map[string]tools.Tool{}, disabled: map[[2]string]bool{}, denied: map[[2]string]bool{},
		records: map[string][]audit.Record{}, held: map[string]int{}}
	return f, kernel.Define(kernel.Plugin{ID: "aiops/tools-fake", Provides: []kernel.AnyKey{tools.Key},
		Inject: append(needs, kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)),
		Apply: func(c *kernel.Context, _ any) error {
			a := &activation{f: f, act: c, tenants: everyRow{f: f}, authz: everyActor{f: f}, caps: tools.PostExecute.Bind(c)}
			if len(needs) > 0 {
				a.tenants, a.authz = tenants.Key.Of(c), tenants.AuthzKey.Of(c)
			}
			a.table = tenants.NewTable[entry](c, tools.Key, a.tenants, oneGeneration{})
			a.gate = tools.PreExecute.Bind(c, a.tenants, oneGeneration{})
			f.mu.Lock()
			f.cur = a
			f.mu.Unlock()
			return tools.Key.Provide(c, registry{a})
		}})
}

// everyRow is the tenants of New: what of it the table and the hooks read.
type everyRow struct {
	tenants.Tenants
	f *Fake
}

func (e everyRow) Enabled(ctx context.Context, id string) bool {
	h, _ := tenants.FromContext(ctx)
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	return h.Tenant() != "" && !e.f.disabled[[2]string{tenants.RowID(id), h.Tenant()}]
}

func (e everyRow) Switch(ctx context.Context, id string) (bool, error) {
	return e.Enabled(ctx, id), nil
}

func (everyRow) Audience(context.Context) ([]kernel.Audience, error) {
	return []kernel.Audience{kernel.Unscoped}, nil
}

// everyActor is the authz of New: what of it the dispatcher asks.
type everyActor struct {
	tenants.Authz
	f *Fake
}

func (e everyActor) Check(_ context.Context, subject string, p tenants.Permission) error {
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	if e.f.denied[[2]string{subject, string(p)}] {
		return tenants.ErrDenied
	}
	return nil
}

// oneGeneration is a composition with a committed generation of no row, so that the gate asks the
// listeners that it finds and expects none.
type oneGeneration struct{ composition.Reader }

func (oneGeneration) Committed(composition.Scope) (composition.Generation, bool) {
	return composition.Generation{Scope: composition.ScopeProcess}, true
}

// Disable makes row not enabled for the tenant, for the fake of New. The row is its composed id,
// and "" is the row that a test mounts with no loader.
func (f *Fake) Disable(row, tenant string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disabled[[2]string{row, tenant}] = true
}

// Deny takes the permission from the actor, for the fake of New.
func (f *Fake) Deny(actor string, p tenants.Permission) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.denied[[2]string{actor, string(p)}] = true
}

// FailScrub has every scrub fail with err from now on, and none after nil.
func (f *Fake) FailScrub(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scrub = err
}

func (f *Fake) current() *activation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// Specs is Registry.Specs of the current activation.
func (f *Fake) Specs(ctx context.Context, r tools.Run) ([]tools.ToolSpec, error) {
	if a := f.current(); a != nil {
		return registry{a}.Specs(ctx, r)
	}
	return nil, kernel.ErrInactive
}

// Invoke is Registry.Invoke of the current activation.
func (f *Fake) Invoke(ctx context.Context, r tools.Run, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	if a := f.current(); a != nil {
		return registry{a}.Invoke(ctx, r, req)
	}
	return nil, kernel.ErrInactive
}

// Registrations is Registry.Inventory of the current activation.
func (f *Fake) Registrations() []tools.Registration {
	if a := f.current(); a != nil {
		return a.table.Inventory()
	}
	return nil
}

// Inventory lists the registered names, sorted.
func (f *Fake) Inventory() []string {
	var out []string
	for _, r := range f.Registrations() {
		out = append(out, r.Name)
	}
	return out
}

// Contribution returns the tool last registered under name, so a test can call it after its fiber is
// released.
func (f *Fake) Contribution(name string) (tools.Tool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tools[name]
	return t, ok
}

// Calls returns every call of a tool so far, in order, of every activation.
func (f *Fake) Calls() []Called {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Records returns the audit records of the tenant so far, in order.
func (f *Fake) Records(tenant string) []audit.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.records[tenant])
}

// Drive calls each operation of each tool of the tenant of ctx once, for the generated two-tenant
// test, with arguments that name the tenant wherever the schema takes a text. An answer that holds
// what another tenant sent fails, as does a tool that is not called.
func (f *Fake) Drive(ctx context.Context) error {
	a := f.current()
	if a == nil {
		return kernel.ErrInactive
	}
	var errs []error
	for _, e := range a.table.All(ctx) {
		for _, args := range examples(e.Value.spec, calllog.Text(ctx)) {
			within, cancel := calllog.Entry(ctx)
			leave, ok := e.Enter()
			if !ok {
				errs = append(errs, fmt.Errorf("the tool %q was not called: %w", e.Name, kernel.ErrInactive))
			} else {
				r, err := e.Value.t.Invoke(within, &tools.InvokeRequest{ID: "driven", Name: e.Name, Args: args})
				said, _ := json.Marshal(r)
				errs = append(errs, calllog.Check(ctx, e.Name, unescape(said)+fmt.Sprint(err)))
				leave()
			}
			cancel()
		}
	}
	return errors.Join(errs...)
}

func unescape(b []byte) string { return strings.ReplaceAll(string(b), `\"`, `"`) }

// examples returns arguments for each operation of a tool: each field with a value of its type, a
// text with text in it, and a field with the name of a time with one.
func examples(s tools.ToolSpec, text string) (out []json.RawMessage) {
	var params struct {
		Properties map[string]struct {
			Type    string
			Enum    []any
			Minimum *float64
		}
	}
	_ = json.Unmarshal(s.Params, &params) // which Check has read
	fields := map[string]any{}
	for name, p := range params.Properties {
		switch {
		case len(p.Enum) > 0:
			fields[name] = p.Enum[0]
		case name == "from" || name == "since":
			fields[name] = "2026-01-01T00:00:00Z"
		case name == "to" || name == "at":
			fields[name] = "2026-01-01T01:00:00Z"
		case p.Type == "string":
			fields[name] = text
		case p.Type == "integer" || p.Type == "number":
			fields[name] = 1
			if p.Minimum != nil {
				fields[name] = *p.Minimum
			}
		}
	}
	ops := s.Operations
	if len(ops) == 0 {
		ops = []tools.Operation{{}}
	}
	for _, o := range ops {
		if o.Name != "" {
			fields["operation"] = o.Name
		}
		args, _ := json.Marshal(fields)
		out = append(out, args)
	}
	return out
}

// entry is a tool with what its registration said.
type entry struct {
	t    tools.Tool
	spec tools.ToolSpec
	opts tools.Options
}

// activation is what one activation of the plugin holds.
type activation struct {
	f       *Fake
	act     *kernel.Context
	tenants tenants.Tenants
	authz   tenants.Authz
	table   *tenants.Table[entry]
	gate    gate.Checker[tools.Call, tools.Verdict]
	caps    kernel.WaterfallDispatcher[tools.Answered, int]
	guard   callguard.Guard
}

// registry is what the plugin provides: the methods of tools.Registry and no other.
type registry struct{ a *activation }

func (r registry) Inventory() []tools.Registration { return r.a.table.Inventory() }

func (r registry) Register(c *kernel.Context, name string, o tools.Options, t tools.Tool) error {
	if t == nil {
		return fmt.Errorf("%w: %q has no tool", tools.ErrSpec, name)
	}
	if err := o.Check(); err != nil {
		return err
	}
	s, err := t.Describe(c.Std())
	if err == nil {
		err = s.Check()
	}
	if err == nil && s.Name != name && name != "" {
		err = fmt.Errorf("%w: it is %q and registers as %q", tools.ErrSpec, s.Name, name)
	}
	if err != nil {
		return err
	}
	return c.Effect(tools.Label(name), func() (kernel.Disposer, error) {
		d, err := r.a.table.Add(c, name, entry{t, s.Offered(), tools.Options{Pillars: slices.Clone(o.Pillars)}})
		if err == nil {
			r.a.f.mu.Lock()
			defer r.a.f.mu.Unlock()
			r.a.f.tools[name] = t
		}
		return d, err
	})
}

// enter takes the lease of a call and checks what every call needs.
func (a *activation) enter(ctx context.Context, r tools.Run) (func(), error) {
	leave, ok := a.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	h, _ := tenants.FromContext(ctx)
	err := cmp.Or(ctx.Err(), r.Check())
	if err == nil && h.Tenant() == "" {
		err = tenants.ErrNoTenant
	}
	if err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

func (r registry) Specs(ctx context.Context, run tools.Run) ([]tools.ToolSpec, error) {
	r.a.f.AddTenant(ctx, "Specs")
	leave, err := r.a.enter(ctx, run)
	if err != nil {
		return nil, err
	}
	defer leave()
	var out []tools.ToolSpec
	for _, e := range r.a.table.All(ctx) {
		ok, err := r.a.offers(ctx, run, e)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, e.Value.spec)
		}
	}
	return out, nil
}

// offers reports whether run is offered e.
func (a *activation) offers(ctx context.Context, run tools.Run, e tenants.Entry[entry]) (bool, error) {
	s := e.Value.spec
	if !run.Gets(e.Name, e.Value.opts) || s.Effects != tools.Read {
		return false, nil
	}
	if run.Actor == tools.PlatformActor {
		if !tenants.Viewer.Allows(s.Permission) {
			return false, nil
		}
	} else if err := a.authz.Check(tenants.LastSeen(ctx), run.Actor, s.Permission); err != nil {
		if errors.Is(err, tenants.ErrDenied) {
			err = nil
		}
		return false, err
	}
	if len(s.Prerequisites) == 0 {
		return true, nil
	}
	leave, ok := e.Enter()
	if !ok {
		return false, nil
	}
	defer leave()
	_, err := e.Value.t.Describe(ctx)
	return err == nil, ctx.Err()
}

func refused(format string, args ...any) *tools.InvokeResult {
	return &tools.InvokeResult{Status: tools.Refused, Body: fmt.Sprintf(format, args...)}
}

func (r registry) Invoke(ctx context.Context, run tools.Run, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	a := r.a
	a.f.AddTenant(ctx, "Invoke", req.Args)
	leave, err := a.enter(ctx, run)
	if err != nil {
		return nil, err
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	call := tools.Call{Run: run.ID, Pillar: run.Pillar, Kind: run.Kind, Actor: run.Actor, Tool: req.Name}
	res, err := a.answer(ctx, run, req, &call)
	if err != nil {
		return nil, err
	}
	limit := tools.MaxOutput
	auds, err := a.tenants.Audience(ctx)
	if err != nil {
		return nil, err
	}
	round := gate.For(ctx, a.tenants)
	for _, to := range auds {
		if limit, err = a.caps.RunWith(round, to, tools.Answered{Call: call, Status: res.Status, Bytes: len(res.Body)},
			func(context.Context, tools.Answered) (int, error) { return limit, nil }); err != nil {
			return nil, err
		}
	}
	a.f.mu.Lock()
	err = a.f.scrub
	a.f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	a.finish(h.Tenant(), res, call, max(tools.MinOutput, min(limit, tools.MaxOutput)))
	a.f.mu.Lock()
	defer a.f.mu.Unlock()
	actor := run.Actor
	if actor == tools.PlatformActor {
		actor = ""
	}
	a.f.records[h.Tenant()] = append(a.f.records[h.Tenant()], audit.Record{Actor: actor, Action: tools.Audited, Object: req.Name,
		Detail: map[string]string{"run": run.ID, "status": string(res.Status), "operation": call.Operation}})
	return res, nil
}

// finish scrubs all that leaves with res and cuts it to most bytes.
func (a *activation) finish(tenant string, res *tools.InvokeResult, call tools.Call, most int) {
	replaced := false
	scrub := func(s string) string {
		out := a.f.pii.Scrub(tenant, s)
		replaced = replaced || out != s
		return out
	}
	res.Body, res.Notes = scrub(res.Body), slices.Clone(res.Notes)
	for i, n := range res.Notes {
		res.Notes[i] = scrub(n)
	}
	if ref := res.Reference; ref != nil {
		ref.Tool, ref.Operation, ref.Query, ref.Link = call.Tool, call.Operation, scrub(ref.Query), scrub(ref.Link)
	}
	res.Finish(most, replaced)
}

// answer refuses the call or makes it. What it returns shares nothing with what the tool keeps.
func (a *activation) answer(ctx context.Context, run tools.Run, req *tools.InvokeRequest, call *tools.Call) (*tools.InvokeResult, error) {
	e, err := a.table.Lookup(ctx, req.Name)
	offered := false
	if err == nil {
		if offered, err = a.offers(ctx, run, e); err != nil {
			return nil, err
		}
	}
	if !offered {
		return refused("This run is not offered a tool %.64q.", req.Name), nil
	}
	s := e.Value.spec
	call.Effects, call.Signal = s.Effects, s.Signal
	if err := s.CheckArgs(req.Args); err != nil {
		return refused("%v", err), nil
	}
	call.Operation = s.Operation(req.Args)
	auds, err := a.tenants.Audience(ctx)
	if err != nil {
		return nil, err
	}
	within, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	if d := a.gate.Check(within, auds, *call); d.Verdict != tools.Allow {
		return refused("A rule of this site does not allow the call."), ctx.Err()
	}
	h, _ := tenants.FromContext(ctx)
	back, ok := a.take(ctx, "run "+run.ID, "tenant "+h.Tenant())
	if !ok {
		return refused("Too many calls are under way. Ask for less at once."), ctx.Err()
	}
	defer back()
	var res *tools.InvokeResult
	made := false
	err = a.guard.Do(ctx, h.Tenant(), cmp.Or(e.Row, e.Name), deadline, e.Std, e.Enter, func(ctx context.Context) error {
		made = true
		r, err := e.Value.t.Invoke(ctx, &tools.InvokeRequest{ID: req.ID, Name: req.Name, Args: slices.Clone(req.Args), Subject: run.Subject})
		a.f.mu.Lock()
		a.f.calls = append(a.f.calls, Called{h.Tenant(), *req, r, err})
		a.f.mu.Unlock()
		if res = tools.Answer(r, err); res.Status.Failure() {
			return res.Err()
		}
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case res != nil:
		return res, nil
	case made:
		return tools.Answer(nil, err), nil
	}
	return &tools.InvokeResult{Status: tools.Unavailable, Body: "The tool is left alone for a moment."}, nil
}

// take takes a place under each name, for which it waits, and returns what gives them back.
func (a *activation) take(ctx context.Context, run, tenant string) (back func(), ok bool) {
	f := a.f
	for end := time.Now().Add(patience); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(time.Millisecond) {
		f.mu.Lock()
		if ok = f.held[run] < perRun && f.held[tenant] < perTenant; ok {
			f.held[run]++
			f.held[tenant]++
		}
		f.mu.Unlock()
		if ok {
			return func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.held[run]--
				f.held[tenant]--
			}, true
		}
	}
	return nil, false
}
