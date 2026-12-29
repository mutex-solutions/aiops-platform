// SPDX-License-Identifier: Apache-2.0

package identityoidc_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	identityoidc "github.com/mutex-solutions/aiops-platform/plugins/identity-oidc"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// issuer is an OpenID Connect issuer on this host.
type issuer struct {
	t   *testing.T
	url string

	mu    sync.Mutex
	keys  []jose.JSONWebKey
	down  bool
	reads int           // of the keys
	stuck chan struct{} // once set it answers nothing before this is closed
}

func newIssuer(t *testing.T, keys ...signer) *issuer {
	i := &issuer{t: t}
	i.has(keys...)
	mux := http.NewServeMux()
	say := func(w http.ResponseWriter, v any) {
		i.mu.Lock()
		stuck := i.stuck
		i.mu.Unlock()
		if stuck != nil {
			<-stuck
		}
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.down {
			http.Error(w, "the issuer is down", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /realm/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		say(w, map[string]any{"issuer": i.url, "jwks_uri": i.url + "/keys", "id_token_signing_alg_values_supported": []string{"HS256", "RS256", "none"}})
	})
	mux.HandleFunc("GET /realm/keys", func(w http.ResponseWriter, _ *http.Request) {
		i.mu.Lock()
		i.reads++
		set := jose.JSONWebKeySet{Keys: slices.Clone(i.keys)}
		i.mu.Unlock()
		say(w, set)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	i.url = s.URL + "/realm"
	return i
}

func (i *issuer) has(keys ...signer) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.keys = nil
	for _, k := range keys {
		i.keys = append(i.keys, k.public)
	}
}

func (i *issuer) goes(down bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.down = down
}

func (i *issuer) read() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.reads
}

// signer is a key of an issuer.
type signer struct {
	t      testing.TB
	alg    jose.SignatureAlgorithm
	id     string
	key    crypto.Signer
	public jose.JSONWebKey
}

func newSigner(t testing.TB, id string, alg jose.SignatureAlgorithm) signer {
	t.Helper()
	var key crypto.Signer
	var err error
	switch alg {
	case jose.RS256, jose.PS256:
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	case jose.ES256:
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case jose.EdDSA:
		_, key, err = ed25519.GenerateKey(rand.Reader)
	}
	if err != nil {
		t.Fatal(err)
	}
	return signer{t, alg, id, key, jose.JSONWebKey{Key: key.Public(), KeyID: id, Use: "sig"}}
}

// sign returns the token of claims.
func (s signer) sign(claims map[string]any) string {
	s.t.Helper()
	made, err := jose.NewSigner(jose.SigningKey{Algorithm: s.alg, Key: jose.JSONWebKey{Key: s.key, KeyID: s.id}}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		s.t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		s.t.Fatal(err)
	}
	jws, err := made.Sign(payload)
	if err != nil {
		s.t.Fatal(err)
	}
	token, err := jws.CompactSerialize()
	if err != nil {
		s.t.Fatal(err)
	}
	return token
}

// claims are those of a good token of alice, with what change says; nil takes one away.
func (i *issuer) claims(change map[string]any) map[string]any {
	now := time.Now()
	c := map[string]any{"iss": i.url, "aud": "aiops", "sub": "alice", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	for k, v := range change {
		if c[k] = v; v == nil {
			delete(c, k)
		}
	}
	return c
}

func bearer(tokens ...string) *http.Request {
	r := httptest.NewRequest("GET", "/v1/incidents", nil)
	for _, t := range tokens {
		r.Header.Add("Authorization", "Bearer "+t)
	}
	return r
}

func (i *issuer) config(change map[string]any) map[string]any {
	c := map[string]any{"issuer": i.url, "audience": "aiops", "tenant": "acme"}
	maps.Copy(c, change)
	return c
}

func (i *issuer) alice() identities.Claim {
	return identities.Claim{Tenant: "acme", Issuer: i.url, Subject: "alice", Verified: true}
}

func TestConformance(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities mounts the plugin for its suite (plugin check step 5), beside an issuer on
// this host.
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	rs, es, ed := newSigner(t, "rs", jose.RS256), newSigner(t, "es", jose.ES256), newSigner(t, "ed", jose.EdDSA)
	i := newIssuer(t, rs, es, ed)
	valid := map[string]conformance.Valid{}
	for _, s := range []signer{rs, es, ed} {
		valid["a token of "+string(s.alg)] = conformance.Valid{Request: bearer(s.sign(i.claims(nil))), Claim: i.alice()}
	}
	valid["a token for us among others"] = conformance.Valid{Request: bearer(rs.sign(i.claims(map[string]any{"aud": []string{"other", "aiops"}, "tenant": "globex"}))), Claim: i.alice()}
	grouped := i.alice()
	grouped.Groups = []string{"/platform-admins", "a,b"}
	valid["a token with groups"] = conformance.Valid{Request: bearer(rs.sign(i.claims(map[string]any{"groups": grouped.Groups}))), Claim: grouped}
	refused := map[string]*http.Request{}
	for name, token := range i.bad(rs) {
		refused[name] = bearer(token)
	}
	refused["two tokens"] = bearer(rs.sign(i.claims(nil)), es.sign(i.claims(map[string]any{"sub": "bob"})))
	expired, forged := refused["it has ended"], refused["another key signed it"]
	delete(refused, "it has ended")
	delete(refused, "another key signed it")

	root := kerneltest.New(t)
	_, dp := dialerfake.New()
	kerneltest.Mount(root, dp)
	return conformance.Contribution(root.Plugin(identityoidc.Plugin, i.config(nil)),
		conformance.Credentials{Valid: valid, Expired: conformance.Bad{Request: expired}, Forged: conformance.Bad{Request: forged}, Refused: refused}), root
}

// bad are tokens that name the issuer and are refused, by why.
func (i *issuer) bad(k signer) map[string]string {
	b64 := base64.RawURLEncoding.EncodeToString
	now := time.Now()
	at := func(d time.Duration) int64 { return now.Add(d).Unix() }
	good := i.claims(nil)
	payload, err := json.Marshal(good)
	if err != nil {
		i.t.Fatal(err)
	}
	unsigned := func(head string, sum func(string) []byte) string {
		text := b64([]byte(head)) + "." + b64(payload)
		return text + "." + b64(sum(text))
	}
	der, err := x509.MarshalPKIXPublicKey(k.key.Public())
	if err != nil {
		i.t.Fatal(err)
	}
	keyed := func(secret []byte) func(string) []byte {
		return func(text string) []byte { h := hmac.New(sha256.New, secret); h.Write([]byte(text)); return h.Sum(nil) }
	}
	whole := k.sign(good)
	parts := strings.Split(whole, ".")
	embedded := newSigner(i.t, "none of the issuer's", jose.ES256)
	jwk, err := json.Marshal(embedded.public)
	if err != nil {
		i.t.Fatal(err)
	}
	pss := k
	pss.alg = jose.PS256
	return map[string]string{
		"it has ended":           k.sign(i.claims(map[string]any{"exp": at(-2 * time.Minute)})),
		"it names no end":        k.sign(i.claims(map[string]any{"exp": nil})),
		"it does not hold yet":   k.sign(i.claims(map[string]any{"nbf": at(2 * time.Minute)})),
		"it is for another":      k.sign(i.claims(map[string]any{"aud": "other"})),
		"it is for nobody":       k.sign(i.claims(map[string]any{"aud": nil})),
		"it names no subject":    k.sign(i.claims(map[string]any{"sub": nil})),
		"its subject is empty":   k.sign(i.claims(map[string]any{"sub": ""})),
		"another key signed it":  newSigner(i.t, k.id, k.alg).sign(good),
		"an unknown key":         newSigner(i.t, "unknown", k.alg).sign(good),
		"a key with no id":       newSigner(i.t, "", k.alg).sign(good),
		"alg none":               unsigned(`{"alg":"none","typ":"JWT"}`, func(string) []byte { return nil }),
		"alg none in capitals":   unsigned(`{"alg":"NONE"}`, func(string) []byte { return nil }),
		"no algorithm":           unsigned(`{"typ":"JWT"}`, func(string) []byte { return nil }),
		"HMAC with the PEM key":  unsigned(`{"alg":"HS256","kid":"`+k.id+`"}`, keyed(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))),
		"HMAC with the DER key":  unsigned(`{"alg":"HS256","kid":"`+k.id+`"}`, keyed(der)),
		"HMAC with no secret":    unsigned(`{"alg":"HS256"}`, keyed(nil)),
		"a key of its own":       unsigned(`{"alg":"ES256","jwk":`+string(jwk)+`}`, func(text string) []byte { return embedded.raw(text) }),
		"an algorithm not taken": pss.sign(good),
		"another payload":        parts[0] + "." + b64([]byte(strings.Replace(string(payload), "alice", "mallory", 1))) + "." + parts[2],
		"no signature":           parts[0] + "." + parts[1] + ".",
	}
}

// raw is the signature of ES256 over text.
func (s signer) raw(text string) []byte {
	sum := sha256.Sum256([]byte(text))
	a, b, err := ecdsa.Sign(rand.Reader, s.key.(*ecdsa.PrivateKey), sum[:])
	if err != nil {
		s.t.Fatal(err)
	}
	return append(a.FillBytes(make([]byte, 32)), b.FillBytes(make([]byte, 32))...)
}

// mount mounts the plugin for i beside a dispatcher and returns the registry.
func (i *issuer) mount(change map[string]any) (*kernel.Root, *kernel.Fiber, identities.Registry, *dialerfake.Fake) {
	i.t.Helper()
	root := kerneltest.New(i.t)
	dials, dp := dialerfake.New()
	_, ip := identitiesfake.New()
	var reg identities.Registry
	kerneltest.Mount(root, dp, ip, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = identities.Key.Of(c); return nil }}))
	f := root.Plugin(identityoidc.Plugin, i.config(change))
	if err := f.Await(i.t.Context()); err != nil {
		i.t.Fatal(err)
	}
	return root, f, reg, dials
}

