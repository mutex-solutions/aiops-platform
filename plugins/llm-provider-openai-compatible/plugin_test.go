// SPDX-License-Identifier: Apache-2.0

package llmprovideropenaicompatible_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	llmprovideropenaicompatible "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-openai-compatible"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// provider mounts the row with cfg and returns what it registers, under the name it registers it.
func provider(t *testing.T, r site, name string, cfg map[string]any) (llmproviders.Provider, *kernel.Fiber) {
	t.Helper()
	rec, p := fake.New()
	kerneltest.Mount(r.root, p)
	f := r.root.Plugin(llmprovideropenaicompatible.Plugin, cfg)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	x, ok := rec.Contribution(name)
	if !ok {
		t.Fatalf("the row registers %v, not %s", rec.Inventory(), name)
	}
	return x, f
}

func ask(text string) *llmproviders.CompletionRequest {
	return &llmproviders.CompletionRequest{Model: "m", MaxTokens: 5, Messages: []llmproviders.Message{{Role: llmproviders.User, Text: text}}}
}

func as(t *testing.T, tenant string) context.Context { return tenantsfake.As(t.Context(), tenant) }

const done = `{"model":"m","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`

func TestValidate(t *testing.T) {
	good := map[string]any{"baseURL": "https://models.example.com/v1"}
	for field, values := range map[string][]any{
		"baseURL": {"", "models.example.com", "ftp://models.example.com", "https://", "https://u:hidden@models.example.com", "https://models.example.com?key=hidden", "https://models.example.com?", "https://models.example.com#hidden"},
		"name":    {""}, "key": {"\n", "hidden hidden", "hid\nden\n"}, "keySecret": {"", "a\nhidden"}, "limitField": {"", "hidden"}, "answerFormat": {"", "hidden"},
		"extra": {"hidden", "null", `["hidden"]`, `{"a":"hidden"`, `{"a":"hidden"} {}`, `{"model":"hidden"}`, `{"a":1,"Stream":"hidden"}`, `{"n":2}`},
	} {
		for _, v := range values {
			cfg := map[string]any{"baseURL": good["baseURL"]}
			cfg[field] = v
			r := around(t)
			_, p := fake.New()
			kerneltest.Mount(r.root, p)
			if err := r.root.Plugin(llmprovideropenaicompatible.Plugin, cfg).Await(t.Context()); err == nil || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), "hidden") {
				t.Errorf("%s %q: %v, want an error that names the field and not its value", field, v, err)
			}
		}
	}
}

// Each tenant's call carries the tenant's own key, read for that call.
func TestTheKeyIsTheTenants(t *testing.T) {
	var got []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, done)
	}))
	defer s.Close()
	r := around(t)
	r.dialer.Route("models.example.com:80", strings.TrimPrefix(s.URL, "http://"))
	p, _ := provider(t, r, "local", map[string]any{"name": "local", "baseURL": "http://models.example.com/v1", "keySecret": "model"})
	seed := func(tenant, key string) {
		r.secrets.Seed(tenant, llmprovideropenaicompatible.ID, "", "model", []byte(key))
	}
	seed("acme", "key-a")
	seed("globex", "key-g")
	for _, tenant := range []string{"acme", "globex", "initech"} {
		if _, err := p.Complete(as(t, tenant), ask("a")); err != nil {
			t.Fatal(err)
		}
	}
	seed("acme", "key-b")
	if _, err := p.Complete(as(t, "acme"), ask("a")); err != nil {
		t.Fatal(err)
	}
	if want := "Bearer key-a|Bearer key-g||Bearer key-b"; strings.Join(got, "|") != want {
		t.Errorf("the calls carried %q, want %q", strings.Join(got, "|"), want)
	}
	if calls := r.dialer.Calls(); len(calls) == 0 || calls[0].Host != "models.example.com:80" || calls[0].Tenant != "acme" {
		t.Errorf("the dials are %+v, want the first to the upstream, of the tenant", calls)
	}
	seed("acme", "key b\n")
	if _, err := p.Complete(as(t, "acme"), ask("a")); !errors.Is(err, llmproviders.ErrUntaken) || strings.Contains(err.Error(), "key b") || len(got) != 4 {
		t.Errorf("a secret that is no key = %v after %d calls, want ErrUntaken without its text and no call", err, len(got))
	}
	if _, err := p.Complete(t.Context(), ask("a")); err == nil || len(got) != 4 {
		t.Errorf("a call with no tenant = %v after %d calls, want an error and no call", err, len(got))
	}
}

