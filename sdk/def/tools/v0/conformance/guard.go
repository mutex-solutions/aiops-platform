// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// alice is a viewer of acme and of globex, and mallory holds nothing.
const (
	alice   = "conformance#alice"
	mallory = "conformance#mallory"
	pillar  = "incident"
)

// The most calls that one run and one tenant have under way at once (ADR-053 decision 10).
const (
	perRun    = 4
	perTenant = 8
)

const params = `{"type":"object","additionalProperties":false,"required":["operation"],"properties":{
	"operation":{"type":"string","enum":["look","list"]},"q":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":50}}}`

// look and list are calls that fit params.
const (
	look = `{"operation":"look","q":"up"}`
	list = `{"operation":"list","limit":5}`
)

func specOf(name string) *tools.ToolSpec {
	return &tools.ToolSpec{Name: name, Description: "Reads " + name + ".", Params: json.RawMessage(params), Effects: tools.Read, Signal: tools.Logs, Dialect: "none", ScopeNote: "The suite",
		Operations: []tools.Operation{{Name: "look"}, {Name: "list", Needs: []string{"limit"}}}}
}

func runOf(id string) tools.Run {
	return tools.Run{ID: id, Pillar: pillar, Kind: "investigate", Actor: alice}
}

// guarded are the cases of the guard that every dispatcher keeps around a contribution. Each call is
// of a run of its own, so that the limit of a run does not stand before that of the row.
func guarded() (out []check) {
	for _, c := range deftest.GuardCases {
		out = append(out, check{"tools/guard-" + c.Name, func(e *env) {
			names := []string{"a", "b"}
			var calls atomic.Int32
			c.Run(deftest.Guarded{Fail: e.fail, Mount: func(do func(context.Context) error) *kernel.Fiber {
				f, _ := e.does(names[0], func(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
					return &tools.InvokeResult{Body: "read"}, do(ctx)
				})
				names = names[1:]
				return f
			}, Call: func(ctx context.Context, tenant string, second bool) error {
				r, err := e.reg.Invoke(tenantsfake.As(ctx, tenant), runOf(fmt.Sprint("r", calls.Add(1))), &tools.InvokeRequest{Name: map[bool]string{false: "a", true: "b"}[second], Args: json.RawMessage(look)})
				if err != nil {
					return err
				}
				return r.Err()
			}}, e.t.Context())
		}})
	}
	return out
}

