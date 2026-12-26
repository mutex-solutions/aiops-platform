// SPDX-License-Identifier: Apache-2.0

package llmgateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	llmgateway "github.com/mutex-solutions/aiops-platform/plugins/llm-gateway"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/conformance"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A price that is not stated is no zero: the row does not start, and the error names the entry and
// the field (ADR-012 decision 7).
func TestAnAbsentPriceFailsValidate(t *testing.T) {
	zero := func(change map[string]any) map[string]any {
		p := map[string]any{"inputPerMillion": "0", "cachedInputPerMillion": "0", "outputPerMillion": "0"}
		for k, v := range change {
			if p[k] = v; v == nil {
				delete(p, k)
			}
		}
		return p
	}
	for name, c := range map[string]struct {
		models []any
		wants  []string // nil for a config that the row takes
	}{
		"an explicit zero":         {[]any{model(llm.Runs, nil)}, nil},
		"a rate":                   {[]any{model(llm.USD, nil)}, nil},
		"one rate above zero":      {[]any{model(llm.Runs, map[string]any{"price": zero(map[string]any{"outputPerMillion": "0.000001"})})}, nil},
		"an empty price":           {[]any{model(llm.Runs, map[string]any{"price": map[string]any{}})}, []string{"models[0]", "default", "no price"}},
		"no rate for the input":    {[]any{model(llm.Runs, map[string]any{"price": zero(map[string]any{"inputPerMillion": nil})})}, []string{"default", "price.inputPerMillion is left out"}},
		"no rate for the cache":    {[]any{model(llm.USD, map[string]any{"price": zero(map[string]any{"cachedInputPerMillion": nil, "inputPerMillion": "1"})})}, []string{"default", "price.cachedInputPerMillion is left out"}},
		"no rate for the output":   {[]any{model(llm.Runs, map[string]any{"price": zero(map[string]any{"outputPerMillion": nil})})}, []string{"default", "price.outputPerMillion is left out"}},
		"a rate below zero":        {[]any{model(llm.Runs, map[string]any{"price": zero(map[string]any{"outputPerMillion": "-1"})})}, []string{"price.outputPerMillion", "no amount"}},
		"a rate of seven decimals": {[]any{model(llm.Runs, map[string]any{"price": zero(map[string]any{"outputPerMillion": "0.0000001"})})}, []string{"price.outputPerMillion", "no amount"}},
		"two units": {[]any{model(llm.USD, map[string]any{"tiers": []any{"fast"}}), model(llm.Runs, map[string]any{"alias": "free", "tiers": []any{"standard", "deep"}})},
			[]string{"models[1]", "free", "one budget"}},
		"a tier with no entry":  {[]any{model(llm.Runs, map[string]any{"tiers": []any{"fast", "deep"}})}, []string{"no entry serves the tier standard"}},
		"a tier with two":       {[]any{model(llm.Runs, map[string]any{"tiers": []any{"fast", "standard", "deep"}}), model(llm.Runs, map[string]any{"alias": "two", "tiers": []any{"deep"}})}, []string{"models[1]", "deep"}},
		"two entries, one mute": {[]any{model(llm.Runs, nil), model(llm.Runs, map[string]any{"alias": "two"})}, []string{"tiers is empty"}},
		"no limits":             {[]any{model(llm.Runs, map[string]any{"contextTokens": int64(0)})}, []string{"contextTokens"}},
		"no model":              {nil, []string{"no entry serves the tier fast"}},
	} {
		_, err := llmgateway.Plugin.Decode(config(c.models...))
		if (err != nil) != (c.wants != nil) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range c.wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want it to name %q", name, err, want)
			}
		}
	}
	absent := model(llm.Runs, nil)
	delete(absent, "price")
	if _, err := llmgateway.Plugin.Decode(config(absent)); err == nil || !strings.Contains(err.Error(), "no price") {
		t.Errorf("an entry with no price: %v", err)
	}
}

// consumer is a fiber that holds llm.
type consumer struct {
	c *kernel.Context
	g llm.Gateway
}

func (s *site) consumer(t *testing.T) *consumer {
	t.Helper()
	k := &consumer{}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/holder", Inject: []kernel.Dep{kernel.Need(llm.Key)},
		Apply: func(c *kernel.Context, _ any) error { k.c, k.g = c, llm.Key.Of(c); return nil }}))
	return k
}

