// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the llmProviders definition (07-c4-plugin-sdk.md section
// 8.2). The obligations half is what a provider owes and runs against an upstream that the caller
// has recorded, which answers Exchanges; the guard half is what the dispatcher owes and runs on
// the real one and on the recording fake, with a provider of the suite. The suite names no upstream.
//
// The guard half reaches the dispatcher as its consumers do, by the Call that its caller hands in,
// since the registry has no method that calls a provider. What the dispatcher owes to a run beside
// what is here, the budget in its unit, the price that is absent, the caps, and the instance key
// that holds only under a run lease, is in terms of the key llm and is held by the suite of that
// definition. The cases of a provider that is off for one tenant arrive with the table of S4b,
// under a raised revision.
//
// A failed case prints one line, which starts with its id.
package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Tenant is the tenant of every call of the obligations half, and of the guard half where it needs
// no second one.
const Tenant = "acme"

// Subject is the implementation under test, made by Contribution or Dispatcher.
type Subject struct {
	fiber *kernel.Fiber
	way   *Way
}

// Way is how the guard half reaches a dispatcher. All its calls are of one run.
type Way struct {
	// Call returns the way in to the provider registered under name that the dispatcher gives its
	// consumers. The tenant of a call is that of the handle in its context.
	Call func(name string) llmproviders.Provider
	// Seed is a text that the bound scrub takes out of a request.
	Seed string
	// Metered returns what the dispatcher metered under the run, a call each, in order.
	Metered func() []llmproviders.Usage
	// Pause sets agents-paused, or ends it.
	Pause func(on bool)
	// Bare says that the dispatcher gives its consumers no way to Embed and Models, which the
	// gateway does not while nobody asks for one (ADR-012 decision 1). No case calls them then.
	Bare bool
}

// Dispatcher names the fiber of a dispatcher under test, which provides llmproviders.Key: Run
// runs the guard half on it.
func Dispatcher(f *kernel.Fiber, w Way) Subject { return Subject{f, &w} }

// Contribution names the fiber of a provider under test, mounted on a root where nothing provides
// llmproviders.Key, whose upstream answers Exchanges: Run runs the obligations half on it.
func Contribution(f *kernel.Fiber) Subject { return Subject{f, nil} }

// Mount mounts the implementation under test on a root of its own. Run calls it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

type check struct {
	id  string
	run func(e *env)
}

// Obligations and Guards are the ids of the cases of each half, in their order.
var Obligations, Guards = ids(obligations), ids(guards)

func ids(cs []check) (out []string) {
	for _, c := range cs {
		out = append(out, c.id)
	}
	return out
}

// Run runs the half that the subject of the first mount asks for.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	s, root := mount(t)
	cases, setup := guards, (*env).guard
	if s.way == nil {
		cases, setup = obligations, (*env).obligation
	}
	rec := deftest.Ran(t, "llmproviders", deftest.Half(s.way != nil))
	for i, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "llmproviders/"), func(t *testing.T) {
			if i > 0 {
				s, root = mount(t)
			}
			e := &env{t: t, id: c.id, root: root, s: s}
			setup(e)
			c.run(e)
		})
	}
}