var guards = append(guarded(), []check{
	{"tools/guard-register", func(e *env) {
		fa, _ := e.adds("a")
		fb, _ := e.adds("b")
		la, _ := fa.Effects(e.t.Context())
		lb, _ := fb.Effects(e.t.Context())
		if !slices.Contains(la, tools.Label("a")) || slices.Contains(la, tools.Label("b")) || !slices.Contains(lb, tools.Label("b")) {
			e.fail("each registration is not an effect of its own fiber: a holds %v, b holds %v", la, lb)
		}
		note := specOf("note")
		note.ScopeNote = "two\nlines"
		unchecked := specOf("unchecked")
		unchecked.Operations, unchecked.Params = nil, json.RawMessage(`{"type":"object","properties":{"a":{"type":"string","format":"date-time"}}}`)
		for what, c := range map[string]struct {
			name string
			o    tools.Options
			t    tools.Tool
			want error
		}{
			"no name": {"", tools.Options{}, &sink{spec: specOf("a")}, tenants.ErrName}, "a name that is taken": {"a", tools.Options{}, &sink{spec: specOf("a")}, tenants.ErrName},
			"no tool": {"none", tools.Options{}, nil, tools.ErrSpec}, "the name of another": {"c", tools.Options{}, &sink{spec: specOf("d")}, tools.ErrSpec},
			"a scope note of two lines": {"note", tools.Options{}, &sink{spec: note}, tools.ErrSpec}, "a rule that nobody checks": {"unchecked", tools.Options{}, &sink{spec: unchecked}, tools.ErrSpec},
			"a pillar twice": {"c", tools.Options{Pillars: []string{"x", "x"}}, &sink{spec: specOf("c")}, tools.ErrOptions},
		} {
			f := e.root.Plugin(files(c.name, c.o, c.t), nil)
			err := f.Await(e.t.Context())
			if st, _ := f.State(e.t.Context()); st != kernel.Failed || !errors.Is(err, c.want) {
				e.fail("Register with %s = %v, want %v", what, err, c.want)
			}
		}
		if got := e.names(); !slices.Equal(got, []string{"a", "b"}) {
			e.fail("after refused registrations Inventory = %v, want a and b", got)
		}
	}},
	{"tools/guard-offered", func(e *env) {
		// The tool set of the group and the rows that name the pillar, in the order of the names.
		e.files("zeta", tools.Options{Pillars: []string{"other", pillar}}, &sink{spec: specOf("zeta")})
		e.files("beta", tools.Options{Pillars: []string{"other"}}, &sink{spec: specOf("beta")})
		e.files("alpha", tools.Options{}, &sink{spec: specOf("alpha")})
		run := runOf("r-1")
		run.Tools = []string{"alpha", "nobody"}
		e.offers("acme", run, "alpha", "zeta")
		run.Tools = nil
		e.offers("acme", run, "zeta")
		run.Pillar = "third"
		e.offers("acme", run)
		specs, err := e.reg.Specs(as(e.t, "acme"), runOf("r-1"))
		if want := specOf("zeta").Offered(); err != nil || !reflect.DeepEqual(specs, []tools.ToolSpec{want}) || !strings.Contains(specs[0].Description, "list needs limit") {
			e.fail("Specs = %+v, %v; want %+v, whose description says what each operation needs", specs, err, want)
		}
	}},
	{"tools/guard-subject", func(e *env) {
		// A tool learns what the run is about from the registry, and nothing of what the caller wrote there.
		var got []string
		e.does("a", func(_ context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
			got = append(got, req.Subject)
			return &tools.InvokeResult{Body: "read"}, nil
		})
		for _, subject := range []string{"incident:i-1", ""} {
			run := runOf("r-1")
			run.Subject = subject
			req := &tools.InvokeRequest{Name: "a", Args: json.RawMessage(look), Subject: "incident:i-2"}
			if r, err := e.reg.Invoke(as(e.t, "acme"), run, req); err != nil || r.Status != tools.OK || req.Subject != "incident:i-2" {
				e.fail("Invoke = %+v, %v, and the request of the caller is %+v", r, err, req)
			}
		}
		if want := []string{"incident:i-1", ""}; !slices.Equal(got, want) {
			e.fail("the tool was told of the subjects %q, want %q", got, want)
		}
	}},
	{"tools/guard-permission", func(e *env) {
		// A tool that the actor may not use is absent, and a call of it reaches nothing.
		_, s := e.adds("view")
		act := specOf("act")
		act.Permission = tenants.IncidentsAct
		_, sa := e.files("act", tools.Options{Pillars: []string{pillar}}, &sink{spec: act})
		e.site.Tenants.Bind("acme", "conformance#bob", tenants.Operator)
		run := runOf("r-1")
		e.offers("acme", run, "view")
		e.refused("acme", run, "act", look)
		for actor, want := range map[string][]string{mallory: nil, "conformance#bob": {"act", "view"}, tools.PlatformActor: {"view"}} {
			run.Actor = actor
			e.offers("acme", run, want...)
		}
		run.Actor = "conformance#bob"
		e.offers("globex", run) // a role is of one tenant
		run.Actor = mallory
		e.refused("acme", run, "view", look)
		e.got(s, 0)
		e.got(sa, 0)
	}},
	{"tools/guard-write", func(e *env) {
		w := specOf("write")
		w.Effects = tools.Write
		_, s := e.files("write", tools.Options{Pillars: []string{pillar}}, &sink{spec: w})
		var asked atomic.Int32
		e.listens(func(context.Context, tools.Call) (tools.Verdict, error) { asked.Add(1); return tools.Allow, nil })
		for _, kind := range []string{"investigate", "ask"} {
			for _, actor := range []string{alice, tools.PlatformActor} {
				run := tools.Run{ID: "r-1", Pillar: pillar, Kind: kind, Actor: actor, Tools: []string{"write"}}
				e.offers("acme", run)
				e.refused("acme", run, "write", look)
			}
		}
		e.got(s, 0)
	}},
	{"tools/guard-prerequisites", func(e *env) {
		p := specOf("oncall")
		p.Prerequisites = []string{"An on-call provider is registered for the tenant"}
		s := &sink{spec: p, lacks: map[string]bool{"globex": true}}
		e.files("oncall", tools.Options{Pillars: []string{pillar}}, s)
		e.offers("acme", runOf("r-1"), "oncall")
		e.offers("globex", runOf("r-2"))
		e.refused("globex", runOf("r-2"), "oncall", look)
		e.got(s, 0)
		e.invokes("acme", runOf("r-1"), "oncall", look)
	}},
	{"tools/guard-arguments", func(e *env) {
		_, s := e.adds("a")
		for args, want := range map[string]string{
			``: "object", `[]`: "object", `{"q":"up"}`: "operation", `{"operation":"drop"}`: "operation", `{"operation":"list"}`: "limit", `{"operation":"list","limit":51}`: "50",
			`{"operation":"look","tenant":"globex"}`: "tenant", `{"operation":"look","q":7}`: "q",
		} {
			if r := e.refused("acme", runOf("r-1"), "a", args); !strings.Contains(r.Body, want) {
				e.fail("the refusal of the arguments %s says %q, and not what is wrong: %s", args, r.Body, want)
			}
		}
		e.refused("acme", runOf("r-1"), "nobody", look)
		e.got(s, 0)
		e.invokes("acme", runOf("r-1"), "a", list)
		if got := e.got(s, 1)[0]; got.tenant != "acme" || got.req.Name != "a" || got.req.ID != "call-1" || string(got.req.Args) != list {
			e.fail("the tool got %+v for %s, want the call as it was made", got.req, got.tenant)
		}
	}},
	{"tools/guard-gate", func(e *env) {
		_, s := e.adds("a")
		var verdict atomic.Value
		verdict.Store(tools.Deny)
		var asked atomic.Value
		e.listens(func(_ context.Context, c tools.Call) (tools.Verdict, error) {
			asked.Store(c)
			if v := verdict.Load().(tools.Verdict); v != "" {
				return v, nil
			}
			return tools.Allow, errors.New("conformance: the listener fails")
		})
		e.refused("acme", runOf("r-1"), "a", list)
		want := tools.Call{Run: "r-1", Pillar: pillar, Kind: "investigate", Actor: alice, Tool: "a", Operation: "list", Effects: tools.Read, Signal: tools.Logs}
		if got := asked.Load(); got != want {
			e.fail("the listener was asked with %+v, want %+v", got, want)
		}
		verdict.Store(tools.Verdict(""))
		e.refused("acme", runOf("r-1"), "a", list)
		e.got(s, 0)
		verdict.Store(tools.Allow)
		e.invokes("acme", runOf("r-1"), "a", list)
		e.got(s, 1)
	}},
	{"tools/guard-gate-tree", func(e *env) {
		// A listener in the tree of a tenant has a say in the calls of that tenant alone.
		_, s := e.adds("a")
		e.active(e.tree("globex").Plugin(listener(func(context.Context, tools.Call) (tools.Verdict, error) { return tools.Deny, nil }), nil), "the listener in the tree of globex")
		e.invokes("acme", runOf("r-1"), "a", look)
		e.refused("globex", runOf("r-2"), "a", look)
		e.got(s, 1)
	}},
	{"tools/guard-output", func(e *env) {
		body := strings.Repeat("a line of the log, é\n", 2000)
		e.says("a", &tools.InvokeResult{Body: body, Notes: []string{"The store had more."}})
		r := e.invokes("acme", runOf("r-1"), "a", look)
		if len(r.Body) > tools.MaxOutput || len(r.Body) < tools.MaxOutput/2 || !utf8.ValidString(r.Body) || !strings.HasPrefix(body, r.Body[:1000]) {
			e.fail("the model sees %d bytes of an answer of %d, want %d at most", len(r.Body), len(body), tools.MaxOutput)
		}
		if !strings.Contains(r.Body, "The store had more.") || !strings.Contains(r.Body, fmt.Sprint(len(body))) || r.Notes != nil {
			e.fail("an answer that is cut does not end with what is missing: %q", r.Body[len(r.Body)-200:])
		}
		if !strings.HasPrefix(r.Whole, body) {
			e.fail("the whole of an answer that is cut is %d bytes, want %d", len(r.Whole), len(body))
		}
	}},
	{"tools/guard-post-execute", func(e *env) {
		// A listener lowers the cap and raises it never, and learns no text.
		e.says("a", &tools.InvokeResult{Body: strings.Repeat("a line of a log.\n", 2400)})
		var limit atomic.Int32
		var asked atomic.Value
		e.mount(caps(func(_ context.Context, a tools.Answered, next kernel.Next[int]) (int, error) {
			asked.Store(a)
			most, err := next()
			if n := int(limit.Load()); n != 0 {
				most = n
			}
			return most, err
		}))
		for set, want := range map[int]int{0: tools.MaxOutput, 4 << 10: 4 << 10, 1 << 20: tools.MaxOutput, -1: tools.MinOutput} {
			limit.Store(int32(set))
			if r := e.invokes("acme", runOf("r-1"), "a", list); len(r.Body) > want || len(r.Body) < want/2 {
				e.fail("with the cap %d of a listener the model sees %d bytes, want %d at most and not far below", set, len(r.Body), want)
			}
		}
		if got := asked.Load().(tools.Answered); got.Tool != "a" || got.Operation != "list" || got.Run != "r-1" || got.Status != tools.OK || got.Bytes != 2400*17 {
			e.fail("the listener was asked with %+v", got)
		}
		// A row that is off for the tenant has no say in its calls.
		limit.Store(0)
		e.site.Tenants.Disable("off", "acme")
		deftest.Active(e.t, e.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "off"}).Plugin(caps(func(context.Context, tools.Answered, kernel.Next[int]) (int, error) {
			return tools.MinOutput, nil
		}), nil))
		if on, off := e.invokes("globex", runOf("r-2"), "a", list), e.invokes("acme", runOf("r-3"), "a", list); len(on.Body) > tools.MinOutput || len(off.Body) <= tools.MinOutput {
			e.fail("a row that is off for acme gives it %d bytes, and globex %d; want the cap of the row for globex alone", len(off.Body), len(on.Body))
		}
	}},
	{"tools/guard-scrub", func(e *env) {
		seeds := slices.Sorted(maps.Keys(piifake.Seeds()))
		all := "Bearer " + strings.Join(seeds, "\nBearer ")
		fails := errors.New(all)
		answers := map[string]func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error){
			"served": func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Body: all, Notes: []string{all}, Reference: &tools.Reference{Tool: all, Operation: all, Query: all, Link: "https://example.com/?q=" + all}}, nil
			},
			"refused": func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Status: tools.Refused, Body: all}, nil
			},
			"failed": func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) { return nil, fails },
			"long": func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Body: strings.Repeat(all+"\n", 200)}, nil
			},
		}
		for name, do := range answers {
			e.does(name, do)
			r := e.calls("acme", runOf("r-"+name), name, look)
			said, _ := json.Marshal(r)
			for _, seed := range seeds {
				quoted, _ := json.Marshal(seed)
				if strings.Contains(string(said), strings.Trim(string(quoted), `"`)) {
					e.fail("an answer that %s leaves with the identifier %q", name, seed)
				}
			}
			if !strings.Contains(r.Body, tools.ReplacedNote) || !strings.Contains(r.Body, "Bearer ") {
				e.fail("an answer that %s does not say that values in it were replaced: %q", name, r.Body)
			}
			if name == "served" && (r.Reference == nil || r.Reference.Tool != name || r.Reference.Operation != "look") {
				e.fail("the reference is %+v; want the tool and the operation that were called, whatever the tool says", r.Reference)
			}
		}
		e.says("plain", &tools.InvokeResult{Body: "nothing to hide"})
		if r := e.invokes("acme", runOf("r-plain"), "plain", look); r.Body != "nothing to hide" {
			e.fail("an answer with no identifier leaves as %q", r.Body)
		}
	}},
	{"tools/guard-scrub-edge", func(e *env) {
		// No cut leaves a part of an identifier that the scrub would have known whole.
		const seed = "alice.ng+oncall@mail.example.com"
		for i := range 3 {
			name := fmt.Sprint("at", i)
			e.says(name, &tools.InvokeResult{Body: strings.Repeat("w", tools.MaxOutput-400+i*11) + " " + strings.Repeat(seed+" ", 40)})
			if r := e.invokes("acme", runOf(name), name, look); strings.Contains(r.Body, "alice") || strings.Contains(r.Whole, "alice") {
				e.fail("a cut leaves a part of the identifier %q", seed)
			}
		}
	}},
	{"tools/guard-scrub-fails", func(e *env) {
		if e.site.ScrubFails == nil {
			return
		}
		_, s := e.adds("a")
		e.site.ScrubFails(errors.New("conformance: no scrub"))
		if r, err := e.reg.Invoke(as(e.t, "acme"), runOf("r-1"), callOf("a", look)); r != nil || err == nil {
			e.fail("with a scrub that fails Invoke = %+v, %v; want an error and nothing of the answer", r, err)
		}
		e.site.ScrubFails(nil)
		e.invokes("acme", runOf("r-1"), "a", look)
		e.got(s, 2)
	}},
	{"tools/guard-audit", func(e *env) {
		e.adds("a")
		e.does("bad", func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) { return nil, deftest.ErrFar })
		e.invokes("acme", runOf("r-1"), "a", `{"operation":"look","q":"SECRET"}`)
		e.refused("acme", runOf("r-2"), "a", `{"operation":"drop SECRET"}`)
		e.refused("acme", runOf("r-3"), "nobody", look)
		e.calls("acme", runOf("r-4"), "bad", look)
		own := runOf("r-5")
		own.Actor = tools.PlatformActor
		e.invokes("acme", own, "a", look)
		var got [][4]string
		for _, r := range e.site.Records(e.t, "acme") {
			if r.Action != tools.Audited || strings.Contains(fmt.Sprint(r), "SECRET") {
				e.fail("the record is %+v; want the action %s and no text of the call", r, tools.Audited)
			}
			got = append(got, [4]string{r.Detail["run"], r.Object, r.Detail["status"], r.Actor})
		}
		if want := [][4]string{{"r-1", "a", "ok", alice}, {"r-2", "a", "refused", alice}, {"r-3", "nobody", "refused", alice}, {"r-4", "bad", "failed", alice}, {"r-5", "a", "ok", ""}}; !slices.Equal(got, want) {
			e.fail("the audit records are %v, want one for each call: %v", got, want)
		}
		if other := e.site.Records(e.t, "globex"); len(other) != 0 {
			e.fail("the calls of acme are on the chain of globex: %v", other)
		}
	}},
	{"tools/guard-statuses", func(e *env) {
		// A refused call says nothing against the tool, and each failure has its class.
		answers := map[string]func(ctx context.Context) (*tools.InvokeResult, error){
			"refused": func(context.Context) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Status: tools.Refused, Body: "at most 30 days"}, nil
			},
			"unavailable": func(context.Context) (*tools.InvokeResult, error) {
				return nil, fmt.Errorf("far: %w", tools.ErrUnavailable)
			},
			"timeout": func(ctx context.Context) (*tools.InvokeResult, error) { <-ctx.Done(); return nil, ctx.Err() },
			"failed":  func(context.Context) (*tools.InvokeResult, error) { return nil, deftest.ErrFar },
		}
		for name, do := range answers {
			e.does(name, func(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) { return do(ctx) })
			if r := e.calls("acme", runOf("r-1"), name, look); string(r.Status) != name || r.Body == "" {
				e.fail("an answer that is %s comes as %+v", name, r)
			}
		}
		for range 64 { // far above the failures that open a breaker
			if r := e.calls("acme", runOf("r-1"), "refused", look); r.Status != tools.Refused || !strings.Contains(r.Body, "at most 30 days") {
				e.fail("after calls that the tool refused one more comes as %+v", r)
			}
		}
	}},
	{"tools/guard-run-limit", func(e *env) { e.limit(perRun, func(int) tools.Run { return runOf("r-1") }, runOf("r-2"), "acme") }},
	{"tools/guard-tenant-limit", func(e *env) {
		e.limit(perTenant, func(i int) tools.Run { return runOf(fmt.Sprint("r-", i)) }, runOf("r-other"), "globex")
	}},
	{"tools/guard-tenants", func(e *env) {
		_, s := e.adds("a")
		if r, err := e.reg.Invoke(e.t.Context(), runOf("r-1"), callOf("a", look)); r != nil || !errors.Is(err, tenants.ErrNoTenant) {
			e.fail("Invoke under no handle = %+v, %v; want tenants.ErrNoTenant", r, err)
		}
		if specs, err := e.reg.Specs(e.t.Context(), runOf("r-1")); specs != nil || !errors.Is(err, tenants.ErrNoTenant) {
			e.fail("Specs under no handle = %v, %v; want tenants.ErrNoTenant", specs, err)
		}
		if _, err := e.reg.Specs(as(e.t, "acme"), tools.Run{}); !errors.Is(err, tools.ErrRun) {
			e.fail("Specs for no run = %v, want ErrRun", err)
		}
		if _, err := e.reg.Invoke(as(e.t, "acme"), tools.Run{ID: "r-1", Pillar: pillar, Kind: "ask"}, callOf("a", look)); !errors.Is(err, tools.ErrRun) {
			e.fail("Invoke for a run with no actor = %v, want ErrRun", err)
		}
		e.site.Tenants.Disable("", "globex")
		e.offers("globex", runOf("r-1"))
		e.refused("globex", runOf("r-1"), "a", look)
		e.got(s, 0)
		e.invokes("acme", runOf("r-1"), "a", look)
		e.got(s, 1)
	}},
	{"tools/guard-tree", func(e *env) {
		// A tool in the tree of a tenant is of that tenant, and two trees may hold one name.
		in := map[string]*sink{}
		for _, tenant := range []string{"acme", "globex"} {
			in[tenant] = &sink{spec: specOf("own"), do: func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) {
				return &tools.InvokeResult{Body: "of " + tenant}, nil
			}}
			e.active(e.tree(tenant).Plugin(files("own", tools.Options{Pillars: []string{pillar}}, in[tenant]), nil), "the tool in the tree of "+tenant)
		}
		for _, tenant := range []string{"acme", "globex"} {
			if r := e.invokes(tenant, runOf("r-"+tenant), "own", look); r.Body != "of "+tenant || e.got(in[tenant], 1)[0].tenant != tenant {
				e.fail("the tool of the tree of %s answers %q", tenant, r.Body)
			}
		}
		own := runOf("r-default")
		own.Actor = tools.PlatformActor
		e.offers("default", own)
		e.refused("default", own, "own", look)
		if got := e.reg.Inventory(); len(got) != 2 || got[0] != (tools.Registration{Tenant: "acme", Name: "own"}) || got[1] != (tools.Registration{Tenant: "globex", Name: "own"}) {
			e.fail("Inventory = %+v, want own of acme and own of globex", got)
		}
	}},
	{"tools/guard-dispose", func(e *env) {
		f, s := e.adds("a")
		e.dispose(f)
		if got := e.names(); len(got) != 0 {
			e.fail("after the fiber of the tool was disposed Inventory = %v", got)
		}
		e.offers("acme", runOf("r-1"))
		if r := e.calls("acme", runOf("r-1"), "a", look); r.Status == tools.OK {
			e.fail("a call after the fiber of the tool was disposed = %+v", r)
		}
		e.got(s, 0)
		var late *kernel.Context
		h := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { late = c; return nil }}))
		e.dispose(h)
		if err := e.reg.Register(late, "late", tools.Options{}, &sink{spec: specOf("late")}); !errors.Is(err, kernel.ErrInactiveEffect) || len(e.names()) != 0 {
			e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
		}
	}},
	{"tools/guard-release", func(e *env) {
		e.adds("a")
		old := e.reg
		var live *kernel.Context
		e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
		inactive := func(when string) {
			r, err := old.Invoke(as(e.t, "acme"), runOf("r-1"), callOf("a", look))
			specs, none := old.Specs(as(e.t, "acme"), runOf("r-1"))
			reg := old.Register(live, "y", tools.Options{}, &sink{spec: specOf("y")})
			if r != nil || specs != nil || !errors.Is(err, kernel.ErrInactive) || !errors.Is(none, kernel.ErrInactive) || !errors.Is(reg, kernel.ErrInactive) || len(old.Inventory()) != 0 {
				e.fail("%s: Invoke = %+v, %v, Specs = %v, %v, Register = %v, Inventory = %v; want kernel.ErrInactive each time and nothing", when, r, err, specs, none, reg, old.Inventory())
			}
		}
		if err := e.fiber.Update(e.t.Context(), nil); err != nil {
			e.fail("restart: %v", err)
		}
		e.settle()
		e.active(e.fiber, "the restarted dispatcher")
		inactive("on the first activation, with the second one ACTIVE")
		e.invokes("acme", runOf("r-1"), "a", look) // the tool registered again
		old = e.reg
		e.dispose(e.fiber)
		inactive("after the dispatcher was disposed")
	}},
	{"tools/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[tools.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside tools.Registry: %v", doors)
		}
	}},
}...)

