// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"html"
	"io"
	"log/slog"
	"maps"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

const (
	sureOrigin  = "https://admin.example.test"
	sureIDP     = "https://issuer.example.test"
	sureTenant  = "acme"
	sureSubject = "alice"
	sureClient  = "sure-test"
	surePath    = "/ui/admin/sure-test" // test-only write, not a registered product route
	sureCode    = "synthetic-callback-code-marker"
	sureAccess  = "synthetic-access-token-marker"
)

type sureStation struct {
	t      *testing.T
	r      *row
	mux    *nethttp.ServeMux
	store  *kvfake.Fake
	log    bytes.Buffer
	forms  []url.Values
	authz  surePermission
	issuer *sureIssuer
}

type surePermission struct {
	denied tenants.Permission
	checks []tenants.Permission
}

func (a *surePermission) Check(_ context.Context, subject string, p tenants.Permission) error {
	a.checks = append(a.checks, p)
	if subject != sureIDP+"#"+sureSubject || p == a.denied {
		return tenants.ErrDenied
	}
	return nil
}

func (*surePermission) Roles(context.Context, string) ([]tenants.Role, error) { return nil, nil }

// The issuer implements only discovery, token and JWKS requests. The callback still uses the
// real OAuth exchange and ID token verifier, but no request leaves the process.
type sureIssuer struct {
	identities.Registry // only Verify is used
	signer              jose.Signer
	public              jose.JSONWebKey
	id                  string
	claim               identities.Claim
	rejection           string
	posts               int
}

func (i *sureIssuer) Verify(_ context.Context, q *nethttp.Request) (identities.Caller, error) {
	if got := q.Header.Get("Authorization"); i.id == "" || got != "Bearer "+i.id && got != "Bearer "+sureAccess {
		return identities.Caller{}, identities.ErrRejected
	}
	return identitiesfake.CallerOf(i.claim.Tenant, i.claim), nil
}

func (i *sureIssuer) RoundTrip(q *nethttp.Request) (*nethttp.Response, error) {
	if q.URL.Scheme+"://"+q.URL.Host != sureIDP {
		return nil, errors.New("unexpected issuer origin")
	}
	var body any
	code := nethttp.StatusOK
	switch q.Method + " " + q.URL.Path {
	case "GET /.well-known/openid-configuration":
		body = map[string]any{
			"issuer": sureIDP, "authorization_endpoint": sureIDP + "/authorize",
			"token_endpoint": sureIDP + "/token", "jwks_uri": sureIDP + "/keys",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		}
	case "GET /keys":
		body = jose.JSONWebKeySet{Keys: []jose.JSONWebKey{i.public}}
	case "POST /token":
		i.posts++
		if q.ParseForm() != nil || q.Form.Get("code_verifier") == "" || q.Form.Get("code") != sureCode {
			return nil, errors.New("unexpected token request")
		}
		if i.rejection != "" {
			code = nethttp.StatusBadRequest
			body = map[string]string{"error": "invalid_grant", "error_description": i.rejection}
		} else {
			body = map[string]string{"access_token": sureAccess, "token_type": "Bearer", "id_token": i.id}
		}
	default:
		return nil, errors.New("unexpected issuer endpoint")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &nethttp.Response{StatusCode: code, Header: nethttp.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(raw))}, nil
}

