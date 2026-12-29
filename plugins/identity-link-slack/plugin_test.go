// SPDX-License-Identifier: Apache-2.0

package identitylinkslack_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	identitylinkslack "github.com/mutex-solutions/aiops-platform/plugins/identity-link-slack"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	chatconformance "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	chatfake "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const row = "identity-link-slack"

// people is a surface that keeps links in memory: the workspace w of the team T1.
type people struct {
	chatsurfaces.Surface
	mu    sync.Mutex
	links map[string]chatsurfaces.Link
	mails map[string]string
	fail  error
	race  func(person string)
}

func (*people) Serve(ctx context.Context, _ chatsurfaces.EnvelopeSink) error {
	<-ctx.Done()
	return ctx.Err()
}

func (p *people) Link(_ context.Context, _, person string) (*chatsurfaces.Link, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return nil, p.fail
	}
	if l, ok := p.links[person]; ok {
		return &l, nil
	}
	return nil, chatsurfaces.ErrNotLinked
}

func (p *people) SetLink(_ context.Context, _, person string, l chatsurfaces.Link) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.race != nil {
		p.race(person)
		p.race = nil
	}
	if held, ok := p.links[person]; ok && held.Verified && !l.Verified {
		return chatsurfaces.ErrLinked
	}
	for other, held := range p.links {
		if other != person && held.Issuer == l.Issuer && held.Subject == l.Subject {
			return chatsurfaces.ErrLinked
		}
	}
	p.links[person] = l
	return nil
}

func (p *people) Mail(_ context.Context, _, person string) (string, error) {
	return p.mails[person], nil
}

func (*people) Holds(_ context.Context, installation, team string) (bool, error) {
	return installation == "w" && team == "T1", nil
}

func (p *people) link(person string) chatsurfaces.Link {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.links[person]
}

// senders is the registry of chat, whose sender a test says: in the context of a call, or with a header
// that nothing else reads, for the suite of identities.
type senders struct{ chatsurfaces.Registry }

type senderKey struct{}

func (senders) Sender(ctx context.Context) (chatsurfaces.Sender, bool) {
	s, ok := ctx.Value(senderKey{}).(chatsurfaces.Sender)
	return s, ok
}

func from(ctx context.Context, tenant, person string, external bool) context.Context {
	return context.WithValue(tenantsfake.As(ctx, tenant), senderKey{}, chatsurfaces.Sender{Surface: "slack", At: chatsurfaces.Place{Installation: "w"}, Person: chatsurfaces.Person{ID: person, External: external}})
}

type site struct {
	*testing.T
	root     *kernel.Root
	row      *kernel.Fiber
	people   *people
	dir      *tenantsfake.Fake
	http     *httpfake.Fake
	ids      *identitiesfake.Fake
	chat     *chatfake.Fake
	clock    *clockfake.Clock
	idp      *issuer
	slack    *issuer
	registry identities.Registry
	log      *strings.Builder
}

func around(t *testing.T, cfg map[string]any, ids bool) *site {
	t.Helper()
	s := &site{T: t, people: &people{links: map[string]chatsurfaces.Link{}, mails: map[string]string{}}, log: &strings.Builder{}}
	s.root = kerneltest.New(t, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(&locked{w: s.log}, nil) }))
	var dir, routes, clk, inner kernel.Plugin
	s.dir, dir = tenantsfake.New()
	s.http, routes = httpfake.New()
	s.clock, clk = clockfake.NewAt(time.Now())
	s.chat, inner = chatfake.New()
	_, dial := dialerfake.New()
	kerneltest.Mount(s.root, dir, routes, clk, dial)
	// The fake of chat is behind one that lets the test say who sent what.
	below := s.root.Context().Isolate(chatsurfaces.Key)
	if err := below.Plugin(inner, nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reg chatsurfaces.Registry
	if err := below.Plugin(kernel.Define(kernel.Plugin{ID: "aiops-test/people", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			reg = chatsurfaces.Key.Of(c)
			return reg.Register(c, "slack", chatsurfaces.Options{Links: s.people, LinksTo: row}, s.people)
		}}), nil).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "aiops-test/senders", Provides: []kernel.AnyKey{chatsurfaces.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return chatsurfaces.Key.Provide(c, chatsurfaces.Registry(senders{reg}))
		}}))
	if ids {
		var p kernel.Plugin
		s.ids, p = identitiesfake.New()
		kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/tokens", Inject: []kernel.Dep{kernel.Need(identities.Key)},
			Apply: func(c *kernel.Context, _ any) error {
				s.registry = identities.Key.Of(c)
				return s.registry.Register(c, "tokens", bearer{s})
			}}))
	}
	s.row = s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(identitylinkslack.Plugin, cfg)
	if ids {
		if err := s.row.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

type locked struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *locked) Write(b []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.w.Write(b) }