// limit has most calls hang, each of the run that of gives it, and wants one more refused, and one
// of other in the tenant where served.
func (e *env) limit(most int, of func(i int) tools.Run, other tools.Run, where string) {
	e.t.Helper()
	entered, release := make(chan struct{}, 64), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	var held atomic.Bool
	held.Store(true)
	hang := func(ctx context.Context, _ *tools.InvokeRequest) (*tools.InvokeResult, error) {
		if held.Load() {
			entered <- struct{}{}
			<-release
		}
		return &tools.InvokeResult{Body: "read"}, nil
	}
	// Of several rows, so that no limit of a row is reached first.
	var names []string
	for i := range 4 {
		names = append(names, fmt.Sprint("t", i))
		e.does(names[i], hang)
	}
	answers := make(chan tools.Status, most)
	call := func(i int) (*tools.InvokeResult, error) {
		return e.reg.Invoke(as(e.t, "acme"), of(i), callOf(names[i%len(names)], look))
	}
	for i := range most {
		go func() {
			r, err := call(i)
			if err != nil {
				r = &tools.InvokeResult{}
			}
			answers <- r.Status
		}()
	}
	for range most {
		select {
		case <-entered:
		case s := <-answers:
			free()
			e.fail("with fewer than %d calls under way one ends as %q", most, s)
		case <-time.After(10 * time.Second):
			free()
			e.fail("fewer than %d calls are under way at once", most)
		}
	}
	held.Store(false)
	if r, err := call(most); err != nil || r.Status != tools.Refused || !strings.Contains(r.Body, "less at once") {
		free()
		e.fail("with %d calls under way one more = %+v, %v; want it refused, with a text that says to ask for less at once", most, r, err)
	}
	r, err := e.reg.Invoke(as(e.t, where), other, callOf(names[0], look))
	free()
	if err != nil || r.Status != tools.OK {
		e.fail("with the calls of another at their limit one = %+v, %v; want it served", r, err)
	}
	for range most {
		if s := <-answers; s != tools.OK {
			e.fail("a call that was under way at the limit ends as %q", s)
		}
	}
	if r, err := call(0); err != nil || r.Status != tools.OK {
		e.fail("after the calls at the limit ended one more = %+v, %v", r, err)
	}
}