func acme(t *testing.T) context.Context { return tenantsfake.As(t.Context(), "acme") }

func (k *consumer) open(t *testing.T, r llm.Run) llm.View {
	t.Helper()
	v, err := k.g.Open(k.c, acme(t), r)
	if err != nil {
		t.Fatalf("Open of %s: %v", r.ID, err)
	}
	return v
}

// started returns a site whose clock runs, with an upstream that answers.
func started(t *testing.T, cfg map[string]any, real ...kernel.Plugin) (*site, *consumer) {
	t.Helper()
	s := newSite(t, cfg, nil, real...)
	if s.clk != nil {
		s.runs(t)
	}
	kerneltest.Mount(s.root, contribution("probe", &s.upstream))
	s.upstream.set(says("because", &llmproviders.Usage{InputTokens: 30, CachedTokens: 20, OutputTokens: 5}))
	return s, s.consumer(t)
}

// Each request that reached a model has a row, and each day of a tenant one, and none of them
// holds a text of the request or of the answer (ADR-012 decisions 9 and 10).
func TestTheMeterWritesEachCallAndNoText(t *testing.T) {
	s, k := started(t, config(model(llm.USD, nil)))
	v := k.open(t, wide("r-1"))
	ctx := acme(t)
	stream := func(r *llm.Request) error { return v.Stream(ctx, llm.Deep, r, &llmproviders.Collector{}) }
	if err := stream(ask("SE-RET question")); err != nil {
		t.Fatal(err)
	}
	s.upstream.set(says("SE-RETanswer", nil))
	if err := stream(ask("SE-RET question")); err != nil {
		t.Fatal(err)
	}
	s.upstream.set(func(_ context.Context, _ *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		return errors.Join(out.Send(&llmproviders.Chunk{Text: "SE-"}), errors.New("the line broke at SE-RET"))
	})
	if err := stream(ask("SE-RET question")); err == nil {
		t.Fatal("an answer that broke off passed")
	}
	s.upstream.set(func(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error {
		return llmproviders.ErrRequest
	})
	if err := stream(ask("SE-RET question")); !errors.Is(err, llmproviders.ErrRequest) {
		t.Fatalf("a refused request = %v", err)
	}
	if err := v.Report(ctx, 2, llmproviders.Usage{InputTokens: 7, OutputTokens: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Close(ctx); err != nil {
		t.Fatal(err)
	}
	var got []string
	s.query(t, `SELECT tenant_id, run_id, request, alias, model, tier, input_tokens, cached_tokens, output_tokens, counted_by, cost_micro_usd, input_rate, cached_rate, output_rate, ended,
		started_at > '2025-12-31' AND duration_ms >= 0 FROM llm_usage ORDER BY request`, func(rows rows) error {
		vals, err := rows.Values()
		got = append(got, fmt.Sprint(vals...))
		return err
	})
	row := func(n int, model string, in, cached, out int, by string, cost int, ended string) string {
		return fmt.Sprint("acme", "r-1", int64(n), "default", model, "deep", int64(in), int64(cached), int64(out), by, int64(cost), int64(1000000), int64(100000), int64(2000000), ended, true)
	}
	const bound = 15 + 3*16 + 2*conformance.OutputTokens // the highest price, where the model did not count
	want := []string{
		row(1, "upstream/"+conformance.Model, 30, 20, 5, "provider", 22, "stop"),
		row(2, "upstream/"+conformance.Model, 7, 0, 9, "harness", bound, "stop"), // the estimate was 5 and 4
		row(3, conformance.Model, 5, 0, 1, "estimate", bound, "failed"),
		row(4, conformance.Model, 0, 0, 0, "none", 0, "refused"),
	}
	if !slices.Equal(got, want) {
		t.Errorf("llm_usage holds\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if held := s.leases.Held("acme", "llm-gateway/usd/"+s.clk.Now().UTC().Format(time.DateOnly)); held != 22+2*bound {
		t.Errorf("the day is charged with %d, want what the calls cost, %d", held, 22+2*bound)
	}

	s.budget("acme", llm.USD, 3)
	for range 2 {
		if _, err := k.g.Open(k.c, ctx, wide("r-2")); err == nil {
			t.Fatal("a run opens past the budget")
		}
	}
	got = nil
	s.query(t, `SELECT tenant_id, day, unit, amount, refused_at > '2025-12-31' FROM llm_budget`, func(rows rows) error {
		vals, err := rows.Values()
		got = append(got, fmt.Sprint(vals...))
		return err
	})
	if want := []string{fmt.Sprint("acme", s.clk.Now().UTC().Format(time.DateOnly), "usd", int64(3), true)}; !slices.Equal(got, want) {
		t.Errorf("llm_budget holds %q, want %q", got, want)
	}
	for _, table := range []string{"llm_usage", "llm_budget", "llm_virtual_key"} {
		s.query(t, `SELECT x::text FROM `+table+` x`, func(rows rows) error {
			var text string // with the opening of the run, whose random letters spell any word
			err := rows.Scan(&text)
			if strings.Contains(text, "SE-") {
				t.Errorf("a row of %s holds a text: %s", table, text)
			}
			return err
		})
	}
}

// A request of a tenant whose tree is not mounted reaches no model, since a listener or a
// provider of the tenant may be in it.
func TestARequestWaitsForTheTreeOfItsTenant(t *testing.T) {
	trees, tp := treesfake.New()
	s, k := started(t, config(model(llm.Runs, nil)))
	kerneltest.Mount(s.root, tp)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	v := k.open(t, wide("r-1"))
	for _, mounted := range []bool{false, true} {
		trees.Set("acme", mounted)
		err := v.Stream(acme(t), llm.Deep, ask("why"), &llmproviders.Collector{})
		if mounted && err != nil || !mounted && !errors.Is(err, tenanttrees.ErrNoTree) {
			t.Errorf("a request with the tree mounted %v = %v", mounted, err)
		}
	}
}

// The first refusal of a day is the one that the row keeps.
func TestTheRowOfADayKeepsItsFirstRefusal(t *testing.T) {
	s := newSite(t, config(model(llm.Runs, nil)), nil)
	k := s.consumer(t)
	s.budget("acme", llm.Runs, 0)
	start := s.clk.Now()
	for range 2 {
		s.clk.Advance(time.Hour)
		if _, err := k.g.Open(k.c, acme(t), wide("r")); err == nil {
			t.Fatal("a run opens past the budget")
		}
	}
	s.query(t, `SELECT refused_at FROM llm_budget`, func(rows rows) error {
		var at time.Time
		err := rows.Scan(&at)
		if !at.Equal(start.Add(time.Hour)) {
			t.Errorf("the first refusal was at %s, want %s", at, start.Add(time.Hour))
		}
		return err
	})
}

// Nothing leaves while the scrub fails, and nothing of what it was given is in the error.
func TestNothingLeavesUnscrubbed(t *testing.T) {
	s, k := started(t, config(model(llm.USD, nil)))
	calls := 0
	s.upstream.set(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		calls++
		return out.Send(&llmproviders.Chunk{Finish: llmproviders.FinishStop})
	})
	v, broken := k.open(t, wide("r-1")), errors.New("the salt does not read")
	s.pii.Fail(broken)
	if err := v.Stream(acme(t), llm.Fast, ask("ask bob@example.org"), &llmproviders.Collector{}); !errors.Is(err, broken) || calls != 0 {
		t.Errorf("Stream while pii fails = %v with %d calls; want its error and none", err, calls)
	}
	got, err := v.Close(acme(t))
	if err != nil || got != (llm.Totals{}) {
		t.Errorf("Close = %+v, %v; want nothing used", got, err)
	}
	if held := s.leases.Inventory(); len(held) != 0 {
		t.Errorf("the leases %q are left", held)
	}
}

// listener is a row that denies a request, or sends it to another tier.
func listener(id string, verdict llm.Verdict, to llm.Tier) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Hooks: []kernel.HookUse{llm.Requests.Use(kernel.DefaultStage), llm.Routes.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			llm.Requests.On(c, kernel.DefaultStage, func(context.Context, llm.Asked) (llm.Verdict, error) { return verdict, nil })
			llm.Routes.On(c, kernel.DefaultStage, func(_ context.Context, a llm.Asked, next kernel.Next[llm.Tier]) (llm.Tier, error) {
				if b, _ := json.Marshal(a); strings.Contains(string(b), "SECRET") {
					return "", errors.New("the payload holds a text")
				}
				if to != "" {
					return to, nil
				}
				return next()
			})
			return nil
		}})
}