func newSureStation(t *testing.T) *sureStation {
	t.Helper()
	clk, _ := clockfake.New()
	store, kvPlugin := kvfake.NewWith(clk.Now)
	_, tenantPlugin := tenantsfake.New()
	root := kerneltest.New(t)
	s := &sureStation{t: t, store: store, mux: nethttp.NewServeMux()}
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("could not create a fixture key")
	}
	const keyID = "sure-test-key"
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: private, KeyID: keyID}}, nil)
	if err != nil {
		t.Fatal("could not create fixture signer")
	}
	s.issuer = &sureIssuer{signer: signer, public: jose.JSONWebKey{Key: private.Public(), KeyID: keyID, Algorithm: "ES256", Use: "sig"}}
	cfg := Config{Administration: true, FreshSignIn: true, Issuer: sureIDP, ClientID: sureClient, ClientSecret: "synthetic-sure-fixture", Token: "id_token", Session: 8 * time.Hour}
	sealed, err := newSeal(cfg.ClientSecret)
	if err != nil {
		t.Fatal("could not initialize fixture seal")
	}
	p, err := parse(os.DirFS("../.."), sureIDP)
	if err != nil {
		t.Fatal(err)
	}
	r := &row{cfg: cfg, origin: sureOrigin, pages: p, clk: clk, seal: sealed, log: slog.New(slog.NewTextHandler(&s.log, nil)), paths: s.mux,
		authz: &s.authz, ids: s.issuer, way: issuer{http: &nethttp.Client{Transport: s.issuer}},
		perms: map[string]tenants.Permission{"POST " + surePath: tenants.ManagePlugins}}
	kerneltest.Mount(root, tenantPlugin, kvPlugin, kernel.Define(kernel.Plugin{
		ID: "aiops-test/web-sure", Inject: []kernel.Dep{kernel.Need(kv.Key), kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			r.kv, r.mint = kv.Key.Of(c), tenants.MintKey.Of(c)
			return nil
		},
	}))
	s.r = r
	s.mux.HandleFunc("POST "+surePath, r.sure("Apply test change", []field{{Name: "note", Label: "Notes"}}, func(_ *asker, w nethttp.ResponseWriter, form url.Values) {
		s.forms = append(s.forms, maps.Clone(form))
		w.WriteHeader(nethttp.StatusNoContent)
	}))
	s.mux.HandleFunc("GET "+againPath+"{name}", r.again)
	s.mux.HandleFunc("GET "+signIn, r.start)
	s.mux.HandleFunc("GET "+backPath, r.back)
	return s
}

func (s *sureStation) session(random string) *nethttp.Cookie {
	s.t.Helper()
	kept, err := json.Marshal(session{Issuer: sureIDP, Subject: sureSubject, Verified: true})
	if err != nil || s.r.kv.Set(tenantsfake.As(s.t.Context(), sureTenant), kvKey(random), kept, s.r.cfg.Session) != nil {
		s.t.Fatal("could not make a fixture session")
	}
	value := sureTenant + "." + random
	return cookie(sessionCookie, value+"."+s.r.seal.tag(value), int(s.r.cfg.Session.Seconds()))
}

func (s *sureStation) request(method, path string, form url.Values, cookies ...*nethttp.Cookie) *nethttp.Request {
	q := httptest.NewRequestWithContext(s.t.Context(), method, sureOrigin+path, strings.NewReader(form.Encode()))
	if method == nethttp.MethodPost {
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		q.Header.Set("Origin", sureOrigin)
		q.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	for _, c := range cookies {
		q.AddCookie(c)
	}
	if claim, err := s.r.claim(q.Context(), q); err == nil {
		ctx := tenantsfake.As(q.Context(), claim.Tenant)
		q = q.WithContext(identities.With(ctx, identitiesfake.CallerOf(claim.Tenant, claim)))
	} else if !errors.Is(err, errNoSession) {
		s.t.Fatal("could not read fixture session")
	}
	return q
}

func (s *sureStation) serve(q *nethttp.Request, want int) *httptest.ResponseRecorder {
	s.t.Helper()
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, q)
	if w.Code != want {
		s.t.Fatalf("response status = %d, want %d", w.Code, want)
	}
	return w
}

func sureCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *nethttp.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == name && c.MaxAge >= 0 && c.Value != "" {
			return c
		}
	}
	return nil
}

type sureTrip struct {
	cookie *nethttp.Cookie
	query  url.Values
	flow   flow
}