// bearer is the verifier of the tokens of the identity provider of the site.
type bearer struct{ s *site }

func (bearer) Mine(_ context.Context, r *http.Request) bool {
	return r.Header.Get("Authorization") != ""
}

func (b bearer) Verify(_ context.Context, r *http.Request) (identities.Claim, error) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims := b.s.idp.reads(token)
	if claims == nil {
		return identities.Claim{}, errors.New("not signed by the issuer")
	}
	tenant, _ := claims["tenant"].(string)
	return identities.Claim{Tenant: tenant, Issuer: "https://login.example.com", Subject: claims["sub"].(string), Verified: claims["sub"] != "robot"}, nil
}

// The suite of identities runs on the verifier. Its credential is the sender of an envelope, a value of the
// context, for which a request stands by a header that the verifier does not read.
func TestConformance(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities is the mount that step 5 of plugin check looks up by its name.
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := around(t, nil, false)
	s.people.links["UALICE"] = chatsurfaces.Link{Issuer: "idp", Subject: "alice", Verified: true}
	s.people.mails["UROBERTSON"] = "bob@example.com"
	s.dir.Bind("globex", "idp#bob@example.com", tenants.Operator)
	stands := func(who string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Aiops-Test-Sender", who)
		return r
	}
	return conformance.Contribution(s.row, conformance.Credentials{
		Valid: map[string]conformance.Valid{
			"a verified link":     {Request: stands("acme UALICE"), Claim: identities.Claim{Tenant: "acme", Issuer: "idp", Subject: "alice", Verified: true}},
			"a link by address":   {Request: stands("globex UROBERTSON"), Claim: identities.Claim{Tenant: "globex", Issuer: "idp", Subject: "bob@example.com"}},
			"the same in another": {Request: stands("globex UALICE"), Claim: identities.Claim{Tenant: "globex", Issuer: "idp", Subject: "alice", Verified: true}},
		},
		Expired: conformance.Bad{Absent: "a link has no end"}, Forged: conformance.Bad{Absent: "nobody but chat says who sent an envelope"},
		Refused: map[string]*http.Request{"a person with no account": stands("acme UNOBODY"), "a person of another organisation": stands("acme UALICE external")},
		In: func(ctx context.Context, r *http.Request) context.Context {
			who := strings.Fields(r.Header.Get("Aiops-Test-Sender"))
			return from(ctx, who[0], who[1], len(who) > 2)
		},
	}), s.root
}

// The command link keeps the obligations of a command.
func TestCommandConformance(t *testing.T) { chatconformance.Run(t, MountChatsurfaces) }

// MountChatsurfaces is that of the command, which step 5 of plugin check looks up as well.
func MountChatsurfaces(t *testing.T) (chatconformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	_, dir := tenantsfake.New()
	_, routes := httpfake.New()
	_, clk := clockfake.New()
	_, dial := dialerfake.New()
	_, ids := identitiesfake.New()
	kerneltest.Mount(root, dir, routes, clk, dial, ids)
	return chatconformance.Contribution(root.Plugin(identitylinkslack.Plugin, nil)), root
}

