// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the llm definition: what the provider of llm owes to a run
// (ADR-012; 03-c3-kernel.md section 8.7). It runs on the gateway and on the fake, with a model of
// the suite behind them. What the gateway owes to a provider of models is the guard half of the
// suite of llmProviders. The hooks are held by the tests of the gateway, since the fake asks none.
//
// A failed case prints one line, which starts with its id.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The one model of the suite, which serves every tier: a token in costs a millionth of a dollar, a
// cached one a tenth of that, and a token out two; with the unit Runs each rate is zero.
const (
	Model         = "suite-model"
	InputRate     = "1.00"
	CachedRate    = "0.10"
	OutputRate    = "2.00"
	ContextTokens = 1000
	OutputTokens  = 100
	Parallel      = 8
	// LastRequest is the price of one request at the limits, in millionths of a dollar.
	LastRequest = ContextTokens + 2*OutputTokens
)

// Tenant and Other are the tenants of the suite, both active.
const Tenant, Other = "acme", "globex"

// Upstream is what the model of the suite answers with.
type Upstream func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error

// Env is one mounted provider.
type Env struct {
	Root     *kernel.Root
	Provider *kernel.Fiber
	// Upstream sets what the model answers from now on. It is set before the first request.
	Upstream func(Upstream)
	// Seed is a text that the bound scrub takes out, and Word another one, of the closed form of a
	// name, such as an address of a host.
	Seed, Word string
	// Pause sets agents-paused, or ends it, and Suspend makes a tenant suspended, or active.
	Pause   func(on bool)
	Suspend func(tenant string, on bool)
	// Budget sets the amount of a day for a tenant, in the unit of the mount.
	Budget func(tenant string, amount int64)
	// Advance moves the clock by d. A wait of the provider ends without it.
	Advance func(d time.Duration)
}

// Mount mounts the provider under test on a root of its own, with the model of the suite at the
// price of unit.
type Mount func(t *testing.T, unit llm.Unit) *Env

type check struct {
	id   string
	unit llm.Unit
	run  func(*env)
}

// Run runs the suite.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	rec := deftest.Ran(t, "llm", "obligations")
	for _, c := range checks {
		rec.Run(t, strings.TrimPrefix(c.id, "llm/"), func(t *testing.T) {
			e := &env{Env: mount(t, c.unit), t: t, id: c.id}
			e.fiber, e.c, e.g = deftest.Consume(t, e.Root, llm.Key)
			e.Upstream(e.answer)
			c.run(e)
		})
	}
}

