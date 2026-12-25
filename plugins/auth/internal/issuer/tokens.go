// SPDX-License-Identifier: Apache-2.0

package issuer

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// sign returns the token of c under the key.
func (r *row) sign(kid string, key *ecdsa.PrivateKey, c tokens.Claims) (string, error) {
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: kid}}, (&jose.SignerOptions{}).WithType(jose.ContentType(c.Type)))
	if err != nil {
		return "", err
	}
	body, err := c.Encode(r.now())
	if err != nil {
		return "", err
	}
	signed, err := s.Sign(body)
	if err != nil {
		return "", err
	}
	return signed.CompactSerialize()
}

func (v view) Token(ctx context.Context, id, secret string, scopes []string) (_ string, err error) {
	leave, err := v.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	outcome := "granted"
	defer func() {
		switch {
		case errors.Is(err, tokens.ErrRefused), errors.Is(err, tokens.ErrScope):
			outcome = "refused"
		case err != nil:
			outcome = "error"
		}
		v.r.asked.Record(ctx, 1, outcome)
	}()
	of, c, _, err := v.r.proven(ctx, id, secret, true)
	if err != nil {
		return "", err
	}
	if err := tokens.CheckAgentScopes(scopes); err != nil {
		return "", err
	}
	kid, key, err := v.r.signer(of, tokens.Edge)
	if err != nil {
		return "", err
	}
	h, _ := tenants.FromContext(of)
	now := v.r.now()
	t, err := v.r.sign(kid, key, tokens.Claims{Type: tokens.AgentType, Issuer: v.r.cfg.Issuer, Tenant: h.Tenant(), Subject: id, Scopes: scopes, ID: tokens.NewUUID(), Expires: now.Add(tokens.TTL)})
	if err != nil {
		return "", err
	}
	over, tell := v.r.meter.Over(c, now)
	if over {
		outcome = "over_budget"
	}
	if tell { // an alert and never a refusal: a refused token becomes failed writes
		if err := v.r.db.InTx(of, func(tx sql.Tx) error {
			return v.r.raise(tx, tokens.OverBudgetTopic, id, map[string]string{"kind": string(c.Kind)})
		}); err != nil {
			v.r.log.WarnContext(of, "an agent asks for more tokens than its budget, and the event was not written", "agent", id, "error", err)
		}
	}
	return t, nil
}

func (v view) MintAdmin(ctx context.Context, ttl time.Duration) (string, error) {
	leave, err := v.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	switch {
	case !v.r.worker:
		return "", tokens.ErrRole
	case ttl < time.Second || ttl > tokens.TTL:
		return "", tokens.ErrInvalid
	}
	kid, key, err := v.r.signer(ctx, tokens.Admins)
	if err != nil {
		return "", err
	}
	h, _ := tenants.FromContext(ctx)
	c := tokens.Claims{Type: tokens.AdminType, Issuer: v.r.cfg.AdminIssuer, Tenant: h.Tenant(), Subject: "aiops-worker", Scopes: []string{tokens.AdminScope}, ID: tokens.NewUUID(), Expires: v.r.now().Add(ttl)}
	if err := v.r.cell.InTx(ctx, func(tx sql.Tx) error { // it reaches every tenant, so the chain of the platform has each
		return v.r.said(ctx, tx, "admin_token.minted", c.ID, map[string]string{"tenant": c.Tenant, "expires": c.Expires.Format(rfc3339)})
	}); err != nil {
		return "", err
	}
	return v.r.sign(kid, key, c)
}

func (v view) Verify(ctx context.Context, raw, audience string) (tokens.Claims, error) {
	leave, err := v.r.enter()
	if err != nil {
		return tokens.Claims{}, err
	}
	defer leave()
	signed, err := jose.ParseSigned(raw, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil || len(signed.Signatures) != 1 || strings.Count(raw, ".") != 2 {
		return tokens.Claims{}, tokens.ErrRefused
	}
	head := signed.Signatures[0].Protected
	key, p, err := v.r.known(ctx, head.KeyID)
	if err != nil {
		return tokens.Claims{}, err
	}
	body, err := signed.Verify(key)
	if err != nil {
		return tokens.Claims{}, tokens.ErrRefused
	}
	issuer := v.r.cfg.Issuer
	if p == tokens.Admins {
		issuer = v.r.cfg.AdminIssuer
	}
	typ, _ := head.ExtraHeaders[jose.HeaderType].(string)
	c, err := tokens.DecodeClaims(body, typ, p, issuer, audience, v.r.now())
	if err == nil && c.Type == tokens.ServiceType {
		err = v.r.serves(ctx, c)
	}
	if err != nil {
		return tokens.Claims{}, err
	}
	return c, nil
}
