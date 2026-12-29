// SPDX-License-Identifier: Apache-2.0

package signin_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
)

const site = "https://aiops.example.com"

var start = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

// person is an invocation in a home of its own, with more of the environment in env.
func person(t *testing.T, env ...string) commands.Invocation {
	all := map[string]string{"HOME": t.TempDir()}
	for i := 0; i < len(env); i += 2 {
		all[env[i]] = env[i+1]
	}
	return commands.Invocation{Env: func(name string) (string, bool) { v, ok := all[name]; return v, ok }}
}

func address(t *testing.T, raw string) *url.URL {
	t.Helper()
	at, err := signin.Address(raw)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// keep writes k as aiopsctl login does.
func keep(t *testing.T, inv commands.Invocation, at string, k signin.Kept) (path string) {
	t.Helper()
	dir, unlock, err := signin.Lock(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	b, err := json.Marshal(k)
	path = signin.File(dir, address(t, at))
	if err := errors.Join(err, signin.Write(path, b), signin.Write(signin.Last(dir), []byte(at))); err != nil {
		t.Fatal(err)
	}
	return path
}

func jwt(claims map[string]any) string {
	b, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
}

// One site has one form of its address, and a token goes over TLS or stays on this host.
func TestAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"https://aiops.example.com":           site,
		"HTTPS://AIOps.Example.com:443/":      site,
		"https://aiops.example.com:8443":      site + ":8443",
		"https://aiops.example.com/Ops//":     site + "/Ops",
		"http://localhost:80":                 "http://localhost",
		"http://LOCALHOST:8080":               "http://localhost:8080",
		"http://127.0.0.1:443":                "http://127.0.0.1:443",
		"http://[::1]:80/":                    "http://[::1]",
		"http://aiops.example.com":            "",
		"http://localhost.example.com":        "",
		"aiops.example.com":                   "",
		"https://:443":                        "",
		"https://me@aiops.example.com":        "",
		"https://aiops.example.com/?a=b":      "",
		"https://aiops.example.com/#a":        "",
		"ftp://aiops.example.com":             "",
		"file:///etc":                         "",
		"http://169.254.169.254":              "",
		"http://127.0.0.1.example.com:8080/x": "",
	} {
		got, err := signin.Address(raw)
		if (err == nil) != (want != "") || err == nil && got.String() != want {
			t.Errorf("Address of %q = %v, %v; want %q", raw, got, err, want)
		}
	}
}

// The order of the address and of the token: the environment, the row, the sign-in to exactly that site.
func TestTheOrderOfAddressAndToken(t *testing.T) {
	const other = "https://other.example.com"
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(" of-the-row\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		env       []string
		row       signin.Site
		at, token string
		says      string // of an error
	}{
		"the last login":                {nil, signin.Site{}, site, "kept", ""},
		"the row goes before it":        {nil, signin.Site{URL: site + ":443/", TokenFile: file}, site, "of-the-row", ""},
		"the environment goes first":    {[]string{"AIOPS_API_URL", other, "AIOPS_API_TOKEN", " of-the-environment "}, signin.Site{URL: site, TokenFile: file}, other, "of-the-environment", ""},
		"an empty address is none":      {[]string{"AIOPS_API_URL", ""}, signin.Site{}, site, "kept", ""},
		"an empty token is an error":    {[]string{"AIOPS_API_TOKEN", ""}, signin.Site{TokenFile: file}, "", "", "no token"},
		"two tokens":                    {[]string{"AIOPS_API_TOKEN", "a b"}, signin.Site{}, "", "", "the token is none"},
		"no token for another site":     {[]string{"AIOPS_API_URL", other}, signin.Site{}, "", "", "aiopsctl login " + other},
		"the row names another site":    {nil, signin.Site{URL: other}, "", "", "AIOPS_API_TOKEN=$(aiopsctl token)"},
		"no home":                       {[]string{"HOME", ""}, signin.Site{URL: site}, "", "", "AIOPS_API_TOKEN"},
		"a home that is no path":        {[]string{"HOME", "."}, signin.Site{}, "", "", "no address of a site"},
		"another directory of settings": {[]string{"XDG_CONFIG_HOME", t.TempDir()}, signin.Site{}, "", "", "aiopsctl login <address>"},
	} {
		home := t.TempDir()
		keep(t, person(t, "HOME", home), site, signin.Kept{Token: "kept", Ends: time.Now().Add(time.Hour)})
		at, token, err := c.row.Caller(t.Context(), person(t, append([]string{"HOME", home}, c.env...)...))
		if c.says != "" {
			if err == nil || token != "" || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s: %v, %q, %v; want %q", name, at, token, err, c.says)
			}
			continue
		}
		if err != nil || at.String() != c.at || token != c.token {
			t.Errorf("%s: %v, %q, %v; want %s and %q", name, at, token, err, c.at, c.token)
		}
	}
}