// The first contact: one account of the tenant that goes by the address, and nothing else.
func TestTheLinkByAddress(t *testing.T) {
	s := around(t, nil, true)
	ask := func(tenant, person string) (identities.Caller, error) {
		r := httptest.NewRequest("GET", "/", nil)
		return s.registry.Verify(from(t.Context(), tenant, person, false), r)
	}
	s.people.mails = map[string]string{"UALICE": "Alice@Example.com", "UTWO": "two@example.com", "UEVE": "eve@example.com", "UEMPTY": "", "UTWIN": "alice@example.com"}
	for _, r := range []tenants.Role{tenants.Operator, tenants.Approver} {
		s.dir.Bind("acme", "idp#alice@example.com", r)
	}
	s.dir.Bind("acme", "idp#two@example.com", tenants.Viewer)
	s.dir.Bind("acme", "other#two@example.com", tenants.Viewer)
	s.dir.Bind("globex", "idp#eve@example.com", tenants.Operator)
	by, err := ask("acme", "UALICE")
	if err != nil || by.Subject() != "idp#alice@example.com" || by.Verified() || by.Tenant() != "acme" {
		t.Errorf("alice is %+v, %v", by, err)
	}
	if l := s.people.link("UALICE"); l != (chatsurfaces.Link{Issuer: "idp", Subject: "alice@example.com"}) {
		t.Errorf("the link is %+v", l)
	}
	for _, who := range []string{"UTWO", "UEVE", "UEMPTY", "UTWIN", "UNOBODY"} {
		if by, err := ask("acme", who); !errors.Is(err, identities.ErrRejected) || s.people.link(who) != (chatsurfaces.Link{}) {
			t.Errorf("%s is %+v, %v; want nobody", who, by, err)
		}
	}
	s.people.fail = errors.New("the database is away")
	if _, err := ask("acme", "UALICE"); !errors.Is(err, identities.ErrUnavailable) {
		t.Errorf("while nobody can say: %v, want ErrUnavailable", err)
	}
}

// A first contact that races a sign-in goes on with the verified link that the sign-in wrote.
func TestAFirstContactThatRacesASignIn(t *testing.T) {
	s := around(t, nil, true)
	s.people.mails = map[string]string{"UALICE": "alice@example.com"}
	s.dir.Bind("acme", "idp#alice@example.com", tenants.Operator)
	want := chatsurfaces.Link{Issuer: "idp", Subject: "alice@example.com", Verified: true}
	s.people.race = func(person string) { s.people.links[person] = want }
	by, err := s.registry.Verify(from(t.Context(), "acme", "UALICE", false), httptest.NewRequest("GET", "/", nil))
	if err != nil || !by.Verified() || by.Subject() != "idp#alice@example.com" || s.people.link("UALICE") != want {
		t.Errorf("alice is %+v, %v, with the link %+v; want the verified link, and no error", by, err, s.people.link("UALICE"))
	}
}

// issuer is an OpenID Connect issuer. Who signs in there is who.
type issuer struct {
	t      *testing.T
	server *httptest.Server
	key    *rsa.PrivateKey
	client string
	secret string
	who    map[string]any // the claims of who is signed in
	mu     sync.Mutex
	codes  map[string]url.Values
	// lies changes the claims of the token.
	lies func(map[string]any)
}

func newIssuer(t *testing.T, client, secret string) *issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	i := &issuer{t: t, key: key, client: client, secret: secret, codes: map[string]url.Values{}}
	mux := http.NewServeMux()
	say := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		at := i.server.URL
		say(w, map[string]any{"issuer": at, "authorization_endpoint": at + "/authorize", "token_endpoint": at + "/token", "jwks_uri": at + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		say(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		i.mu.Lock()
		asked, ok := i.codes[r.Form.Get("code")]
		delete(i.codes, r.Form.Get("code"))
		i.mu.Unlock()
		id, secret, basic := r.BasicAuth()
		if !basic {
			id, secret = r.Form.Get("client_id"), r.Form.Get("client_secret")
		}
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if c := asked.Get("code_challenge"); !ok || id != i.client || secret != i.secret || r.Form.Get("redirect_uri") != asked.Get("redirect_uri") || c != "" && c != base64.RawURLEncoding.EncodeToString(sum[:]) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			say(w, map[string]string{"error": "invalid_grant", "error_description": "the code was " + r.Form.Get("code")})
			return
		}
		claims := map[string]any{"iss": i.server.URL, "aud": i.client, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
		if n := asked.Get("nonce"); n != "" {
			claims["nonce"] = n
		}
		for k, v := range i.who {
			claims[k] = v
		}
		if i.lies != nil {
			i.lies(claims)
		}
		say(w, map[string]any{"access_token": "of-no-use", "token_type": "Bearer", "id_token": i.signs(claims)})
	})
	i.server = httptest.NewServer(mux)
	t.Cleanup(i.server.Close)
	return i
}