// The hooks come after the caps and the budget and before the scrub: a denial is an error of its
// own, and a listener may send a request to another tier inside the range of the run, whose model
// then has its own caps and price.
func TestTheHooksOfARequest(t *testing.T) {
	s, k := started(t, config(model(llm.USD, map[string]any{"alias": "small", "model": "small", "tiers": []any{"fast"}}),
		model(llm.USD, map[string]any{"alias": "large", "model": "large", "tiers": []any{"standard", "deep"}, "outputTokens": int64(50),
			"price": map[string]any{"inputPerMillion": "2", "cachedInputPerMillion": "2", "outputPerMillion": "2"}})))
	var seen []string
	say := says("because", nil)
	s.upstream.set(func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		seen = append(seen, fmt.Sprint(r.Model, " ", r.MaxTokens))
		return say(ctx, r, out)
	})
	r := wide("r-1")
	r.Highest = llm.Standard
	v := k.open(t, r)
	stream := func() error { return v.Stream(acme(t), llm.Fast, ask("SECRET"), &llmproviders.Collector{}) }
	with := func(p kernel.Plugin, do func()) {
		t.Helper()
		f := s.root.Plugin(p, nil)
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		do()
		_ = f.Dispose(t.Context())
		_ = f.Await(t.Context())
	}
	with(listener("test/denies", llm.Deny, ""), func() {
		if err := stream(); !errors.Is(err, llm.ErrDenied) || len(seen) != 0 {
			t.Errorf("a denied request = %v with the calls %v; want ErrDenied and none", err, seen)
		}
	})
	with(listener("test/routes", llm.Allow, llm.Standard), func() {
		if err := stream(); err != nil || !slices.Equal(seen, []string{"large 50"}) {
			t.Errorf("a request sent to another tier = %v with the calls %v; want it at that model with its limit", err, seen)
		}
	})
	with(listener("test/strays", llm.Allow, llm.Deep), func() {
		if err := stream(); !errors.Is(err, llm.ErrTier) || len(seen) != 1 {
			t.Errorf("a request sent outside the range of the run = %v, want ErrTier", err)
		}
	})
	with(listener("test/quiet", llm.Allow, ""), func() {
		if err := stream(); err != nil || !slices.Equal(seen, []string{"large 50", "small 100"}) {
			t.Errorf("a request that no listener changes = %v with the calls %v", err, seen)
		}
	})
	// A row that is off for the tenant sends none of its requests elsewhere.
	s.tenants.Disable("off", "acme")
	seen = nil
	off := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "off"}).Plugin(listener("test/off", llm.Allow, llm.Deep), nil)
	if err := errors.Join(off.Await(t.Context()), stream()); err != nil || !slices.Equal(seen, []string{"small 100"}) {
		t.Errorf("beside a row that is off for the tenant a request = %v with the calls %v", err, seen)
	}
	got, err := v.Close(acme(t))
	if want := (llm.Totals{Requests: 3, InputTokens: 6, OutputTokens: 9, MicroUSD: 2*(6+3*16) + 2*50 + 2*(6+3*16+2*100), FirstRequest: got.FirstRequest}); err != nil || got != want {
		t.Errorf("Close = %+v, %v; want %+v: each at the highest price of its own model, and the refused ones free", got, err, want)
	}
}

