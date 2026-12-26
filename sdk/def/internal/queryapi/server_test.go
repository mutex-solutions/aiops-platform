// SPDX-License-Identifier: Apache-2.0

package queryapi_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryapi"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const query = "a_query_of_the_test"

var call = queryapi.Call{Path: "query", Params: url.Values{"query": {query}}}

// serve returns a server of a provider on a root of its own whose store is h.
func serve(t *testing.T, h http.HandlerFunc) (*kernel.Root, *kernel.Fiber, *queryapi.Server) {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	hc := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(hc.CloseIdleConnections)
	s := &queryapi.Server{Client: hc, Base: srv.URL + "/", MaxBytes: 1000}
	root := kerneltest.New(t)
	f := root.Plugin(deftest.Plugin("test/provider", nil, nil, nil, func(c *kernel.Context) error { s.Act = c; return nil }), nil)
	deftest.Active(t, f)
	return root, f, s
}

// ofSite returns ctx for the tenant of a site with one, whom a server with no Token serves.
func ofSite(ctx context.Context) context.Context { return tenantsfake.As(ctx, "default") }

func fails(t *testing.T, s *queryapi.Server, want ...error) error {
	t.Helper()
	_, body, err := s.Ask(ofSite(t.Context()), call)
	if body != nil || err == nil {
		t.Fatalf("the call returned %q, %v; want an error alone", body, err)
	}
	for _, w := range want {
		if !errors.Is(err, w) {
			t.Errorf("the call: %v, want %v", err, w)
		}
	}
	if strings.Contains(err.Error(), query) {
		t.Errorf("the error repeats the query: %v", err)
	}
	return err
}

// The cap holds for what the client would keep in memory, so a small body that inflates past
// it is refused too, and a server that never ends its answer is left at the cap.
func TestAnAnswerAboveTheCapIsRefused(t *testing.T) {
	var size atomic.Int64
	var zipped, endless atomic.Bool
	_, _, s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var out io.Writer = w
		if zipped.Load() {
			if r.Header.Get("Accept-Encoding") != "gzip" {
				t.Error("the client takes no gzip, so the case shows nothing")
			}
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			defer z.Close()
			out = z
		}
		for {
			if _, err := io.WriteString(out, strings.Repeat("a", int(size.Load()))); err != nil || !endless.Load() {
				return
			}
		}
	})
	size.Store(1000)
	if status, body, err := s.Ask(ofSite(t.Context()), call); status != 200 || len(body) != 1000 || err != nil {
		t.Fatalf("an answer at the cap: %d, %d bytes, %v", status, len(body), err)
	}
	size.Store(1001)
	fails(t, s, queryapi.ErrTooLarge)
	size.Store(1 << 20)
	zipped.Store(true)
	fails(t, s, queryapi.ErrTooLarge)
	zipped.Store(false)
	endless.Store(true)
	fails(t, s, queryapi.ErrTooLarge)
}

// A store that answers with a redirect would have the credential sent on.
func TestARedirectIsNotFollowed(t *testing.T) {
	var other atomic.Int64
	_, _, s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/query" {
			other.Add(1)
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	s.Token = func(context.Context) ([]byte, error) { return []byte("t"), nil }
	if status, _, err := s.Ask(ofSite(t.Context()), call); status != http.StatusTemporaryRedirect || err != nil || other.Load() != 0 {
		t.Errorf("a redirect: %d, %v and %d calls elsewhere", status, err, other.Load())
	}
}