var obligations = []check{
	{"llmproviders/register", func(e *env) {
		if labels, _ := e.s.fiber.Effects(e.t.Context()); !slices.Contains(labels, llmproviders.Label(e.name)) {
			e.fail("the row does not hold the registration %q in its ledger: %v", llmproviders.Label(e.name), labels)
		}
	}},
	{"llmproviders/complete", func(e *env) { e.answers(plain(), plainAnswer) }},
	{"llmproviders/tool-calls", func(e *env) { e.answers(calling(), callingAnswer) }},
	{"llmproviders/conversation", func(e *env) { e.answers(answering(), answeringAnswer) }},
	{"llmproviders/length", func(e *env) { e.answers(short(), shortAnswer) }},
	{"llmproviders/embed", func(e *env) {
		if got, err := e.p.Embed(e.ctx(), embedding()); err != nil || !reflect.DeepEqual(got, embedAnswer) {
			e.fail("Embed = %+v, %v; want %+v: a vector for each text, in order, and the usage", got, err, embedAnswer)
		}
	}},
	{"llmproviders/models", func(e *env) {
		if got, err := e.p.Models(e.ctx()); err != nil || !slices.Equal(got, models) {
			e.fail("Models = %v, %v; want %v", got, err, models)
		}
	}},
	{"llmproviders/overload", func(e *env) {
		for method, err := range e.refusals(ModelFull) {
			var full *llmproviders.Overloaded
			if !errors.As(err, &full) || full.RetryAfter != RetryAfter || errors.Is(err, llmproviders.ErrRequest) {
				e.fail("%s of an upstream that is overloaded = %v, want an *Overloaded with RetryAfter %s", method, err, RetryAfter)
			}
		}
	}},
	{"llmproviders/refused", func(e *env) {
		for method, err := range e.refusals(ModelLost) {
			var full *llmproviders.Overloaded
			if !errors.Is(err, llmproviders.ErrRequest) || errors.As(err, &full) {
				e.fail("%s of a model that the upstream does not serve = %v, want ErrRequest", method, err)
			}
		}
		for method, err := range e.refusals("") {
			if !errors.Is(err, llmproviders.ErrRequest) {
				e.fail("%s with no model = %v, want ErrRequest", method, err)
			}
		}
	}},
	{"llmproviders/cut", func(e *env) {
		got := &tape{}
		err := e.p.Stream(e.ctx(), ask(ModelCut), got)
		var full *llmproviders.Overloaded
		if err == nil || errors.Is(err, llmproviders.ErrRequest) || errors.As(err, &full) || len(got.chunks) == 0 || got.finished() {
			e.fail("Stream of an answer that breaks off = %v, with the chunks %+v; want an error after the first chunk, and no last one", err, got.chunks)
		}
		if resp, err := e.p.Complete(e.ctx(), ask(ModelCut)); err == nil {
			e.fail("Complete of an answer that breaks off = %+v, want an error", resp)
		}
	}},
	{"llmproviders/sink", func(e *env) {
		full, sent := errors.New("the sink is full"), 0
		if err := e.p.Stream(e.ctx(), plain(), sink(func(*llmproviders.Chunk) error { sent++; return full })); !errors.Is(err, full) || sent != 1 {
			e.fail("Stream to a sink that fails = %v after %d chunks, want its error after one", err, sent)
		}
	}},
	{"llmproviders/cancel", func(e *env) {
		ctx, cancel := context.WithCancel(e.ctx())
		defer cancel()
		if err := e.ends(func() error {
			return e.p.Stream(ctx, ask(ModelStalled), sink(func(*llmproviders.Chunk) error { cancel(); return nil }))
		}); !errors.Is(err, context.Canceled) {
			e.fail("Stream that its caller cancels after a chunk = %v, want context.Canceled", err)
		}
		late, cancel := context.WithTimeout(e.ctx(), 50*time.Millisecond)
		defer cancel()
		if err := e.ends(func() error { _, err := e.p.Complete(late, ask(ModelStalled)); return err }); !errors.Is(err, context.DeadlineExceeded) {
			e.fail("Complete past the deadline of its context = %v, want context.DeadlineExceeded", err)
		}
		for method, err := range e.all(ctx, e.p, ModelChat) {
			if !errors.Is(err, context.Canceled) {
				e.fail("%s under a context that is cancelled = %v, want context.Canceled", method, err)
			}
		}
	}},
	{"llmproviders/release", func(e *env) {
		begun, out := make(chan struct{}), make(chan error, 1)
		go func() {
			out <- e.p.Stream(e.ctx(), ask(ModelStalled), sink(func(*llmproviders.Chunk) error { close(begun); return nil }))
		}()
		select {
		case <-begun:
		case err := <-out:
			e.fail("Stream = %v before its first chunk", err)
		}
		e.dispose(e.s.fiber)
		if err := e.ends(func() error { return <-out }); !errors.Is(err, kernel.ErrInactive) {
			e.fail("Stream in flight while its row unloads = %v, want kernel.ErrInactive", err)
		}
		if got := e.rec.Inventory(); len(got) != 0 {
			e.fail("the registrations %v outlived their row", got)
		}
		for method, err := range e.all(e.ctx(), e.p, ModelChat) {
			if !errors.Is(err, kernel.ErrInactive) {
				e.fail("%s after the row was disposed = %v, want kernel.ErrInactive", method, err)
			}
		}
	}},
}

