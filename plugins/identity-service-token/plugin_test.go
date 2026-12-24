// SPDX-License-Identifier: Apache-2.0

package identityservicetoken_test

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	identityservicetoken "github.com/mutex-solutions/aiops-platform/plugins/identity-service-token"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	tokensfake "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// jwt is a compact JWS with the header head and the claims of a service token.
func jwt(head string) string {
	b64 := base64.RawURLEncoding.EncodeToString
	return b64([]byte(head)) + "." + b64([]byte(`{"iss":"https://edge.example.net","sub":"ci","tenant":"acme","orgid":"acme","scope":"metrics:read","aud":"gateway","exp":4102444800,"jti":"j1"}`)) + "." + b64([]byte("signature"))
}

func bearer(tokens ...string) *http.Request {
	r := httptest.NewRequest("GET", "/v1/incidents", nil)
	for _, t := range tokens {
		r.Header.Add("Authorization", t)
	}
	return r
}

var (
	service = jwt(`{"alg":"ES256","typ":"aiops-service+jwt","kid":"k1"}`)
	refused = map[string]*http.Request{
		"a service token":                bearer("Bearer " + service),
		"in another case":                bearer("bearer  " + service),
		"with the whole media type":      bearer("Bearer " + jwt(`{"alg":"ES256","typ":"application/AIOps-Service+JWT"}`)),
		"with no signature algorithm":    bearer("Bearer " + jwt(`{"alg":"none","typ":"aiops-service+jwt"}`)),
		"with its first part alone":      bearer("Bearer " + service[:strings.Index(service, ".")]),
		"behind a credential of another": bearer("Bearer "+jwt(`{"alg":"RS256","typ":"JWT"}`), "Bearer "+service),
	}
)

// noIssuer is why a composition with no auth has no valid, expired or forged token: each is
// refused unread.
const noIssuer = "the composition has no auth, which mints service tokens"

// site is a root with the rows around the plugin: the composition, whose committed generation
// holds auth or not, and the fake of tokens, which makes real tokens.
type site struct {
	*testing.T
	root *kernel.Root
	rows *compositionfake.Reader
	fake *tokensfake.Fake
	auth *kernel.Fiber
	v    tokens.Tokens
}

func newSite(t *testing.T, auth ...composition.Row) *site {
	t.Helper()
	s := &site{T: t, root: kerneltest.New(t)}
	rows, p := compositionfake.New()
	rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: auth})
	kerneltest.Mount(s.root, p)
	s.rows = rows
	return s
}

// withAuth is a site whose auth is ACTIVE and has a key that signs.
func withAuth(t *testing.T) *site {
	t.Helper()
	s := newSite(t, composition.Row{ID: "auth", Plugin: "aiops/auth"})
	f, p := tokensfake.New()
	f.Ready(tokens.Edge)
	s.fake, s.auth = f, s.root.Plugin(p, nil)
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/issuer", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.v = tokens.Key.Of(c); return nil }}))
	return s
}

func (s *site) mint(tenant, name string, life time.Duration) (id, raw string) {
	s.Helper()
	got, raw, err := s.v.MintService(tenantsfake.As(s.Context(), tenant), tokens.ServiceSpec{Name: name, Scopes: []string{"metrics:read"}, Life: life})
	if err != nil {
		s.Fatal(err)
	}
	return got.ID, raw
}

// The verifier passes the obligations half on real tokens of two tenants. A service subject has
// a namespace of its own and is not verified for approvals.
func TestConformance(t *testing.T) { conformance.Run(t, MountIdentities) }