func TestTheTokenOfACall(t *testing.T) {
	var got atomic.Value
	_, _, s := serve(t, func(_ http.ResponseWriter, r *http.Request) { got.Store(r.Header.Get("Authorization")) })
	var token string
	var gone error
	s.Token = func(context.Context) ([]byte, error) { return []byte(token), gone }
	token = "one-token\n" // as a file or an editor leaves it
	if _, _, err := s.Ask(ofSite(t.Context()), call); err != nil || got.Load() != "Bearer one-token" {
		t.Errorf("Authorization = %q, %v", got.Load(), err)
	}
	got.Store("")
	for _, token = range []string{"", " \n", "two words", "line\r\nX-Other: 1", "qxz\u00e9n"} {
		if err := fails(t, s, queryapi.ErrDenied); len(token) > 2 && strings.Contains(err.Error(), token[:3]) {
			t.Errorf("the error repeats the token: %v", err)
		}
	}
	// A name with no secret is a credential that is not there; a vault that does not answer says
	// nothing of the credential, and the call may pass later.
	for _, c := range []struct{ err, want, not error }{
		{fmt.Errorf("get: %w", secrets.ErrNotFound), queryapi.ErrDenied, queryapi.ErrUnavailable},
		{errors.New("the vault is shut"), queryapi.ErrUnavailable, queryapi.ErrDenied},
	} {
		gone = c.err
		if err := fails(t, s, c.want, c.err); errors.Is(err, c.not) {
			t.Errorf("the vault says %v: %v, want no %v", c.err, err, c.not)
		}
	}
	if got.Load() != "" {
		t.Error("a call with no token reached the store")
	}
}

func TestTheUserAndPasswordOfACall(t *testing.T) {
	var got atomic.Value
	_, _, s := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		got.Store(user + "|" + password)
	})
	var secret string
	s.Token, s.Basic = func(context.Context) ([]byte, error) { return []byte(secret), nil }, true
	for in, want := range map[string]string{"u:p\r\n": "u|p", "u: a b:c \n": "u| a b:c ", "key:": "key|", "u:p\u00e9": "u|p\u00e9"} {
		secret = in
		if _, _, err := s.Ask(ofSite(t.Context()), call); err != nil || got.Load() != want {
			t.Errorf("%q arrives as %q, %v; want %q", in, got.Load(), err, want)
		}
	}
	got.Store("")
	for _, secret = range []string{"", "\n", "qxz-alone", "qxz:a\nb", "qxz:\xff"} {
		if err := fails(t, s, queryapi.ErrDenied); strings.Contains(err.Error(), "qxz") {
			t.Errorf("the error repeats the secret: %v", err)
		}
	}
	if got.Load() != "" {
		t.Error("a call with no user and password reached the store")
	}
}

// A store, or a proxy before it, may write a password that it decoded into the text of a refusal, or
// the pair as it was sent.
func TestNoErrorHoldsThePassword(t *testing.T) {
	const password = `abc"d\u00e9f<jkl\mno`
	_, _, s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		user, got, _ := r.BasicAuth()
		w.WriteHeader(http.StatusBadGateway)
		text, _ := json.Marshal(got)
		fmt.Fprintf(w, "no such user %s with %s, %q or %+q in %s", user, text, got, got, r.Header.Get("Authorization"))
	})
	s.Token, s.Basic = func(context.Context) ([]byte, error) { return []byte("reader:" + password), nil }, true
	_, _, err := queryapi.Do(tenantsfake.As(t.Context(), "acme"), s.Ask, call)
	if want := `no such user reader with \"[credential]\", \"[credential]\" or \"[credential]\" in Basic [credential]`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a refusal that repeats the password: %v, want %s", err, want)
	}
}

// Check refuses what a call would only find out, by the name of the field.
func TestRefusedConfigs(t *testing.T) {
	ok := queryapi.Config{Endpoint: "https://store/x/", Auth: queryapi.Auth{Secret: "s", Scheme: "basic"}, Timeout: time.Second, MaxBytes: 1}
	if base, err := ok.Check("/api/"); base != "https://store/x/api/" || err != nil {
		t.Errorf("Check = %q, %v", base, err)
	}
	for field, change := range map[string]func(*queryapi.Config){
		"endpoint":    func(c *queryapi.Config) { c.Endpoint = "store" },
		"auth.secret": func(c *queryapi.Config) { c.Auth.Secret = "hidden\n" },
		"auth.scheme": func(c *queryapi.Config) { c.Auth.Scheme = "hidden" },
		"auth.scheme must be bearer, or basic beside": func(c *queryapi.Config) { c.Auth.Secret = "" },
		"ca":       func(c *queryapi.Config) { c.CA = "hidden" },
		"timeout":  func(c *queryapi.Config) { c.Timeout = 0 },
		"maxBytes": func(c *queryapi.Config) { c.MaxBytes = 256<<20 + 1 },
	} {
		c := ok
		change(&c)
		if _, err := c.Check("/api/"); err == nil || !strings.HasPrefix(err.Error(), field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("a wrong %s: %v", field, err)
		}
	}
}