var guards = []check{
	{"llmproviders/guard-register", func(e *env) {
		f := e.mount(row("probe", e.probe))
		if got := e.reg.Inventory(); !slices.Equal(got, []string{"probe"}) {
			e.fail("Inventory = %v, want [probe]", got)
		}
		if labels, _ := f.Effects(e.t.Context()); !slices.Contains(labels, llmproviders.Label("probe")) {
			e.fail("the registration is no effect of its row: %v", labels)
		}
		for _, name := range []string{"", "probe"} {
			if err := deftest.Failure(e.t, e.root.Plugin(row(name, e.probe), nil)); !errors.Is(err, llmproviders.ErrName) {
				e.fail("Register(%q) = %v, want ErrName", name, err)
			}
		}
		e.mount(row("other", e.probe))
		if got := e.reg.Inventory(); !slices.Equal(got, []string{"other", "probe"}) {
			e.fail("Inventory = %v, want the two names, sorted", got)
		}
	}},
	{"llmproviders/guard-pass", func(e *env) {
		e.mount(row("probe", e.probe))
		if got, err := e.call.Complete(e.ctx(), calling()); err != nil || !reflect.DeepEqual(got, callingAnswer) {
			e.fail("Complete = %+v, %v; want the answer of the provider, %+v", got, err, callingAnswer)
		}
		got := &tape{}
		if err := e.call.Stream(e.ctx(), calling(), got); err != nil || !reflect.DeepEqual(got.chunks, probeChunks) {
			e.fail("Stream sent %+v, %v; want the chunks of the provider as they came", got.chunks, err)
		}
		if e.s.way.Bare {
			return
		}
		if got, err := e.call.Embed(e.ctx(), embedding()); err != nil || !reflect.DeepEqual(got, embedAnswer) {
			e.fail("Embed = %+v, %v; want %+v", got, err, embedAnswer)
		}
		if got, err := e.call.Models(e.ctx()); err != nil || !slices.Equal(got, models) {
			e.fail("Models = %v, %v; want %v", got, err, models)
		}
	}},
	{"llmproviders/guard-scrub", func(e *env) {
		e.mount(row("probe", e.probe))
		req, seed := answering(), " "+e.s.way.Seed+" "
		for i := range req.Messages {
			req.Messages[i].Text += seed
		}
		req.Tools = slices.Clone(tools)
		req.Tools[0].Description = seed
		req.Messages[2].ToolCalls = slices.Clone(calls)
		req.Messages[2].ToolCalls[0].Arguments = `{"query": "` + e.s.way.Seed + `"}`
		_, errComplete := e.call.Complete(e.ctx(), req)
		errStream := e.call.Stream(e.ctx(), req, &tape{})
		want, errEmbed := 2, error(nil)
		if !e.s.way.Bare {
			want = 3
			_, errEmbed = e.call.Embed(e.ctx(), &llmproviders.EmbedRequest{Model: ModelEmbed, Input: []string{"x", seed}})
		}
		if err := errors.Join(errComplete, errStream, errEmbed); err != nil || len(e.probe.got()) != want {
			e.fail("the provider got %d requests of %d: %v", len(e.probe.got()), want, err)
		}
		for i, got := range e.probe.got() {
			if e.s.way.Seed == "" || strings.Contains(got, e.s.way.Seed) {
				e.fail("the request %d reached the provider with the seed %q unscrubbed: %s", i, e.s.way.Seed, got)
			}
		}
		if !strings.Contains(req.Messages[0].Text, seed) || !strings.Contains(req.Messages[2].ToolCalls[0].Arguments, e.s.way.Seed) {
			e.fail("the scrub changed the request of the caller")
		}
	}},
	{"llmproviders/guard-metered", func(e *env) {
		e.mount(row("probe", e.probe))
		_, errComplete := e.call.Complete(e.ctx(), plain())
		errStream := e.call.Stream(e.ctx(), plain(), &tape{})
		want, errEmbed := []llmproviders.Usage{*callingAnswer.Usage, *callingAnswer.Usage}, error(nil)
		if !e.s.way.Bare {
			want = append(want, *embedAnswer.Usage)
			_, errEmbed = e.call.Embed(e.ctx(), embedding())
		}
		if got := e.s.way.Metered(); errors.Join(errComplete, errStream, errEmbed) != nil || !slices.Equal(got, want) {
			e.fail("a Complete, a Stream and an Embed are metered as %+v, want %+v (%v, %v, %v)", got, want, errComplete, errStream, errEmbed)
		}
	}},
	{"llmproviders/guard-paused", func(e *env) {
		e.mount(row("probe", e.probe))
		e.s.way.Pause(true)
		_, errComplete := e.call.Complete(e.ctx(), plain())
		errStream := e.call.Stream(e.ctx(), plain(), &tape{})
		errEmbed := errors.New("no way to embed")
		if !e.s.way.Bare {
			_, errEmbed = e.call.Embed(e.ctx(), embedding())
		}
		if errComplete == nil || errStream == nil || errEmbed == nil {
			e.fail("while the agents are paused Complete = %v, Stream = %v, Embed = %v; want each refused", errComplete, errStream, errEmbed)
		}
		if got := e.probe.got(); len(got) != 0 {
			e.fail("the provider was called while the agents are paused: %v", got)
		}
		e.s.way.Pause(false)
		if _, err := e.call.Complete(e.ctx(), plain()); err != nil {
			e.fail("Complete after the pause = %v", err)
		}
	}},
	{"llmproviders/guard-refusals", func(e *env) {
		e.mount(row("probe", e.probe))
		for _, want := range []error{&llmproviders.Overloaded{RetryAfter: RetryAfter}, fmt.Errorf("%w: no such model", llmproviders.ErrRequest)} {
			e.probe.set(func(context.Context) error { return want })
			for i := range bound {
				if _, err := e.call.Complete(e.ctx(), plain()); !errors.Is(err, want) {
					e.fail("call %d of a provider that answers %v = %v; want that error each time: it opens no breaker", i+1, want, err)
				}
			}
		}
	}},
	{"llmproviders/guard-effect", func(e *env) {
		var late *kernel.Context
		f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/holder", Apply: func(c *kernel.Context, _ any) error { late = c; return nil }}))
		e.dispose(f)
		if err := e.reg.Register(late, "probe", e.probe); !errors.Is(err, kernel.ErrInactiveEffect) {
			e.fail("Register from a disposed fiber = %v, want kernel.ErrInactiveEffect", err)
		}
	}},
	{"llmproviders/guard-dispose", func(e *env) {
		f := e.mount(row("probe", e.probe))
		e.dispose(f)
		if got := e.reg.Inventory(); len(got) != 0 {
			e.fail("Inventory = %v after the row was disposed", got)
		}
		if _, err := e.call.Complete(e.ctx(), plain()); err == nil || len(e.probe.got()) != 0 {
			e.fail("Complete after the row was disposed = %v, with %d calls of its provider; want an error and none", err, len(e.probe.got()))
		}
	}},
	{"llmproviders/guard-release", func(e *env) {
		old := e.reg
		e.released(func() error { return e.s.fiber.Update(e.t.Context(), nil) }, old)
		deftest.Active(e.t, e.s.fiber) // the second activation serves, and the first does not
		e.released(func() error { return e.s.fiber.Dispose(e.t.Context()) }, old)
	}},
	{"llmproviders/guard-side-door", func(e *env) {
		if doors := deftest.SideDoors[llmproviders.Registry](e.reg); len(doors) > 0 {
			e.fail("the provided registry has methods outside its interface: %v", doors)
		}
	}},
	{"llmproviders/guard-lease", func(e *env) {
		h, disposed := newHeld(), make(chan struct{})
		e.probe.set(h.wait)
		f := e.mount(row("probe", e.probe, disposed))
		out := make(chan error, 1)
		go func() { _, err := e.call.Complete(e.ctx(), plain()); out <- err }()
		e.enters(h)
		_ = f.Dispose(e.t.Context())
		select {
		case <-disposed:
			close(h.release)
			e.fail("the row was disposed while a call of its provider was in flight")
		case <-time.After(leaseWait):
		}
		close(h.release)
		if err := <-out; err != nil {
			e.fail("the call in flight while its row was disposed = %v", err)
		}
	}},
	{"llmproviders/guard-deadline", func(e *env) {
		e.probe.set(func(ctx context.Context) error {
			if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > 30*time.Minute {
				return errors.New("no deadline within half an hour")
			}
			<-ctx.Done()
			return ctx.Err()
		})
		e.mount(row("probe", e.probe))
		far, cancel := context.WithTimeout(e.ctx(), 24*time.Hour)
		defer cancel()
		if err := e.call.Stream(far, plain(), &tape{}); !errors.Is(err, context.DeadlineExceeded) {
			e.fail("Stream of a provider that waits for the end of its context = %v, want context.DeadlineExceeded", err)
		}
	}},
	{"llmproviders/guard-cap", func(e *env) {
		h := newHeld()
		e.probe.set(h.wait)
		e.mount(row("probe", e.probe))
		ctx, cancel := context.WithCancel(e.ctx())
		var wg sync.WaitGroup
		for range bound {
			wg.Go(func() { _, _ = e.call.Complete(ctx, plain()) })
		}
		e.enters(h)
		time.Sleep(capWait)
		n := len(h.entered) + 1
		cancel()
		close(h.release)
		wg.Wait()
		if n == bound {
			e.fail("%d calls of one row were in flight at once: the dispatcher has no cap", n)
		}
		e.probe.set(nil)
		if _, err := e.call.Complete(e.ctx(), plain()); err != nil {
			e.fail("Complete after the calls of the row returned = %v", err)
		}
	}},
	{"llmproviders/guard-breaker", func(e *env) {
		entered := make(chan struct{})
		e.probe.set(func(ctx context.Context) error {
			entered <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		})
		e.mount(row("probe", e.probe))
		for range bound {
			ctx, cancel := context.WithCancel(e.ctx())
			go func() { <-entered; cancel() }()
			if _, err := e.call.Complete(ctx, plain()); !errors.Is(err, context.Canceled) {
				e.fail("Complete that its caller cancelled while the provider ran = %v, want context.Canceled: it opens no breaker", err)
			}
		}
		failing := errors.New("the upstream failed")
		e.probe.set(func(context.Context) error { return failing })
		for i := 0; ; i++ {
			before := len(e.probe.got())
			_, err := e.call.Complete(e.ctx(), plain())
			if err == nil || i > bound {
				e.fail("call %d of a failing provider = %v; want an error, and no call of it once the breaker opens", i+1, err)
			}
			if len(e.probe.got()) == before {
				break
			}
			if !errors.Is(err, failing) {
				e.fail("call %d of a failing provider = %v, want its error", i+1, err)
			}
		}
		e.probe.set(nil)
		for end := time.Now().Add(trialWait); ; time.Sleep(trialWait / 1000) {
			if _, err := e.call.Complete(e.ctx(), plain()); err == nil {
				break
			} else if time.Now().After(end) {
				e.fail("with the provider sound again Complete = %v; want within %s a trial that closes the breaker", err, trialWait)
			}
		}
	}},
	{"llmproviders/guard-tenants", func(e *env) {
		failing := errors.New("the upstream failed")
		e.probe.set(func(ctx context.Context) error {
			if h, _ := tenants.FromContext(ctx); h.Tenant() == Tenant {
				return failing
			}
			return nil
		})
		e.mount(row("probe", e.probe))
		for i := 0; ; i++ {
			before := len(e.probe.got())
			if _, err := e.call.Complete(e.ctx(), plain()); err == nil || i > bound {
				e.fail("call %d of a provider that fails for the tenant %s = %v; want an error, and no call of it once the breaker opens", i+1, Tenant, err)
			}
			if len(e.probe.got()) == before {
				break
			}
		}
		if _, err := e.call.Complete(tenantsfake.As(e.t.Context(), "globex"), plain()); err != nil {
			e.fail("the breaker of the tenant %s holds back the call of another tenant, or the provider did not get its handle: %v", Tenant, err)
		}
	}},
	{"llmproviders/guard-panic", func(e *env) {
		e.probe.set(func(context.Context) error { panic("the provider is broken") })
		e.mount(row("probe", e.probe))
		if _, err := e.call.Complete(e.ctx(), plain()); err == nil {
			e.fail("Complete of a provider that panics passed")
		}
		e.probe.set(nil)
		if _, err := e.call.Complete(e.ctx(), plain()); err != nil {
			e.fail("Complete after a panic of the provider = %v", err)
		}
	}},
}

