// SPDX-License-Identifier: Apache-2.0

package commandlogin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-login"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// The site and its issuer are one server, which the dialer of the test reaches at a fixed address.
const (
	site       = "http://localhost:8080"
	issuer     = site + "/realms/it"
	deviceCode = "the-device-code"
	refresh    = "the-refresh-token"
)

// far is a site with its issuer, on a clock that only the waits of the command move.
type far struct {
	srv *httptest.Server

	mu     sync.Mutex
	at     time.Time
	waits  []time.Duration
	asked  []string // the routes, below the address of the site
	forms  map[string]url.Values
	serve  map[string]http.HandlerFunc // in place of what is below
	say    httpdef.SignInAnswer
	names  map[string]any // the discovery document
	device map[string]any
	polls  []string // the error of each poll, before the one that gets tokens
	claims map[string]any
	tokens map[string]any
}

const (
	signInRoute    = "/v1/sign-in"
	discoveryRoute = "/realms/it/.well-known/openid-configuration"
	deviceRoute    = "/realms/it/device"
	tokenRoute     = "/realms/it/token"
	revokeRoute    = "/realms/it/revoke"
)

func token(claims map[string]any) string {
	b, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// says is a route that answers the status, with an error code.
func says(status int, code string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { answer(w, status, map[string]string{"error": code}) }
}

// away is a route that gives no answer.
func away(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

func newFar(t *testing.T) *far {
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	f := &far{at: at, forms: map[string]url.Values{}, serve: map[string]http.HandlerFunc{},
		say:    httpdef.SignInAnswer{Issuer: issuer, ClientID: "aiops", Audience: "aiops", Scopes: []string{"openid", "groups"}, SubjectClaim: "sub", GroupsClaim: "groups"},
		names:  map[string]any{"issuer": issuer, "token_endpoint": site + tokenRoute, "device_authorization_endpoint": site + deviceRoute, "revocation_endpoint": site + revokeRoute},
		device: map[string]any{"device_code": deviceCode, "user_code": "WDJB-MJHT", "verification_uri": site + "/device", "verification_uri_complete": site + "/device?user_code=WDJB-MJHT", "expires_in": 600},
		claims: map[string]any{"iss": issuer, "aud": "aiops", "sub": "ann", "iat": at.Unix(), "exp": at.Unix() + 300, "groups": []string{"/ops, all", "/platform-admins"}},
		tokens: map[string]any{"access_token": "an-opaque-access-token", "refresh_token": refresh, "expires_in": 300},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.http))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *far) http(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r.URL.Path)
	if err := r.ParseForm(); err != nil {
		panic(err)
	}
	f.forms[r.URL.Path] = r.PostForm
	if serve := f.serve[r.URL.Path]; serve != nil {
		serve(w, r)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET " + signInRoute:
		answer(w, 200, f.say)
	case "GET " + discoveryRoute:
		answer(w, 200, f.names)
	case "POST " + deviceRoute:
		answer(w, 200, f.device)
	case "POST " + tokenRoute:
		if len(f.polls) > 0 {
			code := f.polls[0]
			f.polls = f.polls[1:]
			// An issuer that repeats what it was sent.
			answer(w, 400, map[string]any{"error": code, "error_description": r.PostForm.Encode()})
			return
		}
		all := maps.Clone(f.tokens)
		if _, set := all["id_token"]; !set {
			all["id_token"] = token(f.claims)
		}
		answer(w, 200, all)
	case "POST " + revokeRoute:
	default:
		http.NotFound(w, r)
	}
}

func (f *far) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.at
}

func (f *far) wait(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at, f.waits = f.at.Add(d), append(f.waits, d)
	return ctx.Err()
}

