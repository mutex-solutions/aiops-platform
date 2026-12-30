// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The sign-in: the authorization code flow by the server, with PKCE, state and nonce, as that of
// identity-link-slack. The state of a sign-in under way is sealed into a cookie of the browser that began
// it, so every replica goes on with it, and a stranger makes the platform keep nothing.

const (
	flowCookie = "__Host-aiops-sign-in"
	goodFor    = 10 * time.Minute // of a sign-in under way

	// tries is how many codes this process gives to the issuer at once, and rest how long a refused one keeps its
	// place after that.
	tries = 8
	rest  = time.Second
)

// seal has the two keys that come from the client secret.
type seal struct {
	aead cipher.AEAD // of a sign-in under way and the forms kept apart from it
	mac  []byte      // of the tags of a session and its proof
}

func newSeal(secret string) (seal, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "aiops web sign-in v1", 32)
	if err != nil {
		return seal{}, err
	}
	mac, err := hkdf.Key(sha256.New, []byte(secret), nil, "aiops web session v1", 32)
	if err != nil {
		return seal{}, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return seal{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return seal{aead, mac}, err
}

// flow is a sign-in under way.
type flow struct {
	State    string    `json:"s"`
	Verifier string    `json:"v"`
	Nonce    string    `json:"n"`
	To       string    `json:"t"`
	Until    time.Time `json:"u"`
	Act      *actFlow  `json:"a,omitempty"` // only a POST can begin this kind of sign-in
}

func (s seal) close(f flow) (string, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nil, nil, raw, nil)), nil
}

func (s seal) open(text string) (f flow, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err == nil {
		raw, err = s.aead.Open(nil, nil, raw, nil)
	}
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	return f, err
}

// issuer is what the issuer says of itself, read at the first sign-in, so the row is ACTIVE while it is
// away. conf is one for all sign-ins, since it learns how the issuer takes the client secret.
type issuer struct {
	http     *nethttp.Client
	mu       sync.Mutex
	provider *oidc.Provider
	conf     *oauth2.Config
	places   places
}

// places bounds what a stranger, who can begin a sign-in and come back with any code, makes the site ask of
// its issuer. Each is taken until its time.
type places struct {
	mu    sync.Mutex
	until [tries]time.Time
}

// take takes a place and returns what gives it back at a moment, or nil where none is free.
func (p *places) take(now time.Time) func(time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.until {
		if !now.Before(p.until[i]) {
			p.until[i] = now.Add(goodFor) // longer than any exchange
			return func(at time.Time) {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.until[i] = at
			}
		}
	}
	return nil
}

func (r *row) discover(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	r.way.mu.Lock()
	defer r.way.mu.Unlock()
	if r.way.provider == nil {
		p, err := oidc.NewProvider(ctx, r.cfg.Issuer)
		if err != nil {
			return nil, nil, errors.New("the issuer does not say where it signs in: " + brief(err))
		}
		r.way.provider = p
		r.way.conf = &oauth2.Config{ClientID: r.cfg.ClientID, ClientSecret: r.cfg.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: r.origin + backPath,
			Scopes: append([]string{oidc.ScopeOpenID}, r.cfg.Scopes...)}
	}
	return r.way.provider, r.way.conf, nil
}

// brief is err without what an issuer answered, which may hold a code.
func brief(err error) string {
	if r := (*oauth2.RetrieveError)(nil); errors.As(err, &r) {
		return fmt.Sprintf("it answers %s", r.ErrorCode)
	}
	return "it does not answer, or not as an issuer does"
}