// leaseWait is how long a dispatcher with no lease has to dispose a row with a call in flight,
// capWait how long one with no cap has to start every call, trialWait how long an open breaker
// has to let a trial through, and endWait how long a call has to notice its end; bound is above
// any cap and any count of failures of a dispatcher.
const (
	leaseWait = 500 * time.Millisecond
	capWait   = 500 * time.Millisecond
	trialWait = 90 * time.Second
	endWait   = 10 * time.Second
	bound     = 64
)

// env is what one case runs on: p of the obligations half is the provider under test, registered
// under name; call of the guard half is the way in to probe, which no row holds yet.
type env struct {
	t     *testing.T
	id    string
	root  *kernel.Root
	s     Subject
	rec   *fake.Registry
	name  string
	p     llmproviders.Provider
	reg   llmproviders.Registry
	call  llmproviders.Provider
	probe *probe
}

func (e *env) fail(format string, a ...any) { e.t.Helper(); e.t.Fatalf(e.id+": "+format, a...) }

// ctx is the context of a call: it carries the handle of Tenant.
func (e *env) ctx() context.Context { return tenantsfake.As(e.t.Context(), Tenant) }

func (e *env) obligation() {
	e.t.Helper()
	rec, p := fake.New()
	e.mount(p)
	_ = e.root.Settle(e.t.Context())
	names := rec.Inventory()
	if st, _ := e.s.fiber.State(e.t.Context()); st != kernel.Active || len(names) != 1 {
		e.fail("the row is %s and registered %v; want it ACTIVE with one provider: %v", st, names, e.s.fiber.Await(e.t.Context()))
	}
	e.rec, e.name = rec, names[0]
	e.p, _ = rec.Contribution(e.name)
}

