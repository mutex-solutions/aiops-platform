// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"testing"
	"time"
)

// Signer is an ES256 signing key with its id, as the token service holds one.
type Signer struct {
	Kid string
	key *ecdsa.PrivateKey
}

// NewSigner makes a key.
func NewSigner(t testing.TB, kid string) *Signer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &Signer{kid, key}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// JWKS is the public key set of signers.
func JWKS(signers ...*Signer) []byte {
	keys := []map[string]string{}
	for _, s := range signers {
		point, err := s.key.PublicKey.Bytes()
		if err != nil {
			panic(err)
		}
		keys = append(keys, map[string]string{"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": s.Kid, "x": b64(point[1:33]), "y": b64(point[33:])})
	}
	b, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		panic(err)
	}
	return b
}

// Claims are the claims of a token.
type Claims map[string]any

// With returns c with more set; a nil value takes the claim away.
func (c Claims) With(more Claims) Claims {
	out := maps.Clone(c)
	for k, v := range more {
		if out[k] = v; v == nil {
			delete(out, k)
		}
	}
	return out
}

// TokenOf returns the claims of a token of issuer for one tenant, in the form of
// 04-c3-agent-fleet-gateway.md §3.1 token.
func TokenOf(issuer, tenant, scope string) Claims {
	now := time.Now()
	return Claims{"iss": issuer, "sub": "agent-1", "tenant": tenant, "orgid": tenant, "scope": scope, "aud": "gateway",
		"exp": now.Add(15 * time.Minute).Unix(), "jti": rand.Text()}
}

// Sign returns the token of c in its compact form.
func (s *Signer) Sign(c Claims) string {
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": s.Kid})
	body, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	text := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(text))
	r, v, err := ecdsa.Sign(rand.Reader, s.key, sum[:])
	if err != nil {
		panic(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	v.FillBytes(sig[32:])
	return text + "." + b64(sig)
}
