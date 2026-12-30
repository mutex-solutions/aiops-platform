// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	web "github.com/mutex-solutions/aiops-platform/plugins/web"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "write the golden pages anew")

const (
	siteURL = "https://aiops.example.com"
	session = "__Host-aiops-session"
	pending = "__Host-aiops-sign-in"
	hostile = `<script>alert(1)</script>"'` + turned
	turned  = "\u202e" // what follows it reads from right to left
)

var start = time.Date(2026, 12, 29, 3, 12, 4, 0, time.UTC)

// The stand-ins for the definitions that the pages read. Each answers for the tenant acme alone.
type cases struct {
	incidents.Incidents
	*book
	mu      sync.Mutex
	records []incidents.Record
	lines   []incidents.Entry
	fail    error
}

func ofAcme(ctx context.Context) bool { h, _ := tenants.FromContext(ctx); return h.Tenant() == "acme" }

func (c *cases) List(ctx context.Context, f incidents.Filter) (out []incidents.Record, _ error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.records {
		if ofAcme(ctx) && (!f.Open || !r.State.Ended()) {
			out = append(out, r)
		}
	}
	return out, c.fail
}

func (c *cases) Get(ctx context.Context, id string) (incidents.Record, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.records {
		if ofAcme(ctx) && r.ID == id {
			return r, c.fail
		}
	}
	return incidents.Record{}, errors.Join(incidents.ErrNotFound, c.fail)
}

func (c *cases) Timeline(_ context.Context, _ string, after int) (out []incidents.Entry, _ error) {
	for _, l := range c.lines {
		if l.Seq > after && len(out) < 1000 {
			out = append(out, l)
		}
	}
	return out, c.fail
}

// floor has the tickets that a test gives it, or hands each call to Approval where that is set.
type floor struct {
	approval.Approval
	tickets []approval.Ticket
	rule    approval.Tier
	fail    error
}

func (f *floor) List(ctx context.Context, state approval.State) ([]approval.Ticket, error) {
	if f.Approval != nil {
		return f.Approval.List(ctx, state)
	}
	if !ofAcme(ctx) {
		return nil, nil
	}
	return f.tickets, f.fail
}

type ledger struct {
	changes.Changes
	change   changes.Change
	more     []changes.Change // the older ones
	reported changes.Candidate
	fail     error
	toldFail error
}

func (l *ledger) Get(ctx context.Context, id string) (changes.Change, error) {
	if l.fail != nil {
		return changes.Change{}, l.fail
	}
	for _, c := range append([]changes.Change{l.change}, l.more...) {
		if ofAcme(ctx) && c.ID == id {
			return c, nil
		}
	}
	return changes.Change{}, changes.ErrUnknown
}

func (l *ledger) Told(ctx context.Context, id string) (changes.Candidate, error) {
	if l.toldFail != nil {
		return changes.Candidate{}, l.toldFail
	}
	if ofAcme(ctx) && l.reported.ID == id {
		return l.reported, nil
	}
	return changes.Candidate{}, changes.ErrUnknown
}

type rota struct {
	oncallproviders.Registry
	*book
	pages     []oncallproviders.Page
	providers []string
	bindings  []oncallproviders.Binding
	duties    []oncallproviders.Duty
	watch     oncallproviders.Watch
	fail      error // of the duties and the watch
}

func (r *rota) Providers(context.Context) ([]string, error) { return r.providers, nil }

func (r *rota) Bindings(context.Context) ([]oncallproviders.Binding, error) { return r.bindings, nil }

func (r *rota) Pages(_ context.Context, incident string) (out []oncallproviders.Page, _ error) {
	for _, p := range r.pages {
		if p.Incident == incident {
			out = append(out, p)
		}
	}
	return out, nil
}

// idp stands in for the issuer of the site.
type idp struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	now    func() time.Time
	mu     sync.Mutex
	codes  map[string]url.Values
	posts  int // that the token endpoint had
	who    string
	lies   func(map[string]any)
}

func newIDP(t *testing.T, now func() time.Time) *idp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	i := &idp{key: key, now: now, codes: map[string]url.Values{}, who: "alice"}
	mux := http.NewServeMux()
	say := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		at := i.server.URL
		say(w, 200, map[string]any{"issuer": at, "authorization_endpoint": at + "/authorize", "token_endpoint": at + "/token", "jwks_uri": at + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		say(w, 200, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		i.mu.Lock()
		i.posts++
		asked, ok := i.codes[r.Form.Get("code")]
		delete(i.codes, r.Form.Get("code")) // a code is good once
		i.mu.Unlock()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || asked.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
			say(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		claims := map[string]any{"iss": i.server.URL, "aud": "aiops", "sub": i.who, "nonce": asked.Get("nonce"), "exp": i.now().Add(time.Hour).Unix(), "iat": i.now().Unix()}
		if i.lies != nil {
			i.lies(claims)
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, nil)
		if err != nil {
			t.Error(err)
			return
		}
		raw, _ := json.Marshal(claims)
		jws, err := signer.Sign(raw)
		if err != nil {
			t.Error(err)
			return
		}
		token, _ := jws.CompactSerialize()
		say(w, 200, map[string]any{"access_token": "of-no-use", "token_type": "Bearer", "id_token": token})
	})
	i.server = httptest.NewServer(mux)
	t.Cleanup(i.server.Close)
	return i
}

// asked returns how many requests the token endpoint had.
func (i *idp) asked() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.posts
}

// authorize is the person signing in at the issuer: the code and the state that the browser comes back with.
func (i *idp) authorize(t *testing.T, location string) url.Values {
	t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, i.server.URL+"/authorize?") {
		t.Fatalf("the sign-in goes to %q", location)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("state") == "" || q.Get("redirect_uri") != siteURL+"/ui/sign-in/back" {
		t.Fatalf("the request of the sign-in is %v", q)
	}
	code := rand.Text()
	i.mu.Lock()
	i.codes[code] = q
	i.mu.Unlock()
	return url.Values{"code": {code}, "state": {q.Get("state")}}
}