func (e *env) guard() {
	e.t.Helper()
	deftest.Active(e.t, e.s.fiber)
	_, _, e.reg = deftest.Consume(e.t, e.root, llmproviders.Key)
	e.call, e.probe = e.s.way.Call("probe"), &probe{}
}

// answers asks for req whole and as a stream, and wants want each time.
func (e *env) answers(req *llmproviders.CompletionRequest, want *llmproviders.CompletionResponse) {
	e.t.Helper()
	got, err := e.p.Complete(e.ctx(), req)
	if err != nil || !reflect.DeepEqual(got, want) {
		e.fail("Complete = %+v, %v; want %+v with the usage %+v", got, err, want, want.Usage)
	}
	var all llmproviders.Collector
	if err := e.p.Stream(e.ctx(), req, &all); err != nil {
		e.fail("Stream = %v", err)
	}
	if got, err := all.Response(); err != nil || !reflect.DeepEqual(got, want) {
		e.fail("the chunks of Stream make %+v, %v; want %+v with the usage %+v", got, err, want, want.Usage)
	}
}

// all calls each method of p for model and yields its error, with a Stream that sent no chunk.
func (e *env) all(ctx context.Context, p llmproviders.Provider, model string) func(func(string, error) bool) {
	return func(yield func(string, error) bool) {
		_, err := p.Complete(ctx, ask(model))
		if !yield("Complete", err) {
			return
		}
		got := &tape{}
		if err = p.Stream(ctx, ask(model), got); len(got.chunks) > 0 {
			err = fmt.Errorf("a chunk came before the refusal %w", err)
		}
		if !yield("Stream", err) {
			return
		}
		if _, err = p.Embed(ctx, &llmproviders.EmbedRequest{Model: model, Input: embedding().Input}); !yield("Embed", err) {
			return
		}
		_, err = p.Models(ctx)
		yield("Models", err)
	}
}