func (i *issuer) signs(claims map[string]any) string {
	i.t.Helper()
	sg, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: i.key, KeyID: "k1"}}, nil)
	if err != nil {
		i.t.Fatal(err)
	}
	raw, _ := json.Marshal(claims)
	jws, err := sg.Sign(raw)
	if err != nil {
		i.t.Fatal(err)
	}
	out, _ := jws.CompactSerialize()
	return out
}

func (i *issuer) reads(token string) (claims map[string]any) {
	jws, err := jose.ParseSigned(token, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		return nil
	}
	raw, err := jws.Verify(i.key.Public())
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		return nil
	}
	return claims
}

// signsIn does what the page of the issuer does once the person has signed in: it sends the browser back.
func (i *issuer) signsIn(address string) string {
	i.t.Helper()
	u, err := url.Parse(address)
	if err != nil || !strings.HasPrefix(address, i.server.URL+"/authorize?") {
		i.t.Fatalf("the browser is sent to %q, not to the issuer", address)
	}
	q := u.Query()
	if q.Get("client_id") != i.client || q.Get("response_type") != "code" || !strings.Contains(q.Get("scope"), "openid") {
		i.t.Fatalf("the issuer is asked with %v", q)
	}
	code := rand.Text()
	i.mu.Lock()
	i.codes[code] = q
	i.mu.Unlock()
	return q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
}

// browser keeps the cookies of one person.
type browser struct {
	s      *site
	cookie *http.Cookie
}

func (b *browser) goes(address string) (code int, next, page string) {
	b.s.Helper()
	path, ok := strings.CutPrefix(address, "https://aiops.example.com")
	if !ok {
		b.s.Fatalf("the browser goes to %q", address)
	}
	r := httptest.NewRequest("GET", path, nil)
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	res := b.s.http.Do(httpdef.Public, r)
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	for _, c := range res.Cookies() {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(c.Name, "__Host-") {
			b.s.Errorf("the cookie %+v can be read or sent by others", c)
		}
		if b.cookie = c; c.MaxAge < 0 {
			b.cookie = nil
		}
	}
	if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		b.s.Errorf("the page has the headers %v", res.Header)
	}
	return res.StatusCode, res.Header.Get("Location"), string(body)
}

func signSite(t *testing.T) *site {
	t.Helper()
	idp, slack := newIssuer(t, "aiops", ""), newIssuer(t, "1.2", "app-secret")
	s := around(t, map[string]any{"publicURL": "https://aiops.example.com", "clientID": "1.2", "clientSecret": "app-secret", "url": slack.server.URL, "signIn": map[string]any{"issuer": idp.server.URL, "clientID": "aiops"}}, true)
	s.idp, s.slack = idp, slack
	idp.who = map[string]any{"sub": "alice", "tenant": "acme"}
	slack.who = map[string]any{"sub": "UALICE", "https://slack.com/team_id": "T1"}
	return s
}

// address is what the button of /aiops link opens for a person.
func (s *site) address(person string) string {
	s.Helper()
	x, _ := s.chat.Command("link")
	r, err := x.Run(tenantsfake.As(s.Context(), "acme"), &chatsurfaces.Invocation{Kind: chatsurfaces.Typed, Verb: "link", At: chatsurfaces.Place{Installation: "w", Channel: "c"}, Person: chatsurfaces.Person{ID: person}})
	if err != nil || len(r.Message.Actions) != 1 || len(r.Message.Only) != 1 || r.Message.Only[0] != person {
		s.Fatalf("link = %+v, %v", r, err)
	}
	r.Message.Key, r.Message.At = "k", chatsurfaces.Place{Installation: "w", Channel: "c"}
	if err := r.Message.Check(); err != nil {
		s.Error(err)
	}
	// The address is random text, so a name of four letters stood in it by chance once.
	if strings.Contains(r.Message.Actions[0].URL, person) {
		s.Error("the address names the person")
	}
	return r.Message.Actions[0].URL
}