// Two sites have two files, and one that others can read is refused.
func TestTheFileOfASignIn(t *testing.T) {
	config := t.TempDir()
	inv := person(t, "XDG_CONFIG_HOME", config)
	path := keep(t, inv, site, signin.Kept{Token: "one"})
	keep(t, inv, "http://localhost:8080", signin.Kept{Token: "two"})
	if want := filepath.Join(config, "aiops", "sites", "https%3A%2F%2Faiops.example.com.json"); path != want {
		t.Errorf("the file is %s, want %s", path, want)
	}
	for at, want := range map[string]string{site: "one", "http://localhost:8080": "two"} {
		if k, err := signin.Read(inv, address(t, at)); err != nil || k.Token != want {
			t.Errorf("the sign-in to %s is %q, %v; want %q", at, k.Token, err, want)
		}
	}
	if _, err := signin.Read(inv, address(t, "https://other.example.com")); !errors.Is(err, signin.ErrNone) {
		t.Errorf("a site with no sign-in: %v", err)
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o620} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := signin.Read(inv, address(t, site)); err == nil || errors.Is(err, signin.ErrNone) || !strings.Contains(err.Error(), "others can read") {
			t.Errorf("a file of mode %o: %v", mode, err)
		}
	}
	if err := errors.Join(os.Chmod(path, 0o600), os.WriteFile(path, []byte("a-secret"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if _, err := signin.Read(inv, address(t, site)); err == nil || strings.Contains(err.Error(), "a-secret") {
		t.Errorf("a file that is no sign-in: %v", err)
	}
	if left, err := filepath.Glob(filepath.Join(config, "aiops", "sites", ".new-*")); err != nil || len(left) > 0 {
		t.Errorf("a write left %v, %v", left, err)
	}
}

func TestTakeReadsWhatTheSiteWillAsk(t *testing.T) {
	const issuer = "https://login.example.org"
	at := float64(start.Unix())
	far := at + 90*24*3600 // the clock of the issuer is not this one
	for name, c := range map[string]struct {
		claims map[string]any
		life   float64
		ends   time.Duration // after start
		says   string
	}{
		"as it says":              {map[string]any{"iat": at, "exp": at + 300}, 0, 5 * time.Minute, ""},
		"a clock that is wrong":   {map[string]any{"iat": far, "exp": far + 300}, 0, 5 * time.Minute, ""},
		"an answer that is less":  {map[string]any{"iat": far, "exp": far + 300}, 60, time.Minute, ""},
		"an answer that is more":  {map[string]any{"iat": far, "exp": far + 300}, 3600, 5 * time.Minute, ""},
		"no iat":                  {map[string]any{"exp": at + 300}, 60, 5 * time.Minute, ""},
		"an iat of no use":        {map[string]any{"iat": at + 900, "exp": at + 300}, 0, 5 * time.Minute, ""},
		"no iat and it has ended": {map[string]any{"exp": at - 300}, 0, 0, ""},
		"a list":                  {map[string]any{"aud": []any{1, "account", "aiops"}, "iat": at, "exp": at + 300}, 0, 5 * time.Minute, ""},
		"a life without end":      {map[string]any{"iat": at, "exp": 1e300}, 0, (1 << 32) * time.Second, ""},
		"another issuer":          {map[string]any{"iss": issuer + "/", "exp": at}, 0, 0, "of another issuer"},
		"another audience":        {map[string]any{"aud": "aiops2", "exp": at}, 0, 0, "not for the audience"},
		"an audience of no use":   {map[string]any{"aud": map[string]any{"aiops": true}, "exp": at}, 0, 0, "not for the audience"},
		"no exp":                  {nil, 0, 0, "when it ends"},
		"an exp that is a text":   {map[string]any{"exp": "1"}, 0, 0, "when it ends"},
		"a subject of no use":     {map[string]any{"sub": 7, "exp": at}, 0, 0, `the claim "sub"`},
	} {
		claims := map[string]any{"iss": issuer, "aud": "aiops", "sub": "ann"}
		for k, v := range c.claims {
			claims[k] = v
		}
		k := signin.Kept{Issuer: issuer, ClientID: "aiops", Audience: "aiops", SubjectClaim: "sub"}
		err := k.Take(signin.Answer{ID: jwt(claims), Access: "opaque", Life: c.life}, start)
		switch {
		case c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says) || k.Token != ""):
			t.Errorf("%s: %v, want %q", name, err, c.says)
		case c.says == "" && (err != nil || !k.Ends.Equal(start.Add(c.ends)) || k.Token != jwt(claims)):
			t.Errorf("%s: it ends at %v, %v; want %v", name, k.Ends, err, start.Add(c.ends))
		}
	}
	k := signin.Kept{Issuer: issuer, ClientID: "aiopsctl", Audience: "aiops", SubjectClaim: "sub"}
	access := jwt(map[string]any{"iss": issuer, "aud": "aiops", "sub": "ann", "exp": at})
	if err := k.Take(signin.Answer{ID: "an-id-token", Access: access}, start); err != nil || k.Token != access {
		t.Errorf("a client that is not the audience: %q, %v; want the access token", k.Token, err)
	}
	for _, token := range []string{"opaque", "a.b", "e30.bnVsbA.c2ln", "e30.e30.c2\nln", "e30.e30.c2ln.x.y"} {
		if c, err := signin.Claims(token); err == nil {
			t.Errorf("%q has the claims %v", token, c)
		}
	}
}