// A failure of the model that is no overload is not tried again, and a model that takes all it can
// counts as overloaded.
func TestWhatIsTriedAgain(t *testing.T) {
	s, k := started(t, config(model(llm.Runs, map[string]any{"parallel": int64(1)})))
	calls, failing := 0, errors.New("the upstream failed")
	s.upstream.set(func(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error {
		calls++
		return failing
	})
	v := k.open(t, wide("r-1"))
	stream := func() error { return v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}) }
	if err := stream(); !errors.Is(err, failing) || calls != 1 {
		t.Errorf("Stream of a model that fails = %v after %d calls, want its error after one", err, calls)
	}
	begun, release := make(chan struct{}), make(chan struct{})
	s.upstream.set(func(_ context.Context, _ *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		begun <- struct{}{}
		<-release
		return out.Send(&llmproviders.Chunk{Finish: llmproviders.FinishStop})
	})
	first := make(chan error, 1)
	go func() { first <- stream() }()
	<-begun
	var full *llmproviders.Overloaded
	if err := stream(); !errors.As(err, &full) {
		t.Errorf("a second call of a model that takes one at once = %v, want *Overloaded", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Error(err)
	}
	if got, _ := v.Close(acme(t)); got.Requests != 2 {
		t.Errorf("Close = %+v, want the two that reached the model", got)
	}
}