func (s *sureStation) trip(w *httptest.ResponseRecorder) sureTrip {
	s.t.Helper()
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil || u.Scheme+"://"+u.Host+u.Path != sureIDP+"/authorize" {
		s.t.Fatal("redirect does not go to the fixture issuer")
	}
	c := sureCookie(s.t, w, flowCookie)
	if c == nil {
		s.t.Fatal("issuer redirect has no flow cookie")
	}
	f, err := s.r.seal.open(c.Value)
	v := u.Query()
	if err != nil || v.Get("state") == "" || v.Get("state") != f.State || v.Get("nonce") == "" || v.Get("nonce") != f.Nonce {
		s.t.Fatal("issuer redirect and flow cookie do not agree")
	}
	if v.Get("code_challenge_method") != "S256" || v.Get("code_challenge") == "" || v.Get("redirect_uri") != sureOrigin+backPath {
		s.t.Fatal("issuer redirect is missing PKCE or has the wrong callback")
	}
	return sureTrip{c, v, f}
}

func (s *sureStation) challenge(c *nethttp.Cookie, form url.Values) sureTrip {
	s.t.Helper()
	p := s.trip(s.serve(s.request(nethttp.MethodPost, surePath, form, c), nethttp.StatusSeeOther))
	if p.flow.Act == nil || p.flow.Act.Name == "" || p.query.Get("prompt") != "login" || p.query.Get("max_age") != "600" {
		s.t.Fatal("admin challenge does not bind the form or request fresh sign-in")
	}
	if len(s.forms) != 0 {
		s.t.Fatal("admin challenge called the write")
	}
	return p
}