// MountIdentities mounts the plugin for its suite (plugin check step 5).
func MountIdentities(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := withAuth(t)
	_, old := s.mint("acme", "ci", time.Hour)
	s.fake.Advance(2 * time.Hour)
	_, acme := s.mint("acme", "ci", 0)
	_, globex := s.mint("globex", "ci", 0)
	id, revoked := s.mint("acme", "gone", 0)
	if err := s.v.RevokeService(tenantsfake.As(t.Context(), "acme"), id); err != nil {
		t.Fatal(err)
	}
	head := strings.LastIndex(acme, ".")
	creds := conformance.Credentials{
		Valid: map[string]conformance.Valid{
			"of acme":   {Request: bearer("Bearer " + acme), Claim: identities.Claim{Tenant: "acme", Issuer: "aiops-service", Subject: "ci"}},
			"of globex": {Request: bearer("bearer  " + globex), Claim: identities.Claim{Tenant: "globex", Issuer: "aiops-service", Subject: "ci"}},
		},
		Expired: conformance.Bad{Request: bearer("Bearer " + old)},
		Forged:  conformance.Bad{Request: bearer("Bearer " + acme[:head] + globex[strings.LastIndex(globex, "."):])},
		Refused: maps.Clone(refused),
	}
	creds.Refused["revoked"] = bearer("Bearer " + revoked)
	creds.Refused["two of them"] = bearer("Bearer "+acme, "Bearer "+globex)
	return conformance.Contribution(s.root.Plugin(identityservicetoken.Plugin, nil), creds), s.root
}

// The verifier passes it with no issuer too: it knows a service token and rejects every one
// (03-c3-kernel.md section 10, A13), and a row that somebody disabled is no issuer.
func TestConformanceWithNoIssuer(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		s := newSite(t)
		s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "auth", Plugin: "aiops/auth"}}})
		return conformance.Contribution(s.root.Plugin(identityservicetoken.Plugin, nil), conformance.Credentials{NoIssuer: noIssuer, Expired: conformance.Bad{Absent: noIssuer}, Forged: conformance.Bad{Absent: noIssuer}, Refused: refused}), s.root
	})
}

// dispatcher mounts the fake of the dispatcher and the plugin and returns the registry.
func (s *site) dispatcher() identities.Registry {
	s.Helper()
	_, p := identitiesfake.New()
	kerneltest.Mount(s.root, p, identityservicetoken.Plugin)
	var reg identities.Registry
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/dispatcher", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = identities.Key.Of(c); return nil }}))
	if err := s.root.Settle(s.Context()); err != nil { // the plugin takes tokens in a child fiber
		s.Fatal(err)
	}
	return reg
}

// Whoever holds a service token is a caller, and nobody whose vote counts: one operator who
// makes two tokens is not two approvers (ADR-068 decision 38).
func TestAServiceTokenApprovesNothing(t *testing.T) {
	s := withAuth(t)
	_, raw := s.mint("acme", "ci", 0)
	caller, err := s.dispatcher().Verify(t.Context(), bearer("Bearer "+raw))
	if err != nil || caller.Tenant() != "acme" || caller.Subject() != "aiops-service#ci" || caller.Verified() {
		t.Fatalf("the caller is %+v, %v; want aiops-service#ci of acme, not verified", caller, err)
	}
	if err := approval.CheckVote("acme", caller, approval.VoteApprove, "api"); !errors.Is(err, approval.ErrCaller) {
		t.Errorf("a vote of the service = %v, want ErrCaller", err)
	}
}

// A token that is good is refused for now, and not for good, while auth cannot say so: it is
// away although the site composes it, or it cannot read its tables.
func TestAnIssuerThatIsAway(t *testing.T) {
	s := withAuth(t)
	_, raw := s.mint("acme", "ci", 0)
	reg := s.dispatcher()
	verify := func(when string, want error) {
		t.Helper()
		_, err := reg.Verify(t.Context(), bearer("Bearer "+raw))
		if want == nil && err != nil || !errors.Is(err, want) || want == identities.ErrUnavailable && errors.Is(err, identities.ErrRejected) {
			t.Errorf("a service token %s = %v, want %v", when, err, want)
		}
	}
	verify("with auth", nil)
	if err := s.auth.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	verify("while auth is away", identities.ErrUnavailable)
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess, Unmounted: []composition.Row{{ID: "auth", Plugin: "aiops/auth", Denied: true}}})
	verify("while admission keeps auth out", identities.ErrUnavailable)
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	verify("without auth", identities.ErrRejected)

	s = newSite(t, composition.Row{ID: "auth", Plugin: "aiops/auth"})
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/deaf", Provides: []kernel.AnyKey{tokens.Key},
		Apply: func(c *kernel.Context, _ any) error { return tokens.Key.Provide(c, deaf{}) }}))
	reg = s.dispatcher()
	verify("while the database is away", identities.ErrUnavailable)
}