// mountRow mounts the row, and a dialer that reaches f.
func mountRow(t *testing.T, f *far) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	dials, p := dialerfake.New()
	dials.Route("localhost:8080", strings.TrimPrefix(f.srv.URL, "http://"))
	kerneltest.Mount(root, p)
	return root, root.Plugin(plugin.Define(row.Row(f.now, f.wait)), nil)
}

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of plugin
// check does. A sign-in needs the home of a person.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root, f := mountRow(t, newFar(t))
	return conformance.Contribution(f, "fixtures").WithEnv(map[string]string{"HOME": t.TempDir()}), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// dispatch runs argv in the environment env. No command but token prints a secret, whatever it does.
func dispatch(t *testing.T, f *far, env map[string]string, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, f)
	rec, p := fake.New()
	rec.Env = env
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{In: strings.NewReader(""), Out: &o, Err: &e})
	shown := e.String()
	if argv[0] != "token" {
		shown += o.String()
	}
	for _, secret := range []string{deviceCode, refresh, "an-opaque-access-token", token(f.claims)} {
		if strings.Contains(shown, secret) {
			t.Errorf("%q shows the secret %q: %s", argv, secret, shown)
		}
	}
	return code, o.String(), e.String()
}

func person(t *testing.T) map[string]string { return map[string]string{"HOME": t.TempDir()} }

func kept(env map[string]string, at string) string {
	return filepath.Join(env["HOME"], ".config", "aiops", "sites", url.QueryEscape(at)+".json")
}