func (e *env) names() []string {
	var out []string
	for _, r := range e.reg.Inventory() {
		out = append(out, r.Name)
	}
	return out
}

func callOf(name, args string) *tools.InvokeRequest {
	return &tools.InvokeRequest{ID: "call-1", Name: name, Args: json.RawMessage(args)}
}

// offers fails the case unless run is offered the tools want.
func (e *env) offers(tenant string, run tools.Run, want ...string) {
	e.t.Helper()
	specs, err := e.reg.Specs(as(e.t, tenant), run)
	var got []string
	for _, s := range specs {
		got = append(got, s.Name)
	}
	if err != nil || !slices.Equal(got, want) {
		e.fail("%+v is offered %v for %s, %v; want %v", run, got, tenant, err, want)
	}
}

// calls makes a call that has an answer, of whatever status.
func (e *env) calls(tenant string, run tools.Run, name, args string) *tools.InvokeResult {
	e.t.Helper()
	r, err := e.reg.Invoke(as(e.t, tenant), run, callOf(name, args))
	if err != nil || r == nil {
		e.fail("Invoke of %s %s for %s = %+v, %v; want an answer", name, args, tenant, r, err)
	}
	return r
}

// invokes fails the case unless the call is served.
func (e *env) invokes(tenant string, run tools.Run, name, args string) *tools.InvokeResult {
	e.t.Helper()
	r := e.calls(tenant, run, name, args)
	if r.Status != tools.OK {
		e.fail("the call %s %s for %s is %s: %q; want it served", name, args, tenant, r.Status, r.Body)
	}
	return r
}

