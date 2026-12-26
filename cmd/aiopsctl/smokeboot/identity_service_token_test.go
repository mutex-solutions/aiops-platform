// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	identityplugin "github.com/mutex-solutions/aiops-platform/plugins/identity"
	identityservicetoken "github.com/mutex-solutions/aiops-platform/plugins/identity-service-token"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// serviceSite is a site whose auth has a key that signs, in a committed composition.
func serviceSite(t *testing.T) *authSite {
	t.Helper()
	s := newAuthSite(t, "worker")
	s.comp.Commit(composition.Generation{Scope: composition.ScopeProcess, Rows: []composition.Row{{ID: "auth", Plugin: auth.ID}}})
	ctx, keys := t.Context(), s.v.Keys()
	kid, err := keys.Next(ctx, tokens.Edge)
	if err == nil {
		err = errors.Join(keys.Rendered(ctx, kid), keys.Publish(ctx, kid, tokens.MinMargin))
	}
	if err != nil {
		t.Fatal(err)
	}
	s.advance(tokens.MinMargin)
	return s
}

func (s *authSite) service(tenant, name string, life time.Duration) (id, raw string) {
	s.T.Helper()
	got, raw, err := s.v.MintService(s.as(tenant), tokens.ServiceSpec{Name: name, Scopes: []string{"metrics:read"}, Life: life})
	if err != nil {
		s.T.Fatal(err)
	}
	return got.ID, raw
}

func withBearer(raw string) *http.Request {
	r := httptest.NewRequest("GET", "/v1/incidents", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	return r
}

// TestIdentityServiceTokenOnDSN is the suite of identities on the verifier of service tokens
// beside the real auth, and the caller that http-server gets of the real dispatcher: it is not
// verified, it ends with its token and with its tenant, and it waits while auth is away.
func TestIdentityServiceTokenOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	t.Run("suite", func(t *testing.T) {
		conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
			s := serviceSite(t)
			_, old := s.service("acme", "ci", time.Hour)
			s.advance(2 * time.Hour)
			_, acme := s.service("acme", "ci", 0)
			_, globex := s.service("globex", "ci", 0)
			id, revoked := s.service("acme", "gone", 0)
			if err := s.v.RevokeService(s.as("acme"), id); err != nil {
				t.Fatal(err)
			}
			claim := func(tenant string) identities.Claim {
				return identities.Claim{Tenant: tenant, Issuer: identityservicetoken.Issuer, Subject: "ci"}
			}
			return conformance.Contribution(s.root.Plugin(identityservicetoken.Plugin, nil), conformance.Credentials{
				Valid:   map[string]conformance.Valid{"of acme": {Request: withBearer(acme), Claim: claim("acme")}, "of globex": {Request: withBearer(globex), Claim: claim("globex")}},
				Expired: conformance.Bad{Request: withBearer(old)},
				Forged:  conformance.Bad{Request: withBearer(acme[:strings.LastIndex(acme, ".")] + globex[strings.LastIndex(globex, "."):])},
				Refused: map[string]*http.Request{"revoked": withBearer(revoked)},
			}), s.root
		})
	})
	t.Run("dispatcher", func(t *testing.T) {
		s := serviceSite(t)
		var reg identities.Registry
		kerneltest.Mount(s.root, identityplugin.Plugin, identityservicetoken.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/surface", Inject: []kernel.Dep{kernel.Need(identities.Key)},
			Apply: func(c *kernel.Context, _ any) error { reg = identities.Key.Of(c); return nil }}))
		verify := func(raw string) (identities.Caller, error) {
			return reg.Verify(context.Background(), withBearer(raw))
		}
		refused := func(when, raw string, want error) {
			t.Helper()
			if _, err := verify(raw); !errors.Is(err, want) || errors.Is(err, identities.ErrRejected) != (want == identities.ErrRejected) {
				t.Errorf("a service token %s = %v, want %v", when, err, want)
			}
		}
		id, acme := s.service("acme", "ci", 0)
		_, globex := s.service("globex", "ci", 0)
		if c, err := verify(acme); err != nil || c.Tenant() != "acme" || c.Subject() != "aiops-service#ci" || c.Verified() {
			t.Errorf("the caller is %+v, %v; want aiops-service#ci of acme, not verified", c, err)
		}
		if err := s.v.RevokeService(s.as("acme"), id); err != nil {
			t.Fatal(err)
		}
		refused("that was revoked", acme, identities.ErrRejected)
		if _, err := verify(globex); err != nil {
			t.Errorf("the token of another tenant = %v", err)
		}
		s.exec("UPDATE tenant_directory.tenant SET status = 'suspended' WHERE tenant_id = 'globex'")
		s.exec("UPDATE tenant_directory.tenant_index SET status = 'suspended' WHERE id = 'globex'")
		refused("of a suspended tenant", globex, identities.ErrRejected)
		s.unload(s.providers[len(s.providers)-1])
		refused("while auth is away", globex, identities.ErrUnavailable)
	})
}