// verify asks the dispatcher who a token is from.
func verify(t *testing.T, reg identities.Registry, what, token, subject string, want error) {
	t.Helper()
	c, err := reg.Verify(t.Context(), bearer(token))
	if !errors.Is(err, want) || c.Subject() != subject || (err == nil) != c.Verified() {
		t.Errorf("%s = %+v, %v; want %q, %v", what, c, err, subject, want)
	}
	if want == identities.ErrRejected && errors.Is(err, identities.ErrUnavailable) {
		t.Errorf("%s = %v; want a refusal for good", what, err)
	}
}

// Each token that is not good is refused for good, which http-server answers with 401, and none
// is a fault of the row: the breaker of its guard stays closed for the good ones.
func TestABadTokenIsRejectedForGood(t *testing.T) {
	k := newSigner(t, "a", jose.RS256)
	i := newIssuer(t, k)
	_, _, reg, _ := i.mount(nil)
	who := i.alice().PlatformSubject()
	verify(t, reg, "a good token", k.sign(i.claims(nil)), who, nil)
	for name, token := range i.bad(k) {
		verify(t, reg, name, token, "", identities.ErrRejected)
	}
	other := newIssuer(t, k)
	verify(t, reg, "a token of another issuer with our key", k.sign(other.claims(nil)), "", identities.ErrRejected)
	verify(t, reg, "a token that names no issuer", k.sign(i.claims(map[string]any{"iss": nil})), "", identities.ErrRejected)
	verify(t, reg, "a good token after them", k.sign(i.claims(nil)), who, nil)
	if n := i.read(); n > 3 {
		t.Errorf("the keys were read %d times; want 3 at most", n)
	}
}