// bearer is the verifier of the tokens of the site: everybody whom the issuer names is of the tenant acme.
type bearer struct{ idp *idp }

func (bearer) Mine(_ context.Context, r *http.Request) bool {
	return r.Header.Get("Authorization") != ""
}

func (b bearer) Verify(_ context.Context, r *http.Request) (identities.Claim, error) {
	jws, err := jose.ParseSigned(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		return identities.Claim{}, err
	}
	raw, err := jws.Verify(b.idp.key.Public())
	if err != nil {
		return identities.Claim{}, err
	}
	var claims struct {
		Sub    string   `json:"sub"`
		Groups []string `json:"groups"`
	}
	err = json.Unmarshal(raw, &claims)
	return identities.Claim{Tenant: "acme", Issuer: b.idp.server.URL, Subject: claims.Sub, Verified: true, Groups: claims.Groups}, err
}

type site struct {
	*testing.T
	root     *kernel.Root
	row      *kernel.Fiber
	http     *httpfake.Fake
	dir      *tenantsfake.Fake
	clock    *clockfake.Clock
	dial     *dialerfake.Fake
	idp      *idp
	cases    *cases
	floor    *floor
	ledger   *ledger
	rota     *rota
	book     *book // what cases and rota were asked to do
	registry identities.Registry
	people   tenants.Tenants
	authz    tenants.Authz
	kv       kv.KV
	kvs      *kvfake.Fake
}

type siteOptions struct {
	config    map[string]any
	env       map[string]string
	flags     map[string]string
	log       slog.Handler
	noChanges bool
}

// around mounts the row. With ids false nothing provides identities, so that the suite of identities brings
// its own. more is mounted before the row.
func around(t *testing.T, ids bool, more ...kernel.Plugin) *site {
	t.Helper()
	return aroundWith(t, ids, siteOptions{}, more...)
}

func aroundWith(t *testing.T, ids bool, opts siteOptions, more ...kernel.Plugin) *site {
	t.Helper()
	asked := &book{}
	root := kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = opts.log }))
	s := &site{T: t, root: root, cases: &cases{book: asked}, floor: &floor{}, ledger: &ledger{}, rota: &rota{book: asked}, book: asked}
	var dir, routes, clk, store, dial kernel.Plugin
	s.dir, dir = tenantsfake.New()
	s.http, routes = httpfake.New()
	s.clock, clk = clockfake.NewAt(start)
	s.kvs, store = kvfake.NewWith(s.clock.Now)
	// One scope for all, so that a test can write the session that the row reads.
	s.kvs.Modules(func(kernel.Entry, string) (launch.ModuleInfo, bool) { return launch.ModuleInfo{Scope: "web"}, true })
	s.dial, dial = dialerfake.New()
	launcher, lp := launchfake.New()
	launcher.Environment = opts.env
	launcher.Flags = opts.flags
	s.idp = newIDP(t, s.clock.Now)
	kerneltest.Mount(s.root, dir, routes, clk, store, dial, lp,
		kernel.Define(kernel.Plugin{ID: "aiops-test/defs", Provides: []kernel.AnyKey{incidents.Key, approval.Key, oncallproviders.Key},
			Apply: func(c *kernel.Context, _ any) error {
				return errors.Join(incidents.Key.Provide(c, incidents.Incidents(s.cases)), approval.Key.Provide(c, approval.Approval(s.floor)),
					oncallproviders.Key.Provide(c, oncallproviders.Registry(s.rota)))
			}}),
		kernel.Define(kernel.Plugin{ID: "aiops-test/reads", Inject: []kernel.Dep{kernel.Need(tenants.AuthzKey), kernel.Need(tenants.Key), kernel.Need(kv.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				s.authz, s.people, s.kv = tenants.AuthzKey.Of(c), tenants.Key.Of(c), kv.Key.Of(c)
				return nil
			}}))
	if !opts.noChanges {
		kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/changes", Provides: []kernel.AnyKey{changes.Key},
			Apply: func(c *kernel.Context, _ any) error { return changes.Key.Provide(c, changes.Changes(s.ledger)) }}))
	}
	kerneltest.Mount(s.root, more...)
	if ids {
		_, p := identitiesfake.New()
		kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/tokens", Inject: []kernel.Dep{kernel.Need(identities.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				s.registry = identities.Key.Of(c)
				return s.registry.Register(c, "tokens", bearer{s.idp})
			}}))
		// The order of http-server: identity, then the permission of the route.
		s.http.Identify(func(r *http.Request) (context.Context, bool) {
			by, err := s.registry.Verify(r.Context(), r)
			if err != nil {
				return nil, false
			}
			return identities.With(tenantsfake.As(r.Context(), by.Tenant()), by), true
		})
		s.http.Permit(func(ctx context.Context, p tenants.Permission) bool {
			by, _ := identities.FromContext(ctx)
			return s.authz.Check(ctx, by.Subject(), p) == nil
		})
	}
	config := map[string]any{"publicURL": siteURL, "issuer": s.idp.server.URL, "clientID": "aiops", "clientSecret": "synthetic"}
	for field, value := range opts.config {
		config[field] = value
	}
	s.row = s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "web"}).Plugin(web.Plugin, config)
	if ids {
		settled(t, s.root, s.row)
	}
	return s
}

