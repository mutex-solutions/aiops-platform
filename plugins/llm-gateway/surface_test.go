// SPDX-License-Identifier: Apache-2.0

package llmgateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func surface(models ...any) map[string]any {
	c := config(models...)
	c["surface"] = map[string]any{"enabled": true}
	return c
}

// identified has the listener ask the registry of verifiers who a request is from, as http-server
// does before it mints the handle, and then the bindings of directory, which the replicas of a site
// share, for the permission of the route.
func (s *site) identified(t *testing.T, directory *site) *site {
	t.Helper()
	var authz tenants.Authz
	kerneltest.Mount(directory.root, kernel.Define(kernel.Plugin{ID: "test/authz", Inject: []kernel.Dep{kernel.Need(tenants.AuthzKey)},
		Apply: func(c *kernel.Context, _ any) error { authz = tenants.AuthzKey.Of(c); return nil }}))
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		caller, _ := identities.FromContext(ctx)
		return authz.Check(ctx, caller.Subject(), p) == nil
	})
	var ids identities.Registry
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/identified", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { ids = identities.Key.Of(c); return nil }}))
	s.http.Identify(func(r *http.Request) (context.Context, bool) {
		caller, err := ids.Verify(r.Context(), r)
		return identities.With(tenantsfake.As(r.Context(), caller.Tenant()), caller), err == nil
	})
	return s
}

const (
	chat   = "/v1/llm/chat/completions"
	models = "/v1/llm/models"
)

// call makes a request of the surface under key and returns the status, the code of a refusal and
// the body.
func (s *site) call(ctx context.Context, key, path, body string) (status int, code, text string, h http.Header) {
	method := http.MethodPost
	if body == "" {
		method = http.MethodGet
	}
	r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	resp := s.http.Do(httpdef.Internal, r)
	b, _ := io.ReadAll(resp.Body)
	var f struct{ Error struct{ Code string } }
	_ = json.Unmarshal(b, &f)
	return resp.StatusCode, f.Error.Code, string(b), resp.Header
}

func forInstance(id string, steps int) llm.Run {
	r := wide(id)
	r.Instance, r.Caps.Steps = "harness-1", steps
	return r
}

// A key works while a run is open for its instance, and names that run (ADR-012 decision 14).
func TestTheKeyOfAnInstanceWorksWhileItsRunIsOpen(t *testing.T) {
	s, k := started(t, surface(model(llm.Runs, nil)))
	s.identified(t, s)
	key, err := k.g.MakeKey(acme(t), "harness-1")
	if err != nil {
		t.Fatal(err)
	}
	refused := func(when, key string, status int, code string) {
		t.Helper()
		for path, body := range map[string]string{models: "", chat: `{"model":"fast","messages":[{"role":"user","content":"x"}]}`} {
			if got, c, text, _ := s.call(t.Context(), key, path, body); got != status || c != code {
				t.Errorf("%s %s = %d %q, want %d %q: %s", path, when, got, c, status, code, text)
			}
		}
	}
	refused("before a run is open", key, http.StatusForbidden, "no_run")
	refused("with a key that nobody made", key[:len(key)-1]+"_", http.StatusUnauthorized, "")
	refused("with the secret under another tenant", strings.Replace(key, "acme", "globex", 1), http.StatusUnauthorized, "")
	refused("with no key", "x", http.StatusUnauthorized, "")

	r := forInstance("r-1", 3)
	r.Highest = llm.Standard
	v := k.open(t, r)
	if status, _, text, _ := s.call(t.Context(), key, models, ""); status != http.StatusOK || strings.Contains(text, "deep") || !strings.Contains(text, `"id":"fast"`) || !strings.Contains(text, `"id":"standard"`) {
		t.Errorf("the models are %d %s, want the tiers of the run", status, text)
	}
	if status, _, text, _ := s.call(t.Context(), key, chat, `{"model":"fast","messages":[{"role":"user","content":"x"}]}`); status != http.StatusOK || !strings.Contains(text, `"content":"because"`) || !strings.Contains(text, `"total_tokens":35`) {
		t.Errorf("an answer is %d %s", status, text)
	}
	if status, code, text, _ := s.call(t.Context(), key, chat, `{"model":"deep","messages":[{"role":"user","content":"x"}]}`); status != http.StatusForbidden || code != "tier" {
		t.Errorf("a tier outside the range = %d %s", status, text)
	}
	if err := v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}); err != nil {
		t.Error(err)
	}
	withTools := `{"model":"fast","messages":[{"role":"user","content":"x"}],"tools":[{"type":"function","function":{"name":"logs"}}]}`
	if status, code, text, _ := s.call(t.Context(), key, chat, withTools); status != http.StatusForbidden || code != "cap" {
		t.Errorf("a request with tools at the ceiling, which the view and the surface count together = %d %s", status, text)
	}
	got, err := v.Close(acme(t))
	if err != nil || got.Requests != 2 || got.InputTokens != 60 {
		t.Errorf("Close = %+v, %v; want the request of the surface and that of the view", got, err)
	}
	refused("after the run has ended", key, http.StatusForbidden, "no_run")
	if again, err := k.g.MakeKey(acme(t), "harness-1"); err != nil || again == key {
		t.Errorf("a second MakeKey = %v", err)
	}
	refused("with the key before", key, http.StatusUnauthorized, "")
	s.query(t, `SELECT hash FROM llm_virtual_key`, func(rows rows) error {
		var hash string
		err := rows.Scan(&hash)
		if len(hash) != 64 || strings.Contains(key, hash) {
			t.Errorf("the row keeps %q, want a SHA-256", hash)
		}
		return err
	})
	// What the key may do is a binding, which leaves with it.
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/bindings", Inject: []kernel.Dep{kernel.Need(tenants.Key)}, Apply: func(c *kernel.Context, _ any) error {
		if got, err := tenants.Key.Of(c).Bindings(acme(t)); err != nil || !slices.Equal(got, []tenants.Binding{{Subject: "llm-gateway#harness-1", Role: tenants.Harness}}) {
			t.Errorf("the bindings with a key are %v, %v", got, err)
		}
		if err := k.g.DropKey(acme(t), "harness-1"); err != nil {
			t.Error(err)
		}
		if got, err := tenants.Key.Of(c).Bindings(acme(t)); err != nil || len(got) != 0 {
			t.Errorf("the bindings without one are %v, %v", got, err)
		}
		return nil
	}}))
}