// The clocks may be apart by the skew, at both ends of a token.
func TestTheClocksMayBeApart(t *testing.T) {
	k := newSigner(t, "a", jose.ES256)
	i := newIssuer(t, k)
	at := func(d time.Duration) int64 { return time.Now().Add(d).Unix() }
	for name, c := range map[string]struct {
		skew   string
		claims map[string]any
		want   error
	}{
		"ended within the skew":      {"1m", map[string]any{"exp": at(-30 * time.Second)}, nil},
		"ended before it":            {"1m", map[string]any{"exp": at(-90 * time.Second)}, identities.ErrRejected},
		"ended with no skew":         {"0s", map[string]any{"exp": at(-2 * time.Second)}, identities.ErrRejected},
		"begins within the skew":     {"1m", map[string]any{"nbf": at(30 * time.Second)}, nil},
		"begins after it":            {"1m", map[string]any{"nbf": at(90 * time.Second)}, identities.ErrRejected},
		"begins soon with no skew":   {"0s", map[string]any{"nbf": at(30 * time.Second)}, identities.ErrRejected},
		"a begin that is no number":  {"1m", map[string]any{"nbf": "now"}, identities.ErrRejected},
		"ends in the greatest skew":  {"5m", map[string]any{"exp": at(-4 * time.Minute)}, nil},
		"ended after the lawful one": {"5m", map[string]any{"exp": at(-6 * time.Minute)}, identities.ErrRejected},
	} {
		_, _, reg, _ := i.mount(map[string]any{"clockSkew": c.skew})
		subject := ""
		if c.want == nil {
			subject = i.alice().PlatformSubject()
		}
		verify(t, reg, name, k.sign(i.claims(c.claims)), subject, c.want)
	}
}