// settled waits as the boot does before a site is ready: until the row is up, and until it has taken the
// definitions that it runs without, which it does after that. Until then a page says that their service does not answer.
func settled(t *testing.T, root *kernel.Root, row *kernel.Fiber) {
	t.Helper()
	if err := errors.Join(row.Await(t.Context()), root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func (s *site) bind(who string, roles ...tenants.Role) {
	for _, r := range roles {
		s.dir.Bind("acme", s.idp.server.URL+"#"+who, r)
	}
}

// platformAdmin gives who the role over the platform, beside those of the tenant.
func (s *site) platformAdmin(who string) {
	s.Helper()
	if err := s.people.PutPlatformUser(s.Context(), tenants.PlatformUser{Subject: s.idp.server.URL + "#" + who, Role: tenants.PlatformAdmin}); err != nil {
		s.Fatal(err)
	}
}

// browser keeps cookies as one does, and follows no redirect.
type browser struct {
	s       *site
	cookies map[string]string
}

func (s *site) browser() *browser { return &browser{s, map[string]string{}} }

type got struct {
	code   int
	header http.Header
	body   string
}

// sends is one request of the browser under a context, with a form as its body where there is one.
func (b *browser) sends(ctx context.Context, method, target, body string, header ...string) got {
	b.s.Helper()
	r := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	res := b.s.http.Do(httpdef.Public, r)
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		b.s.Error(err) // and not Fatal: a test may call this on a goroutine
	}
	return got{res.StatusCode, res.Header, string(out)}
}

// do is a request with no form, whose cookies the browser keeps.
func (b *browser) do(method, target string, header ...string) got {
	b.s.Helper()
	out := b.sends(b.s.Context(), method, target, "", header...)
	for _, c := range (&http.Response{Header: out.header}).Cookies() {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
			b.s.Errorf("the cookie %s is %+v", c.Name, c)
		}
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return out
}

// ours are the headers that a browser sends with a form of a page of the site.
var ours = []string{"Origin", siteURL, "Sec-Fetch-Site", "same-origin"}

// posts sends a form.
func (b *browser) posts(target, body string, header ...string) got {
	b.s.Helper()
	return b.sends(b.s.Context(), "POST", target, body, header...)
}

// signs is the whole road of a sign-in, and returns the answer of the callback.
func (b *browser) signs(who, to string) got {
	b.s.Helper()
	b.s.idp.who = who
	out := b.do("GET", "/ui/sign-in?to="+url.QueryEscape(to))
	if out.code != http.StatusSeeOther {
		b.s.Fatalf("sign-in = %d %s", out.code, out.body)
	}
	back := b.s.idp.authorize(b.s.T, out.header.Get("Location"))
	return b.do("GET", "/ui/sign-in/back?"+back.Encode())
}

func TestSignIn(t *testing.T) {
	s := around(t, true)
	s.bind("alice", tenants.Viewer)
	b := s.browser()
	if out := b.do("GET", "/ui/incidents"); out.code != 303 || out.header.Get("Location") != "/ui/?code=401&to=%2Fui%2Fincidents" {
		t.Fatalf("a page with no session = %d %q", out.code, out.header.Get("Location"))
	}
	if out := b.signs("alice", "/ui/incidents"); out.code != 303 || out.header.Get("Location") != "/ui/incidents" {
		t.Fatalf("callback = %d %q %s", out.code, out.header.Get("Location"), out.body)
	}
	tenant, random, _ := strings.Cut(b.cookies[session], ".")
	if tenant != "acme" || len(random) < 20 || b.cookies[pending] != "" {
		t.Fatalf("the cookies are %v", b.cookies)
	}
	if out := b.do("GET", "/ui/incidents"); out.code != 200 {
		t.Fatalf("the page = %d %s", out.code, out.body)
	}
	if out := b.do("GET", "/ui/"); out.code != 303 || out.header.Get("Location") != "/ui/now" {
		t.Errorf("the landing with a session = %d", out.code)
	}
	if out := b.do("GET", "/"); out.code != 303 || out.header.Get("Location") != "/ui/" {
		t.Errorf("/ = %d %q", out.code, out.header.Get("Location"))
	}
	// The session is no credential for a path that is not of a page.
	r := httptest.NewRequest("GET", "/v1/incidents", nil)
	r.AddCookie(&http.Cookie{Name: session, Value: b.cookies[session]})
	if _, err := s.registry.Verify(t.Context(), r); err == nil {
		t.Error("the cookie of a session opens /v1")
	}
	// Sign-out is a write: only a page of this site sends it, and then the session is gone for a copy too.
	copied := s.browser()
	copied.cookies[session] = b.cookies[session]
	for _, h := range [][]string{nil, {"Origin", "https://example.com"}, {"Origin", siteURL, "Sec-Fetch-Site", "cross-site"}} {
		if out := b.do("POST", "/ui/sign-out", h...); out.code != 403 {
			t.Errorf("sign-out with %q = %d", h, out.code)
		}
	}
	if out := b.do("POST", "/ui/sign-out", "Origin", siteURL, "Sec-Fetch-Site", "same-origin"); out.code != 303 || b.cookies[session] != "" {
		t.Fatalf("sign-out = %d, cookies %v", out.code, b.cookies)
	}
	if out := copied.do("GET", "/ui/incidents"); out.code != 303 {
		t.Errorf("a copy of the cookie after sign-out = %d", out.code)
	}
}

// A request of a page has the groups of the sign-in: without them authz would take away the roles that they give.
func TestASessionKeepsTheGroups(t *testing.T) {
	s := around(t, true)
	s.idp.lies = func(claims map[string]any) { claims["groups"] = []string{"/operators", "/a,b"} }
	b := s.browser()
	b.signs("alice", "")
	r := httptest.NewRequest("GET", "/ui/now", nil)
	r.AddCookie(&http.Cookie{Name: session, Value: b.cookies[session]})
	if by, err := s.registry.Verify(t.Context(), r); err != nil || !slices.Equal(by.Groups(), []string{"/operators", "/a,b"}) {
		t.Errorf("the caller of a page has the groups %q, %v", by.Groups(), err)
	}
}

// A cookie that somebody made up costs a hash: it reaches no store, by whichever path.
func TestAMadeUpCookieReachesNoStore(t *testing.T) {
	s := around(t, true)
	s.bind("alice", tenants.Viewer)
	good := signedIn(s, "alice").cookies[session]
	at := strings.LastIndex(good, ".")
	tag := good[at+1:]
	before := len(s.kvs.TenantCalls())
	for _, bad := range []string{good[:at], good[:at+1], good[:at+1] + strings.Repeat("0", len(tag)), "globex" + strings.TrimPrefix(good, "acme"),
		"acme." + strings.Repeat("a", 26) + "." + tag} {
		b := s.browser()
		b.cookies[session] = bad
		if out := b.do("GET", "/ui/now"); out.code != 303 {
			t.Errorf("a page with %q = %d", bad, out.code)
		}
		if out := b.do("GET", "/ui/"); out.code != 200 {
			t.Errorf("the landing with %q = %d", bad, out.code)
		}
		if out := b.do("POST", "/ui/sign-out", "Origin", siteURL); out.code != 303 {
			t.Errorf("the sign-out with %q = %d", bad, out.code)
		}
	}
	if n := len(s.kvs.TenantCalls()) - before; n != 0 {
		t.Errorf("made-up cookies made %d calls to the store", n)
	}
}

func TestANewSignInEndsTheSessionBefore(t *testing.T) {
	s := around(t, true)
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	copied := s.browser()
	copied.cookies[session] = b.cookies[session]
	if out := copied.do("GET", "/ui/now"); out.code != 200 {
		t.Fatalf("the copy before = %d", out.code)
	}
	b.signs("alice", "")
	if out := copied.do("GET", "/ui/now"); out.code != 303 {
		t.Errorf("the copy of the first session = %d", out.code)
	}
	if out := b.do("GET", "/ui/now"); out.code != 200 {
		t.Errorf("the second session = %d", out.code)
	}
}

// A stranger can come back with any code. The issuer hears of a few at once, and once each after a sign-in that
// worked has shown how it takes the secret.
func TestRefusedCodesAreBounded(t *testing.T) {
	s := around(t, true)
	s.bind("alice", tenants.Viewer)
	signedIn(s, "alice")
	b := s.browser()
	back := s.idp.authorize(t, b.do("GET", "/ui/sign-in").header.Get("Location"))
	kept := b.cookies[pending]
	junk := func() int {
		b.cookies[pending] = kept
		return b.do("GET", "/ui/sign-in/back?"+url.Values{"state": back["state"], "code": {"junk"}}.Encode()).code
	}
	before := s.idp.asked()
	for i := range 8 {
		if code := junk(); code != 502 {
			t.Fatalf("refused code %d = %d", i, code)
		}
	}
	if code := junk(); code != 503 {
		t.Errorf("one more = %d; want 503", code)
	}
	if n := s.idp.asked() - before; n != 8 {
		t.Errorf("the issuer had %d requests; want 8", n)
	}
	s.clock.Advance(time.Second)
	b.cookies[pending] = kept
	if out := b.do("GET", "/ui/sign-in/back?"+back.Encode()); out.code != 303 {
		t.Errorf("a good code a second later = %d %s", out.code, out.body)
	}
}

func TestSignInRefuses(t *testing.T) {
	s := around(t, true)
	s.bind("alice", tenants.Viewer)
	refused := func(name string, b *browser, out got, code int) {
		t.Helper()
		if out.code != code || b.cookies[session] != "" {
			t.Errorf("%s = %d, session %q; want %d and none", name, out.code, b.cookies[session], code)
		}
	}
	begin := func() (*browser, url.Values) {
		b := s.browser()
		return b, s.idp.authorize(t, b.do("GET", "/ui/sign-in").header.Get("Location"))
	}

	b, back := begin()
	back.Set("state", "another")
	refused("wrong state", b, b.do("GET", "/ui/sign-in/back?"+back.Encode()), 400)

	_, back = begin()
	other := s.browser()
	refused("a browser that did not begin it", other, other.do("GET", "/ui/sign-in/back?"+back.Encode()), 400)

	s.idp.lies = func(c map[string]any) { c["nonce"] = "another" }
	b = s.browser()
	refused("wrong nonce", b, b.signs("alice", ""), 502)
	s.idp.lies = nil

	b, back = begin()
	kept := b.cookies[pending]
	if out := b.do("GET", "/ui/sign-in/back?"+back.Encode()); out.code != 303 || out.header.Get("Location") != "/ui/" {
		t.Fatalf("callback = %d %s", out.code, out.body)
	}
	delete(b.cookies, session)
	refused("the same address again", b, b.do("GET", "/ui/sign-in/back?"+back.Encode()), 400)
	b.cookies[pending] = kept // and with the cookie of the sign-in kept, the issuer refuses the code
	refused("a reused code", b, b.do("GET", "/ui/sign-in/back?"+back.Encode()), 502)

	b, back = begin()
	s.clock.Advance(time.Hour)
	refused("a sign-in that took too long", b, b.do("GET", "/ui/sign-in/back?"+back.Encode()), 400)

	for _, to := range []string{"https://example.com/", "//example.com/ui/", "/v1/incidents", "/ui/../v1/incidents"} {
		if out := s.browser().signs("alice", to); out.code != 303 || out.header.Get("Location") != "/ui/" {
			t.Errorf("to=%q ends at %d %q", to, out.code, out.header.Get("Location"))
		}
	}
}

func TestASessionEnds(t *testing.T) {
	s := around(t, true)
	s.bind("alice", tenants.Viewer)
	b := s.browser()
	b.signs("alice", "")
	s.clock.Advance(8*time.Hour - time.Second)
	if out := b.do("GET", "/ui/now"); out.code != 200 {
		t.Fatalf("within the session = %d", out.code)
	}
	s.clock.Advance(2 * time.Second) // use did not make it longer
	out := b.do("GET", "/ui/now")
	if out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=401") {
		t.Fatalf("after the session = %d %q", out.code, out.header.Get("Location"))
	}
	if out = b.do("GET", out.header.Get("Location")); out.code != 401 || !strings.Contains(out.body, "session has ended") || !strings.Contains(out.body, `href="/ui/sign-in?to=%2Fui%2Fnow"`) {
		t.Errorf("the landing = %d %s", out.code, out.body)
	}
	if out = s.browser().do("GET", "/ui/?code=401&to=/ui/now"); out.code != 401 || strings.Contains(out.body, "has ended") || !strings.Contains(out.body, "Sign in to see this page") {
		t.Errorf("the landing for a browser that had no session = %d %s", out.code, out.body)
	}
	for _, bad := range []string{"platform." + strings.Repeat("a", 26), "../x." + strings.Repeat("a", 26), "acme.", "acme", "acme." + strings.Repeat("a", 26)} {
		x := s.browser()
		x.cookies[session] = bad
		if out := x.do("GET", "/ui/now"); out.code != 303 {
			t.Errorf("the cookie %q = %d", bad, out.code)
		}
	}
}