// The surface is off until the row turns it on (ADR-012 decision 13), and the view serves without it.
func TestTheSurfaceIsOffByDefault(t *testing.T) {
	s, k := started(t, config(model(llm.Runs, nil)))
	if routes, verifiers := s.http.Inventory(), s.ids.Inventory(); len(routes)+len(verifiers) != 0 {
		t.Errorf("the row has the routes %q and the verifiers %q", routes, verifiers)
	}
	if err := k.open(t, wide("r-1")).Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}); err != nil {
		t.Error(err)
	}
	on := newSite(t, surface(model(llm.Runs, nil)), nil)
	if got := on.http.Inventory(); len(got) != 4 || slices.ContainsFunc(got, func(r string) bool { return !strings.HasPrefix(r, "http:internal ") }) {
		t.Errorf("the routes are %q, want four on the internal listener", got)
	}
}

// The surface takes the fields that it knows, and refuses another by its name.
func TestTheWireFormatOfTheSurface(t *testing.T) {
	s, k := started(t, surface(model(llm.Runs, nil)))
	s.identified(t, s)
	key, err := k.g.MakeKey(acme(t), "harness-1")
	if err != nil {
		t.Fatal(err)
	}
	k.open(t, forInstance("r-1", 99))
	var got *llmproviders.CompletionRequest
	s.upstream.set(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		got = r
		for _, k := range []llmproviders.Chunk{{Text: "a<b"}, {ToolCalls: []llmproviders.ToolCallChunk{{Index: 0, ID: "c1", Name: "logs", Arguments: `{"q":`}}},
			{ToolCalls: []llmproviders.ToolCallChunk{{Index: 0, Arguments: `1}`}}}, {Model: "upstream", Finish: llmproviders.FinishToolCalls, Usage: &llmproviders.Usage{InputTokens: 3, OutputTokens: 2}}} {
			if err := out.Send(&k); err != nil {
				return err
			}
		}
		return nil
	})
	whole := `{"model":"standard","stream":%,"stream_options":{"include_usage":true},"max_tokens":9,"temperature":0.5,"stop":["END"],"n":1,"tool_choice":"required",
		"messages":[{"role":"system","content":"rules"},{"role":"user","content":[{"type":"text","text":"ask "},{"type":"text","text":"bob@example.org"}]},
			{"role":"assistant","content":null,"tool_calls":[{"id":"c0","type":"function","function":{"name":"logs","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c0","content":"none"}],
		"tools":[{"type":"function","function":{"name":"logs","description":"Read logs.","parameters":{"type":"object"}}}],
		"response_format":{"type":"json_schema","json_schema":{"name":"answer","strict":true,"schema":{"type":"object"}}}}`
	status, _, text, _ := s.call(t.Context(), key, chat, strings.Replace(whole, "%", "false", 1))
	if status != http.StatusOK || !strings.Contains(text, `"content":"a<b"`) || !strings.Contains(text, `"arguments":"{\"q\":1}"`) || !strings.Contains(text, `"finish_reason":"tool_calls"`) || strings.Contains(text, "upstream") {
		t.Errorf("a whole answer is %d %s", status, text)
	}
	b, _ := json.Marshal(got)
	if got.MaxTokens != 9 || len(got.Messages) != 4 || string(got.Answer) != `{"type":"object"}` || got.ToolChoice != llmproviders.ToolRequired || len(got.Stop) != 1 ||
		!strings.HasPrefix(got.Messages[1].Text, "ask email-") || strings.Contains(string(b), "bob@") || strings.Contains(string(b), "harness") || strings.Contains(string(b), "r-1") {
		t.Errorf("the model got %s", b)
	}
	status, _, text, h := s.call(t.Context(), key, chat, strings.Replace(whole, "%", "true", 1))
	if status != http.StatusOK || h.Get("Content-Type") != "text/event-stream" || strings.Count(text, "data: ") != 6 || !strings.HasSuffix(text, "data: [DONE]\n\n") ||
		!strings.Contains(text, `"completion_tokens":2`) || !strings.Contains(text, `"finish_reason":"tool_calls"`) {
		t.Errorf("a stream is %d %s", status, text)
	}
	for body, name := range map[string]string{
		`{"model":"fast","messages":[],"user":"bob@example.org"}`:                                                             `"user"`,
		`{"model":"fast","messages":[{"role":"user","content":"x","name":"bob"}]}`:                                            `"name"`,
		`{"model":"fast","messages":[{"role":"user","content":[{"type":"image_url","image_url":{}}]}]}`:                       "messages[0]",
		`{"model":"fast","messages":[{"role":"user","content":"x"}],"n":2}`:                                                   "n is 1",
		`{"model":"fast","messages":[{"role":"user","content":"x"}],"response_format":{"type":"json_object"}}`:                "response_format",
		`{"model":"fast","messages":[{"role":"user","content":"x"}]} {}`:                                                      "follows",
		`{"model":"fast","messages":[{"role":"user","content":"x"}],"tools":[{"type":"function","function":{"name":"a b"}}]}`: "tools[0]",
		`{`: "no request",
	} {
		if status, code, text, _ := s.call(t.Context(), key, chat, body); status != http.StatusBadRequest || code != "request" || !strings.Contains(strings.ReplaceAll(text, `\"`, `"`), name) || strings.Contains(text, "bob@") {
			t.Errorf("%s = %d %s, want 400 that names %s", body, status, text, name)
		}
	}
	plain := `{"model":"fast","messages":[{"role":"user","content":"x"}]}`
	s.upstream.set(func(context.Context, *llmproviders.CompletionRequest, llmproviders.ChunkSink) error {
		return &llmproviders.Overloaded{RetryAfter: 11 * time.Second, Reason: "192.0.2.9 is full"}
	})
	if status, code, text, h := s.call(t.Context(), key, chat, plain); status != http.StatusTooManyRequests || code != "overloaded" || h.Get("Retry-After") != "11" || strings.Contains(text, "192.0.2.9") {
		t.Errorf("an overload = %d %s, Retry-After %q", status, text, h.Get("Retry-After"))
	}
	s.upstream.set(func(_ context.Context, _ *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		return errors.Join(out.Send(&llmproviders.Chunk{Text: "be"}), errors.New("the host models.example.com broke"))
	})
	if status, code, text, _ := s.call(t.Context(), key, chat, plain); status != http.StatusBadGateway || code != "failed" || strings.Contains(text, "models.example.com") {
		t.Errorf("a failure = %d %s", status, text)
	}
	if status, _, text, _ := s.call(t.Context(), key, chat, strings.Replace(plain, "{", `{"stream":true,`, 1)); status != http.StatusOK || !strings.Contains(text, `"code":"failed"`) || strings.Contains(text, "[DONE]") {
		t.Errorf("a stream that breaks = %d %s, want an error in it and no end", status, text)
	}
	s.paused.Store(true)
	if status, code, _, _ := s.call(t.Context(), key, chat, plain); status != http.StatusForbidden || code != "paused" {
		t.Errorf("a request while the agents are paused = %d %s, want 403 paused", status, code)
	}
}