// The gateway waits for as long as the upstream asks before it tries again.
func TestTheWaitIsThatOfTheUpstream(t *testing.T) {
	s, k := started(t, config(model(llm.Runs, nil)))
	calls, answer := 0, says("because", nil)
	s.upstream.set(func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		if calls++; calls == 1 {
			return &llmproviders.Overloaded{RetryAfter: 7 * time.Second}
		}
		return answer(ctx, r, out)
	})
	v, start := k.open(t, wide("r-1")), s.clk.Now()
	if err := v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}); err != nil || calls != 2 || s.clk.Now().Sub(start) < 7*time.Second {
		t.Errorf("Stream = %v after %d calls and %s; want the answer of the second, 7 s later", err, calls, s.clk.Now().Sub(start))
	}
}

// withTool is a request that is never the last one of a run.
func withTool(text string) *llm.Request {
	r := ask(text)
	r.Tools = []llmproviders.ToolSpec{{Name: "logs", Params: json.RawMessage(`{}`)}}
	return r
}

// What a day holds for a request is its highest price, with a token for each byte of its text and
// the framing, and not its estimate; and a scrub that makes the text longer is admitted again.
func TestARequestIsHeldAtItsBound(t *testing.T) {
	s, k := started(t, config(model(llm.USD, nil)))
	calls := 0
	s.upstream.set(func(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error {
		calls++
		return errors.New("asked")
	})
	refused := func(what string, day int64, r *llm.Request, needed int64) {
		t.Helper()
		s.budget("acme", llm.USD, day)
		v := k.open(t, wide("r-1"))
		var b *llm.Budget
		if err := v.Stream(acme(t), llm.Fast, r, &llmproviders.Collector{}); !errors.As(err, &b) || b.Needed != needed || calls != 0 {
			t.Errorf("%s = %v with %d calls; want *Budget that needs %d, and none", what, err, calls, needed)
		}
		if got, err := v.Close(acme(t)); err != nil || got != (llm.Totals{}) {
			t.Errorf("%s: Close = %+v, %v; want nothing used", what, got, err)
		}
	}
	r := withTool(strings.Repeat("x", 300))
	r.MaxTokens = 10
	const tool = 4 + 2
	const text, frame, out = 300 + tool, 3*16 + 256 + 16, 2 * 10
	refused("a request of which the day covers the estimate", conformance.LastRequest+text+frame+out-1, r, text+frame+out)

	s.pii.Put("bob", "email")
	long := int64(len(s.pii.Scrub("acme", strings.Repeat("bob ", 20))))
	r = withTool(strings.Repeat("bob ", 20))
	r.MaxTokens = 10
	refused("one that the scrub makes longer than the day covers", conformance.LastRequest+long+tool+frame+out-1, r, long+tool+frame+out)

	s.budget("acme", llm.USD, 1e6)
	run := wide("r-2")
	run.Caps.InputTokens = 100
	var c *llm.Cap
	if err := k.open(t, run).Stream(acme(t), llm.Fast, r, &llmproviders.Collector{}); !errors.As(err, &c) || c.Name != llm.CapInputTokens || calls != 0 {
		t.Errorf("one that the scrub makes longer than the cap = %v with %d calls; want *Cap on its tokens, and none", err, calls)
	}
}

// A text has a token at least, so a count of none is no count.
func TestACountOfZeroIsNone(t *testing.T) {
	s, k := started(t, config(model(llm.USD, nil)))
	s.upstream.set(says("because", &llmproviders.Usage{}))
	v := k.open(t, wide("r-1"))
	if err := v.Stream(acme(t), llm.Fast, ask("SECRET question"), &llmproviders.Collector{}); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Close(acme(t)); err != nil || got.InputTokens != 5 || got.OutputTokens != 3 || got.MicroUSD == 0 {
		t.Errorf("Close = %+v, %v; want the estimate, and a price", got, err)
	}
}

// A caller that takes no more chunks is no failure of the model, whose breaker stays closed.
func TestAFailureOfTheCallerIsNoneOfTheModel(t *testing.T) {
	_, k := started(t, config(model(llm.Runs, nil)))
	v, full := k.open(t, wide("r-1")), errors.New("the client is gone")
	for range 20 {
		if err := v.Stream(acme(t), llm.Fast, ask("x"), deaf{full}); !errors.Is(err, full) {
			t.Fatalf("Stream to a caller that takes nothing = %v, want its error", err)
		}
	}
	if err := v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}); err != nil {
		t.Errorf("Stream after it = %v", err)
	}
}