// seeded has one incident with a text of every kind that a sender or a model writes.
func seeded(s *site, text string) {
	s.Helper()
	sure := 0.86
	kim, sam := s.idp.server.URL+"#kim", s.idp.server.URL+"#sam"
	ns, err := entity.New(entity.Namespace, "eu-1", "shop")
	if err != nil {
		s.Fatal(err)
	}
	s.ledger.reported = changes.Candidate{ID: "ext-1234", Summary: "checkout at the revision r-42: Sync finished" + text,
		Source: "argo-cd" + text, Outcome: "synced" + text, Actor: changes.Automation, Start: start.Add(-14 * time.Minute), Targets: []entity.Ref{ns, target(s.T)}}
	rca, _ := json.Marshal(incidents.RCA{Cut: []string{"evidence"}, Summary: "Payments fail " + text, Cause: "No connection " + text, Confidence: &sure, FollowUps: []string{"Roll back " + text},
		SuspectChangeID: s.ledger.reported.ID, SuspectListed: true,
		Evidence: []incidents.Evidence{{Result: "r3", Shows: "All in use " + text, Found: true, Tool: "metrics", Operation: "query", Query: "up " + text, Link: "javascript:alert(2)", From: start.Add(-time.Hour), To: start},
			{Result: "r4", Shows: "A runbook " + text, Found: true, Tool: "runbook", Operation: "fetch", Link: "https://git.example.com/runbooks/checkout"},
			{Result: "r9", Shows: "Nothing " + text}}})
	at := start.Add(-12 * time.Minute)
	s.cases.records = []incidents.Record{
		{Incident: incidents.Incident{ID: "i-1"}, State: incidents.AwaitingApproval, Title: "Checkout is failing " + text, Priority: "P1", Change: "c-1", Total: 2, Firing: 1, Opened: at,
			Members: []incidents.Alert{{Name: "Payments fail " + text, Severity: "critical" + text, Firing: true, Joined: at, Seen: start}},
			Runs: []incidents.Run{{ID: "n-2", State: incidents.RunRunning, Harness: "native", Waits: text, Steps: 3, Asked: start.Add(-time.Minute)},
				{ID: "n-1", State: incidents.RunComplete, StoppedBy: "done", Flags: []string{incidents.Unresolved}, RCA: rca, AlertsAfter: 1, Asked: at, Ended: start.Add(-5 * time.Minute)}}},
		{Incident: incidents.Incident{ID: "i-2"}, State: incidents.Resolved, Title: "Search answers slowly", Priority: "P3", Total: 1, Opened: start.Add(-48 * time.Hour)},
	}
	s.cases.lines = []incidents.Entry{{Seq: 1, At: at, Text: "The incident opens " + text}, {Seq: 2, At: start, Actor: kim + text, Text: "A page is acknowledged"}}
	s.floor.tickets = []approval.Ticket{{ID: "t1", ActionClass: "rollback" + text, Requester: sam + text, Tier: 1, Quorum: 1, Warning: "Traffic stops " + text, Expires: start.Add(30 * time.Minute)}}
	s.ledger.change = changes.Change{ID: "c-1", State: changes.PendingApproval, Requester: sam, Tier: 1, Reason: text, Created: at, Updated: at,
		Plan: changes.Plan{Action: "rollback", Rollback: "roll forward " + text}}
	s.rota.pages = []oncallproviders.Page{{Incident: "i-1", Status: oncallproviders.Sent, Asked: at}, {Incident: "i-2", Status: oncallproviders.Acked, AckedBy: kim, Asked: at}}
	s.rota.providers, s.rota.bindings = []string{"pager"}, []oncallproviders.Binding{{Match: oncallproviders.Every, Provider: "pager", Policy: "first"}}
}