// signs goes the whole way in one browser and returns the last page.
func (s *site) signs(b *browser, address string) (code int, page string) {
	s.Helper()
	code, next, page := b.goes(address)
	for _, i := range []*issuer{s.idp, s.slack} {
		if code != http.StatusFound {
			return code, page
		}
		code, next, page = b.goes(i.signsIn(next))
	}
	return code, page
}

func TestSignIn(t *testing.T) {
	s := signSite(t)
	b := &browser{s: s}
	if code, page := s.signs(b, s.address("UALICE")); code != http.StatusOK || !strings.Contains(page, "is linked") || b.cookie != nil {
		t.Fatalf("the sign-in ends with %d: %s", code, page)
	}
	if l := s.people.link("UALICE"); l != (chatsurfaces.Link{Issuer: "https://login.example.com", Subject: "alice", Verified: true}) {
		t.Errorf("the link is %+v", l)
	}
	by, err := s.registry.Verify(from(t.Context(), "acme", "UALICE", false), httptest.NewRequest("GET", "/", nil))
	if err != nil || !by.Verified() || by.Subject() != "https://login.example.com#alice" {
		t.Errorf("alice is %+v, %v", by, err)
	}
	// The same account for another user of Slack.
	s.slack.who["sub"] = "UROBERTSON"
	if code, page := s.signs(&browser{s: s}, s.address("UROBERTSON")); code != http.StatusConflict || s.people.link("UROBERTSON") != (chatsurfaces.Link{}) {
		t.Errorf("a second user with the account of alice: %d %s", code, page)
	}
}

// Every way to a link that is not that of the person who asked.
func TestASignInThatIsRefused(t *testing.T) {
	for what, c := range map[string]struct {
		change func(*site)
		code   int
	}{
		"another user of Slack":            {func(s *site) { s.slack.who["sub"] = "UMALLORY" }, http.StatusForbidden},
		"another workspace":                {func(s *site) { s.slack.who["https://slack.com/team_id"] = "T2" }, http.StatusForbidden},
		"no workspace":                     {func(s *site) { delete(s.slack.who, "https://slack.com/team_id") }, http.StatusForbidden},
		"an account of another tenant":     {func(s *site) { s.idp.who["tenant"] = "globex" }, http.StatusForbidden},
		"an account that is not verified":  {func(s *site) { s.idp.who["sub"] = "robot" }, http.StatusForbidden},
		"a token of Slack for another app": {func(s *site) { s.slack.lies = func(c map[string]any) { c["aud"] = "9.9" } }, http.StatusBadGateway},
		"a token of Slack of before":       {func(s *site) { s.slack.lies = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() } }, http.StatusBadGateway},
		"a token of another sign-in":       {func(s *site) { s.slack.lies = func(c map[string]any) { c["nonce"] = "x" } }, http.StatusBadGateway},
		"a tenant that is suspended":       {func(s *site) { s.dir.Put(tenants.Record{ID: "acme", Status: "suspended"}, tenants.Limits{}) }, http.StatusBadGateway},
	} {
		t.Run(what, func(t *testing.T) {
			s := signSite(t)
			c.change(s)
			b := &browser{s: s}
			code, page := s.signs(b, s.address("UALICE"))
			if code != c.code || len(s.people.links) != 0 || b.cookie != nil {
				t.Errorf("the sign-in ends with %d and the links %v: %s", code, s.people.links, page)
			}
		})
	}
}