// An issuer that is slow is asked in its own time, and the sign-in then works with nothing exported.
func TestLoginWaitsForThePerson(t *testing.T) {
	f, env := newFar(t), person(t)
	f.polls = []string{"authorization_pending", "slow_down", "authorization_pending"}
	code, out, errOut := dispatch(t, f, env, "login", site+"/")
	if code != 0 || out != "" {
		t.Fatalf("login: exit %d, %q, %s", code, out, errOut)
	}
	for _, want := range []string{site + " at the issuer " + issuer, "Open " + site + "/device?user_code=WDJB-MJHT\n", "The code is WDJB-MJHT.", "signed in to " + site} {
		if !strings.Contains(errOut, want) {
			t.Errorf("login does not say %q: %s", want, errOut)
		}
	}
	if want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second}; !slices.Equal(f.waits, want) {
		t.Errorf("the waits are %v, want %v", f.waits, want)
	}
	if want := (url.Values{"client_id": {"aiops"}, "scope": {"openid groups"}}); !reflect.DeepEqual(f.forms[deviceRoute], want) {
		t.Errorf("the issuer was sent %v, want %v", f.forms[deviceRoute], want)
	}
	if want := (url.Values{"client_id": {"aiops"}, "device_code": {deviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}); !reflect.DeepEqual(f.forms[tokenRoute], want) {
		t.Errorf("a poll sent %v, want %v", f.forms[tokenRoute], want)
	}
	b, err := os.ReadFile(kept(env, site))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"issuer":"` + issuer + `","clientID":"aiops","audience":"aiops","subjectClaim":"sub","groupsClaim":"groups","token":"` + token(f.claims) + `","refreshToken":"` + refresh + `","ends":"2026-01-02T03:05:30Z"}` + "\n"
	if string(b) != want {
		t.Errorf("the file is %s, want %s", b, want)
	}
	for path, mode := range map[string]fs.FileMode{kept(env, site): 0o600, filepath.Dir(kept(env, site)): 0o700, filepath.Dir(filepath.Dir(kept(env, site))): 0o700} {
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v; want the mode %v", path, i, err, mode)
		}
	}
	if code, out, errOut := dispatch(t, f, env, "token"); code != 0 || out != token(f.claims)+"\n" || errOut != "" {
		t.Errorf("token: exit %d, %q, %q", code, out, errOut)
	}
}

// What the person has to know about the sign-in is said.
func TestLoginSaysWhatLimitsIt(t *testing.T) {
	f, env := newFar(t), person(t)
	delete(f.tokens, "refresh_token")
	env["AIOPS_API_TOKEN"], env["AIOPS_API_URL"] = "another", site
	f.device["user_code"], f.device["verification_uri_complete"] = "A\x1b[2K\u202eB", ""
	code, _, errOut := dispatch(t, f, env, "login")
	if code != 0 || strings.ContainsAny(errOut, "\x1b\u202e") {
		t.Fatalf("login: exit %d, %q", code, errOut)
	}
	for _, want := range []string{"Open " + site + "/device\n", "until 2026-01-02T03:05:05Z", "AIOPS_API_TOKEN is set"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("login does not say %q: %s", want, errOut)
		}
	}
}

func TestTheIssuerIsAskedAgainOrEndsTheSignIn(t *testing.T) {
	twice := func(f *far) {
		f.serve[tokenRoute] = func(w http.ResponseWriter, r *http.Request) {
			f.serve[tokenRoute] = func(w http.ResponseWriter, r *http.Request) {
				delete(f.serve, tokenRoute)
				says(503, "")(w, r)
			}
			away(w, r)
		}
	}
	for name, c := range map[string]struct {
		change func(*far)
		says   string // "" for a sign-in
		waits  int
	}{
		"away for a while": {twice, "", 3},
		"refused":          {func(f *far) { f.polls = []string{"access_denied"} }, "access_denied", 1},
		"too late":         {func(f *far) { f.polls = []string{"expired_token"} }, "expired_token", 1},
		"it ran out": {func(f *far) {
			f.polls, f.device["expires_in"] = slices.Repeat([]string{"authorization_pending"}, 9), 12
		}, "the code ran out", 3},
		"its own interval": {func(f *far) {
			f.polls, f.device["expires_in"], f.device["interval"] = slices.Repeat([]string{"authorization_pending"}, 9), 12, 7
		}, "the code ran out", 2},
		"it repeats the code": {func(f *far) { f.polls = []string{refresh} }, "400\n", 1},
		"a page": {func(f *far) {
			f.serve[tokenRoute] = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, deviceCode) }
		}, "200\n", 1},
	} {
		f, env := newFar(t), person(t)
		c.change(f)
		code, _, errOut := dispatch(t, f, env, "login", site)
		if (code == 0) != (c.says == "") || !strings.Contains(errOut, c.says) || len(f.waits) != c.waits {
			t.Errorf("%s: exit %d after %d waits, %q; want %d and %q", name, code, len(f.waits), errOut, c.waits, c.says)
		}
		if _, err := os.Stat(kept(env, site)); (err == nil) != (c.says == "") {
			t.Errorf("%s: the file of the sign-in: %v", name, err)
		}
	}
}

// The wait of the row ends with its context.
func TestAnInterruptEndsTheWait(t *testing.T) {
	f := newFar(t)
	root := kerneltest.New(t)
	dials, p := dialerfake.New()
	dials.Route("localhost:8080", strings.TrimPrefix(f.srv.URL, "http://"))
	rec, q := fake.New()
	rec.Env = person(t)
	kerneltest.Mount(root, p, q, row.Plugin)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := rec.Dispatch(ctx, []string{"login", site}, commands.Streams{}); !errors.Is(err, context.Canceled) {
		t.Errorf("login: %v, want the error of its context", err)
	}
}

// A wrong setting has a message of its own, and nothing is kept.
func TestAFalseSettingIsFound(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*far)
		says   string
	}{
		"no sign-in":           {func(f *far) { f.serve[signInRoute] = http.NotFound }, "AIOPS_API_TOKEN works without one"},
		"a site that starts":   {func(f *far) { f.serve[signInRoute] = says(503, "") }, "503"},
		"an issuer in clear":   {func(f *far) { f.say.Issuer = "http://login.example.org" }, "is not https"},
		"another issuer":       {func(f *far) { f.names["issuer"] = issuer + "/" }, "is that of"},
		"no token endpoint":    {func(f *far) { delete(f.names, "token_endpoint") }, "no token_endpoint"},
		"an endpoint in clear": {func(f *far) { f.names["revocation_endpoint"] = "http://login.example.org/r" }, "not https"},
		"no device grant":      {func(f *far) { delete(f.names, "device_authorization_endpoint") }, "offers no sign-in by a code"},
		"an unknown client":    {func(f *far) { f.serve[deviceRoute] = says(401, "invalid_client") }, "401 invalid_client"},
		"a page in clear":      {func(f *far) { f.device["verification_uri_complete"] = "http://login.example.org/d" }, "not https"},
		"a token of another":   {func(f *far) { f.claims["iss"] = "https://other.example.org" }, "of another issuer"},
		"another audience":     {func(f *far) { f.claims["aud"] = []string{"account", "aiops2"} }, "not for the audience"},
		"no end":               {func(f *far) { delete(f.claims, "exp") }, "does not say when it ends"},
		"no subject":           {func(f *far) { f.say.SubjectClaim = "oid" }, `no text in the claim "oid"`},
		"no ID token":          {func(f *far) { f.tokens["id_token"] = "" }, "no token of the kind"},
		"an opaque token":      {func(f *far) { f.say.ClientID = "aiopsctl" }, "is no JWT"},
	} {
		f, env := newFar(t), person(t)
		c.change(f)
		if code, out, errOut := dispatch(t, f, env, "login", site); code != 1 || out != "" || !strings.Contains(errOut, c.says) {
			t.Errorf("%s: exit %d, %q, %q; want %q", name, code, out, errOut, c.says)
		}
		if _, err := os.Stat(kept(env, site)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: something is kept: %v", name, err)
		}
	}
}

// Nobody is sent to the issuer for a sign-in that has no place here.
func TestLoginNeedsAHome(t *testing.T) {
	f := newFar(t)
	if code, _, errOut := dispatch(t, f, nil, "login", site); code != 1 || !strings.Contains(errOut, "HOME") || slices.Contains(f.asked, deviceRoute) {
		t.Errorf("exit %d, %q after %q", code, errOut, f.asked)
	}
}

// No redirect takes a secret along: the other host gets no request at all.
func TestNoRedirectIsFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the other host was asked %s", r.URL)
	}))
	defer other.Close()
	for _, route := range []string{signInRoute, discoveryRoute, deviceRoute, tokenRoute, revokeRoute} {
		f, env := newFar(t), person(t)
		f.serve[route] = http.RedirectHandler(other.URL, http.StatusTemporaryRedirect).ServeHTTP
		code, _, errOut := dispatch(t, f, env, "login", site)
		if route == revokeRoute && code == 0 {
			code, _, errOut = dispatch(t, f, env, "logout")
		}
		if code != 1 || !strings.Contains(errOut, "307") {
			t.Errorf("%s: exit %d, %q", route, code, errOut)
		}
	}
}

// The issuer of a site stays the one of the first sign-in until logout, and so do the client and the audience: a site
// that names those of another one would get a token that is good there.
func TestTheIssuerOfASiteIsKept(t *testing.T) {
	f, env := newFar(t), person(t)
	if code, _, errOut := dispatch(t, f, env, "login", site); code != 0 {
		t.Fatal(errOut)
	}
	first := f.say
	for name, change := range map[string]func(){
		"another issuer":   func() { f.say.Issuer = "https://false.example" },
		"another client":   func() { f.say.ClientID = "aiops-2" },
		"another audience": func() { f.say.Audience = "aiops-2" },
	} {
		change()
		f.asked = nil
		if code, _, errOut := dispatch(t, f, env, "login"); code != 1 || !strings.Contains(errOut, "aiopsctl logout "+site) || !slices.Equal(f.asked, []string{signInRoute}) {
			t.Errorf("%s: exit %d, %s, after %q", name, code, errOut, f.asked)
		}
		f.say = first
	}
	if code, _, errOut := dispatch(t, f, env, "logout"); code != 0 {
		t.Errorf("logout: %s", errOut)
	}
	f.say.ClientID, f.say.Audience, f.claims["aud"] = "aiops-2", "aiops-2", "aiops-2"
	if code, _, errOut := dispatch(t, f, env, "login", site); code != 0 || !strings.Contains(errOut, `by the client "aiops-2"`) {
		t.Errorf("after logout: %s", errOut)
	}
}

// A sign-in that login does not keep ends at the issuer: the one before, and before the new one is made, since an
// issuer may end both with it, and one whose tokens are refused here.
func TestLoginRevokesWhatItDoesNotKeep(t *testing.T) {
	f, env := newFar(t), person(t)
	login := func(what string, exit int, revoked, says string) {
		t.Helper()
		f.asked, f.forms = nil, map[string]url.Values{}
		code, _, errOut := dispatch(t, f, env, "login", site)
		if got := f.forms[revokeRoute].Get("token"); code != exit || got != revoked || !strings.Contains(errOut, says) || strings.Contains(errOut, "not revoked") != (says == "not revoked") {
			t.Errorf("%s: exit %d, revoked %q, %q; want %d, %q and %q", what, code, got, errOut, exit, revoked, says)
		}
	}
	login("the first", 0, "", "signed in")
	f.tokens["refresh_token"] = "the-second-one"
	login("again", 0, refresh, "signed in")
	if slices.Index(f.asked, revokeRoute) > slices.Index(f.asked, tokenRoute) {
		t.Errorf("the one before is revoked behind the new one: %q", f.asked)
	}
	f.serve[revokeRoute] = says(503, "")
	login("the issuer refuses", 0, "the-second-one", "not revoked")
	delete(f.serve, revokeRoute)
	f, env = newFar(t), person(t)
	f.claims["aud"] = "another"
	login("a token that is refused", 1, refresh, "not for the audience")
}

// A person whose token names no groups, or in a form that is no list, is signed in: the server takes such a token, and
// whoami says why there are none.
func TestATokenWithNoGroupsIsKept(t *testing.T) {
	for want, change := range map[string]func(*far){
		`the token has no claim "groups"`:       func(f *far) { delete(f.claims, "groups") },
		`the claim "groups" is no list of text`: func(f *far) { f.claims["groups"] = "/ops" },
	} {
		f, env := newFar(t), person(t)
		change(f)
		if code, _, errOut := dispatch(t, f, env, "login", site); code != 0 {
			t.Errorf("login where %s: exit %d, %q", want, code, errOut)
		}
		if _, err := os.Stat(kept(env, site)); err != nil {
			t.Errorf("where %s nothing is kept: %v", want, err)
		}
		if code, out, errOut := dispatch(t, f, env, "whoami"); code != 0 || !strings.Contains(out, want) {
			t.Errorf("whoami where %s: exit %d, %q, %q", want, code, out, errOut)
		}
	}
}

func TestLogoutRevokesAndForgets(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*far, string)
		says   string // "" for a token that was revoked
	}{
		"revoked":            {func(*far, string) {}, ""},
		"no such endpoint":   {func(f *far, _ string) { delete(f.names, "revocation_endpoint") }, "no revocation_endpoint"},
		"the issuer is away": {func(f *far, _ string) { f.serve[discoveryRoute] = away }, "was not revoked"},
		"it refuses":         {func(f *far, _ string) { f.serve[revokeRoute] = says(400, refresh) }, "was not revoked"},
		"a file of others":   {func(_ *far, path string) { _ = os.Chmod(path, 0o644) }, "others can read"},
		"a file of nothing":  {func(_ *far, path string) { _ = os.WriteFile(path, []byte(refresh), 0o600) }, "holds no sign-in"},
	} {
		f, env := newFar(t), person(t)
		if code, _, errOut := dispatch(t, f, env, "login", site); code != 0 {
			t.Fatal(errOut)
		}
		c.change(f, kept(env, site))
		code, _, errOut := dispatch(t, f, env, "logout")
		if (code == 0) != (c.says == "") || !strings.Contains(errOut, c.says) {
			t.Errorf("%s: exit %d, %q; want %q", name, code, errOut, c.says)
		}
		if want := (url.Values{"client_id": {"aiops"}, "token": {refresh}, "token_type_hint": {"refresh_token"}}); c.says == "" && !reflect.DeepEqual(f.forms[revokeRoute], want) {
			t.Errorf("%s: the issuer was sent %v, want %v", name, f.forms[revokeRoute], want)
		}
		for _, path := range []string{kept(env, site), filepath.Join(env["HOME"], ".config", "aiops", "site")} {
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: %s is still there: %v", name, path, err)
			}
		}
	}
	f := newFar(t)
	if code, _, errOut := dispatch(t, f, person(t), "logout", site); code != 1 || !strings.Contains(errOut, "not signed in") {
		t.Errorf("with no sign-in: exit %d, %q", code, errOut)
	}
}

// whoami says why a person has no groups, for a sign-in and for a token of the environment.
func TestWhoamiSaysWhatTheTokenHas(t *testing.T) {
	for name, c := range map[string]struct {
		token string
		want  string
		code  int
	}{
		"groups":     {token(map[string]any{"iss": issuer, "sub": "ann", "groups": []string{"a\nb", "c"}}), "groups, by the claim \"groups\": 2\n  \"a\\nb\"\n  \"c\"\nthe token does not say when it ends\n", 0},
		"none":       {token(map[string]any{"iss": issuer, "sub": "ann", "exp": 1767323100}), "no claim \"groups\"\nends: 2026-01-02T03:05:00Z\n", 0},
		"empty":      {token(map[string]any{"iss": issuer, "sub": "ann", "groups": []string{}}), "groups, by the claim \"groups\": 0\n", 0},
		"one text":   {token(map[string]any{"iss": issuer, "sub": "ann", "groups": "a"}), "no list of texts", 0},
		"a number":   {token(map[string]any{"iss": issuer, "sub": "ann", "groups": []any{"a", 1}}), "no list of texts", 0},
		"no subject": {token(map[string]any{"iss": issuer}), "no text in the claim \"sub\"", 1},
		"no JWT":     {"an-opaque-token", "no JWT", 1},
	} {
		env := person(t)
		env["AIOPS_API_URL"], env["AIOPS_API_TOKEN"] = site, c.token
		code, out, errOut := dispatch(t, newFar(t), env, "whoami")
		if code != c.code || !strings.Contains(out+errOut, c.want) || code == 0 && !strings.HasPrefix(out, "site: "+site+"\nsubject: "+issuer+"#ann\n") || strings.Contains(out+errOut, c.token) {
			t.Errorf("%s: exit %d, %q, %q; want %q", name, code, out, errOut, c.want)
		}
	}
	f, env := newFar(t), person(t)
	f.say.SubjectClaim, f.say.GroupsClaim, f.claims["oid"], f.claims["roles"] = "oid", "roles", "0-1", []string{"admin"}
	if code, _, errOut := dispatch(t, f, env, "login", site); code != 0 {
		t.Fatal(errOut)
	}
	if code, out, errOut := dispatch(t, f, env, "whoami"); code != 0 || !strings.Contains(out, issuer+"#0-1\ngroups, by the claim \"roles\": 1\n  \"admin\"\n") {
		t.Errorf("the claims of the site: exit %d, %q, %q", code, out, errOut)
	}
}

// token prints one line or none, so a script can take what it says.
func TestTokenPrintsATokenAlone(t *testing.T) {
	for name, c := range map[string]struct {
		env       map[string]string
		out, says string
	}{
		"of the environment, with no site": {map[string]string{"AIOPS_API_TOKEN": " another\n"}, "another\n", ""},
		"set and empty":                    {map[string]string{"AIOPS_API_TOKEN": ""}, "", "empty"},
		"no site":                          {map[string]string{}, "", "aiopsctl login"},
		"no sign-in":                       {map[string]string{"AIOPS_API_URL": site}, "", "aiopsctl login " + site},
	} {
		c.env["HOME"] = t.TempDir()
		code, out, errOut := dispatch(t, newFar(t), c.env, "token")
		if (code == 0) != (c.says == "") || out != c.out || !strings.Contains(errOut, c.says) || strings.Count(errOut, "\n") > 1 {
			t.Errorf("%s: exit %d, %q, %q; want %q and %q", name, code, out, errOut, c.out, c.says)
		}
	}
}
