// SPDX-License-Identifier: Apache-2.0

package identitysiteoperator_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	identitysiteoperator "github.com/mutex-solutions/aiops-platform/plugins/identity-site-operator"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// here is the certificate of the listener that the requests come in on.
var here = []byte("the certificate of the internal listener")

// site is a home with a key pair and a root with the launcher of its process.
type site struct {
	*testing.T
	home string
	key  []byte
	root *kernel.Root
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, home: t.TempDir(), root: kerneltest.New(t)}
	s.pair()
	l, p := launchfake.New()
	l.Flags = map[string]string{"home": s.home}
	kerneltest.Mount(s.root, p)
	return s
}

// pair makes a key pair in the home, as aiopsctl does, in place of the one that it has.
func (s *site) pair() {
	s.Helper()
	key, pub, err := wire.NewSiteKey()
	dir := filepath.Join(s.home, wire.OperatorDir)
	if err := errors.Join(err, os.RemoveAll(dir), os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, wire.SitePubFile), pub, 0o600)); err != nil {
		s.Fatal(err)
	}
	s.key = key
}

func (s *site) token(audience []byte, at time.Time) string {
	s.Helper()
	token, err := wire.SiteToken(s.key, wire.SiteAudience(audience), at)
	if err != nil {
		s.Fatal(err)
	}
	return token
}

// on is a request with the tokens that came in on the listener of the certificate, nil for none.
func on(certificate []byte, tokens ...string) *http.Request {
	r := httptest.NewRequest("POST", "/v1/admin/plugins/enable", nil)
	for _, t := range tokens {
		r.Header.Add("Authorization", "Bearer "+t)
	}
	return r.WithContext(httpdef.WithCertificate(context.Background(), certificate))
}

// issuer is the issuer that a token names.
func issuer(t *testing.T, token string) string {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(b), `"iss":"`)
	iss, _, _ := strings.Cut(after, `"`)
	return iss
}

func TestConformance(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities mounts the plugin for its suite (plugin check step 5).
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t)
	now := time.Now()
	stale := s.token(here, now)
	s.pair()
	good := s.token(here, now)
	parts, b64 := strings.Split(good, "."), base64.RawURLEncoding.EncodeToString
	return conformance.Contribution(s.root.Plugin(identitysiteoperator.Plugin, nil), conformance.Credentials{
		Valid:   map[string]conformance.Valid{"of the site": {Request: on(here, good), Claim: identities.Claim{Tenant: "default", Issuer: issuer(t, good), Subject: "site-operator"}}},
		Expired: conformance.Bad{Request: on(here, s.token(here, now.Add(-2*time.Minute)))},
		Forged:  conformance.Bad{Request: on(here, parts[0]+"."+parts[1]+"."+strings.Split(stale, ".")[2])},
		Refused: map[string]*http.Request{
			"of the key before":             on(here, stale),
			"with alg none":                 on(here, b64([]byte(`{"alg":"none","typ":"aiops-site+jwt"}`))+"."+parts[1]+"."),
			"for another listener":          on([]byte("another certificate"), good),
			"on a listener that has no TLS": on(nil, good),
			"two of them":                   on(here, good, s.token(here, now)),
		},
	}), s.root
}

// registry mounts the fake of the dispatcher and the plugin as the row, and returns the dispatcher.
func (s *site) registry(row string) identities.Registry {
	s.Helper()
	_, p := identitiesfake.New()
	kerneltest.Mount(s.root, p)
	if err := s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: row}).Plugin(identitysiteoperator.Plugin, nil).Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	var reg identities.Registry
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/dispatcher", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = identities.Key.Of(c); return nil }}))
	return reg
}

// The site operator approves nothing: it is a caller that nobody verified for that, so who holds
// the home is not both the one who asks and the one who approves (ADR-067 decisions 9 and 12).
func TestTheSiteOperatorApprovesNothing(t *testing.T) {
	s := newSite(t)
	c, err := s.registry(identities.SiteOperator).Verify(on(here).Context(), on(here, s.token(here, time.Now())))
	if err != nil || c.Tenant() != "default" || c.Verified() || !strings.HasPrefix(c.Subject(), "aiops-site:") || !strings.HasSuffix(c.Subject(), "#site-operator") {
		t.Fatalf("the caller is %+v, %v; want the site operator of default, not verified", c, err)
	}
	if err := approval.CheckVote("default", c, approval.VoteApprove, "api"); !errors.Is(err, approval.ErrCaller) {
		t.Errorf("a vote of the site operator = %v, want ErrCaller", err)
	}
	// authz knows the caller by the row that vouched, so a row of another id makes nobody of it.
	if !identities.IsSiteOperator(c) {
		t.Errorf("the row %q vouched for the site operator", c.Verifier())
	}
	s = newSite(t)
	if c, err := s.registry("another-row").Verify(on(here).Context(), on(here, s.token(here, time.Now()))); err != nil || c.Verifier() != "another-row" || identities.IsSiteOperator(c) {
		t.Errorf("the caller of another row is %+v, %v", c, err)
	}
}

// The public key is read at each request, so to remove operator/ of the home revokes the pair at
// once, and the pair that the next command makes is good at once.
func TestTheKeyIsReadAtEachRequest(t *testing.T) {
	s := newSite(t)
	reg := s.registry(identities.SiteOperator)
	verify := func(what, token string, want error) {
		t.Helper()
		_, err := reg.Verify(on(here).Context(), on(here, token))
		if !errors.Is(err, want) || want == identities.ErrRejected && errors.Is(err, identities.ErrUnavailable) {
			t.Errorf("%s = %v, want %v", what, err, want)
		}
	}
	first := s.token(here, time.Now())
	verify("a token of the pair", first, nil)
	if err := os.RemoveAll(filepath.Join(s.home, wire.OperatorDir)); err != nil {
		t.Fatal(err)
	}
	verify("a token of a pair that was removed", first, identities.ErrRejected)
	s.pair()
	verify("a token of the pair before", first, identities.ErrRejected)
	verify("a token of the new pair", s.token(here, time.Now()), nil)
	// A file that does not read says nothing of the token.
	pub := filepath.Join(s.home, wire.OperatorDir, wire.SitePubFile)
	if err := errors.Join(os.Remove(pub), os.Mkdir(pub, 0o700)); err != nil {
		t.Fatal(err)
	}
	verify("a token while the key does not read", s.token(here, time.Now()), identities.ErrUnavailable)
}

// The token of an identity provider that names the same subject is left to its own verifier.
func TestOtherTokensAreNotItsOwn(t *testing.T) {
	s := newSite(t)
	f, p := identitiesfake.New()
	kerneltest.Mount(s.root, p, identitysiteoperator.Plugin)
	v, ok := f.Contribution("site-operator")
	if !ok {
		t.Fatalf("registered %v", f.Inventory())
	}
	b64 := base64.RawURLEncoding.EncodeToString
	oidc := b64([]byte(`{"alg":"RS256","typ":"JWT","kid":"k"}`)) + "." + b64([]byte(`{"iss":"https://id.example","sub":"site-operator","aud":"aiops"}`)) + "." + b64([]byte("s"))
	if c, err := v.Verify(t.Context(), on(here, oidc)); !errors.Is(err, identities.ErrNotMine) {
		t.Errorf("an ID token = %+v, %v; want ErrNotMine", c, err)
	}
}