// refused fails the case unless the call is refused, with a text.
func (e *env) refused(tenant string, run tools.Run, name, args string) *tools.InvokeResult {
	e.t.Helper()
	r := e.calls(tenant, run, name, args)
	if r.Status != tools.Refused || r.Body == "" || r.Reference != nil {
		e.fail("the call %s %s for %s is %s: %q; want it refused, with a text", name, args, tenant, r.Status, r.Body)
	}
	return r
}

// got fails the case unless s was called want times.
func (e *env) got(s *sink, want int) []called {
	e.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.calls) != want {
		e.fail("the tool %s was called %d times, want %d: %+v", s.spec.Name, len(s.calls), want, s.calls)
	}
	return slices.Clone(s.calls)
}

// tree is the context of the tree of the tenant.
func (e *env) tree(tenant string) *kernel.Context {
	e.t.Helper()
	_, _, roots := deftest.Consume(e.t, e.root, tenants.RootsKey)
	h, _ := tenants.FromContext(as(e.t, tenant))
	tree, err := roots.Tree(h)
	if err != nil {
		e.fail("Tree(%s): %v", tenant, err)
	}
	return tree
}

// listens mounts a listener of the gate.
func (e *env) listens(fn func(context.Context, tools.Call) (tools.Verdict, error)) {
	e.t.Helper()
	e.mount(listener(fn))
}