// refusals is all for the methods that name a model, each of which has to refuse it with no chunk.
func (e *env) refusals(model string) func(func(string, error) bool) {
	return func(yield func(string, error) bool) {
		for method, err := range e.all(e.ctx(), e.p, model) {
			if err != nil && strings.HasPrefix(err.Error(), "a chunk came") {
				e.fail("%s: %v", method, err)
			}
			if method != "Models" && !yield(method, err) {
				return
			}
		}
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
	case <-time.After(endWait):
		e.fail("the call did not end within %s", endWait)
		return nil
	}
}

// enters waits until the provider is called.
func (e *env) enters(h *held) {
	e.t.Helper()
	select {
	case <-h.entered:
	case <-time.After(endWait):
		e.fail("the provider was not called within %s", endWait)
	}
}

// released ends the activation of the dispatcher by end and holds old, its registry, to
// kernel.ErrInactive.
func (e *env) released(end func() error, old llmproviders.Registry) {
	e.t.Helper()
	if err := end(); err != nil {
		e.fail("release: %v", err)
	}
	_ = e.s.fiber.Await(e.t.Context())
	_ = e.root.Settle(e.t.Context())
	var live *kernel.Context
	f := e.mount(kernel.Define(kernel.Plugin{ID: "conformance/live", Apply: func(c *kernel.Context, _ any) error { live = c; return nil }}))
	if err := old.Register(live, "probe", e.probe); !errors.Is(err, kernel.ErrInactive) || len(old.Inventory()) != 0 {
		e.fail("a released registry answers Register = %v, Inventory = %v; want kernel.ErrInactive and nothing listed", err, old.Inventory())
	}
	e.dispose(f)
}

