// SPDX-License-Identifier: Apache-2.0

package keys

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const issuer = "https://idp.example.com"

// site is an issuer behind a client that dials nothing, with a clock of its own.
type site struct {
	t   *testing.T
	set *Set

	mu    sync.Mutex
	at    time.Time
	keys  []any
	jwks  string // where the document says that they are
	fault func() (*http.Response, error)
	reads atomic.Int32 // of the key set
}

func newSite(t *testing.T) *site {
	s := &site{t: t, at: time.Now(), jwks: issuer + "/keys"}
	s.set = New(issuer, &http.Client{Transport: s}, func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.at
	})
	return s
}

func (s *site) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault()
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		return answer(200, map[string]any{"issuer": issuer, "jwks_uri": s.jwks}), nil
	case "/keys":
		s.reads.Add(1)
		return answer(200, map[string]any{"keys": s.keys}), nil
	}
	return answer(404, nil), nil
}

func answer(code int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}
}

func (s *site) change(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

func (s *site) pass(d time.Duration) { s.change(func() { s.at = s.at.Add(d) }) }

// key is a new key of the issuer's, and a token that it signed.
func key(t *testing.T, id string) (public jose.JSONWebKey, token string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: private, KeyID: id}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	jws, err := signer.Sign([]byte("payload of " + id))
	if err != nil {
		t.Fatal(err)
	}
	token, err = jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return jose.JSONWebKey{Key: private.Public(), KeyID: id, Algorithm: "ES256", Use: "sig"}, token
}

func (s *site) verify(what, token string, want error) {
	s.t.Helper()
	payload, err := s.set.Verify(s.t.Context(), token)
	if !errors.Is(err, want) || (err == nil) != strings.HasPrefix(string(payload), "payload of ") {
		s.t.Errorf("%s = %q, %v; want %v", what, payload, err, want)
	}
}

// A key that the issuer drops is no longer trusted after fresh, and an issuer that is away takes
// no key away before usable.
func TestKeysAgeOut(t *testing.T) {
	s := newSite(t)
	a, signedA := key(t, "a")
	b, signedB := key(t, "b")
	s.keys = []any{a, b}
	s.verify("a key", signedA, nil)
	s.change(func() { s.keys = []any{b} })
	s.verify("a key that was dropped just now", signedA, nil)
	s.pass(fresh)
	s.verify("a key that was dropped", signedA, ErrKey)
	s.verify("a key that stays", signedB, nil)

	down := func() (*http.Response, error) { return nil, errors.New("no route") }
	s.change(func() { s.fault = down })
	s.pass(usable - time.Minute)
	s.verify("a known key while the issuer is away", signedB, nil)
	s.verify("an unknown key while the issuer is away", signedA, ErrLater)
	s.pass(time.Minute)
	s.verify("a key that nobody confirmed for a day", signedB, ErrAway)
	s.change(func() { s.fault = nil })
	s.pass(pause)
	s.verify("a key once the issuer is back", signedB, nil)
}

// A token that names a key which the issuer does not have is refused for good if the keys were
// read for it, and the tokens that anybody makes up cost the issuer few reads.
func TestAnUnknownKeyIsRefusedAndCostsLittle(t *testing.T) {
	s := newSite(t)
	a, signed := key(t, "a")
	s.keys = []any{a}
	s.verify("a key", signed, nil)
	forge := func(reads int) {
		t.Helper()
		for n := range 50 {
			want := ErrKey
			if n >= reads {
				want = ErrLater
			}
			_, forged := key(t, "nobody's")
			s.verify("an unknown key", forged, want)
		}
	}
	forge(burst - 1)
	if n := s.reads.Load(); n != burst {
		t.Errorf("%d reads of the keys for 50 forged tokens; want %d", n, burst)
	}
	_, forged := key(t, "a")
	s.verify("a known id over another key", forged, ErrSignature)
	s.pass(2 * pause)
	b, rotated := key(t, "b")
	s.change(func() { s.keys = []any{b} })
	s.verify("a new key", rotated, nil)
	if n := s.reads.Load(); n != burst+1 {
		t.Errorf("%d reads of the keys; want %d: a wrong signature of a known key asks for nothing", n, burst+1)
	}
	s.pass(time.Hour)
	forge(burst)
	if n := s.reads.Load(); n != 2*burst+1 {
		t.Errorf("%d reads of the keys after an hour of rest; want %d", n, 2*burst+1)
	}
}