// A request on the surface while the rows of its tenant start is told to come again, with no text of
// the error.
func TestARequestOnTheSurfaceWhileTheTreeStarts(t *testing.T) {
	trees, tp := treesfake.New()
	s, k := started(t, surface(model(llm.Runs, nil)))
	kerneltest.Mount(s.root, tp)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.identified(t, s)
	key, err := k.g.MakeKey(acme(t), "harness-1")
	if err != nil {
		t.Fatal(err)
	}
	k.open(t, forInstance("r-1", 3))
	trees.Set("acme", false)
	const plain = `{"model":"fast","messages":[{"role":"user","content":"x"}]}`
	status, code, text, h := s.call(t.Context(), key, chat, plain)
	if status != http.StatusServiceUnavailable || h.Get("Retry-After") != "1" || code != "starting" ||
		!strings.Contains(text, "the rows of the tenant start: try again") || strings.Contains(text, `"acme"`) || strings.Contains(text, tenanttrees.ErrNoTree.Error()) {
		t.Errorf("a request while the tree starts = %d %s %v; want 503, Retry-After 1 and the words alone", status, text, h)
	}
}

// hanging is an upstream that says when it is called and ends with its context.
func (s *site) hanging() <-chan struct{} {
	begun := make(chan struct{}, 4)
	s.upstream.set(func(ctx context.Context, _ *llmproviders.CompletionRequest, _ llmproviders.ChunkSink) error {
		begun <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	})
	return begun
}