// Who has only a part of a sign-in goes nowhere with it.
func TestAStolenSignIn(t *testing.T) {
	s := signSite(t)
	address := s.address("UALICE")
	victim, thief := &browser{s: s}, &browser{s: s}
	_, next, _ := victim.goes(address)
	back := s.idp.signsIn(next)
	if code, _, page := thief.goes(back); code != http.StatusBadRequest || !strings.Contains(page, "this browser") {
		t.Errorf("the code of the site in another browser: %d %s", code, page)
	}
	_, next, _ = victim.goes(s.idp.signsIn(next)) // the first code is still good for the victim's browser
	if code, _, _ := thief.goes(s.slack.signsIn(next)); code != http.StatusBadRequest {
		t.Errorf("the code of Slack in another browser: %d", code)
	}
	own := &browser{s: s} // a sign-in of the thief's own, with the last step first
	own.goes(address)
	if code, _, page := own.goes("https://aiops.example.com/slack/link/slack?code=x&state=y"); code != http.StatusBadRequest {
		t.Errorf("the last step first: %d %s", code, page)
	}
	for _, bad := range []string{"https://aiops.example.com/slack/link", "https://aiops.example.com/slack/link?t=x", strings.Replace(address, "?t=", "?t=A", 1), "https://aiops.example.com/slack/link?t=" + url.QueryEscape(victim.cookie.Value)} {
		if code, next, _ := (&browser{s: s}).goes(bad); code != http.StatusBadRequest || next != "" {
			t.Errorf("%.60q opens a sign-in: %d", bad, code)
		}
	}
	s.clock.Advance(16 * time.Minute)
	if code, _, _ := (&browser{s: s}).goes(address); code != http.StatusBadRequest {
		t.Errorf("an address of long ago: %d", code)
	}
	if code, _, _ := victim.goes(s.slack.signsIn(next)); code != http.StatusBadRequest {
		t.Errorf("a sign-in that took too long: %d", code)
	}
	if len(s.people.links) != 0 {
		t.Errorf("the links are %v", s.people.links)
	}
}

// The issuer refuses, or is away: the person hears it, and no code or secret is in the log.
func TestAnIssuerThatFails(t *testing.T) {
	s := signSite(t)
	s.idp.secret = "changed"
	b := &browser{s: s}
	_, next, _ := b.goes(s.address("UALICE"))
	back := s.idp.signsIn(next)
	if code, _, page := b.goes(back); code != http.StatusBadGateway || !strings.Contains(page, "try again") {
		t.Errorf("a refused code: %d %s", code, page)
	}
	u, _ := url.Parse(back)
	if log := s.log.String(); !strings.Contains(log, "invalid_grant") || strings.Contains(log, u.Query().Get("code")) || strings.Contains(log, "app-secret") {
		t.Errorf("the log is %s", log)
	}
	// With no address of the site there is no sign-in, and the command says so.
	none := around(t, nil, true)
	x, _ := none.chat.Command("link")
	r, err := x.Run(tenantsfake.As(t.Context(), "acme"), &chatsurfaces.Invocation{Person: chatsurfaces.Person{ID: "UALICE"}, By: identitiesfake.Caller("acme", "alice", false)})
	if err != nil || len(r.Message.Actions) != 0 || !strings.Contains(r.Message.Text, "no sign-in") || len(none.http.Inventory()) != 0 {
		t.Errorf("a site with no sign-in: %+v, %v, %v", r, err, none.http.Inventory())
	}
}

func TestConfig(t *testing.T) {
	good := func() map[string]any {
		return map[string]any{"publicURL": "https://aiops.example.com", "clientID": "1.2", "clientSecret": "very-secret", "signIn": map[string]any{"issuer": "https://login.example.com", "clientID": "aiops", "token": "access_token"}}
	}
	if _, err := identitylinkslack.Plugin.Decode(good()); err != nil {
		t.Error(err)
	}
	for what, change := range map[string]func(map[string]any){
		"http":                func(c map[string]any) { c["publicURL"] = "http://aiops.example.com" },
		"a path":              func(c map[string]any) { c["publicURL"] = "https://aiops.example.com/x" },
		"no secret":           func(c map[string]any) { c["clientSecret"] = "" },
		"no issuer":           func(c map[string]any) { delete(c["signIn"].(map[string]any), "issuer") },
		"no client":           func(c map[string]any) { delete(c["signIn"].(map[string]any), "clientID") },
		"a token of no kind":  func(c map[string]any) { c["signIn"].(map[string]any)["token"] = "refresh_token" },
		"clients and no site": func(c map[string]any) { delete(c, "publicURL") },
	} {
		c := good()
		change(c)
		if _, err := identitylinkslack.Plugin.Decode(c); err == nil || strings.Contains(err.Error(), "very-secret") {
			t.Errorf("a config with %s: %v", what, err)
		}
	}
}