func (e *env) mount(p kernel.Plugin) *kernel.Fiber {
	e.t.Helper()
	f := e.root.Plugin(p, nil)
	err := f.Await(e.t.Context())
	if st, _ := f.State(e.t.Context()); st != kernel.Active {
		e.fail("%s is %s, want ACTIVE: %v", p.ID, st, err)
	}
	return f
}

func (e *env) dispose(f *kernel.Fiber) { e.t.Helper(); deftest.Dispose(e.t, e.root, f) }

// row is a row that registers p under name. It closes each of disposed when its effects are
// disposed.
func row(name string, p llmproviders.Provider, disposed ...chan struct{}) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "conformance/provider", Inject: []kernel.Dep{kernel.Need(llmproviders.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			for _, d := range disposed {
				c.Defer("conformance/disposed", func(context.Context) error { close(d); return nil })
			}
			return llmproviders.Key.Of(c).Register(c, name, p)
		}})
}

// sink is a ChunkSink made of a function.
type sink func(*llmproviders.Chunk) error

func (s sink) Send(k *llmproviders.Chunk) error { return s(k) }

// tape is a ChunkSink that keeps the chunks.
type tape struct{ chunks []llmproviders.Chunk }

func (t *tape) Send(k *llmproviders.Chunk) error { t.chunks = append(t.chunks, *k); return nil }

