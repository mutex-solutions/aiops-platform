// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// The site operator (ADR-067 decision 9): aiopsctl, run by the user who owns the home, signs a token
// for each request with a key pair of the home, and aiops/identity-site-operator verifies it. The
// token is a JWT with ES256, for the certificate of the one listener that it is sent to.

// The files of the home, in OperatorDir: the pair as PEM, the private key as PKCS #8. The directory
// has mode 0700 and the files 0600.
const (
	OperatorDir = "operator"
	SiteKeyFile = "site.key"
	SitePubFile = "site.pub"
)

// The claims of a token: SiteIssuer with the id of the key is iss, SiteSubject is sub, and exp is at
// most SiteTokenLife after iat.
const (
	SiteIssuer    = "aiops-site:"
	SiteSubject   = "site-operator"
	SiteTokenLife = time.Minute
	siteTokenType = "aiops-site+jwt"
)

// siteSkew is how far the clock may have gone back between the two processes of one host.
const siteSkew = 5 * time.Second

type siteHead struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

type siteClaims struct {
	Iss string `json:"iss"`
	Sub string `json:"sub"`
	Aud string `json:"aud"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

// ErrSiteToken refuses a token of the site operator. It says why, and holds no part of the token.
var ErrSiteToken = errors.New("the token of the site operator is refused")

// SiteAudience is the audience of the listener whose certificate is der: its SHA-256 in hex.
func SiteAudience(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// NewSiteKey makes a key pair and returns its two files.
func NewSiteKey() (key, pub []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(k)
	public, perr := x509.MarshalPKIXPublicKey(k.Public())
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}), errors.Join(err, perr)
}

// SiteToken signs a token of the site operator with the private key file, for audience, from now.
func SiteToken(key []byte, audience string, now time.Time) (string, error) {
	block, _ := pem.Decode(key)
	if block == nil {
		return "", errors.New("the key of the site operator is no PEM")
	}
	any, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	k, ok := any.(*ecdsa.PrivateKey)
	if err != nil || !ok || k.Curve != elliptic.P256() {
		return "", errors.New("the key of the site operator is no ECDSA key on P-256")
	}
	head, err := segment(siteHead{"ES256", siteTokenType})
	claims, cerr := segment(siteClaims{Iss: SiteIssuer + siteKeyID(&k.PublicKey), Sub: SiteSubject, Aud: audience, Iat: now.Unix(), Exp: now.Add(SiteTokenLife).Unix()})
	if err := errors.Join(err, cerr); err != nil {
		return "", err
	}
	signed := head + "." + claims
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// IsSiteToken reports whether token has the type of one, which tells it from the tokens of an
// identity provider and of the site's issuer. It checks nothing else.
func IsSiteToken(token string) bool {
	head, _, _ := strings.Cut(token, ".")
	var h siteHead
	return part(head, &h) == nil && strings.TrimPrefix(strings.ToLower(h.Typ), "application/") == siteTokenType
}

// VerifySiteToken checks a token against the public key file and the audience of the listener that
// got it, and returns its issuer. Every error matches ErrSiteToken.
func VerifySiteToken(token string, pub []byte, audience string, now time.Time) (issuer string, err error) {
	no := func(why string) (string, error) { return "", fmt.Errorf("%w: %s", ErrSiteToken, why) }
	block, _ := pem.Decode(pub)
	if block == nil {
		return no("the public key of the site is no PEM")
	}
	any, err := x509.ParsePKIXPublicKey(block.Bytes)
	k, ok := any.(*ecdsa.PublicKey)
	if err != nil || !ok || k.Curve != elliptic.P256() {
		return no("the public key of the site is no ECDSA key on P-256")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return no("it is no compact JWS")
	}
	var h siteHead
	var c siteClaims
	sig, serr := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if part(parts[0], &h) != nil || part(parts[1], &c) != nil || serr != nil || len(sig) != 64 {
		return no("it does not read")
	}
	if h.Alg != "ES256" || !IsSiteToken(token) {
		return no("its algorithm is not ES256 or its type is another")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(k, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return no("another key signed it")
	}
	iat, exp := time.Unix(c.Iat, 0), time.Unix(c.Exp, 0)
	switch {
	case c.Iss != SiteIssuer+siteKeyID(k) || c.Sub != SiteSubject:
		return no("its issuer or its subject is another")
	case audience == "" || subtle.ConstantTimeCompare([]byte(c.Aud), []byte(audience)) != 1:
		return no("it is for the certificate of another listener")
	case exp.Sub(iat) > SiteTokenLife || !exp.After(iat):
		return no("it is made for longer than a request")
	case now.Before(iat.Add(-siteSkew)) || !now.Before(exp):
		return no("its time is over or has not begun")
	}
	return c.Iss, nil
}

// siteKeyID is the first 128 bits of the SHA-256 of the public key, in hex.
func siteKeyID(k *ecdsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(k) // of a key on P-256
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:16])
}

func segment(v any) (string, error) {
	b, err := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b), err
}

func part(s string, v any) error {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