// issuer is an issuer whose refresh tokens are good for one use, unless keeps is set.
type issuer struct {
	srv *httptest.Server

	mu      sync.Mutex
	refresh string // the one that is good now
	n, asks int
	keeps   bool                             // no answer has another refresh token
	life    int64                            // of a token, in seconds
	answer  func(w http.ResponseWriter) bool // in place of the tokens, where it is true
}

func newIssuer(t *testing.T) *issuer {
	is := &issuer{refresh: "refresh-0", life: 300}
	is.srv = httptest.NewServer(http.HandlerFunc(is.http))
	t.Cleanup(is.srv.Close)
	return is
}

func (is *issuer) http(w http.ResponseWriter, r *http.Request) {
	is.mu.Lock()
	defer is.mu.Unlock()
	out := map[string]any{"issuer": is.srv.URL, "token_endpoint": is.srv.URL + "/token"}
	if r.URL.Path == "/token" {
		is.asks++
		if is.answer != nil && is.answer(w) {
			return
		}
		if r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("client_id") != "aiops" || r.PostFormValue("refresh_token") != is.refresh {
			w.WriteHeader(http.StatusBadRequest)
			out = map[string]any{"error": "invalid_grant", "error_description": r.PostForm.Encode()}
		} else {
			is.n++
			out = map[string]any{"id_token": is.token()}
			if !is.keeps {
				is.refresh = "refresh-" + string(rune('0'+is.n))
				out["refresh_token"] = is.refresh
			}
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (is *issuer) token() string {
	return jwt(map[string]any{"iss": is.srv.URL, "aud": "aiops", "sub": "ann", "iat": 1000, "exp": 1000 + is.life, "n": is.n})
}

// kept is a sign-in that ends in d.
func (is *issuer) kept(d time.Duration) signin.Kept {
	return signin.Kept{Issuer: is.srv.URL, ClientID: "aiops", Audience: "aiops", SubjectClaim: "sub", GroupsClaim: "groups", Token: "old", RefreshToken: "refresh-0", Ends: start.Add(d)}
}

// direct dials what a test listens on. The site itself is never asked, which nothing here serves.
type direct struct{ t *testing.T }

func (d direct) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !strings.HasPrefix(address, "127.0.0.1:") {
		d.t.Errorf("%s was asked", address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func caller(t *testing.T) signin.Site {
	return signin.Site{Dial: direct{t}, Now: func() time.Time { return start }}
}

func TestATokenIsRenewedAMinuteBeforeItsEnd(t *testing.T) {
	for name, c := range map[string]struct {
		left    time.Duration
		refresh string
		asks    int
		says    string
	}{
		"a minute":                        {time.Minute, "refresh-0", 0, ""},
		"less than a minute":              {59 * time.Second, "refresh-0", 1, ""},
		"it ended long ago":               {-24 * time.Hour, "refresh-0", 1, ""},
		"nothing to renew it with":        {59 * time.Second, "", 0, ""},
		"nothing to renew it with, ended": {-time.Second, "", 0, "is over: run aiopsctl login " + site},
	} {
		is, inv := newIssuer(t), person(t)
		k := is.kept(c.left)
		k.RefreshToken = c.refresh
		keep(t, inv, site, k)
		want := "old"
		if c.asks > 0 {
			is.n = 1
			want, is.n = is.token(), 0
		}
		_, token, err := caller(t).Caller(t.Context(), inv)
		if is.asks != c.asks || c.says == "" && (err != nil || token != want) || c.says != "" && (err == nil || token != "" || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %q, %v after %d requests; want %q after %d, %q", name, token, err, is.asks, want, c.asks, c.says)
		}
	}
}

// Two commands at once use a refresh token of one use once, and both have the new token.
func TestTwoCommandsRenewOnce(t *testing.T) {
	for _, life := range []int64{300, 20} { // a short token is used by the one that waited, too
		is, inv := newIssuer(t), person(t)
		is.life = life
		path := keep(t, inv, site, is.kept(0))
		var read, both sync.WaitGroup
		got := make([]string, 2)
		is.mu.Lock() // so the first has no answer before both have read the file
		for i := range got {
			read.Add(1)
			both.Add(1)
			go func() {
				defer both.Done()
				s, once := caller(t), sync.OnceFunc(read.Done)
				s.Now = func() time.Time { once(); return start }
				_, token, err := s.Caller(t.Context(), inv)
				if err != nil {
					t.Error(err)
				}
				got[i] = token
			}()
		}
		read.Wait()
		is.mu.Unlock()
		both.Wait()
		if is.asks != 1 || got[0] != is.token() || got[1] != is.token() {
			t.Errorf("a life of %d s: %d requests, %q; want one and %q", life, is.asks, got, is.token())
		}
		k, err := signin.Read(inv, address(t, site))
		if i, serr := os.Stat(path); err != nil || serr != nil || i.Mode().Perm() != 0o600 || k.RefreshToken != "refresh-1" || !k.Ends.Equal(start.Add(time.Duration(life)*time.Second)) || k.GroupsClaim != "groups" {
			t.Errorf("a life of %d s: the file has %+v, %v, %v", life, k, err, serr)
		}
	}
}

func TestAnAnswerWithNoRefreshTokenLeavesTheOldOne(t *testing.T) {
	is, inv := newIssuer(t), person(t)
	is.keeps, is.life = true, 30 // which every call renews
	keep(t, inv, site, is.kept(0))
	for range 2 {
		if _, token, err := caller(t).Caller(t.Context(), inv); err != nil || token != is.token() {
			t.Errorf("%q, %v; want %q", token, err, is.token())
		}
	}
	if is.asks != 2 {
		t.Errorf("%d requests, want 2", is.asks)
	}
}

// What ends a sign-in says how to begin another one; what does not leaves the file for the next call. No
// error has a secret, also where the issuer repeats it.
func TestARenewalThatFails(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the other host was asked %s", r.URL)
	}))
	defer other.Close()
	reply := func(status int, body string) func(http.ResponseWriter) bool {
		return func(w http.ResponseWriter) bool {
			w.Header().Set("Location", other.URL)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return true
		}
	}
	const over = "is over: run aiopsctl login " + site
	for name, c := range map[string]struct {
		answer func(http.ResponseWriter) bool
		says   string
	}{
		"it was used":         {reply(400, `{"error":"invalid_grant","error_description":"refresh-0"}`), over},
		"no ID token":         {reply(200, `{"access_token":"an-access-token"}`), over},
		"another error":       {reply(400, `{"error":"invalid_client"}`), "was not renewed: the answer is of no use: 400 invalid_client"},
		"it repeats a secret": {reply(400, `{"error":"refresh-0"}`), "was not renewed"},
		"it is ill":           {reply(503, "refresh-0"), "503"},
		"a redirect":          {reply(307, ""), "307"},
		"a page":              {reply(200, "refresh-0"), "200"},
		"another issuer":      {reply(200, `{"id_token":"`+jwt(map[string]any{"iss": "https://other.example.com"})+`"}`), "of another issuer"},
		"no answer":           {func(http.ResponseWriter) bool { panic(http.ErrAbortHandler) }, "was not renewed"},
	} {
		is, inv := newIssuer(t), person(t)
		is.answer = c.answer
		path := keep(t, inv, site, is.kept(30*time.Second))
		before, _ := os.ReadFile(path)
		_, token, err := caller(t).Caller(t.Context(), inv)
		if err == nil || token != "" || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "refresh-0") || strings.Contains(err.Error(), "an-access-token") {
			t.Errorf("%s: %q, %v; want %q", name, token, err, c.says)
		}
		if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
			t.Errorf("%s: the file is %s, %v", name, after, err)
		}
		is.mu.Lock()    // the handler of an answer that was cut off may still run
		is.answer = nil // the next call works where the refresh token is still good
		is.mu.Unlock()
		if _, _, err := caller(t).Caller(t.Context(), inv); err != nil {
			t.Errorf("%s, and then as before: %v", name, err)
		}
	}
}

// Nobody waits for the lock of another process after the end of the command.
func TestTheLockEndsWithTheContext(t *testing.T) {
	is, inv := newIssuer(t), person(t)
	keep(t, inv, site, is.kept(0))
	_, unlock, err := signin.Lock(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := caller(t).Caller(ctx, inv); !errors.Is(err, context.DeadlineExceeded) || is.asks != 0 {
		t.Errorf("%v after %d requests, want the end of the context", err, is.asks)
	}
	unlock()
	if _, _, err := caller(t).Caller(t.Context(), inv); err != nil {
		t.Error(err)
	}
}