// deaf is an auth that cannot read its tables.
type deaf struct{ tokens.Tokens }

func (deaf) Verify(context.Context, string, string) (tokens.Claims, error) {
	return tokens.Claims{}, errors.New("the connection is refused")
}

// A tenant that is suspended has no callers.
func TestATokenOfASuspendedTenant(t *testing.T) {
	s := withAuth(t)
	_, raw := s.mint("acme", "ci", 0)
	reg := s.dispatcher()
	if _, err := reg.Verify(t.Context(), bearer("Bearer "+raw)); err != nil {
		t.Errorf("a token of an active tenant = %v", err)
	}
	s.fake.Suspend("acme")
	if _, err := reg.Verify(t.Context(), bearer("Bearer "+raw)); !errors.Is(err, identities.ErrRejected) {
		t.Errorf("a token of a suspended tenant = %v, want ErrRejected", err)
	}
}

// The token of an identity provider and the one of an agent are left to others.
func TestOtherTokensAreNotItsOwn(t *testing.T) {
	f, p := identitiesfake.New()
	kerneltest.Mount(newSite(t).root, p, identityservicetoken.Plugin)
	v, ok := f.Contribution("service-token")
	if !ok {
		t.Fatalf("registered %v, want service-token", f.Inventory())
	}
	for name, r := range map[string]*http.Request{
		"an ID token":              bearer("Bearer " + jwt(`{"alg":"RS256","typ":"JWT","kid":"k"}`)),
		"an access token":          bearer("Bearer " + jwt(`{"alg":"RS256","typ":"at+jwt"}`)),
		"a token with no type":     bearer("Bearer " + jwt(`{"alg":"ES256"}`)),
		"a header that is no JSON": bearer("Bearer " + jwt(`aiops-service+jwt`)),
		"another scheme":           bearer("Basic " + service),
	} {
		if c, err := v.Verify(t.Context(), r); !errors.Is(err, identities.ErrNotMine) {
			t.Errorf("%s = %+v, %v; want ErrNotMine", name, c, err)
		}
	}
}

// Under the dispatcher's rules, and with no issuer, a service token is rejected for good, not for now, and no other
// verifier can vouch for the request that carries it.
func TestAServiceTokenIsRejected(t *testing.T) {
	root := newSite(t).root
	_, p := identitiesfake.New()
	kerneltest.Mount(root, p, identityservicetoken.Plugin, identitiesfake.Verifier)
	var reg identities.Registry
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error { reg = identities.Key.Of(c); return nil }}))
	alice := identities.Claim{Tenant: "acme", Subject: "alice", Verified: true}
	good := identitiesfake.As(bearer(), alice)
	if c, err := reg.Verify(t.Context(), good); err != nil || c != identitiesfake.Caller("acme", "alice", true) {
		t.Fatalf("a credential of another verifier = %+v, %v; want alice of acme", c, err)
	}
	both := identitiesfake.As(bearer(), alice)
	both.Header.Add("Authorization", "Bearer "+service)
	for name, r := range map[string]*http.Request{"alone": bearer("Bearer " + service), "with another credential": both} {
		_, err := reg.Verify(t.Context(), r)
		if !errors.Is(err, identities.ErrRejected) || errors.Is(err, identities.ErrUnavailable) {
			t.Errorf("a service token %s = %v, want ErrRejected", name, err)
		}
		if strings.Contains(err.Error(), service) || strings.Contains(err.Error(), "ES256") {
			t.Errorf("the refusal shows the token: %v", err)
		}
	}
}
