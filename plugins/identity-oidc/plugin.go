// SPDX-License-Identifier: Apache-2.0

// Package identityoidc is the verifier of the tokens of one OpenID Connect issuer, a
// contribution to identities (03-c3-kernel.md section 3; ADR-066 decisions 3 and 4). A row
// names one issuer and one tenant: whoever the issuer signs for is a subject of that tenant,
// and what the subject may do there is authz's. It wraps go-oidc and dials through dialer.
//
// The keys of the issuer are read with the first token, so the row is ACTIVE while the issuer
// is away, and says of a token that it cannot tell until they are there.
package identityoidc

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mutex-solutions/aiops-platform/plugins/identity-oidc/internal/keys"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/identity-oidc"

// maxSkew is the most that clockSkew may be: a token is good for that much longer.
const maxSkew = 5 * time.Minute

// Config is the row config.
type Config struct {
	// Issuer is the issuer as its tokens name it, byte for byte: https, or http on this host.
	Issuer string
	// Audience is the one that a token must be for.
	Audience string
	// Tenant is the tenant of every subject of the issuer.
	Tenant string
	// SubjectClaim is the claim that names the subject. One that a person can change makes him
	// another subject. The claim email counts only beside a true email_verified.
	SubjectClaim string `default:"sub"`
	// ClockSkew is how far the clocks of the issuer and of this host may be apart.
	ClockSkew time.Duration `default:"1m"`
}

func (c *Config) check() error {
	if err := keys.CheckURL(c.Issuer); err != nil {
		return fmt.Errorf("issuer: %w", err)
	}
	switch {
	case strings.ContainsAny(c.Issuer, "?#"):
		return errors.New("issuer: it has a query or a fragment")
	case c.Audience == "":
		return errors.New("audience is empty")
	case c.Tenant == "" || c.Tenant == tenants.Platform:
		return fmt.Errorf("tenant: %q is no tenant", c.Tenant)
	case c.SubjectClaim == "":
		return errors.New("subjectClaim is empty")
	case c.ClockSkew < 0 || c.ClockSkew > maxSkew:
		return fmt.Errorf("clockSkew must be from 0 to %s", maxSkew)
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(identities.Key), kernel.Need(dialer.Key)},
	Registers: []kernel.AnyKey{identities.Key},
	Validate:  (*Config).check,
	Apply: func(c *kernel.Context, cfg *Config) error {
		client := dialer.Client(dialer.Key.Of(c), 0) // the keys bound each read
		c.Defer("connections to the issuer", func(context.Context) error { client.CloseIdleConnections(); return nil })
		// A site has a row for each issuer, so the row names its verifier.
		row, _ := composition.RowOf(c)
		return identities.Key.Of(c).Register(c, cmp.Or(tenants.RowID(row), "oidc"), verifier{c, *cfg, keys.New(cfg.Issuer, client, time.Now)})
	},
})

type verifier struct {
	c    *kernel.Context
	cfg  Config
	keys *keys.Set
}

// Mine reports whether r carries a token that names the issuer.
func (v verifier) Mine(_ context.Context, r *http.Request) bool { return len(v.tokens(r)) > 0 }

// tokens returns the bearer tokens of r that name the issuer, from every Authorization header.
func (v verifier) tokens(r *http.Request) (out []string) {
	for _, h := range r.Header.Values("Authorization") {
		scheme, token, _ := strings.Cut(h, " ")
		if token = strings.TrimSpace(token); strings.EqualFold(scheme, "Bearer") && issuerOf(token) == v.cfg.Issuer {
			out = append(out, token)
		}
	}
	return out
}

// issuerOf reads the issuer that a JWT names, "" for a text that is none. Nothing of it is
// checked yet: it only says who checks the token.
func issuerOf(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Issuer string `json:"iss"`
	}
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.Issuer
}

// signed is the KeySet of one call of go-oidc, which puts what a KeySet says into a text: it
// keeps the error.
type signed struct {
	*keys.Set
	err error
}

func (s *signed) VerifySignature(ctx context.Context, token string) (payload []byte, err error) {
	payload, s.err = s.Verify(ctx, token)
	return payload, s.err
}

// Verify checks the signature, the issuer and the audience with go-oidc, and the times here,
// since go-oidc has no skew for the end of a token and one of its own for its begin.
func (v verifier) Verify(ctx context.Context, r *http.Request) (identities.Claim, error) {
	leave, ok := v.c.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	tokens := v.tokens(r)
	switch len(tokens) {
	case 0:
		return identities.Claim{}, identities.ErrNotMine
	case 1:
	default:
		return identities.Claim{}, errors.New("the request carries more than one token of the issuer")
	}
	var algorithms []string
	for _, a := range keys.Algorithms() {
		algorithms = append(algorithms, string(a))
	}
	set := &signed{Set: v.keys}
	token, err := oidc.NewVerifier(v.cfg.Issuer, set, &oidc.Config{ClientID: v.cfg.Audience, SupportedSigningAlgs: algorithms, SkipExpiryCheck: true}).
		Verify(ctx, tokens[0])
	switch {
	case errors.Is(set.err, keys.ErrLater):
		return identities.Claim{}, fmt.Errorf("%w: %w", identities.ErrUnsure, set.err)
	case errors.Is(set.err, keys.ErrAway):
		return identities.Claim{}, fmt.Errorf("%w: %w", identities.ErrUnavailable, set.err)
	case set.err != nil:
		return identities.Claim{}, set.err
	case err != nil:
		return identities.Claim{}, err
	}
	subject, err := v.subject(token, time.Now())
	if err != nil {
		return identities.Claim{}, err
	}
	return identities.Claim{Tenant: v.cfg.Tenant, Issuer: v.cfg.Issuer, Subject: subject, Verified: true}, nil
}

// subject checks the times of a token that the issuer signed for us and reads who it is of.
func (v verifier) subject(token *oidc.IDToken, now time.Time) (string, error) {
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return "", errors.New("the claims of the token do not parse")
	}
	if !now.Add(-v.cfg.ClockSkew).Before(token.Expiry) { // the zero time for a token that has none
		return "", errors.New("the token has ended, or names no end")
	}
	if begin, set := claims["nbf"]; set {
		seconds, ok := begin.(float64)
		if !ok || now.Add(v.cfg.ClockSkew).Before(time.Unix(int64(seconds), 0)) {
			return "", errors.New("the token does not hold yet")
		}
	}
	if v.cfg.SubjectClaim == "email" && claims["email_verified"] != true {
		return "", errors.New("the issuer did not verify the e-mail address")
	}
	subject, _ := claims[v.cfg.SubjectClaim].(string)
	if subject == "" {
		return "", fmt.Errorf("the token has no claim %s that is a text", v.cfg.SubjectClaim)
	}
	return subject, nil
}