// Tokens that anybody makes up may use the reads up. A token that comes then with a key which is
// not known is not refused for good: the issuer may have a new one.
func TestANewKeyIsNotRefusedUnread(t *testing.T) {
	s := newSite(t)
	a, signed := key(t, "a")
	s.keys = []any{a}
	s.verify("a key", signed, nil)
	for range 5 {
		_, forged := key(t, "nobody's")
		_, _ = s.set.Verify(t.Context(), forged)
	}
	b, rotated := key(t, "b")
	s.change(func() { s.keys = []any{b} })
	if _, err := s.set.Verify(t.Context(), rotated); err == nil || errors.Is(err, ErrKey) {
		t.Errorf("a new key with no read left = %v; want an error that does not refuse it", err)
	}
	s.pass(pause)
	s.verify("a new key once a read is left", rotated, nil)
}

// An issuer that is away is asked a few times and not for every token.
func TestAnIssuerThatIsAwayIsNotAskedForEachToken(t *testing.T) {
	s := newSite(t)
	a, signed := key(t, "a")
	s.keys = []any{a}
	tries := 0
	s.fault = func() (*http.Response, error) { tries++; return nil, errors.New("no route") }
	for range 50 {
		s.verify("a token", signed, ErrAway)
	}
	if tries != burst {
		t.Errorf("the issuer was asked %d times; want %d", tries, burst)
	}
}

// What the issuer answers is not believed because it answers.
func TestABadAnswerIsAwayAndNoKey(t *testing.T) {
	a, signed := key(t, "a")
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc := a
	enc.Use = "enc"
	for name, change := range map[string]func(*site){
		"an error page": func(s *site) {
			s.fault = func() (*http.Response, error) { return answer(500, strings.Repeat("x", 9000)), nil }
		},
		"another issuer": func(s *site) {
			s.fault = func() (*http.Response, error) {
				return answer(200, map[string]any{"issuer": "https://other.example.com"}), nil
			}
		},
		"keys over plain HTTP":     func(s *site) { s.jwks = "http://idp.example.com/keys" },
		"no address of the keys":   func(s *site) { s.jwks = "" },
		"no keys there":            func(s *site) { s.jwks = issuer + "/nowhere" },
		"an answer without an end": func(s *site) { s.keys = []any{a, strings.Repeat("x", most)} },
		"an empty set":             func(s *site) { s.keys = nil },
		"a key for encryption":     func(s *site) { s.keys = []any{enc} },
		"a secret key":             func(s *site) { s.keys = []any{map[string]any{"kty": "oct", "k": "c2VjcmV0", "kid": "a"}} },
		"a private key":            func(s *site) { s.keys = []any{jose.JSONWebKey{Key: private, KeyID: "a"}} },
	} {
		s := newSite(t)
		s.keys = []any{a}
		change(s)
		_, err := s.set.Verify(t.Context(), signed)
		if !errors.Is(err, ErrAway) || len(err.Error()) > 400 {
			t.Errorf("%s = %v; want a short ErrAway", name, err)
		}
	}
	// One key that is not known takes nothing from the others.
	s := newSite(t)
	s.keys = []any{map[string]any{"kty": "XYZ", "kid": "new"}, a}
	s.verify("a key beside one of an unknown kind", signed, nil)
}

// Many tokens at once cost one read, and the client that began it may leave.
func TestOneReadForManyTokens(t *testing.T) {
	s := newSite(t)
	a, signed := key(t, "a")
	s.keys = []any{a}
	gone, leave := context.WithCancel(t.Context())
	leave()
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			ctx := t.Context()
			if i == 0 {
				ctx = gone
			}
			if _, err := s.set.Verify(ctx, signed); err != nil && i != 0 {
				t.Errorf("Verify = %v", err)
			}
		})
	}
	all.Wait()
	if n := s.reads.Load(); n != 1 {
		t.Errorf("%d reads of the keys; want 1", n)
	}
}

func TestCheckURL(t *testing.T) {
	for s, ok := range map[string]bool{
		"https://idp.example.com": true, "https://idp.example.com/realms/a": true, "http://localhost:8080": true, "http://127.0.0.1:1": true, "http://[::1]:1/x": true,
		"http://idp.example.com": false, "http://localhost.example.com": false, "ftp://localhost": false, "idp.example.com": false, "": false, "https://": false,
		"https://a:b@idp.example.com": false, "https://idp.example.com/#x": false,
	} {
		if err := CheckURL(s); (err == nil) != ok {
			t.Errorf("CheckURL(%q) = %v; want it taken: %t", s, err, ok)
		}
	}
}