// below returns to where it is a path below /ui/ of this site, and "" else: a sign-in sends nobody
// anywhere else.
func below(to string) string {
	u, err := url.Parse(to)
	if err != nil || len(to) > 2048 || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(to, root) || strings.Contains(u.Path, `\`) {
		return ""
	}
	if clean := path.Clean(u.Path); clean != u.Path && clean+"/" != u.Path {
		return ""
	}
	return to
}

func cookie(name, value string, maxAge int) *nethttp.Cookie {
	return &nethttp.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, Secure: true, HttpOnly: true, SameSite: nethttp.SameSiteLaxMode}
}

// start sends the browser to the issuer.
func (r *row) start(w nethttp.ResponseWriter, q *nethttp.Request) {
	r.beginSignIn(w, q, flow{To: below(q.URL.Query().Get("to"))})
}

func (r *row) beginSignIn(w nethttp.ResponseWriter, q *nethttp.Request, f flow) {
	_, conf, err := r.discover(oidc.ClientContext(q.Context(), r.way.http))
	f.State, f.Verifier, f.Nonce, f.Until = rand.Text(), oauth2.GenerateVerifier(), rand.Text(), r.clk.Now().Add(goodFor)
	var text string
	if err == nil {
		text, err = r.seal.close(f)
	}
	if err != nil {
		r.log.WarnContext(q.Context(), "a sign-in cannot begin", "error", err)
		r.signInMessage(w, q, f, told{nethttp.StatusBadGateway, "The sign-in service does not answer. Try again in a moment."})
		return
	}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.Verifier), oidc.Nonce(f.Nonce)}
	if f.Act != nil {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", strconv.Itoa(int(freshFor/time.Second))))
	}
	nethttp.SetCookie(w, cookie(flowCookie, text, int(goodFor.Seconds())))
	nethttp.Redirect(w, q, conf.AuthCodeURL(f.State, opts...), nethttp.StatusSeeOther)
}

// told is an end of a sign-in that the person can read.
type told struct {
	code int
	says string
}

func (t told) Error() string { return t.says }

// back is where the issuer sends the browser. Every answer takes the cookie of the sign-in out of the browser.
// Whoever keeps a copy can come back with it until its time is over: the issuer takes a code once, and places
// bounds how often it is asked. No code, cookie or token reaches the log.
func (r *row) back(w nethttp.ResponseWriter, q *nethttp.Request) {
	nethttp.SetCookie(w, cookie(flowCookie, "", -1))
	var f flow
	if c, err := q.Cookie(flowCookie); err == nil {
		if opened, err := r.seal.open(c.Value); err == nil {
			f = opened
		}
	}
	if f.Act != nil && !r.cfg.Administration {
		nethttp.NotFound(w, q)
		return
	}
	to, err := r.finish(oidc.ClientContext(q.Context(), r.way.http), w, q, f)
	if err == nil {
		nethttp.Redirect(w, q, to, nethttp.StatusSeeOther)
		return
	}
	end := told{nethttp.StatusBadGateway, "The sign-in did not work. Try again."}
	if !errors.As(err, &end) {
		r.log.WarnContext(q.Context(), "a sign-in failed", "error", err)
	}
	r.signInMessage(w, q, f, end)
}

func (r *row) signInMessage(w nethttp.ResponseWriter, q *nethttp.Request, f flow, end told) {
	if f.Act != nil {
		r.bareMessage(w, q, end.code, "Sign-in not finished", end.says)
	} else {
		r.door(w, end.code, door{Says: end.says})
	}
}

func (r *row) finish(ctx context.Context, w nethttp.ResponseWriter, q *nethttp.Request, f flow) (string, error) {
	v := q.URL.Query()
	if !r.clk.Now().Before(f.Until) || f.State == "" || subtle.ConstantTimeCompare([]byte(v.Get("state")), []byte(f.State)) != 1 {
		return "", told{nethttp.StatusBadRequest, "This sign-in did not begin in this browser, or it took too long. Sign in again."}
	}
	code := v.Get("code")
	if code == "" {
		return "", told{nethttp.StatusBadRequest, "The sign-in was not finished. Sign in again."}
	}
	token, err := r.exchange(ctx, code, f)
	if err != nil {
		return "", err
	}
	by, err := r.who(q.Context(), token.credential)
	if err != nil {
		return "", err
	}
	name, subject, _ := strings.Cut(by.Subject(), "#")
	if name != r.cfg.Issuer {
		return "", fmt.Errorf("the verifiers name the issuer %q and the row names %q", name, r.cfg.Issuer)
	}
	kept, err := json.Marshal(session{Issuer: name, Subject: subject, Verified: by.Verified(), Groups: by.Groups()})
	if err != nil {
		return "", err
	}
	h, err := r.mint.Mint(by.Tenant())
	if err != nil {
		return "", err
	}
	random := rand.Text()
	as, stop := context.WithTimeout(tenants.With(q.Context(), h), storeTime)
	defer stop()
	value := by.Tenant() + "." + random
	value += "." + r.seal.tag(value)
	if f.Act != nil {
		return r.finishAct(w, q, as, by, f, token, random, value, kept)
	}
	if err := r.kv.Set(as, kvKey(random), kept, r.cfg.Session); err != nil {
		return "", err
	}
	// The browser forgets the session that it had, so nothing could end that one later.
	if err := r.end(q); err != nil {
		r.log.WarnContext(q.Context(), "the session before this sign-in cannot be ended", "error", err)
	}
	nethttp.SetCookie(w, cookie(sessionCookie, value, int(r.cfg.Session.Seconds())))
	if f.To == "" {
		return root, nil
	}
	return f.To, nil
}

// signed is the token that the site takes, and the ID token of the same sign-in.
type signed struct {
	credential string
	id         *oidc.IDToken
}

// exchange gives the code to the issuer, checks the ID token, and returns the token that the site takes.
func (r *row) exchange(ctx context.Context, code string, f flow) (_ signed, err error) {
	free := r.way.places.take(r.clk.Now())
	if free == nil {
		return signed{}, told{nethttp.StatusServiceUnavailable, "Too many sign-ins come back at once. Sign in again in a moment."}
	}
	defer func() {
		at := r.clk.Now()
		if err != nil {
			at = at.Add(rest)
		}
		free(at)
	}()
	p, conf, err := r.discover(ctx)
	if err != nil {
		return signed{}, err
	}
	t, err := conf.Exchange(ctx, code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return signed{}, errors.New("the issuer gives no token: " + brief(err))
	}
	raw, _ := t.Extra("id_token").(string)
	id, err := p.Verifier(&oidc.Config{ClientID: r.cfg.ClientID, Now: r.clk.Now}).Verify(ctx, raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(f.Nonce)) != 1 {
		return signed{}, errors.New("the ID token does not verify, or is not of this sign-in")
	}
	if r.cfg.Token != "id_token" {
		raw = t.AccessToken
	}
	return signed{raw, id}, nil
}

// who hands the token to the verifiers of the site, as in a request with that token: they alone say whose it
// is, for which tenant, and whether that is verified.
func (r *row) who(ctx context.Context, token string) (identities.Caller, error) {
	ask, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, "/", nil)
	if err != nil {
		return identities.Caller{}, err
	}
	ask.Header.Set("Authorization", "Bearer "+token)
	by, err := r.ids.Verify(ctx, ask)
	if errors.Is(err, identities.ErrRejected) {
		r.log.WarnContext(ctx, "the token of a sign-in is not one that the site takes: its issuer and audience have to be those of a row identity-oidc", "error", err)
		return by, told{nethttp.StatusForbidden, "This site does not take the account that you signed in with."}
	}
	return by, err
}

// leave ends the session of the cookie. It does not sign the person out at the issuer.
func (r *row) leave(w nethttp.ResponseWriter, q *nethttp.Request) {
	if !r.ownWrite(q) {
		r.door(w, nethttp.StatusForbidden, door{Says: "This request did not come from a page of this site. Nothing was done."})
		return
	}
	if err := r.end(q); err != nil {
		r.log.WarnContext(q.Context(), "a session cannot be ended", "error", err)
		r.door(w, nethttp.StatusServiceUnavailable, door{Says: "The sign-out did not work: you are still signed in. Try again."})
		return
	}
	nethttp.SetCookie(w, cookie(sessionCookie, "", -1))
	nethttp.Redirect(w, q, root, nethttp.StatusSeeOther)
}