// A key in the row config, the content of a file that the deployment mounts, is that of every tenant. A secret that was
// handed over before does not stand in for it.
func TestTheKeyOfTheRowConfig(t *testing.T) {
	var got []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, done)
	}))
	defer s.Close()
	r := around(t)
	r.secrets.Seed("acme", llmprovideropenaicompatible.ID, "", "api-key", []byte("key-of-before"))
	p, _ := provider(t, r, "openai-compatible", map[string]any{"baseURL": s.URL, "key": "key-of-the-site\n"})
	for _, tenant := range []string{"acme", "globex"} {
		if _, err := p.Complete(as(t, tenant), ask("a")); err != nil {
			t.Fatal(err)
		}
	}
	if want := "Bearer key-of-the-site|Bearer key-of-the-site"; strings.Join(got, "|") != want {
		t.Errorf("the calls carried %q, want %q", strings.Join(got, "|"), want)
	}
}

// An address that dialer refuses is not reached, and a redirect is not followed: the prompt goes
// to the one upstream that the row config names.
func TestThePromptGoesNowhereElse(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked = true }))
	defer other.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	r := around(t)
	p, _ := provider(t, r, "openai-compatible", map[string]any{"baseURL": s.URL})
	if _, err := p.Complete(as(t, "acme"), ask("a")); err == nil || !strings.Contains(err.Error(), "redirect") || leaked {
		t.Errorf("an upstream that redirects = %v, and the other server was called: %v; want an error and no call", err, leaked)
	}
	r = around(t)
	r.dialer.Refuse("metadata.example.com:443")
	p, _ = provider(t, r, "openai-compatible", map[string]any{"baseURL": "https://metadata.example.com"})
	if _, err := p.Models(as(t, "acme")); !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("Models at an address that is refused = %v, want dialer.ErrRefused", err)
	}
}

func TestTheLimitFieldOfTheConfig(t *testing.T) {
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		var body string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			body = string(b)
			_, _ = io.WriteString(w, done)
		}))
		p, _ := provider(t, around(t), "openai-compatible", map[string]any{"baseURL": s.URL, "limitField": field})
		if _, err := p.Complete(as(t, "acme"), ask("a")); err != nil || strings.Count(body, `"max_`) != 1 || !strings.Contains(body, `"`+field+`":5`) {
			t.Errorf("limitField %s: %v with the body %s", field, err, body)
		}
		s.Close()
	}
}

// What an upstream has of its own goes into each request beside what the row writes.
func TestTheRequestTakesTheSettingsOfTheConfig(t *testing.T) {
	var body string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = io.WriteString(w, done)
	}))
	defer s.Close()
	p, _ := provider(t, around(t), "openai-compatible", map[string]any{"baseURL": s.URL, "answerFormat": "json_object", "extra": `{"example_field": {"on": false}, "other": [1]}`})
	req := ask("a")
	req.Answer = []byte(`{"type":"object"}`)
	_, err := p.Complete(as(t, "acme"), req)
	for _, want := range []string{`"example_field":{"on":false}`, `"other":[1]`, `"model":"m"`, `"max_tokens":5`, `"response_format":{"type":"json_object"}`} {
		if err != nil || !strings.Contains(body, want) {
			t.Errorf("%v with the body %s, want %s in it", err, body, want)
		}
	}
}

// The connections that the calls leave open close with the row.
func TestTheConnectionsCloseWithTheRow(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, done) }))
	defer s.Close()
	r := around(t)
	p, f := provider(t, r, "openai-compatible", map[string]any{"baseURL": s.URL})
	if _, err := p.Complete(as(t, "acme"), ask("a")); err != nil {
		t.Fatal(err)
	}
	if len(r.dialer.Inventory()) != 1 {
		t.Fatalf("%v is open after a call, want one connection that waits for the next", r.dialer.Inventory())
	}
	if err := f.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = f.Await(t.Context())
	for end := time.Now().Add(5 * time.Second); len(r.dialer.Inventory()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%v outlived the row", r.dialer.Inventory())
		}
	}
}