var checks = []check{
	{"llm/open", llm.Runs, func(e *env) {
		bad := e.run("r", 1)
		bad.Caps.Steps = 0
		if _, err := e.open(Tenant, bad); !errors.Is(err, llm.ErrRun) {
			e.fail("Open of a run with no cap on its steps = %v, want ErrRun", err)
		}
		if _, err := e.g.Open(e.c, e.t.Context(), e.run("r", 1)); err == nil {
			e.fail("Open with no tenant handle passed")
		}
		r := e.run("r", 1)
		r.Lowest, r.Highest = llm.Standard, llm.Standard
		v := e.opened(Tenant, r)
		if l, err := v.Limits(llm.Standard); err != nil || l.Alias == "" || l != (llm.Limits{Alias: l.Alias, ContextTokens: ContextTokens, OutputTokens: OutputTokens}) {
			e.fail("Limits = %+v, %v; want those of the model", l, err)
		}
		if _, err := v.Limits(llm.Deep); !errors.Is(err, llm.ErrTier) {
			e.fail("Limits of a tier outside the range = %v, want ErrTier", err)
		}
	}},
	{"llm/answer", llm.USD, func(e *env) {
		v, all := e.opened(Tenant, e.run("r-of-the-run", 3)), &llmproviders.Collector{}
		r := ask("why")
		r.Tools, r.MaxTokens = tools, 7
		if err := v.Stream(e.ctx(Tenant), llm.Fast, r, all); err != nil {
			e.fail("Stream = %v", err)
		}
		got, err := all.Response()
		if err != nil || got.Message.Text != "because" || got.Finish != llmproviders.FinishStop || got.Usage == nil || *got.Usage != used {
			e.fail("the chunks make %+v, %v; want the answer of the model with its usage", got, err)
		}
		if err := v.Stream(e.ctx(Tenant), llm.Fast, ask("why"), &llmproviders.Collector{}); err != nil {
			e.fail("a second Stream = %v", err)
		}
		seen := e.got()
		if len(seen) != 2 || seen[0].Model != Model || seen[0].MaxTokens != 7 || seen[1].MaxTokens != OutputTokens || len(seen[0].Tools) != 1 {
			e.fail("the model got %+v; want its id, the tools, and maxTokens as asked and then its own limit", seen)
		}
		if text := asJSON(seen); strings.Contains(text, Tenant) || strings.Contains(text, "r-of-the-run") || strings.Contains(text, "incident") {
			e.fail("a request names the tenant or the run: %s", text)
		}
		want := llm.Totals{Requests: 2, InputTokens: 2 * used.InputTokens, CachedTokens: 2 * used.CachedTokens, OutputTokens: 2 * used.OutputTokens, MicroUSD: 2 * cost,
			FirstRequest: (&llm.Request{Messages: seen[0].Messages, Tools: seen[0].Tools}).Digest()}
		if got := e.closed(v); got != want {
			e.fail("Close = %+v, want %+v", got, want)
		}
	}},
	{"llm/paused", llm.Runs, func(e *env) {
		v := e.opened(Tenant, e.run("r", 9))
		e.Pause(true)
		if _, err := e.open(Tenant, e.run("r2", 9)); !errors.Is(err, llm.ErrPaused) {
			e.fail("Open while the agents are paused = %v, want ErrPaused", err)
		}
		if err := e.stream(v, ask("why")); !errors.Is(err, llm.ErrPaused) || len(e.got()) != 0 {
			e.fail("Stream while the agents are paused = %v with %d requests to the model; want ErrPaused and none", err, len(e.got()))
		}
		e.Pause(false)
		e.Suspend(Tenant, true)
		if _, err := e.open(Tenant, e.run("r2", 9)); !errors.Is(err, llm.ErrSuspended) {
			e.fail("Open for a suspended tenant = %v, want ErrSuspended", err)
		}
		if err := e.stream(v, ask("why")); !errors.Is(err, llm.ErrSuspended) || len(e.got()) != 0 {
			e.fail("Stream for a suspended tenant = %v with %d requests to the model; want ErrSuspended and none", err, len(e.got()))
		}
		e.opened(Other, e.run("r3", 9))
		e.Suspend(Tenant, false)
		if err := e.stream(v, ask("why")); err != nil {
			e.fail("Stream after both ended = %v", err)
		}
	}},
	{"llm/tier", llm.Runs, func(e *env) {
		r := e.run("r", 9)
		r.Lowest, r.Highest = llm.Fast, llm.Standard
		v := e.opened(Tenant, r)
		for _, t := range []llm.Tier{llm.Deep, "", "best"} {
			if err := v.Stream(e.ctx(Tenant), t, ask("why"), &llmproviders.Collector{}); !errors.Is(err, llm.ErrTier) || len(e.got()) != 0 {
				e.fail("Stream at the tier %q = %v, want ErrTier and no request", t, err)
			}
		}
	}},
	{"llm/steps", llm.Runs, func(e *env) {
		v, with := e.opened(Tenant, e.run("r", 3)), ask("why")
		with.Tools = tools
		for i := range 2 {
			if err := e.stream(v, with); err != nil {
				e.fail("request %d of 3 = %v", i+1, err)
			}
		}
		e.capped(e.stream(v, with), llm.CapSteps, "a request with tools at the ceiling")
		if err := e.stream(v, ask("answer now")); err != nil {
			e.fail("a request with no tools at the ceiling = %v, want it served as the last one", err)
		}
		e.capped(e.stream(v, ask("more")), llm.CapSteps, "a request after the ceiling")
		if n := len(e.got()); n != 3 {
			e.fail("the model got %d requests, want 3", n)
		}
	}},
	{"llm/tokens", llm.Runs, func(e *env) {
		r := e.run("r", 99)
		r.Caps.InputTokens, r.Caps.OutputTokens = 100, OutputTokens+30
		e.usage(&llmproviders.Usage{InputTokens: 60, OutputTokens: OutputTokens})
		v := e.opened(Tenant, r)
		e.capped(e.stream(v, ask(strings.Repeat("x", 303))), llm.CapInputTokens, "a request of 101 tokens by its estimate, of 100")
		if err := e.stream(v, ask(strings.Repeat("x", 300))); err != nil {
			e.fail("a request of 100 tokens by its estimate, of 100 = %v", err)
		}
		e.capped(e.stream(v, ask(strings.Repeat("x", 123))), llm.CapInputTokens, "a request of 41 tokens, of 40 that the count of the model left")
		if err := e.stream(v, ask("x")); err != nil {
			e.fail("a request that fits = %v", err)
		}
		if seen := e.got(); len(seen) != 2 || seen[1].MaxTokens != 30 {
			e.fail("the model got %+v; want maxTokens 30 in the second request, which is what is left", seen)
		}
		r.ID, r.Caps.InputTokens = "r2", 9999
		v = e.opened(Tenant, r)
		e.capped(e.stream(v, ask(strings.Repeat("x", 3*ContextTokens+1))), llm.CapContext, "a request over the context of the model")
		e.usage(&llmproviders.Usage{InputTokens: 1, OutputTokens: OutputTokens + 30})
		if err := e.stream(v, ask("x")); err != nil {
			e.fail("Stream = %v", err)
		}
		e.capped(e.stream(v, ask("x")), llm.CapOutputTokens, "a request after the last token of the answers")
	}},
	{"llm/caps-at-once", llm.Runs, func(e *env) {
		v := e.opened(Tenant, e.run("r", 5))
		var served, capped atomic.Int32
		e.at(20, func(int) {
			var c *llm.Cap
			switch err := e.stream(v, ask("why")); {
			case err == nil:
				served.Add(1)
			case errors.As(err, &c):
				capped.Add(1)
			}
		})
		if served.Load() != 5 || capped.Load() != 15 || len(e.got()) != 5 {
			e.fail("of 20 requests at once %d were served and %d capped, with %d at the model; want 5, 15 and 5", served.Load(), capped.Load(), len(e.got()))
		}
	}},
	{"llm/deadline", llm.Runs, func(e *env) {
		r := e.run("r", 9)
		r.Caps.Deadline = 1500 * time.Millisecond // time for the first scrub of a tenant
		e.hang()
		v := e.opened(Tenant, r)
		e.capped(e.ends(func() error { return e.stream(v, ask("why")) }), llm.CapDeadline, "a request in flight at the deadline")
		e.capped(e.stream(v, ask("why")), llm.CapDeadline, "a request after the deadline")
		if got := e.closed(v); got.Requests != 1 {
			e.fail("Close after the deadline = %+v, want the one request", got)
		}
	}},
	{"llm/close", llm.Runs, func(e *env) {
		v, begun := e.opened(Tenant, e.run("r", 9)), e.hang()
		out := make(chan error, 1)
		go func() { out <- e.stream(v, ask("why")) }()
		<-begun
		first := e.closed(v)
		if err := e.ends(func() error { return <-out }); !errors.Is(err, llm.ErrNoRun) || first.Requests != 1 {
			e.fail("Close = %+v and the request in flight = %v; want it counted, and ended with ErrNoRun", first, err)
		}
		if err := e.stream(v, ask("why")); !errors.Is(err, llm.ErrNoRun) {
			e.fail("Stream after Close = %v, want ErrNoRun", err)
		}
		if again := e.closed(v); again != first {
			e.fail("a second Close = %+v, want %+v", again, first)
		}
		v = e.opened(Tenant, e.run("r2", 9))
		go func() { out <- e.stream(v, ask("why")) }()
		<-begun
		deftest.Dispose(e.t, e.Root, e.fiber)
		if err := e.ends(func() error { return <-out }); !errors.Is(err, llm.ErrNoRun) {
			e.fail("the request in flight of a run whose fiber was disposed = %v, want ErrNoRun", err)
		}
	}},
	{"llm/budget-runs", llm.Runs, func(e *env) {
		e.Budget(Tenant, 2)
		v := e.opened(Tenant, e.run("r1", 9))
		e.closed(e.opened(Tenant, e.run("r2", 9)))
		b := e.spent(Tenant)
		if b.Unit != llm.Runs || b.Amount != 2 || b.Needed != 1 || b.Resets.Location() != time.UTC || b.Resets.Hour() != 0 {
			e.fail("the refusal is %+v; want 2 runs, and the start of the next day in UTC", b)
		}
		if err := e.stream(v, ask("why")); err != nil {
			e.fail("a request of a run that has started, with no run left in the day = %v", err)
		}
		e.opened(Other, e.run("r3", 9))
		e.Advance(24 * time.Hour)
		e.opened(Tenant, e.run("r4", 9))
	}},
	{"llm/budget-usd", llm.USD, func(e *env) {
		e.Budget(Tenant, 3*LastRequest-1)
		views := make([]llm.View, 6)
		e.at(len(views), func(i int) {
			var b *llm.Budget
			v, err := e.open(Tenant, e.run(fmt.Sprint("r", i), 999))
			if views[i] = v; err != nil && !errors.As(err, &b) {
				e.t.Errorf("%s: Open at once with others = %v, want a view or *Budget", e.id, err)
			}
		})
		views = slices.DeleteFunc(views, func(v llm.View) bool { return v == nil })
		if len(views) != 2 {
			e.fail("of 6 runs that open at once %d did, with money for the last request of 2", len(views))
		}
		const amount = 2*LastRequest + 250*cost
		e.Budget(Tenant, amount)
		e.at(6, func(i int) {
			with := ask("why")
			with.Tools = tools
			var err error
			for err == nil {
				err = e.stream(views[i%2], with)
			}
			if b := (*llm.Budget)(nil); !errors.As(err, &b) || b.Unit != llm.USD || b.Amount != amount {
				e.t.Errorf("%s: a request once the day is spent = %v, want *Budget with its amount", e.id, err)
			}
		})
		spent := int64(0)
		for _, v := range views {
			if err := e.stream(v, ask("answer now")); err != nil {
				e.fail("the last request of a run once the day is spent = %v, want it served", err)
			}
			spent += e.closed(v).MicroUSD
		}
		if spent > amount || spent < 50*cost {
			e.fail("the runs of the day spent %d of %d millionths of a dollar", spent, amount)
		}
	}},
	{"llm/budget-last", llm.USD, func(e *env) {
		e.Budget(Tenant, LastRequest-1)
		if b := e.spent(Tenant); b.Needed != LastRequest || b.Amount != LastRequest-1 {
			e.fail("the refusal is %+v, want the price of a last request, %d, and what there is", b, LastRequest)
		}
		e.Budget(Tenant, LastRequest)
		for i := range 3 { // what no request used is given back
			e.closed(e.opened(Tenant, e.run(fmt.Sprint("r", i), 9)))
		}
		v, with := e.opened(Tenant, e.run("r", 9)), ask("why")
		with.Tools = tools
		var b *llm.Budget
		if err := e.stream(v, with); !errors.As(err, &b) || len(e.got()) != 0 {
			e.fail("a request with tools, with the last request alone paid = %v, want *Budget", err)
		}
		if err := e.stream(v, ask("answer now")); err != nil {
			e.fail("the last request, which was paid at Open = %v", err)
		}
		e.Budget(Tenant, cost)
		if err := e.stream(v, ask("again")); !errors.As(err, &b) {
			e.fail("a request after the last one, with the day spent = %v, want *Budget", err)
		}
		if got := e.closed(v); got.MicroUSD != cost {
			e.fail("Close = %+v, want the cost %d", got, cost)
		}
		e.Budget(Tenant, LastRequest+cost-1)
		e.spent(Tenant)
		e.Budget(Tenant, LastRequest+cost) // the cost alone stays charged
		e.closed(e.opened(Tenant, e.run("r9", 9)))
	}},
	{"llm/scrub", llm.Runs, func(e *env) {
		r := ask("the text " + e.Seed)
		escaped := strings.ReplaceAll(e.Seed, "@", `\u0040`)
		r.Messages = append(r.Messages, llmproviders.Message{Role: llmproviders.Assistant, Text: e.Seed, ToolCalls: []llmproviders.ToolCall{
			{ID: "c1", Name: "logs", Arguments: `{"q":"` + e.Seed + `"}`}, {ID: "c2", Name: "logs", Arguments: `{"q":"` + escaped + `"}`}}},
			llmproviders.Message{Role: llmproviders.Tool, ToolCallID: "c1", Text: e.Seed}, llmproviders.Message{Role: llmproviders.Tool, ToolCallID: "c2", Text: e.Seed})
		r.Tools = []llmproviders.ToolSpec{{Name: "logs", Description: e.Seed, Params: json.RawMessage(`{"type":"object","properties":{"q":{"enum":["` + e.Seed + `"]}}}`)}}
		r.Answer, r.Stop = json.RawMessage(`{"type":"object","description":"`+e.Seed+`"}`), []string{e.Seed}
		v := e.opened(Tenant, e.run("r", 9))
		if err := e.stream(v, r); err != nil {
			e.fail("Stream = %v", err)
		}
		if text := asJSON(e.got()); e.Seed == "" || strings.Contains(text, e.Seed) || strings.Contains(text, strings.ReplaceAll(escaped, `\`, `\\`)) {
			e.fail("the seed %q reached the model: %s", e.Seed, text)
		}
		if !strings.Contains(r.Messages[1].Text, e.Seed) || !strings.Contains(string(r.Answer), e.Seed) {
			e.fail("the scrub changed the request of the caller")
		}
		r = ask("x")
		r.Tools = []llmproviders.ToolSpec{{Name: "logs", Params: json.RawMessage(`{"properties":{"` + e.Seed + `":{}}}`)}}
		if err := e.stream(v, r); !errors.Is(err, llmproviders.ErrRequest) || len(e.got()) != 1 {
			e.fail("a request with the seed as a key of a schema = %v, want ErrRequest and no call", err)
		}
	}},
	{"llm/scrub-names", llm.Runs, func(e *env) {
		// A closed form keeps no identifier out: a name that the model has to use is refused, and the
		// id of a call, which it only pairs, is replaced in both places.
		v := e.opened(Tenant, e.run("r", 9))
		for where, r := range map[string]*llm.Request{
			"a key of a schema":   {Tools: []llmproviders.ToolSpec{{Name: "logs", Params: json.RawMessage(`{"properties":{"` + e.Word + `":{}}}`)}}},
			"a key of the answer": {Answer: json.RawMessage(`{"properties":{"` + e.Word + `":{}}}`)},
		} {
			r.Messages = ask("x").Messages
			if err := e.stream(v, r); !errors.Is(err, llmproviders.ErrRequest) || strings.Contains(err.Error(), e.Word) || len(e.got()) != 0 {
				e.fail("a request with an identifier as %s = %v with %d calls; want ErrRequest that does not repeat it, and none", where, err, len(e.got()))
			}
		}
		r := ask("x")
		r.Messages = append(r.Messages, llmproviders.Message{Role: llmproviders.Assistant, ToolCalls: []llmproviders.ToolCall{{ID: e.Word, Name: "logs", Arguments: "{}"}}},
			llmproviders.Message{Role: llmproviders.Tool, ToolCallID: e.Word, Text: "ok"})
		if err := e.stream(v, r); err != nil {
			e.fail("Stream = %v", err)
		}
		got := e.got()[0].Messages
		if id := got[1].ToolCalls[0].ID; id == e.Word || id == "" || id != got[2].ToolCallID {
			e.fail("an identifier as the id of a call reaches the model as %q and %q; want one other id", id, got[2].ToolCallID)
		}
	}},
	{"llm/overload", llm.USD, func(e *env) {
		full, calls := &llmproviders.Overloaded{Reason: "the queue is full"}, 0
		e.Upstream(func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
			if calls++; calls < 3 {
				return full
			}
			return e.answer(ctx, r, out)
		})
		v := e.opened(Tenant, e.run("r", 9))
		if err := e.stream(v, ask("why")); err != nil || calls != 3 {
			e.fail("Stream of a model that is overloaded twice = %v after %d calls; want the answer of the third", err, calls)
		}
		calls = -9
		if err := e.stream(v, ask("why")); !errors.Is(err, full) || calls > -5 || calls < -8 {
			e.fail("Stream of a model that stays overloaded = %v after %d calls; want its error after two to four", err, calls+9)
		}
		calls = 0
		e.Upstream(func(_ context.Context, _ *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
			calls++
			return errors.Join(out.Send(&llmproviders.Chunk{Text: "be"}), full)
		})
		if err := e.stream(v, ask("why")); !errors.Is(err, full) || calls != 1 {
			e.fail("Stream of an answer that broke off for an overload = %v after %d calls; want its error after one", err, calls)
		}
		got, broken := e.closed(v), int64(2*OutputTokens+1)
		if got.Requests != 3 || got.OutputTokens != used.OutputTokens+1 || got.MicroUSD < cost+broken || got.MicroUSD > cost+LastRequest {
			e.fail("Close = %+v; want three requests, with the refused one free and the broken one at its highest price, %d at least", got, cost+broken)
		}
	}},
	{"llm/untaken", llm.USD, func(e *env) {
		// A request that no model took costs nothing, or an upstream that is away would spend the
		// day of each tenant that asks it. The call failed all the same.
		away := fmt.Errorf("the connection is refused: %w", llmproviders.ErrUntaken)
		e.Upstream(func(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error { return away })
		v := e.opened(Tenant, e.run("r", 9))
		if err := e.stream(v, ask("why")); !errors.Is(err, away) {
			e.fail("Stream of a request that no model took = %v, want the error of the provider", err)
		}
		if got := e.closed(v); got != (llm.Totals{Requests: 1, FirstRequest: got.FirstRequest}) {
			e.fail("Close = %+v, want one request that used nothing", got)
		}
	}},
	{"llm/unanswered", llm.USD, func(e *env) {
		// A model that was asked may bill for all that it was allowed, whoever leaves before it
		// says anything. So such a request costs its highest price, and the day is never passed.
		const amount = 4 * LastRequest
		e.Budget(Tenant, amount)
		v, begun, with := e.opened(Tenant, e.run("r", 999)), e.hang(), ask("why")
		with.Tools = tools
		asked := int64(0)
		var b *llm.Budget
		for asked <= amount {
			ctx, leave := context.WithCancel(e.ctx(Tenant))
			out := make(chan error, 1)
			go func() { out <- v.Stream(ctx, llm.Standard, with, &llmproviders.Collector{}) }()
			select {
			case <-begun:
				asked += 2 * OutputTokens
				leave()
				<-out
			case err := <-out:
				if leave(); !errors.As(err, &b) {
					e.fail("a request = %v, want it at the model or *Budget", err)
				}
			}
			if b != nil {
				break
			}
		}
		if b == nil || asked > amount {
			e.fail("the model was asked for answers of %d millionths of a dollar in a day of %d, and the day is not spent", asked, amount)
		}
		if got := e.closed(v); got.MicroUSD < asked || got.MicroUSD > amount {
			e.fail("Close = %+v; want what the model was asked for, %d, and no more than the day, %d", got, asked, amount)
		}
	}},
	{"llm/report", llm.USD, func(e *env) {
		v := e.opened(Tenant, e.run("r", 9))
		if err := e.stream(v, ask("why")); err != nil {
			e.fail("Stream = %v", err)
		}
		e.usage(nil)
		if err := e.stream(v, ask(strings.Repeat("x", 30))); err != nil {
			e.fail("Stream = %v", err)
		}
		e.usage(&llmproviders.Usage{}) // a request has a token at least, so this is no count either
		if err := e.stream(v, ask(strings.Repeat("x", 30))); err != nil {
			e.fail("Stream = %v", err)
		}
		ctx := e.ctx(Tenant)
		// The model counted the first, and the others have the estimate: 10 tokens in and 3 out.
		for n, u := range []llmproviders.Usage{{InputTokens: 900, OutputTokens: 90}, {InputTokens: 1, OutputTokens: 50}} {
			if err := v.Report(ctx, n+1, u); err != nil {
				e.fail("Report of the request %d = %v", n+1, err)
			}
		}
		if err := v.Report(ctx, 4, llmproviders.Usage{}); !errors.Is(err, llm.ErrNoRequest) {
			e.fail("Report of a request that was not made = %v, want ErrNoRequest", err)
		}
		// The highest price of the second stays charged, which no report passes.
		got := e.closed(v)
		want := llm.Totals{Requests: 3, InputTokens: used.InputTokens + 20, CachedTokens: used.CachedTokens, OutputTokens: used.OutputTokens + 53, MicroUSD: got.MicroUSD, FirstRequest: got.FirstRequest}
		if got != want || got.MicroUSD < cost+2*(30+2*OutputTokens) || got.MicroUSD > cost+2*LastRequest {
			e.fail("Close = %+v, want %+v: the count of the model stands, a report counts above the estimate alone, and each of the others costs its highest price", got, want)
		}
	}},
	{"llm/instance", llm.Runs, func(e *env) {
		r := e.run("r1", 9)
		r.Instance = "harness-1"
		if _, err := e.open(Tenant, r); !errors.Is(err, llm.ErrInstance) {
			e.fail("Open for an instance with no key = %v, want ErrInstance", err)
		}
		key, err := e.g.MakeKey(e.ctx(Tenant), "harness-1")
		if err != nil || !regexp.MustCompile(`^aiops-vk\.`+Tenant+`\.[A-Za-z0-9_-]{43}$`).MatchString(key) {
			e.fail("MakeKey = a key of %d characters, %v; want aiops-vk.<tenant>. and 43 characters", len(key), err)
		}
		if _, err := e.g.MakeKey(e.ctx(Tenant), "a#b"); !errors.Is(err, llm.ErrRun) {
			e.fail("MakeKey for a name that is no instance = %v, want ErrRun", err)
		}
		if _, err := e.open(Other, r); !errors.Is(err, llm.ErrInstance) {
			e.fail("Open for the instance of another tenant = %v, want ErrInstance", err)
		}
		v := e.opened(Tenant, r)
		if err := e.stream(v, ask("why")); err != nil {
			e.fail("Stream of a run for an instance = %v", err)
		}
		r.ID = "r2"
		if _, err := e.open(Tenant, r); !errors.Is(err, llm.ErrInstance) {
			e.fail("Open while another run is open for the instance = %v, want ErrInstance", err)
		}
		if got := e.closed(v); got.Requests != 1 {
			e.fail("Close = %+v, want one request", got)
		}
		v = e.opened(Tenant, r)
		if err := e.g.DropKey(e.ctx(Tenant), "harness-1"); err != nil {
			e.fail("DropKey = %v", err)
		}
		if err := e.stream(v, ask("why")); !errors.Is(err, llm.ErrNoRun) {
			e.fail("Stream after the key was dropped = %v, want ErrNoRun", err)
		}
		if err := e.g.DropKey(e.ctx(Tenant), "harness-1"); err != nil {
			e.fail("DropKey of an instance with no key = %v", err)
		}
	}},
	{"llm/release", llm.Runs, func(e *env) {
		v, begun := e.opened(Tenant, e.run("r", 9)), e.hang()
		out := make(chan error, 1)
		go func() { out <- e.stream(v, ask("why")) }()
		<-begun
		if doors := append(deftest.SideDoors[llm.Gateway](e.g), deftest.SideDoors[llm.View](v)...); len(doors) > 0 {
			e.fail("a value has methods outside its interface: %v", doors)
		}
		deftest.Dispose(e.t, e.Root, e.Provider)
		// The kernel ends the fiber that opened the run with the provider, and either may come first.
		if err := e.ends(func() error { return <-out }); !errors.Is(err, kernel.ErrInactive) && !errors.Is(err, llm.ErrNoRun) {
			e.fail("a request in flight while the provider unloads = %v, want kernel.ErrInactive, or ErrNoRun for a holder that left first", err)
		}
		_, errOpen := e.open(Tenant, e.run("r2", 9))
		_, errKey := e.g.MakeKey(e.ctx(Tenant), "h")
		_, errLimits := v.Limits(llm.Fast)
		_, errClose := v.Close(e.ctx(Tenant))
		for name, err := range map[string]error{"Open": errOpen, "MakeKey": errKey, "DropKey": e.g.DropKey(e.ctx(Tenant), "h"), "Limits": errLimits,
			"Stream": e.stream(v, ask("why")), "Report": v.Report(e.ctx(Tenant), 1, llmproviders.Usage{}), "Close": errClose} {
			if !errors.Is(err, kernel.ErrInactive) {
				e.fail("%s after the provider was released = %v, want kernel.ErrInactive", name, err)
			}
		}
	}},
}

// env is what one case runs on: c is the context of a consumer, whose fiber is fiber.
type env struct {
	*Env
	t     *testing.T
	id    string
	fiber *kernel.Fiber
	c     *kernel.Context
	g     llm.Gateway

	mu   sync.Mutex
	seen []*llmproviders.CompletionRequest
	says *llmproviders.Usage
	set  bool // says holds, in the place of used
}

// used is the usage of an answer of the model, and cost its price in millionths of a dollar.
var used = llmproviders.Usage{InputTokens: 30, CachedTokens: 20, OutputTokens: 5}

const cost = 10 + 2 + 2*5

var tools = []llmproviders.ToolSpec{{Name: "logs", Description: "Read logs.", Params: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}}

func ask(text string) *llm.Request {
	return &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: text}}}
}

func asJSON(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return b.String()
}

func (e *env) fail(format string, a ...any) { e.t.Helper(); e.t.Fatalf(e.id+": "+format, a...) }

func (e *env) ctx(tenant string) context.Context { return tenantsfake.As(e.t.Context(), tenant) }

// run is a run over every tier with room for tokens.
func (e *env) run(id string, steps int) llm.Run {
	return llm.Run{ID: id, Pillar: "incident", Kind: "ask", Lowest: llm.Fast, Highest: llm.Deep,
		Caps: llm.Caps{Steps: steps, InputTokens: 1e6, OutputTokens: 1e6, Deadline: time.Hour}}
}

func (e *env) open(tenant string, r llm.Run) (llm.View, error) {
	return e.g.Open(e.c, e.ctx(tenant), r)
}

func (e *env) opened(tenant string, r llm.Run) llm.View {
	e.t.Helper()
	v, err := e.open(tenant, r)
	if err != nil || v == nil {
		e.fail("Open of %s for %s = %v, %v; want a view", r.ID, tenant, v, err)
	}
	return v
}

// spent opens a run that the budget of the day has to refuse, and returns the refusal.
func (e *env) spent(tenant string) *llm.Budget {
	e.t.Helper()
	var b *llm.Budget
	if _, err := e.open(tenant, e.run("refused", 9)); !errors.As(err, &b) {
		e.fail("Open with no budget left = %v, want *Budget", err)
	}
	return b
}

func (e *env) closed(v llm.View) llm.Totals {
	e.t.Helper()
	got, err := v.Close(e.ctx(Tenant))
	if err != nil {
		e.fail("Close = %v", err)
	}
	return got
}

func (e *env) stream(v llm.View, r *llm.Request) error {
	return v.Stream(e.ctx(Tenant), llm.Standard, r, &llmproviders.Collector{})
}

func (e *env) capped(err error, name, what string) {
	e.t.Helper()
	var c *llm.Cap
	if !errors.As(err, &c) || c.Name != name {
		e.fail("%s = %v, want *Cap on %s", what, err, name)
	}
}

// ends returns the error of call, which has to return soon.
func (e *env) ends(call func() error) error {
	e.t.Helper()
	out := make(chan error, 1)
	go func() { out <- call() }()
	select {
	case err := <-out:
		return err
	case <-time.After(10 * time.Second):
		e.fail("the call did not end within 10 s")
		return nil
	}
}

// at runs do n times at once.
func (e *env) at(n int, do func(i int)) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { do(i) })
	}
	wg.Wait()
	if e.t.Failed() {
		e.t.FailNow()
	}
}

// answer is the model of the suite: it answers in two chunks, with the usage used.
func (e *env) answer(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	e.mu.Lock()
	e.seen = append(e.seen, r)
	says := &used
	if e.set {
		says = e.says
	}
	e.mu.Unlock()
	if err := out.Send(&llmproviders.Chunk{Text: "bec"}); err != nil {
		return err
	}
	return out.Send(&llmproviders.Chunk{Text: "ause", Model: r.Model, Finish: llmproviders.FinishStop, Usage: says})
}

// usage has the model report u from now on, nil for nothing.
func (e *env) usage(u *llmproviders.Usage) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.says, e.set = u, true
}

// hang has the model wait for the end of its context from now on, and returns what says that a
// request has come.
func (e *env) hang() <-chan struct{} {
	begun := make(chan struct{}, 8)
	e.Upstream(func(ctx context.Context, _ *llmproviders.CompletionRequest, _ llmproviders.ChunkSink) error {
		begun <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	return begun
}

func (e *env) got() []*llmproviders.CompletionRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.seen)
}
