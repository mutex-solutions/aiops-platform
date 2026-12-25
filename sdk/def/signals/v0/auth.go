// SPDX-License-Identifier: Apache-2.0

package signals

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Auth is how a sender proves who it is. A token of the tenant says whose the request is, on every
// route; HMAC asks for a signature beside it. A contribution picks one and gives its values: it
// brings no code that sees a request (ADR-047 decision 80). The zero value is refused.
type Auth struct {
	kind string
	sig  Signature
}

// Bearer is the token alone, in the header Authorization or, for a sender that sets no header, at
// the end of the path.
func Bearer() Auth { return Auth{kind: "bearer"} }

// HMAC is the token and an HMAC-SHA-256 of the body under a secret that the tenant shares with the
// sender.
func HMAC(s Signature) Auth { return Auth{kind: "hmac", sig: s} }

// Signature returns what HMAC was given, and false for Bearer.
func (a Auth) Signature() (Signature, bool) { return a.sig, a.kind == "hmac" }

func (a Auth) check() error {
	switch {
	case a.kind == "":
		return errors.New("auth is neither Bearer nor HMAC")
	case a.kind == "hmac" && a.sig.Header == "":
		return errors.New("a signature needs its header")
	case a.sig.Encoding != "" && a.sig.Encoding != Hex && a.sig.Encoding != Base64:
		return errors.New("the encoding of a signature is hex or base64")
	case a.sig.Window < 0 || (a.sig.Window > 0) != (a.sig.TimeHeader != ""):
		return errors.New("a signature has the header of a time and a window for it, or neither")
	}
	return nil
}

// The encodings of a signature.
const (
	Hex    = "hex"
	Base64 = "base64"
)

// Signature says where a signature is and what it is of: the body, or with a TimeHeader the time,
// a colon and the body.
type Signature struct {
	Header     string
	Prefix     string // before the signature, such as "sha256="
	Encoding   string // Hex, which "" stands for, or Base64
	TimeHeader string // of the time of the request, in seconds since 1970
	Window     time.Duration
}

// ErrSignature is why Verify refuses, whatever was wrong.
var ErrSignature = errors.New("signals: the request is not signed by the sender, or not now")

// Verify returns nil for a request that was signed under key, and not longer from now than Window
// where it has a time.
func (s Signature) Verify(key []byte, h http.Header, body []byte, now time.Time) error {
	given, ok := strings.CutPrefix(h.Get(s.Header), s.Prefix)
	if !ok || given == "" || len(key) == 0 {
		return ErrSignature
	}
	mac := hmac.New(sha256.New, key)
	if s.TimeHeader != "" {
		at := h.Get(s.TimeHeader)
		sec, err := strconv.ParseInt(at, 10, 64)
		if err != nil || now.Sub(time.Unix(sec, 0)).Abs() > s.Window {
			return ErrSignature
		}
		mac.Write([]byte(at + ":"))
	}
	mac.Write(body)
	decode := hex.DecodeString
	if s.Encoding == Base64 {
		decode = base64.StdEncoding.DecodeString
	}
	sum, err := decode(given)
	if err != nil || !hmac.Equal(sum, mac.Sum(nil)) {
		return ErrSignature
	}
	return nil
}

// tokenForm is the text of a token: the tenant that it names, and 32 random bytes.
var tokenForm = regexp.MustCompile(`^aiops-in\.([a-z0-9][a-z0-9-]{0,60})\.[A-Za-z0-9_-]{43}$`)

// NewToken returns a new token of tenant and its hash, which is what a provider keeps.
func NewToken(tenant string) (text, hash string) {
	secret := make([]byte, 32)
	rand.Read(secret)
	text = "aiops-in." + tenant + "." + base64.RawURLEncoding.EncodeToString(secret)
	return text, hashOf(text)
}

func hashOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Credential reads the token that r carries in Authorization or, with no such header, as the last
// part of its path, {token}. It returns the tenant that the token names, which is proven where that
// tenant has a token with this hash, and false for a request with no token or more than one.
func Credential(r *http.Request) (tenant, hash string, ok bool) {
	text := r.PathValue("token")
	if h := r.Header.Values("Authorization"); len(h) > 0 {
		scheme, given, _ := strings.Cut(h[0], " ")
		if len(h) > 1 || text != "" || !strings.EqualFold(scheme, "Bearer") {
			return "", "", false
		}
		text = strings.TrimSpace(given)
	}
	m := tokenForm.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	return m[1], hashOf(text), true
}