// atPace is a clock that goes as the real one does, on which two replicas agree.
func atPace(t *testing.T) kernel.Plugin {
	start := time.Now()
	clk, p := clockfake.NewAt(start)
	ctx, done := t.Context(), make(chan struct{})
	go func() {
		defer close(done)
		for ; ctx.Err() == nil; time.Sleep(time.Millisecond) {
			clk.Advance(time.Until(clk.Now()) * -1)
		}
	}()
	t.Cleanup(func() { <-done })
	return p
}

// Close, the deadline and a dropped key end the calls that are in flight on the surface, on the
// replica of the run and on another one, whose counts are the same (ADR-012 decision 14; ADR-003
// decision 6).
func TestTheEndOfARunEndsItsCallsOnEveryReplica(t *testing.T) {
	for _, where := range []string{"the same replica", "another replica"} {
		t.Run(where, func(t *testing.T) {
			day := "llm-gateway/usd/" + time.Now().UTC().Format(time.DateOnly)
			s, k := started(t, surface(model(llm.USD, nil)), atPace(t))
			at := s
			if where == "another replica" {
				at = newSite(t, surface(model(llm.USD, nil)), s, atPace(t))
				kerneltest.Mount(at.root, contribution("probe", &at.upstream))
			}
			at.identified(t, s)
			key, err := k.g.MakeKey(acme(t), "harness-1")
			if err != nil {
				t.Fatal(err)
			}
			type reply struct {
				status int
				code   string
			}
			for _, c := range []struct {
				name     string
				deadline time.Duration
				end      func(llm.View)
				code     string
			}{
				{"Close", time.Hour, func(v llm.View) {
					if _, err := v.Close(acme(t)); err != nil {
						t.Errorf("Close = %v", err)
					}
				}, "no_run"},
				{"the deadline", 300 * time.Millisecond, func(llm.View) {}, "cap"},
				{"DropKey", time.Hour, func(llm.View) {
					if err := k.g.DropKey(acme(t), "harness-1"); err != nil {
						t.Errorf("DropKey = %v", err)
					}
				}, "no_run"},
			} {
				begun := at.hanging()
				r := forInstance("r-"+strings.ReplaceAll(c.name, " ", "-"), 9)
				r.Caps.Deadline = c.deadline
				v := k.open(t, r)
				out := make(chan reply, 1)
				go func() {
					status, code, _, _ := at.call(t.Context(), key, chat, `{"model":"fast","messages":[{"role":"user","content":"x"}]}`)
					out <- reply{status, code}
				}()
				select {
				case <-begun:
				case got := <-out:
					t.Fatalf("%s: the call ended with %+v before it reached the model", c.name, got)
				}
				c.end(v)
				select {
				case got := <-out:
					if got.status != http.StatusForbidden || got.code != c.code {
						t.Errorf("%s: the call in flight = %+v, want 403 %s", c.name, got, c.code)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("%s: the call in flight goes on", c.name)
				}
				if got, err := v.Close(acme(t)); err != nil || c.name != "DropKey" && got.Requests != 1 {
					t.Errorf("%s: Close = %+v, %v; want the call of the surface counted", c.name, got, err)
				}
			}
			charged, in := int64(0), 0
			s.query(t, `SELECT cost_micro_usd, ended FROM llm_usage`, func(rows rows) error {
				var cost int64
				var ended string
				err := rows.Scan(&cost, &ended)
				if charged += cost; ended != "cancelled" {
					in++
				}
				return err
			})
			if held := s.leases.Held("acme", day); held != charged || charged == 0 || in != 0 {
				t.Errorf("the day is charged with %d and the rows say %d, %d of them not cancelled", held, charged, in)
			}
		})
	}
}

// The run of an instance whose replica was killed holds the key until its term ends, and one that
// lives holds it for longer.
func TestTheRunOfAKilledReplicaEndsAfterItsTerm(t *testing.T) {
	s := newSite(t, surface(model(llm.Runs, nil)), nil)
	kerneltest.Mount(s.root, contribution("probe", &s.upstream))
	k := s.consumer(t)
	key, err := k.g.MakeKey(acme(t), "harness-1")
	if err != nil {
		t.Fatal(err)
	}
	k.open(t, forInstance("r-1", 9))
	// The clock goes on by a second each time that the replica has looked after its runs, however
	// long that takes it.
	for start := s.clk.Now(); s.clk.Now().Before(start.Add(2 * time.Minute)); {
		if s.clk.Pending() > 0 {
			s.clk.Advance(time.Second)
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	// Another replica at the same time: the run was renewed. The clock of the first one stands from
	// here on, so it renews nothing any more, as one that was killed.
	other := newSite(t, surface(model(llm.Runs, nil)), s)
	kerneltest.Mount(other.root, contribution("probe", &other.upstream))
	other.upstream.set(says("because", nil))
	other.identified(t, s)
	o := other.consumer(t)
	answers := func(when string, status int, code string) {
		t.Helper()
		for path, body := range map[string]string{models: "", chat: `{"model":"fast","messages":[{"role":"user","content":"x"}]}`} {
			if got, c, text, _ := other.call(t.Context(), key, path, body); got != status || c != code {
				t.Errorf("%s %s = %d %q, want %d %q: %s", path, when, got, c, status, code, text)
			}
		}
	}
	other.clk.Advance(s.clk.Now().Sub(other.clk.Now()))
	if _, err := o.g.Open(o.c, acme(t), forInstance("r-2", 9)); !errors.Is(err, llm.ErrInstance) {
		t.Fatalf("Open while the run lives = %v, want ErrInstance", err)
	}
	answers("while the replica of the run lives", http.StatusOK, "")
	other.clk.Advance(time.Minute) // past the term, and long before the deadline of the run
	answers("once it is gone", http.StatusForbidden, "no_run")
	v := o.open(t, forInstance("r-2", 9))
	if err := v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}); err != nil {
		t.Errorf("Stream of the second run = %v", err)
	}
}

// Close returns what a run used also where its key went away first, with its counts.
func TestTheTotalsOutliveTheKey(t *testing.T) {
	_, k := started(t, surface(model(llm.USD, nil)))
	for name, drop := range map[string]func() error{
		"DropKey": func() error { return k.g.DropKey(acme(t), "harness-1") },
		"MakeKey": func() error { _, err := k.g.MakeKey(acme(t), "harness-1"); return err },
	} {
		if _, err := k.g.MakeKey(acme(t), "harness-1"); err != nil {
			t.Fatal(err)
		}
		v := k.open(t, forInstance("r-"+name, 9))
		for range 2 {
			if err := v.Stream(acme(t), llm.Fast, ask("x"), &llmproviders.Collector{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := drop(); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if got, err := v.Close(acme(t)); err != nil || got != (llm.Totals{Requests: 2, InputTokens: 60, CachedTokens: 40, OutputTokens: 10, MicroUSD: 44}) {
				t.Errorf("Close after %s = %+v, %v; want the two requests", name, got, err)
			}
		}
	}
}

// An administrator makes the key of an instance and deletes it, and the holder of a key does neither.
func TestAnAdministratorMakesAndDeletesAKey(t *testing.T) {
	s, _ := started(t, surface(model(llm.Runs, nil)))
	s.identified(t, s)
	const path = "/v1/admin/harness-keys/harness-1"
	do := func(method, path, bearer string) (int, string) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		r.Header.Set("Authorization", "Bearer "+bearer)
		if bearer == "" { // the administrator of acme, by another verifier
			r = r.WithContext(tenantsfake.As(t.Context(), "acme"))
		}
		got := s.http.Do(httpdef.Internal, r)
		b, _ := io.ReadAll(got.Body)
		return got.StatusCode, string(b)
	}
	s.http.Identify(func(r *http.Request) (context.Context, bool) { return r.Context(), true })
	s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
		h, _ := tenants.FromContext(ctx)
		return h.Tenant() == "acme" && p == tenants.SecretsWrite
	})
	code, text := do(http.MethodPut, path, "")
	var made struct {
		Tenant, Instance, Key string
		Models                map[string]struct{ ContextTokens, OutputTokens int64 }
	}
	if err := json.Unmarshal([]byte(text), &made); code != http.StatusOK || err != nil || made.Tenant != "acme" || made.Instance != "harness-1" || !strings.HasPrefix(made.Key, "aiops-vk.acme.") || len(made.Models) != 3 || made.Models["fast"].ContextTokens == 0 {
		t.Fatalf("PUT = %d %s", code, text)
	}
	if code, text := do(http.MethodPut, "/v1/admin/harness-keys/A%23b", ""); code != http.StatusBadRequest {
		t.Errorf("the key of a name that is none = %d %s", code, text)
	}
	s.identified(t, s)
	if code, _ := do(http.MethodPut, path, made.Key); code != http.StatusForbidden {
		t.Errorf("the holder of a key makes one = %d", code)
	}
	if code, c, _, _ := s.call(t.Context(), made.Key, models, ""); code != http.StatusForbidden || c != "no_run" {
		t.Errorf("the key that was made = %d %s", code, c)
	}
	s.http.Identify(func(r *http.Request) (context.Context, bool) { return r.Context(), true })
	s.http.Permit(func(context.Context, tenants.Permission) bool { return true })
	s.http.Identify(func(r *http.Request) (context.Context, bool) {
		return identities.With(r.Context(), identitiesfake.Caller("acme", "eve", true)), true
	})
	for _, method := range []string{http.MethodPut, http.MethodDelete} { // the route lets eve in, and the directory does not
		if code, text := do(method, path, ""); code != http.StatusForbidden || !strings.Contains(text, "forbidden") {
			t.Errorf("%s of who may not = %d %s", method, code, text)
		}
	}
	s.http.Identify(func(r *http.Request) (context.Context, bool) { return r.Context(), true })
	if code, text := do(http.MethodDelete, path, ""); code != http.StatusNoContent {
		t.Errorf("DELETE = %d %s", code, text)
	}
	s.identified(t, s)
	if code, _, _, _ := s.call(t.Context(), made.Key, models, ""); code != http.StatusUnauthorized {
		t.Errorf("a key that was deleted = %d", code)
	}
}

