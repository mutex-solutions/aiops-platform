// SPDX-License-Identifier: Apache-2.0

// Package identityservicetoken is the verifier of service tokens, a contribution to
// identities (03-c3-kernel.md section 3). A service token is a JWT that auth mints, and auth
// alone checks it, by Verify of tokens (ADR-068 decision 6). A composition with no auth has no
// issuer, so there the row knows the token by its type and rejects every one
// (03-c3-kernel.md section 10, A13).
//
// The caller is the service that the operator named, aiops-service#<name>, of the tenant of the
// token. What it may do is authz's, as for every caller; the scopes of the token are for the
// gateway. It is not verified, so no vote of it counts for an approval (ADR-068 decision 38).
package identityservicetoken

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/identity-service-token"

// Issuer is the issuer of every service subject: a name of the verifier's own and not the iss of
// the token, which the agents share and a site may set (ADR-066 decision 3). It is no URL, so no
// row of identity-oidc can have it.
const Issuer = "aiops-service"

// provider is the plugin that alone may provide tokens (00-decisions.md section 4.2).
const provider = "aiops/auth"

// The refusals of a token that nobody has read.
var (
	errNoIssuer = errors.New("a service token, and the composition has no issuer of them")
	errSeveral  = errors.New("the request carries more than one service token")
	errAway     = fmt.Errorf("%w: %s, which checks service tokens, is not active", identities.ErrUnavailable, provider)
)

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row. A composition with no auth has it too, so it takes tokens in a When alone: a
// provider-bound key admits no Want.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(identities.Key), kernel.Need(composition.Key)},
	Registers: []kernel.AnyKey{identities.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		v := &verifier{c: c, rows: composition.Key.Of(c)}
		c.When([]kernel.Dep{kernel.Need(tokens.Key)}, func(w *kernel.Context) error {
			return w.Effect("identity-service-token issuer", func() (kernel.Disposer, error) {
				issuer := tokens.Key.Of(w)
				v.issuer.Store(&issuer)
				return func(context.Context) error { v.issuer.Store(nil); return nil }, nil
			})
		})
		return identities.Key.Of(c).Register(c, "service-token", v)
	},
})

type verifier struct {
	c      *kernel.Context
	rows   composition.Reader
	issuer atomic.Pointer[tokens.Tokens] // nil while the key has no provider
}

// Mine reports whether a service token is in any of the Authorization headers of r.
func (*verifier) Mine(_ context.Context, r *http.Request) bool { return len(carried(r)) > 0 }

// carried returns the service tokens of r, from every Authorization header.
func carried(r *http.Request) (out []string) {
	for _, h := range r.Header.Values("Authorization") {
		scheme, token, _ := strings.Cut(h, " ")
		if token = strings.TrimSpace(token); strings.EqualFold(scheme, "Bearer") && isServiceToken(token) {
			out = append(out, token)
		}
	}
	return out
}

// Verify asks auth. A refusal of auth is final, and whatever else keeps it from an answer is not.
func (v *verifier) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	leave, ok := v.c.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	raw, issuer := carried(r), v.issuer.Load()
	switch {
	case len(raw) == 0:
		return identities.Claim{}, identities.ErrNotMine
	case issuer == nil && v.composed():
		return identities.Claim{}, errAway
	case issuer == nil:
		return identities.Claim{}, errNoIssuer
	case len(raw) > 1:
		return identities.Claim{}, errSeveral
	}
	got, err := (*issuer).Verify(ctx, raw[0], tokens.Audience)
	switch {
	case errors.Is(err, tokens.ErrRefused):
		return identities.Claim{}, err
	case err != nil:
		return identities.Claim{}, fmt.Errorf("%w: %w", identities.ErrUnavailable, err)
	case got.Type != tokens.ServiceType:
		return identities.Claim{}, tokens.ErrRefused
	}
	return identities.Claim{Tenant: got.Tenant, Issuer: Issuer, Subject: got.Subject}, nil
}

// composed reports whether the committed composition has a row of auth that is to run here, so
// that its absence is no answer. With no generation yet nobody can tell, and it is true.
func (v *verifier) composed() bool {
	g, ok := v.rows.Committed(composition.ScopeProcess)
	is := func(r composition.Row) bool { return r.Plugin == provider }
	return !ok || slices.ContainsFunc(g.Rows, is) || slices.ContainsFunc(g.Unmounted, func(r composition.Row) bool { return is(r) && r.Denied })
}

// isServiceToken reports whether token is a compact JWS of the type of a service token, which
// tells it from the token of an identity provider and from the one of an agent, whatever their
// issuers are (RFC 8725 section 3.11; ADR-066, the addition on P03). It checks no signature: the
// type only says who judges the token.
func isServiceToken(token string) bool {
	head, _, _ := strings.Cut(token, ".")
	raw, err := base64.RawURLEncoding.DecodeString(head)
	var h struct {
		Typ string `json:"typ"`
	}
	return err == nil && json.Unmarshal(raw, &h) == nil && strings.TrimPrefix(strings.ToLower(h.Typ), "application/") == tokens.ServiceType
}