func (s *sureStation) token(p sureTrip, by identities.Claim, authTime *time.Time) {
	s.t.Helper()
	now := s.r.clk.Now()
	claims := map[string]any{"iss": sureIDP, "sub": by.Subject, "aud": sureClient, "nonce": p.flow.Nonce, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	if authTime != nil {
		claims["auth_time"] = authTime.Unix()
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		s.t.Fatal("could not encode fixture claims")
	}
	token, err := s.issuer.signer.Sign(raw)
	if err != nil {
		s.t.Fatal("could not sign fixture claims")
	}
	s.issuer.id, err = token.CompactSerialize()
	if err != nil {
		s.t.Fatal("could not serialize fixture token")
	}
	s.issuer.claim = by
}

func sureAlice() identities.Claim {
	return identities.Claim{Tenant: sureTenant, Issuer: sureIDP, Subject: sureSubject, Verified: true}
}

func (s *sureStation) callback(p sureTrip, c *nethttp.Cookie, want int) *httptest.ResponseRecorder {
	s.t.Helper()
	params := url.Values{"state": {p.flow.State}, "code": {sureCode}}
	return s.serve(s.request(nethttp.MethodGet, backPath+"?"+params.Encode(), nil, c, p.cookie), want)
}

func TestSureRequiresRecentProofForThisSession(t *testing.T) {
	for _, name := range []string{"missing", "old", "other session", "future", "fresh"} {
		t.Run(name, func(t *testing.T) {
			s := newSureStation(t)
			c := s.session("first-fixture-session")
			now := s.r.clk.Now()
			cookies := []*nethttp.Cookie{c}
			switch name {
			case "old":
				cookies = append(cookies, s.r.proofCookie(c.Value, now.Add(-11*time.Minute)))
			case "other session":
				other := s.session("second-fixture-session")
				cookies = append(cookies, s.r.proofCookie(other.Value, now))
			case "future":
				cookies = append(cookies, s.r.proofCookie(c.Value, now.Add(2*time.Minute)))
			case "fresh":
				cookies = append(cookies, s.r.proofCookie(c.Value, now))
			}
			q := s.request(nethttp.MethodPost, surePath, url.Values{"note": {"approved fixture note"}}, cookies...)
			if name == "fresh" {
				s.serve(q, nethttp.StatusNoContent)
				if len(s.forms) != 1 || s.forms[0].Get("note") != "approved fixture note" {
					t.Fatal("fresh session did not call the write with the submitted note")
				}
				return
			}
			p := s.trip(s.serve(q, nethttp.StatusSeeOther))
			if p.flow.Act == nil || len(s.forms) > 0 {
				t.Fatal("without fresh proof for this session, expected reauthentication and no write")
			}
		})
	}
}

func TestSureChecksOriginSizeAndRoutePermissionBeforeKeepingAForm(t *testing.T) {
	for _, name := range []string{"origin", "size", "route permission"} {
		t.Run(name, func(t *testing.T) {
			s := newSureStation(t)
			c := s.session("first-fixture-session")
			// Denying a permission other than ManagePlugins catches a hard-coded check.
			s.r.perms["POST "+surePath] = tenants.BindingsWrite
			s.authz.denied = tenants.BindingsWrite
			form := url.Values{"note": {"synthetic-kept-marker"}}
			if name == "size" {
				form.Set("note", strings.Repeat("x", 16<<10)) // field name and '=' put the body over the 16 KiB limit
			}
			q := s.request(nethttp.MethodPost, surePath, form, c)
			want := nethttp.StatusForbidden
			switch name {
			case "origin":
				q.Header.Set("Origin", sureIDP)
			case "size":
				want = nethttp.StatusRequestEntityTooLarge
			}
			w := s.serve(q, want)
			if len(s.forms) != 0 || s.store.Rows(sureTenant) != 1 || sureCookie(t, w, flowCookie) != nil {
				t.Fatal("a rejected request started a sign-in, kept a form or called the write")
			}
			checked := slices.Contains(s.authz.checks, tenants.BindingsWrite)
			if checked != (name == "route permission") {
				t.Fatal("the write did not check the registered permission after validating the form")
			}
		})
	}
}

func TestFreshSignInReturnsToTheEmptySecretsPage(t *testing.T) {
	s := newSureStation(t)
	const at = "/ui/admin/secrets/acme/echo"
	const marker = "synthetic-discarded-value"
	s.r.perms["POST "+at] = tenants.SecretsWrite
	s.mux.HandleFunc("POST "+at, s.r.sureUnkept("Give a secret", maxAdminForm, func(_ *asker, w nethttp.ResponseWriter, _ *nethttp.Request, form url.Values) {
		s.forms = append(s.forms, form)
		w.WriteHeader(nethttp.StatusNoContent)
	}))
	old := s.session("old-secrets-session")
	w := s.serve(s.request(nethttp.MethodPost, at, url.Values{"value": {marker}}, old), nethttp.StatusSeeOther)
	p := s.trip(w)
	if p.flow.Act == nil || p.flow.Act.Name != "" || p.flow.To != at || p.query.Get("prompt") != "login" ||
		len(s.forms) != 0 || s.store.Rows(sureTenant) != 1 || strings.Contains(w.Body.String()+w.Header().Get("Location"), marker) {
		t.Fatal("the challenge kept the secret or did not request a fresh sign-in")
	}
	now := s.r.clk.Now()
	s.token(p, sureAlice(), &now)
	w = s.callback(p, old, nethttp.StatusSeeOther)
	if got := w.Header().Get("Location"); got != at || len(s.forms) != 0 || s.store.Rows(sureTenant) != 1 || sureCookie(t, w, adminCookie) == nil {
		t.Fatal("sign-in did not return to the empty page with proof and no write")
	}
}

func TestSureReturnsOnlyTheKeptFieldsAfterFreshSignIn(t *testing.T) {
	s := newSureStation(t)
	s.r.cfg.Token = "access_token" // the ID token must still supply auth_time
	old := s.session("first-fixture-session")
	const text = `first <note> & "more"`
	const omitted = "synthetic-unretained-field-marker"
	const queryOnly = "synthetic-query-only-marker"
	form := url.Values{"note": {text, "second note"}, "password": {omitted}}
	q := s.request(nethttp.MethodPost, surePath+"?note="+queryOnly, form, old)
	p := s.trip(s.serve(q, nethttp.StatusSeeOther))
	if p.flow.Act == nil || p.flow.Act.Name == "" || len(s.forms) != 0 {
		t.Fatal("expected saved form and no write before sign-in")
	}
	name := p.flow.Act.Name
	as := tenantsfake.As(t.Context(), sureTenant)
	kept, err := s.r.readForm(as, sureTenant, p.flow.Act.Key)
	if err != nil || kept.Name != name || kept.Path != surePath || len(kept.Fields) != 1 || kept.Fields[0].Name != "note" || !slices.Equal(kept.Fields[0].Values, form["note"]) {
		t.Fatal("the store did not retain exactly the allowlisted post values, in order")
	}
	at := s.r.clk.Now().Add(-2 * time.Minute)
	s.token(p, sureAlice(), &at)
	w := s.callback(p, old, nethttp.StatusSeeOther)
	if len(s.forms) != 0 || w.Header().Get("Location") != againPath+name {
		t.Fatal("the callback did not redirect to the retained form without writing")
	}
	rotated, proof := sureCookie(t, w, sessionCookie), sureCookie(t, w, adminCookie)
	if rotated == nil || rotated.Value == old.Value || proof == nil {
		t.Fatal("fresh sign-in did not rotate the session and issue a proof")
	}
	if proof.Name != "__Secure-aiops-admin" || !proof.Secure || !proof.HttpOnly || proof.SameSite != nethttp.SameSiteStrictMode || proof.Path != "/ui/admin/" || proof.Domain != "" || proof.MaxAge != 480 {
		t.Fatal("proof cookie attributes do not match the admin-only ten-minute policy")
	}
	if _, err := s.r.claim(t.Context(), s.request(nethttp.MethodGet, surePath, nil, old)); !errors.Is(err, errNoSession) {
		t.Fatal("the old session still authenticates after rotation")
	}
	if by, err := s.r.claim(t.Context(), s.request(nethttp.MethodGet, surePath, nil, rotated)); err != nil || by.PlatformSubject() != sureAlice().PlatformSubject() || by.Tenant != sureTenant {
		t.Fatal("the new session does not authenticate as the original identity")
	}
	other := s.session("second-fixture-session")
	s.serve(s.request(nethttp.MethodGet, againPath+name, nil, other), nethttp.StatusNotFound)
	s.authz.denied = tenants.ManagePlugins
	s.serve(s.request(nethttp.MethodGet, againPath+name, nil, rotated), nethttp.StatusForbidden)
	s.authz.denied = ""
	// Strict cookies may not accompany a navigation back from the issuer.
	w = s.serve(s.request(nethttp.MethodGet, againPath+name, nil, rotated), nethttp.StatusOK)
	page := w.Body.String()
	if strings.Contains(page, omitted) || strings.Contains(page, "password") || strings.Contains(page, queryOnly) || strings.Contains(page, text) {
		t.Fatal("the resume page contains a non-retained value or unescaped markup")
	}
	decoded := html.UnescapeString(page)
	for _, want := range []string{"Apply test change", "Notes", text, "second note", ">Go on</button>", `action="` + surePath + `"`, `name="_again" value="` + name + `"`, `type="hidden" name="note"`} {
		if !strings.Contains(decoded, want) {
			t.Fatal("the resume page is missing a kept value, its label or the receipt")
		}
	}
	resume := url.Values{resumeField: {name}}
	withoutProof := s.challenge(rotated, resume)
	if withoutProof.flow.Act.Name != name {
		t.Fatal("posting a receipt without proof did not challenge for the same saved form")
	}
	s.serve(s.request(nethttp.MethodPost, surePath, resume, rotated, proof), nethttp.StatusNoContent)
	if len(s.forms) != 1 || len(s.forms[0]) != 1 || !slices.Equal(s.forms[0]["note"], form["note"]) {
		t.Fatal("the resumed write did not receive exactly the retained values once")
	}
	s.serve(s.request(nethttp.MethodPost, surePath, resume, rotated, proof), nethttp.StatusNotFound)
	if len(s.forms) != 1 {
		t.Fatal("a consumed receipt called the write a second time")
	}
}

func TestSureKeepsOnlyTheNewestFormForAnHour(t *testing.T) {
	s := newSureStation(t)
	c := s.session("first-fixture-session")
	first := s.challenge(c, url.Values{"note": {"first note"}})
	second := s.challenge(c, url.Values{"note": {"second note"}})
	if first.flow.Act.Name == second.flow.Act.Name || s.store.Rows(sureTenant) != 2 {
		t.Fatal("the second form did not replace the first")
	}
	missing := s.serve(s.request(nethttp.MethodGet, againPath+first.flow.Act.Name, nil, c), nethttp.StatusNotFound)
	if !strings.Contains(missing.Body.String(), formGone) {
		t.Fatal("a replaced form did not say to fill it in again")
	}
	clk := s.r.clk.(*clockfake.Clock)
	clk.Advance(time.Hour - time.Second)
	s.serve(s.request(nethttp.MethodGet, againPath+second.flow.Act.Name, nil, c), nethttp.StatusOK)
	clk.Advance(time.Second)
	s.serve(s.request(nethttp.MethodGet, againPath+second.flow.Act.Name, nil, c), nethttp.StatusNotFound)
}

func TestSureCanResumeAFormAtTheBodyLimit(t *testing.T) {
	s := newSureStation(t)
	c := s.session("first-fixture-session")
	note := strings.Repeat("x", maxAdminForm-len("note="))
	p := s.challenge(c, url.Values{"note": {note}})
	now := s.r.clk.Now()
	s.token(p, sureAlice(), &now)
	w := s.callback(p, c, nethttp.StatusSeeOther)
	c, proof := sureCookie(t, w, sessionCookie), sureCookie(t, w, adminCookie)
	page := s.serve(s.request(nethttp.MethodGet, w.Header().Get("Location"), nil, c), nethttp.StatusOK).Body.String()
	if !strings.Contains(page, `value="`+note+`" disabled`) {
		t.Fatal("the page would send more than the body limit")
	}
	s.serve(s.request(nethttp.MethodPost, surePath, url.Values{resumeField: {p.flow.Act.Name}}, c, proof), nethttp.StatusNoContent)
	if len(s.forms) != 1 || s.forms[0].Get("note") != note {
		t.Fatal("the receipt did not send the saved value")
	}
}

func TestSureRejectsInvalidFreshIdentityOrAuthenticationTime(t *testing.T) {
	for _, name := range []string{"different subject", "different issuer", "different tenant", "missing auth_time", "stale despite max_age", "future auth_time"} {
		t.Run(name, func(t *testing.T) {
			s := newSureStation(t)
			c := s.session("first-fixture-session")
			p := s.challenge(c, url.Values{"note": {"synthetic-kept-marker"}})
			by, now := sureAlice(), s.r.clk.Now()
			at := &now
			switch name {
			case "different subject":
				by.Subject = "bob"
			case "different issuer":
				by.Issuer = "https://other.example.test"
			case "different tenant":
				by.Tenant = "globex"
			case "missing auth_time":
				at = nil
			case "stale despite max_age":
				now = now.Add(-11 * time.Minute)
			case "future auth_time":
				now = now.Add(2 * time.Minute)
			}
			s.token(p, by, at)
			want := nethttp.StatusForbidden
			if name == "different issuer" {
				want = nethttp.StatusBadGateway // as at each sign-in: the verifiers and the row name two issuers
			}
			w := s.callback(p, c, want)
			if len(s.forms) != 0 || sureCookie(t, w, adminCookie) != nil || sureCookie(t, w, sessionCookie) != nil {
				t.Fatal("refused callback called the write, issued proof or replaced the session")
			}
			if _, err := s.r.claim(t.Context(), s.request(nethttp.MethodGet, surePath, nil, c)); err != nil {
				t.Fatal("a refused fresh sign-in ended the existing session")
			}
			if name == "missing auth_time" && !strings.Contains(w.Body.String(), "freshSignIn") {
				t.Fatal("callback did not explain the freshSignIn setting for an issuer without auth_time")
			}
		})
	}
}

func TestSureKeepsNormalSignInSeparate(t *testing.T) {
	s := newSureStation(t)
	c := s.session("first-fixture-session")
	admin := s.challenge(c, url.Values{"note": {"synthetic-kept-marker"}})
	to := againPath + admin.flow.Act.Name
	normal := s.trip(s.serve(s.request(nethttp.MethodGet, signIn+"?"+url.Values{"to": {to}}.Encode(), nil, c), nethttp.StatusSeeOther))
	if normal.flow.Act != nil || normal.query.Has("prompt") || normal.query.Has("max_age") {
		t.Fatal("normal sign-in asked for admin reauthentication")
	}
	for _, crossed := range []sureTrip{
		{cookie: admin.cookie, flow: normal.flow},
		{cookie: normal.cookie, flow: admin.flow},
	} {
		s.callback(crossed, c, nethttp.StatusBadRequest)
	}
	if s.issuer.posts != 0 {
		t.Fatal("crossing flow cookies and state reached the issuer's token endpoint")
	}
	s.token(normal, sureAlice(), nil)
	w := s.callback(normal, c, nethttp.StatusSeeOther)
	rotated := sureCookie(t, w, sessionCookie)
	if len(s.forms) != 0 || sureCookie(t, w, adminCookie) != nil || rotated == nil || w.Header().Get("Location") != to {
		t.Fatal("normal callback did not issue only a normal session")
	}
	s.serve(s.request(nethttp.MethodGet, to, nil, rotated), nethttp.StatusNotFound)
}

func TestSureWithFreshSignInDisabled(t *testing.T) {
	s := newSureStation(t)
	s.r.cfg.FreshSignIn = false
	c := s.session("first-fixture-session")
	w := s.serve(s.request(nethttp.MethodPost, surePath, url.Values{"note": {"ordinary fixture note"}}, c), nethttp.StatusNoContent)
	if len(s.forms) != 1 || s.forms[0].Get("note") != "ordinary fixture note" || s.store.Rows(sureTenant) != 1 || sureCookie(t, w, adminCookie) != nil || sureCookie(t, w, flowCookie) != nil {
		t.Fatal("freshSignIn false should let the authorized same-origin write proceed without step-up")
	}
}

func TestSureDoesNotLogCredentialsOrFormValues(t *testing.T) {
	s := newSureStation(t)
	c := s.session("first-fixture-session")
	const kept, omitted = "synthetic-kept-log-marker", "synthetic-unretained-log-marker"
	p := s.challenge(c, url.Values{"note": {kept}, "password": {omitted}})
	now := s.r.clk.Now().Add(-time.Hour)
	s.token(p, sureAlice(), &now)
	s.callback(p, c, nethttp.StatusForbidden)
	proof := s.r.proofCookie(c.Value, s.r.clk.Now())
	second := s.challenge(c, url.Values{"note": {kept}, "password": {omitted}})
	// OAuth errors can carry issuer-controlled strings. Exercise the reported failure too.
	s.issuer.rejection = strings.Join([]string{sureCode, sureAccess, s.issuer.id, proof.Value, kept, omitted}, " ")
	s.callback(second, c, nethttp.StatusBadGateway)
	if !strings.Contains(s.log.String(), "a sign-in failed") {
		t.Fatal("expected the issuer failure to be logged without its contents")
	}
	for _, item := range []string{sureCode, sureAccess, s.issuer.id, proof.Value, c.Value, p.cookie.Value, p.flow.State, p.flow.Verifier, p.flow.Nonce, p.flow.Act.Name, second.cookie.Value, second.flow.State, kept, omitted} {
		if item != "" && strings.Contains(s.log.String(), item) {
			t.Fatal("a credential, receipt or form value reached the log")
		}
	}
}