// A key that is made anew voids the one before it, and the binding of the instance is as it was: the
// chain of the tenant says of each key who made it and who deleted it, and nothing of the key.
func TestTheChainHasEachKey(t *testing.T) {
	s, k := started(t, surface(model(llm.Runs, nil)))
	ann := identitiesfake.Caller("acme", "ann", true)
	s.tenants.Bind("acme", ann.Subject(), tenants.TenantAdmin)
	ctx := identities.With(acme(t), ann)
	var keys []string
	for range 2 {
		key, err := k.g.MakeKey(ctx, "harness-1")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	// Who may not leaves the key: the chain below has no deletion of eve.
	eve := identities.With(acme(t), identitiesfake.Caller("acme", "eve", true))
	if err := k.g.DropKey(eve, "harness-1"); !errors.Is(err, tenants.ErrDenied) {
		t.Errorf("DropKey without bindings.write = %v, want ErrDenied", err)
	}
	for range 2 { // the second one finds none
		if err := k.g.DropKey(ctx, "harness-1"); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.chain.Export(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range page.Events {
		if strings.HasPrefix(e.Action, "llm_key.") {
			said = append(said, e.Action+" "+e.Object+" by "+e.Actor)
		}
		for _, key := range keys {
			if strings.Contains(fmt.Sprint(e), key[len(key)-20:]) {
				t.Errorf("the record %+v has a part of a key", e)
			}
		}
	}
	made, by := "llm_key.made harness-1 by ", ann.Subject()
	if want := []string{made + by, made + by, "llm_key.deleted harness-1 by " + by}; by == "" || !slices.Equal(said, want) {
		t.Errorf("the chain has %q, want %q", said, want)
	}
}