func listener(fn func(context.Context, tools.Call) (tools.Verdict, error)) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/listener", Hooks: []kernel.HookUse{tools.PreExecute.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			tools.PreExecute.On(c, kernel.DefaultStage, fn)
			return nil
		}})
}

func caps(fn func(context.Context, tools.Answered, kernel.Next[int]) (int, error)) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/caps", Hooks: []kernel.HookUse{tools.PostExecute.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			tools.PostExecute.On(c, kernel.DefaultStage, fn)
			return nil
		}})
}

// files mounts s as the tool name.
func (e *env) files(name string, o tools.Options, s *sink) (*kernel.Fiber, *sink) {
	e.t.Helper()
	return e.mount(files(name, o, s)), s
}

// adds mounts a tool of the pillar that serves every call.
func (e *env) adds(name string) (*kernel.Fiber, *sink) { e.t.Helper(); return e.does(name, nil) }

// does mounts a tool of the pillar that answers with do.
func (e *env) does(name string, do func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error)) (*kernel.Fiber, *sink) {
	e.t.Helper()
	return e.files(name, tools.Options{Pillars: []string{pillar}}, &sink{spec: specOf(name), do: do})
}

// says mounts a tool of the pillar that answers r.
func (e *env) says(name string, r *tools.InvokeResult) {
	e.t.Helper()
	e.does(name, func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error) { return r, nil })
}