func signedIn(s *site, who string) *browser {
	s.Helper()
	b := s.browser()
	if out := b.signs(who, ""); out.code != 303 {
		s.Fatalf("sign-in of %s = %d %s", who, out.code, out.body)
	}
	return b
}

// of is a browser with a session of who in the tenant, where that person gets the roles: the issuer of the tests, for
// whom all are of acme, cannot give one.
func (s *site) of(tenant, who string, roles ...tenants.Role) *browser {
	s.Helper()
	for _, r := range roles {
		s.dir.Bind(tenant, s.idp.server.URL+"#"+who, r)
	}
	random := strings.Repeat(who[:1], 26)
	sum := sha256.Sum256([]byte(random))
	raw, _ := json.Marshal(map[string]any{"i": s.idp.server.URL, "s": who, "v": true})
	if err := s.kv.Set(tenantsfake.As(s.Context(), tenant), "session."+hex.EncodeToString(sum[:]), raw, time.Hour); err != nil {
		s.Fatal(err)
	}
	b := s.browser()
	b.cookies[session] = tagged(s.T, tenant+"."+random)
	return b
}

// golden holds pages to their files: go test ./plugins/web -update writes them anew.
func (s *site) golden(pages map[string]got) {
	s.Helper()
	issuer, _ := url.Parse(s.idp.server.URL)
	for name, out := range pages {
		if out.code != 200 && name != "not-found" {
			s.Errorf("the page %s = %d", name, out.code)
		}
		body, file := strings.ReplaceAll(out.body, issuer.Host, "idp.example.com"), "testdata/"+name+".golden" // the port changes with each run
		body = regexp.MustCompile(`(What aiops brings) <span>[^<]*</span>`).ReplaceAllString(body, "$1")       // a binary of a release knows its version
		body = regexp.MustCompile(`((?:It f|F)its) [^<]*(</strong>|</span>)`).ReplaceAllString(body, "$1 this site$2")
		if *update {
			if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
				s.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(file)
		if err != nil {
			s.Fatal(err)
		}
		if body != string(want) {
			s.Errorf("the page %s differs from %s:\n%s", name, file, body)
		}
	}
}

func has(t *testing.T, page, body string, want bool, texts ...string) {
	t.Helper()
	for _, x := range texts {
		if strings.Contains(body, x) != want {
			t.Errorf("%s: contains %q = %v", page, x, !want)
		}
	}
}

func TestEachSectionAsksForItsPermission(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	s.bind("viewer", tenants.Viewer)
	s.bind("admin", tenants.TenantAdmin)
	s.bind("approver", tenants.Approver)

	out := signedIn(s, "viewer").do("GET", "/ui/now").body
	has(t, "a viewer", out, true, "Checkout is failing", "Sent, and not acknowledged", "This is for the roles approver, tenant-admin.")
	has(t, "a viewer", out, false, "Traffic stops", `href="/ui/approvals`)

	admin := signedIn(s, "admin")
	out = admin.do("GET", "/ui/now").body
	has(t, "a tenant-admin", out, true, "Traffic stops", "This is for the roles viewer, operator, approver.")
	has(t, "a tenant-admin", out, false, "Checkout is failing", "not acknowledged</span>", `href="/ui/incidents"`)
	if got := admin.do("GET", "/ui/incidents/i-1"); got.code != 303 || !strings.HasPrefix(got.header.Get("Location"), "/ui/?code=403") {
		t.Errorf("a tenant-admin on an incident = %d %q", got.code, got.header.Get("Location"))
	}

	out = signedIn(s, "approver").do("GET", "/ui/now").body
	has(t, "an approver", out, true, "Checkout is failing", "Traffic stops", "Sent, and not acknowledged")

	nobody := signedIn(s, "nobody")
	got := nobody.do("GET", "/ui/now")
	if got.code != 303 {
		t.Fatalf("a person with no role = %d", got.code)
	}
	if got = nobody.do("GET", got.header.Get("Location")); got.code != 403 || !strings.Contains(got.body, s.idp.server.URL+"#nobody") {
		t.Errorf("the page for no right = %d %s", got.code, got.body)
	}
}

func TestWhatSendersAndModelsWriteIsText(t *testing.T) {
	s := around(t, true)
	seeded(s, hostile)
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	for _, page := range []string{"/ui/now", "/ui/incidents", "/ui/incidents/i-1"} {
		out := b.do("GET", page)
		has(t, page, out.body, true, "&lt;script&gt;")
		has(t, page, out.body, false, "<script>alert", `href="javascript:`, "ZgotmplZ", turned)
		if n := strings.Count(out.body, "<script"); n != 1 {
			t.Errorf("%s has %d scripts; want the one of the site", page, n)
		}
	}
}

// A person is named as the issuer of the site names them, and one of another issuer with that issuer.
func TestWhoIsNamed(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	const guest = "kim_example.com#EXT#@tenant.example.com"
	s.bind(guest, tenants.Approver)
	s.floor.tickets[0].Requester = "https://other.example.com#sam"
	out := signedIn(s, guest).do("GET", "/ui/now").body
	has(t, "now", out, true, "<strong>"+guest+"</strong>", "https://other.example.com#sam asks.")
}

func TestThePagesSayWhatIsKnown(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	page := func(path string) string { return b.do("GET", path).body }

	out := page("/ui/incidents/i-1")
	has(t, "a run that is done", out, true, "Payments fail", "no one entity goes by that name", "The list is cut: the agent named more.", `<a href="https://git.example.com/runbooks/checkout" rel="noreferrer">Open at git.example.com</a>`, "roll forward")
	has(t, "a run that is done", out, false, "stopped by", "incomplete", "The last investigation", "This list begins")

	runs := s.cases.records[0].Runs
	s.cases.records[0].Runs = append([]incidents.Run{{ID: "n-3", State: incidents.RunDenied, Failure: "the row storm-mode denies it"}}, runs...)
	s.ledger.change.Plan.Rollback = changes.Noop
	has(t, "a run that was denied after it", page("/ui/incidents/i-1"), true, "The last investigation was denied: the row storm-mode denies it. What stands here is of an earlier one.", "Payments fail", "Nothing undoes it")
	s.ledger.change.Plan.RollbackOf = "c-0"
	has(t, "a rollback", page("/ui/incidents/i-1"), false, "Nothing undoes it", "<dt>Undo</dt>")

	s.cases.lines = make([]incidents.Entry, 1001)
	for i := range s.cases.lines {
		s.cases.lines[i] = incidents.Entry{Seq: i + 1, At: start, Text: "A line"}
	}
	has(t, "a long history", page("/ui/incidents/i-1"), true, "The oldest 1000 lines, UTC", `href="/ui/incidents/i-1?after=1000"`)
	has(t, "its second part", page("/ui/incidents/i-1?after=1000"), true, "After line 1000, UTC", "From the first line")

	has(t, "a site that pages", page("/ui/now"), false, "Nobody is paged", "Nobody can be paged")
	s.rota.bindings = nil
	has(t, "no policy", page("/ui/now"), true, oncallproviders.SaysNoPolicy)
	s.rota.providers = nil
	has(t, "no provider", page("/ui/now"), true, oncallproviders.SaysNoProvider)
	s.rota.pages[0].Status = oncallproviders.Failed
	has(t, "a page that failed", page("/ui/now"), true, "the provider did not confirm it, so call somebody")
}

// fill writes a marker with the way to it into each text and each reference below v, and into the rest what is
// not zero.
func fill(v reflect.Value, at string) {
	switch v.Interface().(type) {
	case time.Time:
		v.Set(reflect.ValueOf(start))
		return
	case json.RawMessage:
		v.SetBytes([]byte(`"zz` + at + `."`))
		return
	case entity.Ref:
		ref, err := entity.New(entity.Cluster, "zz"+at+".")
		if err != nil {
			panic(err)
		}
		v.Set(reflect.ValueOf(ref))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString("zz" + at + ".")
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.Anonymous {
				fill(v.Field(i), at)
			} else {
				fill(v.Field(i), at+"."+f.Name)
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), at)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), at)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Float64:
		v.SetFloat(1)
	}
}