// A token of a key that came with a rotation is taken at once, and one of a key that the issuer
// never had is refused for good, since the keys were read for it.
func TestARotatedKeyIsTaken(t *testing.T) {
	a, b := newSigner(t, "a", jose.RS256), newSigner(t, "b", jose.RS256)
	i := newIssuer(t, a)
	_, _, reg, _ := i.mount(nil)
	who := i.alice().PlatformSubject()
	verify(t, reg, "the first key", a.sign(i.claims(nil)), who, nil)
	verify(t, reg, "a key that is not there yet", b.sign(i.claims(nil)), "", identities.ErrRejected)
	i.has(a, b)
	verify(t, reg, "the second key", b.sign(i.claims(nil)), who, nil)
	verify(t, reg, "the first key beside it", a.sign(i.claims(nil)), who, nil)
	if n := i.read(); n != 3 {
		t.Errorf("the keys were read %d times; want 3", n)
	}
}

// The row is ACTIVE while the issuer is away and says that it cannot tell, which http-server
// answers with 503; it needs no restart once the issuer is there. Whose keys were read once is
// known without the issuer.
func TestTheRowWaitsForItsIssuer(t *testing.T) {
	k := newSigner(t, "a", jose.EdDSA)
	i := newIssuer(t, k)
	i.goes(true)
	root, f, reg, dials := i.mount(nil)
	if n := len(dials.Calls()); n != 0 {
		t.Errorf("%d dials before the first token; want none", n)
	}
	who := i.alice().PlatformSubject()
	verify(t, reg, "a token while the issuer is away", k.sign(i.claims(nil)), "", identities.ErrUnavailable)
	i.goes(false)
	verify(t, reg, "a token once it is back", k.sign(i.claims(nil)), who, nil)
	i.goes(true)
	verify(t, reg, "a known key while it is away again", k.sign(i.claims(nil)), who, nil)
	verify(t, reg, "an unknown key while it is away", newSigner(t, "b", jose.EdDSA).sign(i.claims(nil)), "", identities.ErrUnavailable)

	host := strings.TrimSuffix(strings.TrimPrefix(i.url, "http://"), "/realm")
	if calls := dials.Calls(); len(calls) == 0 || slices.ContainsFunc(calls, func(c dialerfake.Call) bool { return c.Host != host }) {
		t.Errorf("dials %+v; want them all to %s", calls, host)
	}
	if err := errors.Join(f.Dispose(t.Context()), f.Await(t.Context()), root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	if left := dials.Inventory(); len(left) != 0 {
		t.Errorf("after the row left: %v", left)
	}
}

// Anybody can make up a token of the issuer with a key that nobody has. While the row holds the
// keys that it read, such tokens take nothing from the others, whatever the issuer does.
func TestForgedTokensShutNobodyOut(t *testing.T) {
	k := newSigner(t, "a", jose.EdDSA)
	i := newIssuer(t, k)
	_, _, reg, _ := i.mount(nil)
	who, forged := i.alice().PlatformSubject(), newSigner(t, "b", jose.EdDSA).sign(i.claims(nil))
	verify(t, reg, "a token", k.sign(i.claims(nil)), who, nil)
	i.goes(true)
	for range 20 {
		verify(t, reg, "an unknown key while the issuer is away", forged, "", identities.ErrUnavailable)
	}
	verify(t, reg, "a known key behind them", k.sign(i.claims(nil)), who, nil)
	i.goes(false)

	// The issuer hangs, and more of them wait at once than the row may judge.
	_, _, reg, _ = i.mount(nil)
	verify(t, reg, "a token", k.sign(i.claims(nil)), who, nil)
	stuck := make(chan struct{})
	i.mu.Lock()
	i.stuck = stuck
	i.mu.Unlock()
	var all sync.WaitGroup
	defer all.Wait()
	defer close(stuck)
	for range 20 {
		all.Go(func() { _, _ = reg.Verify(t.Context(), bearer(forged)) })
	}
	time.Sleep(200 * time.Millisecond) // in which they are at the row
	verify(t, reg, "a known key while the issuer hangs", k.sign(i.claims(nil)), who, nil)
}

// The subject is the claim that the row names, and an e-mail address counts only when the issuer
// verified it.
func TestTheSubjectIsTheClaimOfTheRow(t *testing.T) {
	k := newSigner(t, "a", jose.ES256)
	i := newIssuer(t, k)
	for name, c := range map[string]struct {
		claim   string
		claims  map[string]any
		subject string
	}{
		"another claim":                       {"preferred_username", map[string]any{"preferred_username": "al"}, "al"},
		"another claim that is not there":     {"preferred_username", nil, ""},
		"a claim that is no text":             {"groups", map[string]any{"groups": []string{"admins"}}, ""},
		"an address":                          {"email", map[string]any{"email": "a@example.com", "email_verified": true}, "a@example.com"},
		"an address that nobody verified":     {"email", map[string]any{"email": "a@example.com", "email_verified": false}, ""},
		"an address with no word on it":       {"email", map[string]any{"email": "a@example.com"}, ""},
		"an address that a text says is true": {"email", map[string]any{"email": "a@example.com", "email_verified": "true"}, ""},
	} {
		_, _, reg, _ := i.mount(map[string]any{"subjectClaim": c.claim})
		want, subject := identities.ErrRejected, ""
		if c.subject != "" {
			want, subject = nil, i.url+"#"+c.subject
		}
		verify(t, reg, name, k.sign(i.claims(c.claims)), subject, want)
	}
}

// The groups are the list of texts of the one claim that the row names, in the token that it verified. With
// anything else there the token is as good as before and names none.
func TestTheGroupsAreThoseOfTheToken(t *testing.T) {
	k := newSigner(t, "a", jose.ES256)
	i := newIssuer(t, k)
	who, admins := i.alice().PlatformSubject(), []string{"/platform-admins", "a,b\n\"c\""}
	for name, c := range map[string]struct {
		claim  string
		claims map[string]any
		want   []string
	}{
		"a list":                 {"groups", map[string]any{"groups": admins}, admins},
		"another claim":          {"https://example.com/groups", map[string]any{"https://example.com/groups": admins, "groups": []string{"none of it"}}, admins},
		"an empty list":          {"groups", map[string]any{"groups": []string{}}, nil},
		"no claim":               {"groups", nil, nil},
		"a text":                 {"groups", map[string]any{"groups": "/platform-admins"}, nil},
		"a map":                  {"groups", map[string]any{"groups": map[string]any{"/platform-admins": true}}, nil},
		"a list with a number":   {"groups", map[string]any{"groups": []any{"/platform-admins", 1}}, nil},
		"a claim within a claim": {"realm_access.roles", map[string]any{"realm_access": map[string]any{"roles": admins}}, nil},
	} {
		_, _, reg, _ := i.mount(map[string]any{"groupsClaim": c.claim})
		r := bearer(k.sign(i.claims(c.claims)))
		for _, h := range []string{"Groups", "X-Groups", "X-Forwarded-Groups"} { // which say nothing
			r.Header.Set(h, "/platform-admins")
		}
		got, err := reg.Verify(t.Context(), r)
		if err != nil || got.Subject() != who || !got.Verified() || !slices.Equal(got.Groups(), c.want) {
			t.Errorf("%s: %+v, %v; want %s with the groups %q", name, got, err, who, c.want)
		}
	}
	_, _, reg, _ := i.mount(nil)
	forged := newSigner(t, "a", jose.ES256).sign(i.claims(map[string]any{"groups": admins}))
	verify(t, reg, "a token with groups that another key signed", forged, "", identities.ErrRejected)
}

// noListener is the http of a role that has no public listener.
type noListener struct{}

func (noListener) Handle(*kernel.Context, httpdef.Route) error { return httpdef.ErrListener }

// Whoever asks is told how a person signs in, in six fields and no more, where the row has a client for it.
func TestTheSiteSaysHowToSignIn(t *testing.T) {
	k := newSigner(t, "a", jose.ES256)
	i := newIssuer(t, k)
	settled := func(root *kernel.Root, p kernel.Plugin) {
		t.Helper()
		kerneltest.Mount(root, p)
		if err := root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(login map[string]any) (*http.Response, string) {
		t.Helper()
		root, _, _, _ := i.mount(map[string]any{"login": login, "groupsClaim": "roles"})
		web, p := httpfake.New()
		settled(root, p)
		res := web.Do(httpdef.Public, httptest.NewRequest("GET", "/v1/sign-in", nil))
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, strings.TrimSpace(string(b))
	}
	res, got := ask(map[string]any{"clientID": "aiops"})
	if want := `{"issuer":"` + i.url + `","clientID":"aiops","audience":"aiops","scopes":["openid"],"subjectClaim":"sub","groupsClaim":"roles"}`; res.StatusCode != http.StatusOK || got != want {
		t.Errorf("the site says %d %s, want %s", res.StatusCode, got, want)
	}
	if h := res.Header; h.Get("Content-Type") != "application/json" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("the header is %v", h)
	}
	if _, got := ask(map[string]any{"clientID": "aiopsctl", "scopes": []any{"offline_access", "profile"}}); !strings.Contains(got, `"clientID":"aiopsctl","audience":"aiops","scopes":["offline_access","profile"]`) {
		t.Errorf("with another client the site says %s", got)
	}
	if res, got := ask(map[string]any{"scopes": []any{"openid"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("with no client the site says %d %s, want 404", res.StatusCode, got)
	}

	root, _, reg, _ := i.mount(map[string]any{"login": map[string]any{"clientID": "aiops"}})
	verify(t, reg, "a token with no http", k.sign(i.claims(nil)), i.alice().PlatformSubject(), nil)
	settled(root, kernel.Define(kernel.Plugin{ID: "test/http", Provides: []kernel.AnyKey{httpdef.Key},
		Apply: func(c *kernel.Context, _ any) error { return httpdef.Key.Provide(c, httpdef.Routes(noListener{})) }}))
	verify(t, reg, "a token in a role with no public listener", k.sign(i.claims(nil)), i.alice().PlatformSubject(), nil)
}

func TestConfigIsChecked(t *testing.T) {
	good := map[string]any{"issuer": "https://idp.example.com", "audience": "aiops", "tenant": "acme"}
	login := func(client string, scopes ...any) map[string]any {
		return map[string]any{"login": map[string]any{"clientID": client, "scopes": scopes}}
	}
	for name, c := range map[string]struct {
		change map[string]any
		want   string
	}{
		"good":                     {nil, ""},
		"no issuer":                {map[string]any{"issuer": ""}, "issuer: "},
		"plain HTTP":               {map[string]any{"issuer": "http://idp.example.com"}, "issuer: it is not https"},
		"plain HTTP here":          {map[string]any{"issuer": "http://localhost:8080"}, ""},
		"an issuer with a hash":    {map[string]any{"issuer": "https://idp.example.com/#x"}, "issuer: "},
		"an issuer with a query":   {map[string]any{"issuer": "https://idp.example.com/?x"}, "issuer: "},
		"no audience":              {map[string]any{"audience": ""}, "audience is empty"},
		"no tenant":                {map[string]any{"tenant": ""}, "tenant: "},
		"the platform":             {map[string]any{"tenant": "platform"}, "tenant: "},
		"no claim":                 {map[string]any{"subjectClaim": ""}, "subjectClaim is empty"},
		"no claim of groups":       {map[string]any{"groupsClaim": ""}, "groupsClaim is empty"},
		"a client for people":      {login("aiops", "openid", "offline_access"), ""},
		"one with no scopes":       {login("aiops"), ""},
		"one with no openid":       {login("aiops", "offline_access"), "login.scopes lacks openid"},
		"another client with none": {login("aiopsctl", "aiops"), ""},
		"scopes with no client":    {login("", "aiops"), ""},
		"a skew below 0":           {map[string]any{"clockSkew": "-1s"}, "clockSkew"},
		"a long skew":              {map[string]any{"clockSkew": "1h"}, "clockSkew"},
	} {
		raw := maps.Clone(good)
		maps.Copy(raw, c.change)
		_, err := identityoidc.Plugin.Decode(raw)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
}