// files is a plugin that registers t under name, and again at each activation.
func files(name string, o tools.Options, t tools.Tool) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/tool-" + name, Inject: []kernel.Dep{kernel.Need(tools.Key)},
		Apply: func(c *kernel.Context, _ any) error { return tools.Key.Of(c).Register(c, name, o, t) }})
}

// sink is a tool that keeps its calls.
type sink struct {
	spec  *tools.ToolSpec
	lacks map[string]bool // the tenants with no prerequisite
	do    func(context.Context, *tools.InvokeRequest) (*tools.InvokeResult, error)

	mu    sync.Mutex
	calls []called
}

type called struct {
	tenant string
	req    tools.InvokeRequest
}

func (s *sink) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	if h, _ := tenants.FromContext(ctx); s.lacks[h.Tenant()] {
		return nil, fmt.Errorf("conformance: %w", tools.ErrPrerequisite)
	}
	spec := *s.spec
	return &spec, nil
}

func (s *sink) Invoke(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	h, _ := tenants.FromContext(ctx)
	s.mu.Lock()
	s.calls = append(s.calls, called{h.Tenant(), *req})
	s.mu.Unlock()
	if s.do != nil {
		return s.do(ctx, req)
	}
	return &tools.InvokeResult{Body: "read"}, nil
}