// What the definitions hand to the row, and what of it a person reads: each is a field that the public route of
// the same data shows (ADR-072 decision 12). Whoever adds one looks there first.
func TestThePagesShowTheseFieldsAlone(t *testing.T) {
	s := around(t, true)
	var rca incidents.RCA
	fill(reflect.ValueOf(&rca).Elem(), "RCA")
	rca.Evidence[0].Link = "https://example.com/" + rca.Evidence[0].Link
	rca.SuspectChangeID += "<suspect>"
	raw, err := json.Marshal(rca)
	if err != nil {
		t.Fatal(err)
	}
	rec, entry := incidents.Record{}, incidents.Entry{}
	fill(reflect.ValueOf(&rec).Elem(), "Incident")
	fill(reflect.ValueOf(&entry).Elem(), "Entry")
	rec.ID, rec.Change = "i-1", "c-1"
	ended, waits := rec.Runs[0], rec.Runs[0]
	ended.RCA, ended.Flags, waits.State = raw, append(ended.Flags, incidents.Incomplete), incidents.RunWaiting
	rec.Runs = []incidents.Run{waits, ended}
	s.cases.records, s.cases.lines = []incidents.Record{rec}, []incidents.Entry{entry}
	s.floor.tickets = make([]approval.Ticket, 1)
	fill(reflect.ValueOf(&s.floor.tickets[0]).Elem(), "Ticket")
	fill(reflect.ValueOf(&s.ledger.change).Elem(), "Change")
	s.ledger.change.ID, s.ledger.change.Plan.RollbackOf = "c-1", ""
	fillCandidate(&s.ledger.reported)
	s.rota.pages, s.rota.providers, s.rota.bindings = make([]oncallproviders.Page, 1), []string{"zzProvider."}, make([]oncallproviders.Binding, 1)
	fill(reflect.ValueOf(&s.rota.pages[0]).Elem(), "Page")
	fill(reflect.ValueOf(&s.rota.bindings[0]).Elem(), "Binding")
	s.rota.pages[0].Incident = "i-1"

	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	var got []string
	for _, page := range []string{"/ui/now", "/ui/incidents", "/ui/incidents/i-1", "/ui/incidents/i-1/merge"} {
		out := b.do("GET", page)
		if out.code != 200 {
			t.Fatalf("%s = %d %s", page, out.code, out.body)
		}
		got = append(got, regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(out.body, -1)...)
	}
	out := b.do("GET", "/ui/incidents/i-1").body
	has(t, "the suspect ID", out, true, "zzRCA.SuspectChangeID.&lt;suspect&gt;")
	has(t, "the suspect ID", out, false, "<suspect>")
	setSuspect(t, &s.cases.records[0].Runs[1], s.ledger.reported.ID, true)
	out = b.do("GET", "/ui/incidents/i-1").body
	has(t, "the suspect report", out, true, "zzCandidate.Summary.&lt;report&gt;", "zzCandidate.Outcome.&lt;report&gt;", "zzCandidate.Source.&lt;report&gt;", "2026-12-29T02:58:04Z")
	has(t, "the suspect report", out, false, "<report>")
	got = append(got, regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(out, -1)...)
	slices.Sort(got)
	got = slices.Compact(got)
	want := []string{"Candidate.Outcome", "Candidate.Source", "Candidate.Summary", "Candidate.Targets", "candidateid",
		"Change.Plan.Action", "Change.Plan.Rollback", "Change.Plan.Target", "Change.Reason", "Change.Requester", "Change.State", "Change.Verdict",
		"Entry.Actor", "Entry.Text",
		"Incident.Feedback.By", "Incident.Feedback.Fix", "Incident.Into", "Incident.Members.Name", "Incident.Members.Severity", "Incident.Priority", "Incident.Runs.Flags", "Incident.Runs.Harness", "Incident.Runs.StoppedBy", "Incident.Runs.Waits", "Incident.State", "Incident.Title",
		"Page.AckedBy", "Page.Status",
		"RCA.Cause", "RCA.Evidence.Link", "RCA.Evidence.Operation", "RCA.Evidence.Query", "RCA.Evidence.Result", "RCA.Evidence.Shows", "RCA.Evidence.Tool", "RCA.FollowUps", "RCA.Summary", "RCA.SuspectChangeID",
		"Ticket.ActionClass", "Ticket.ID", "Ticket.Requester", "Ticket.Targets", "Ticket.Warning"}
	for i := range want {
		want[i] = "zz" + want[i]
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the pages show\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAStoppedServiceAndNothingFound(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	s.bind("alice", tenants.Approver)
	b := signedIn(s, "alice")
	for _, path := range []string{"/ui/incidents/none", "/ui/incidents/no%00such"} {
		if out := b.do("GET", path); out.code != 404 || !strings.Contains(out.body, "There is no such incident.") {
			t.Errorf("%s = %d %s", path, out.code, out.body)
		}
	}
	s.cases.fail = errors.New("synthetic: the store is down")
	if out := b.do("GET", "/ui/incidents/i-1"); out.code != 503 || strings.Contains(out.body, "synthetic") {
		t.Errorf("a stopped service = %d %s", out.code, out.body)
	}
	out := b.do("GET", "/ui/now")
	has(t, "now with a stopped service", out.body, true, "The service that keeps incidents does not answer.", "Traffic stops")
}

func TestEveryAnswerHasItsHeaders(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	s.bind("alice", tenants.Viewer)
	b := signedIn(s, "alice")
	const policy = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	check := func(name string, out got, cache string) {
		t.Helper()
		for header, want := range map[string]string{"Cache-Control": cache, "Content-Security-Policy": policy, "Referrer-Policy": "same-origin", "X-Content-Type-Options": "nosniff"} {
			if got := out.header.Get(header); got != want {
				t.Errorf("%s: %s = %q", name, header, got)
			}
		}
	}
	for _, x := range [][2]string{{"GET", "/"}, {"GET", "/ui/"}, {"GET", "/ui/?code=401"}, {"GET", "/ui/sign-in"}, {"GET", "/ui/sign-in/back"}, {"POST", "/ui/sign-out"},
		{"GET", "/ui/now"}, {"GET", "/ui/incidents"}, {"GET", "/ui/incidents/i-1"}, {"GET", "/ui/incidents/none"}} {
		check(x[0]+" "+x[1], b.do(x[0], x[1]), "no-store")
	}
	files := map[string]string{"ui.css": "text/css; charset=utf-8", "ui.js": "text/javascript; charset=utf-8"}
	for _, m := range regexp.MustCompile(`url\("([^"]+)"\)`).FindAllStringSubmatch(s.browser().do("GET", "/ui/assets/ui.css").body, -1) {
		files[m[1]] = "font/woff2"
	}
	if len(files) != 8 {
		t.Errorf("the stylesheet names %d files, want the 6 fonts", len(files)-2)
	}
	for name, kind := range files {
		file := "/ui/assets/" + name
		out := s.browser().do("GET", file)
		check(file, out, "no-cache")
		if got := out.header.Get("Content-Type"); got != kind || kind == "font/woff2" && !strings.HasPrefix(out.body, "wOF2") {
			t.Errorf("%s: Content-Type = %q, want %q, and a font begins with wOF2", file, got, kind)
		}
		tag := out.header.Get("ETag")
		if out.code != 200 || tag == "" || s.browser().do("GET", file, "If-None-Match", tag).code != 304 {
			t.Errorf("%s = %d, ETag %q", file, out.code, tag)
		}
	}
	for _, name := range []string{"plugin.go", "none.woff2", "LICENSE-plex"} {
		if out := s.browser().do("GET", "/ui/assets/"+name); out.code != 404 {
			t.Errorf("%s = %d", name, out.code)
		}
	}
}

// The licence of the fonts asks that each copy goes with their copyright and its text. The binary embeds the
// fonts alone, and NOTICE is what every artifact that links the row carries.
func TestTheNoticeHoldsTheLicencesOfTheFonts(t *testing.T) {
	notice, err := os.ReadFile("../../NOTICE")
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile("assets/fonts/LICENSE-plex")
	if err != nil || !strings.Contains(string(notice), strings.TrimRight(string(text), "\n")) {
		t.Errorf("NOTICE does not hold the licence of the fonts word for word: %v", err)
	}
}

func TestPages(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	s.bind("alice", tenants.Approver)
	door := s.browser().do("GET", "/ui/")
	b := signedIn(s, "alice")
	s.golden(map[string]got{"door": door, "now": b.do("GET", "/ui/now"), "incidents": b.do("GET", "/ui/incidents"), "incident": b.do("GET", "/ui/incidents/i-1"), "not-found": b.do("GET", "/ui/incidents/none")})
}

// tagged is the value of a cookie for text, by the client secret of the site.
func tagged(t *testing.T, text string) string {
	key, err := hkdf.Key(sha256.New, []byte("synthetic"), nil, "aiops web session v1", 32)
	if err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(text))
	return text + "." + hex.EncodeToString(m.Sum(nil))
}

// The suite of identities runs on the verifier of the sessions.
func TestConformance(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities is the mount that step 5 of plugin check looks up by its name.
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := around(t, false)
	issuer := s.idp.server.URL
	// request seeds the session of who and returns a request with its cookie.
	request := func(tenant, who, random string, ttl time.Duration) *http.Request {
		sum := sha256.Sum256([]byte(random))
		raw, _ := json.Marshal(map[string]any{"i": issuer, "s": who, "v": true})
		if ttl > 0 {
			if err := s.kv.Set(tenantsfake.As(t.Context(), tenant), "session."+hex.EncodeToString(sum[:]), raw, ttl); err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest("GET", "/ui/now", nil)
		r.AddCookie(&http.Cookie{Name: session, Value: tagged(t, tenant+"."+random)})
		return r
	}
	of := func(tenant, who string) conformance.Valid {
		return conformance.Valid{Request: request(tenant, who, strings.Repeat(who[:1], 26), 24*time.Hour), Claim: identities.Claim{Tenant: tenant, Issuer: issuer, Subject: who, Verified: true}}
	}
	valid := map[string]conformance.Valid{"a session": of("acme", "alice"), "one of another tenant": of("globex", "bob")}
	expired := request("acme", "carol", strings.Repeat("c", 26), time.Second)
	s.clock.Advance(time.Minute)
	refused := []*http.Request{request("acme", "dan", strings.Repeat("d", 26), 0), request("platform", "eve", strings.Repeat("e", 26), 0)}
	// A session of one tenant is none of another.
	stolen := httptest.NewRequest("GET", "/ui/now", nil)
	stolen.AddCookie(&http.Cookie{Name: session, Value: tagged(t, "globex."+strings.Repeat("a", 26))})
	refused = append(refused, stolen)
	// That of alice, whose session is there, with the tag of nobody.
	forged := httptest.NewRequest("GET", "/ui/now", nil)
	forged.AddCookie(&http.Cookie{Name: session, Value: "acme." + strings.Repeat("a", 26) + "." + strings.Repeat("0", 64)})
	return conformance.Contribution(s.row, conformance.Credentials{
		Valid: valid, Expired: conformance.Bad{Request: expired}, Forged: conformance.Bad{Request: forged},
		Refused: map[string]*http.Request{"a session that never was": refused[0], "the tenant of the site": refused[1], "the session of another tenant": refused[2]},
	}), s.root
}
