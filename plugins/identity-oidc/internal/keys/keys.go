// SPDX-License-Identifier: Apache-2.0

// Package keys holds the public keys of one OpenID Connect issuer and checks signatures with
// them. It is the KeySet of go-oidc, whose own one does not tell a token that no key signed
// from an issuer that does not answer, trusts a key until a token names another one, and asks
// the issuer once for each forged token.
package keys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
)

// Algorithms are the signature algorithms that a token may have (ADR-066, the addition on
// P04). Neither none nor an HMAC is among them, whose key would be one that everybody knows.
func Algorithms() []jose.SignatureAlgorithm {
	return []jose.SignatureAlgorithm{jose.RS256, jose.ES256, jose.EdDSA}
}

// The errors of Verify. Any other one is that of the context.
var (
	// ErrAway reports that there are no keys and that they cannot be read now.
	ErrAway = errors.New("the keys of the issuer cannot be read now")
	// ErrLater reports a token that names a key which is not among those that are there, while
	// they cannot be read again: the issuer may have it.
	ErrLater = errors.New("the keys of the issuer cannot be read now, and those that are here do not include this one")
	// ErrKey refuses a token that names a key which the issuer does not have.
	ErrKey = errors.New("the issuer has no such key")
	// ErrSignature refuses a token that the key it names did not sign.
	ErrSignature = errors.New("the signature is not of a key of the issuer")
)

// How long the keys last. A key that the issuer drops, as one that was stolen, is no longer
// trusted after fresh; an issuer that is away takes nothing from anybody until usable.
const (
	fresh   = 10 * time.Minute
	usable  = 24 * time.Hour
	timeout = 4 * time.Second // of one read, inside the 5 s that identity gives a verifier
	most    = 1 << 20         // bytes, of one answer
	// A token that names an unknown key has the keys read again, as after a rotation. Anybody
	// can make one, so the reads are counted: burst at once and one more each pause.
	burst = 3
	pause = 10 * time.Second
)

// Set is the keys of one issuer. The first token has them read.
type Set struct {
	issuer string
	client *http.Client
	now    func() time.Time

	mu      sync.Mutex
	keys    []jose.JSONWebKey
	read    time.Time     // when keys were read; zero before
	failed  error         // of the last read
	reading chan struct{} // closed at the end of the read under way, nil with none
	left    float64       // the reads that may begin now
	counted time.Time     // when left was
}

// New returns the keys of issuer, which client reads.
func New(issuer string, client *http.Client, now func() time.Time) *Set {
	c := *client
	c.Transport = capped{client.Transport}
	return &Set{issuer: issuer, client: &c, now: now, left: burst, counted: now()}
}

// capped ends an answer that is longer than most.
type capped struct{ http.RoundTripper }

func (c capped) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := c.RoundTripper.RoundTrip(r)
	if err == nil {
		res.Body = http.MaxBytesReader(nil, res.Body, most)
	}
	return res, err
}

// CheckURL refuses an address from which no key may come: one that is not https, except on this
// host, where plain HTTP reaches no wire.
func CheckURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("it is no absolute URL of a host")
	}
	if u.Scheme == "https" || u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()) {
		return nil
	}
	return errors.New("it is not https")
}

// Verify returns the payload of token, a JWS that a key of the issuer signed.
func (s *Set) Verify(ctx context.Context, token string) ([]byte, error) {
	jws, err := jose.ParseSigned(token, Algorithms())
	if err != nil || len(jws.Signatures) != 1 {
		return nil, ErrSignature
	}
	head := jws.Signatures[0].Header
	keys, err := s.named(ctx, head.KeyID, head.Algorithm)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if payload, err := jws.Verify(k); err == nil {
			return payload, nil
		}
	}
	return nil, ErrSignature
}

// named returns the keys that a token with this header may have been signed with: those of the
// id, or all of them where it names none. It reads the keys first when they are not there, are
// old, or do not hold the id. Anybody can name an id that is not there, so while there are keys
// for others one token at a time waits for that read, and none is refused without one.
func (s *Set) named(ctx context.Context, id, algorithm string) ([]jose.JSONWebKey, error) {
	for tried := false; ; tried = true {
		s.mu.Lock()
		var got []jose.JSONWebKey
		for _, k := range s.keys {
			if (id == "" || k.KeyID == id) && (k.Algorithm == "" || k.Algorithm == algorithm) {
				got = append(got, k)
			}
		}
		age := s.now().Sub(s.read)
		have := !s.read.IsZero() && age < usable
		reading, failed := s.reading, s.failed
		if tried || have && (len(got) > 0 && age < fresh || reading != nil) || reading == nil && !s.may() {
			s.mu.Unlock()
			switch {
			case have && len(got) > 0:
				return got, nil
			case have && tried && failed == nil:
				return nil, ErrKey
			case have && failed != nil:
				return nil, fmt.Errorf("%w: %w", ErrLater, failed)
			case have:
				return nil, ErrLater
			case failed == nil:
				failed = errors.New("they were read too often")
			}
			return nil, fmt.Errorf("%w: %w", ErrAway, failed)
		}
		if reading == nil {
			s.reading = make(chan struct{})
			s.mu.Unlock()
			s.renew(ctx)
			continue
		}
		s.mu.Unlock()
		select {
		case <-reading:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// may takes one read of those that are left. s.mu is held.
func (s *Set) may() bool {
	now := s.now()
	s.left, s.counted = min(burst, s.left+now.Sub(s.counted).Seconds()/pause.Seconds()), now
	if s.left < 1 {
		return false
	}
	s.left--
	return true
}

// renew reads the keys for everybody who waits, so the end of the request that began it does
// not end it.
func (s *Set) renew(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	keys, err := s.fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed = err; err == nil {
		s.keys, s.read = keys, s.now()
	}
	close(s.reading)
	s.reading = nil
}

// fetch asks the issuer where its keys are, which may change, and then for the keys.
func (s *Set) fetch(ctx context.Context) ([]jose.JSONWebKey, error) {
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, s.client), s.issuer)
	if err != nil {
		return nil, brief(err)
	}
	var said struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := p.Claims(&said); err != nil {
		return nil, brief(err)
	}
	if err := CheckURL(said.JWKS); err != nil {
		return nil, fmt.Errorf("the jwks_uri of the issuer: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, said.JWKS, nil)
	if err != nil {
		return nil, brief(err)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, brief(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the jwks_uri of the issuer answers %d", res.StatusCode)
	}
	var set struct{ Keys []json.RawMessage }
	if err := json.NewDecoder(res.Body).Decode(&set); err != nil {
		return nil, errors.New("the jwks_uri of the issuer answers no key set")
	}
	var keys []jose.JSONWebKey
	for _, raw := range set.Keys {
		var k jose.JSONWebKey
		// A key of a kind that is not known is passed over (RFC 7517 section 5), and so is one
		// that is no public key or is for encryption.
		if k.UnmarshalJSON(raw) == nil && k.Valid() && k.IsPublic() && k.Use != "enc" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("the issuer has no key that signs")
	}
	return keys, nil
}

// brief cuts an error that may hold the whole page that the issuer answered with.
func brief(err error) error {
	const long = 200
	if s := err.Error(); len(s) > long {
		return errors.New(s[:long] + "...")
	}
	return err
}