// A store, or a proxy before it, may write the credential into the text of any refusal, as it is
// or as JSON escapes it, and the text goes on to who asked.
func TestNoErrorHoldsTheToken(t *testing.T) {
	const token = `abc"def/ghi<jkl\mno`
	var status atomic.Int64
	bodies := map[string]func(header string) string{
		"plain":  func(h string) string { return "bad header Authorization: " + h },
		"quoted": func(h string) string { return fmt.Sprintf("bad header Authorization: %q", h) },
		"JSON": func(h string) string {
			b, _ := json.Marshal(map[string]string{"status": "error", "error": "bad header Authorization: " + h})
			return strings.ReplaceAll(string(b), "/", `\/`)
		},
	}
	for form, body := range bodies {
		_, _, s := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(int(status.Load()))
			_, _ = io.WriteString(w, body(r.Header.Get("Authorization")))
		})
		s.Token = func(context.Context) ([]byte, error) { return []byte(token), nil }
		for _, code := range []int64{307, 400, 401, 403, 404, 422, 429, 431, 500, 502} {
			status.Store(code)
			_, _, err := queryapi.Do(tenantsfake.As(t.Context(), "acme"), s.Ask, call)
			if err == nil || strings.Contains(err.Error(), "abc") || strings.Contains(err.Error(), "mno") {
				t.Errorf("a %d that repeats the token, %s: %v, want an error without it", code, form, err)
			}
			if code != 401 && code != 403 && !strings.Contains(err.Error(), "Bearer [credential]") {
				t.Errorf("a %d, %s: %v, want the rest of the text", code, form, err)
			}
		}
	}
}

// A store that does not answer holds neither its caller past the end of the call's context
// nor the provider past its unload.
func TestASlowStoreEndsWithTheCallAndWithTheRow(t *testing.T) {
	arrived, end := make(chan struct{}, 1), make(chan struct{})
	root, f, s := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-end:
		}
	})
	defer close(end)
	ask := func(ctx context.Context) <-chan error {
		out := make(chan error, 1)
		go func() { _, _, err := s.Ask(ctx, call); out <- err }()
		select {
		case <-arrived:
		case err := <-out: // it never got there
			out <- err
		}
		return out
	}
	ctx, cancel := context.WithCancel(ofSite(t.Context()))
	done := ask(ctx)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("a call whose context ended: %v", err)
	}
	s.Client.Timeout = 20 * time.Millisecond
	if err := fails(t, s, queryapi.ErrUnavailable); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call past the timeout of the client: %v", err)
	} else {
		<-arrived
	}
	s.Client.Timeout = 0
	done = ask(ofSite(t.Context()))
	deftest.Dispose(t, root, f)
	if err := <-done; !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("a call while the row unloads: %v, want ErrInactive", err)
	}
	fails(t, s, kernel.ErrInactive)
}

func TestBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://store:9090": "http://store:9090/api/", "https://gw.example.com/metrics/": "https://gw.example.com/metrics/api/",
		"": "", "store:9090": "", "ftp://store": "", "http://": "", "http://:80": "", "http://u:hidden@store": "", "http://store?token=hidden": "",
		"http://store?": "", "http://store#hidden": "", "http://hid den": "",
	} {
		got, err := queryapi.BaseURL(in, "/api/")
		if got != want || (err == nil) != (want != "") || strings.Contains(fmt.Sprint(err), "hid") {
			t.Errorf("BaseURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