// A call that hangs keeps neither its provider nor the gateway from unloading: the deadline of a
// model is minutes, and a fiber that still waits at its drain deadline has the process replaced.
func TestACallThatHangsEndsWithItsFibers(t *testing.T) {
	for _, what := range []string{"the provider", "the gateway"} {
		s := newSite(t, config(model(llm.Runs, nil)), nil).runs(t)
		f, entered := s.root.Plugin(contribution("probe", &s.upstream), nil), make(chan struct{})
		if err := f.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if what == "the gateway" {
			f = s.fiber
		}
		s.upstream.set(func(ctx context.Context, _ *llmproviders.CompletionRequest, _ llmproviders.ChunkSink) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		})
		v, answer := s.consumer(t).open(t, wide("r-1")), make(chan error, 1)
		go func() { answer <- v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}) }()
		<-entered
		begun := time.Now()
		if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context())); err != nil {
			t.Errorf("%s unloads with %v", what, err)
		}
		if err := <-answer; err == nil || time.Since(begun) > 8*time.Second {
			t.Errorf("%s unloads: the call that hung = %v after %s, want an error within a few seconds", what, err, time.Since(begun))
		}
	}
}

// A run ends with the fiber that opened it, and the request in flight with it, also where the
// kernel had not come to the effect of the run yet: it drops that one with no call of its disposer.
func TestARunEndsWithAFiberWhoseEffectsWait(t *testing.T) {
	s, _ := started(t, config(model(llm.Runs, nil)))
	entered, busy, held := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.upstream.set(func(ctx context.Context, _ *llmproviders.CompletionRequest, _ llmproviders.ChunkSink) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	})
	k := &consumer{}
	f := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/waits", Inject: []kernel.Dep{kernel.Need(llm.Key)},
		Apply: func(c *kernel.Context, _ any) error { k.c, k.g = c, llm.Key.Of(c); return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.c.RequestEffectScope("held", func(*kernel.EffectScope) error { close(busy); <-held; return nil }); err != nil {
		t.Fatal(err)
	}
	<-busy // and what is asked for from here on waits behind it
	defer func() {
		close(held)
		_ = f.Await(t.Context()) // which says so where the kernel had to wait for long
	}()
	r := wide("r-1")
	r.Caps.Deadline = time.Hour // at which the request would end with the same error, but far too late
	v, answer := k.open(t, r), make(chan error, 1)
	go func() { answer <- v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}) }()
	<-entered
	if err := f.Dispose(t.Context()); err != nil {
		t.Error(err)
	}
	select {
	case err := <-answer:
		if !errors.Is(err, llm.ErrNoRun) {
			t.Errorf("the request in flight = %v, want ErrNoRun", err)
		}
	case <-time.After(30 * time.Second): // guard.While gives it 3
		t.Error("the request in flight goes on without the fiber that opened its run")
	}
}

type deaf struct{ err error }

func (d deaf) Send(*llmproviders.Chunk) error { return d.err }

// A model is asked only once the row of the request is there, so no call goes unrecorded when the
// database is away.
func TestNoModelIsAskedWithoutItsRow(t *testing.T) {
	s, k := started(t, config(model(llm.Runs, nil)))
	v := k.open(t, wide("r-1"))
	asked := 0
	s.upstream.set(func(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		asked++
		return says("because", nil)(ctx, r, out)
	})
	ask := func(want int, refused bool) {
		t.Helper()
		if err := v.Stream(acme(t), llm.Fast, ask("why"), &llmproviders.Collector{}); (err != nil) != refused || asked != want {
			t.Errorf("a request = %v, and the model was asked %d times; want %d, refused %v", err, asked, want, refused)
		}
	}
	ask(1, false)
	// The place of the next row is taken, so its insert fails.
	s.query(t, `INSERT INTO llm_usage SELECT r.* FROM llm_usage u, jsonb_populate_record(NULL::llm_usage, to_jsonb(u) || '{"request": 2}') r RETURNING 1`,
		func(rows) error { return nil })
	ask(1, true)
	ask(2, false)
}
