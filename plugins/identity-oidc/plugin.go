// SPDX-License-Identifier: Apache-2.0

// Package identityoidc is the verifier of the tokens of one OpenID Connect issuer, a
// contribution to identities (03-c3-kernel.md section 3; ADR-066 decisions 3 and 4). A row
// names one issuer and one tenant: whoever the issuer signs for is a subject of that tenant,
// and what the subject may do there is authz's. It wraps go-oidc and dials through dialer.
//
// It hands on the groups that a token names, whose roles are authz's too, and says how a person signs in,
// where its config names a client for that (ADR-071).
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
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mutex-solutions/aiops-platform/plugins/identity-oidc/internal/keys"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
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
	Issuer string `title:"Identity provider issuer" description:"Issuer URL exactly as it appears in tokens. Use HTTPS unless the provider is on this host."`
	// Audience is the one that a token must be for.
	Audience string `title:"Token audience" description:"Audience the provider's tokens must name to be accepted."`
	// Tenant is the tenant of every subject of the issuer.
	Tenant string `title:"Tenant" description:"Tenant assigned to identities from this issuer."`
	// SubjectClaim is the claim that names the subject. One that a person can change makes him
	// another subject. The claim email counts only beside a true email_verified.
	SubjectClaim string `default:"sub" title:"Subject claim" description:"Claim that provides the stable user ID. For email, the email_verified claim must be true."`
	// GroupsClaim is the claim that lists the groups of the subject, by its whole name: a dot in it is
	// none of a path. One that a person can edit gives him each role that he types.
	GroupsClaim string `default:"groups" title:"Groups claim" description:"Full name of the claim listing a user's groups. A dot is part of the claim name, not a path separator."`
	// Login is how a person signs in with aiopsctl. Without a client nothing says so.
	Login Login `title:"Command-line sign-in" description:"Public OAuth client settings for aiopsctl. Leave the client ID blank to omit this sign-in option."`
	// ClockSkew is how far the clocks of the issuer and of this host may be apart.
	ClockSkew time.Duration `default:"1m" title:"Clock skew allowance" description:"Largest allowed difference between the issuer's clock and this host's clock."`
}

// Login is the public client of the issuer that aiopsctl signs in with.
type Login struct {
	ClientID string `title:"Public client ID" description:"OAuth client ID registered with the issuer for aiopsctl."`
	// Scopes are what it asks for, openid alone where none is named.
	Scopes []string `title:"Sign-in scopes" description:"Scopes to request during command-line sign-in. Leave blank for openid only."`
}

func (l Login) scopes() []string {
	if len(l.Scopes) == 0 { // a list has no default of its own in a config
		return []string{"openid"}
	}
	return l.Scopes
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
	case c.GroupsClaim == "":
		return errors.New("groupsClaim is empty")
	case c.Login.ClientID == c.Audience && !slices.Contains(c.Login.scopes(), "openid"):
		return errors.New("login.scopes lacks openid: the client is the audience, so a person signs in with an ID token, and the issuer gives none without it")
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
		if cfg.Login.ClientID != "" {
			signIn(c, httpdef.SignInAnswer{Issuer: cfg.Issuer, ClientID: cfg.Login.ClientID, Audience: cfg.Audience, Scopes: cfg.Login.scopes(),
				SubjectClaim: cfg.SubjectClaim, GroupsClaim: cfg.GroupsClaim})
		}
		return identities.Key.Of(c).Register(c, cmp.Or(tenants.RowID(row), "oidc"), verifier{c, *cfg, keys.New(cfg.Issuer, client, time.Now)})
	},
})

// signIn answers everybody on the public listener, where the role has it, with how a person signs in. It takes
// http in a sub-fiber: the row vouches for whoever asks http-server, and not the other way round. One site has
// one answer, so the route of a second row is refused.
func signIn(c *kernel.Context, answer httpdef.SignInAnswer) {
	c.When([]kernel.Dep{kernel.Need(httpdef.Key)}, func(w *kernel.Context) error {
		err := httpdef.Key.Of(w).Handle(w, httpdef.Route{Listener: httpdef.Public, Pattern: httpdef.SignIn, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(answer) // or the caller has left
		})})
		if errors.Is(err, httpdef.ErrListener) {
			return nil
		}
		return err
	})
}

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
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return identities.Claim{}, errors.New("the claims of the token do not parse")
	}
	subject, err := v.subject(token, claims, time.Now())
	if err != nil {
		return identities.Claim{}, err
	}
	return identities.Claim{Tenant: v.cfg.Tenant, Issuer: v.cfg.Issuer, Subject: subject, Verified: true, Groups: texts(claims[v.cfg.GroupsClaim])}, nil
}

// texts are those of a claim that is a list of texts, and none of anything else: such a token is good for its
// subject, and names no groups.
func texts(claim any) (out []string) {
	list, _ := claim.([]any)
	for _, one := range list {
		text, ok := one.(string)
		if !ok {
			return nil
		}
		out = append(out, text)
	}
	return out
}

// subject checks the times of a token that the issuer signed for us and reads who it is of.
func (v verifier) subject(token *oidc.IDToken, claims map[string]any, now time.Time) (string, error) {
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