func (t *tape) finished() bool {
	return slices.ContainsFunc(t.chunks, func(k llmproviders.Chunk) bool { return k.Finish != "" })
}

// probe is the provider of the suite. It answers with the tool calls, or as set says.
type probe struct {
	mu   sync.Mutex
	do   func(context.Context) error
	seen []string // the requests, as text
}

func (p *probe) set(do func(context.Context) error) { p.mu.Lock(); defer p.mu.Unlock(); p.do = do }

func (p *probe) got() []string { p.mu.Lock(); defer p.mu.Unlock(); return slices.Clone(p.seen) }

// text is the JSON text of a request, as it stands.
func text(req any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(req)
	return b.String()
}

func (p *probe) call(ctx context.Context, req string) error {
	p.mu.Lock()
	p.seen = append(p.seen, req)
	do := p.do
	p.mu.Unlock()
	if do != nil {
		return do(ctx)
	}
	return nil
}

func (p *probe) Complete(ctx context.Context, req *llmproviders.CompletionRequest) (*llmproviders.CompletionResponse, error) {
	if err := p.call(ctx, text(req)); err != nil {
		return nil, err
	}
	resp := *callingAnswer
	return &resp, nil
}

// probeChunks are callingAnswer as the probe streams it, the arguments of the first call in two
// parts.
var probeChunks = []llmproviders.Chunk{
	{ToolCalls: []llmproviders.ToolCallChunk{{Index: 0, ID: calls[0].ID, Name: calls[0].Name, Arguments: calls[0].Arguments[:8]}}},
	{ToolCalls: []llmproviders.ToolCallChunk{{Index: 0, Arguments: calls[0].Arguments[8:]}}},
	{ToolCalls: []llmproviders.ToolCallChunk{{Index: 1, ID: calls[1].ID, Name: calls[1].Name, Arguments: calls[1].Arguments}}},
	{Model: ModelChat, Finish: llmproviders.FinishToolCalls, Usage: callingAnswer.Usage},
}

func (p *probe) Stream(ctx context.Context, req *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	if err := p.call(ctx, text(req)); err != nil {
		return err
	}
	for _, k := range probeChunks {
		if err := out.Send(&k); err != nil {
			return err
		}
	}
	return nil
}

func (p *probe) Embed(ctx context.Context, req *llmproviders.EmbedRequest) (*llmproviders.EmbedResponse, error) {
	if err := p.call(ctx, text(req)); err != nil {
		return nil, err
	}
	resp := *embedAnswer
	return &resp, nil
}

func (p *probe) Models(ctx context.Context) ([]llmproviders.Model, error) {
	if err := p.call(ctx, "models"); err != nil {
		return nil, err
	}
	return slices.Clone(models), nil
}

// held is a call that waits for release, whatever its context.
type held struct{ entered, release chan struct{} }

func newHeld() *held { return &held{make(chan struct{}, 2*bound), make(chan struct{})} }

func (h *held) wait(context.Context) error {
	h.entered <- struct{}{}
	<-h.release
	return nil
}
