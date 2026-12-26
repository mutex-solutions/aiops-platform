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
	"html"
	nethttp "net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The paths of the sign-in, on the public listener. Slack and the identity provider send the browser back
// to the last two, which their settings name.
const (
	startPath = "/slack/link"
	sitePath  = "/slack/link/site"
	slackPath = "/slack/link/slack"
)

const (
	goodFor = 15 * time.Minute // of the address in Slack, and of the sign-in that begins there
	cookie  = "__Host-aiops-slack-link"

	ticketKind, flowKind = "ticket", "flow" // what a sealed text is, so that neither opens as the other
)

// seal closes the state of a sign-in with a key that every process of the site derives from the secret of
// the Slack app. So the state is with the browser, and no process keeps any.
type seal struct{ aead cipher.AEAD }

func newSeal(secret string) (seal, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "aiops identity-link-slack state v1", 32)
	if err != nil {
		return seal{}, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return seal{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return seal{aead}, err
}

func (s seal) close(kind string, v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nil, nil, raw, []byte(kind))), nil
}

func (s seal) open(kind, text string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err == nil {
		raw, err = s.aead.Open(nil, nil, raw, []byte(kind))
	}
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		return errors.New("the state is not one that this site made")
	}
	return nil
}

// ticket says who asked for a link, in which workspace and for which tenant. chat gave it all.
type ticket struct {
	Tenant       string    `json:"t"`
	Installation string    `json:"i"`
	Person       string    `json:"p"`
	Until        time.Time `json:"u"`
}

// flow is a sign-in under way, in a cookie of the browser that began it. Without that cookie nobody goes on
// with it: else a person could have somebody else sign in to the site, and then sign in to Slack himself.
type flow struct {
	ticket
	State    string `json:"s"`           // of the step that comes back next
	Verifier string `json:"v,omitempty"` // of the code of the site
	Nonce    string `json:"n,omitempty"` // of the token of Slack
	Account  string `json:"a,omitempty"` // that the site has verified, once it has
}

// leg is one of the two issuers. What it says of itself is read at the first sign-in, so the row is ACTIVE
// while it is away.
type leg struct {
	issuer, id, secret, back string
	scopes                   []string
	style                    oauth2.AuthStyle

	mu       sync.Mutex
	provider *oidc.Provider
}

func (l *leg) discover(ctx context.Context) (*oidc.Provider, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.provider == nil {
		p, err := oidc.NewProvider(ctx, l.issuer)
		if err != nil {
			return nil, errors.New("the issuer does not say where it signs in: " + brief(err))
		}
		l.provider = p
	}
	return l.provider, nil
}

func (l *leg) config(p *oidc.Provider) *oauth2.Config {
	at := p.Endpoint()
	at.AuthStyle = l.style
	return &oauth2.Config{ClientID: l.id, ClientSecret: l.secret, Endpoint: at, RedirectURL: l.back, Scopes: append([]string{oidc.ScopeOpenID}, l.scopes...)}
}

// brief is err without what an issuer answered, which may hold a code.
func brief(err error) string {
	if r := (*oauth2.RetrieveError)(nil); errors.As(err, &r) {
		return fmt.Sprintf("it answers %s", r.ErrorCode)
	}
	return "it does not answer, or not as an issuer does"
}

func (r *row) address(path string) string { return strings.TrimRight(r.cfg.PublicURL, "/") + path }

// serves registers the three pages. A process whose role has no public listener has none of them.
func (r *row) serves(c *kernel.Context, routes httpdef.Routes) (err error) {
	if r.seal, err = newSeal(r.cfg.ClientSecret); err != nil {
		return err
	}
	in := r.cfg.SignIn
	r.way = &[2]leg{
		{issuer: in.Issuer, id: in.ClientID, secret: in.ClientSecret, back: r.address(sitePath), scopes: in.Scopes},
		{issuer: r.cfg.site(), id: r.cfg.ClientID, secret: r.cfg.ClientSecret, back: r.address(slackPath), style: oauth2.AuthStyleInParams},
	}
	for path, do := range map[string]func(context.Context, nethttp.ResponseWriter, *nethttp.Request) error{startPath: r.start, sitePath: r.site, slackPath: r.slack} {
		err := routes.Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: "GET " + path, Mint: r.mint, Handler: r.page(do)})
		if errors.Is(err, httpdef.ErrListener) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// told is an end of a sign-in that the person can read.
type told struct {
	code int
	says string
}

func (t told) Error() string { return t.says }

func stop(says string) error { return told{nethttp.StatusBadRequest, says} }

// page runs one step. No address, cookie or token reaches the log.
func (r *row) page(do func(context.Context, nethttp.ResponseWriter, *nethttp.Request) error) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, q *nethttp.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		leave, err := r.enter()
		if err == nil {
			defer leave()
			err = do(oidc.ClientContext(q.Context(), r.http), w, q)
		}
		if err == nil {
			return // the browser goes on
		}
		end := told{nethttp.StatusBadGateway, "The sign-in did not work. Type /aiops link in Slack and try again."}
		if !errors.As(err, &end) {
			r.log.WarnContext(q.Context(), "a sign-in for a link failed", "step", q.URL.Path, "error", err)
		}
		nethttp.SetCookie(w, &nethttp.Cookie{Name: cookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: nethttp.SameSiteLaxMode})
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(end.code)
		fmt.Fprintf(w, "<!doctype html><html lang=\"en\"><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width\"><title>Slack account</title><main><h1>Slack account</h1><p>%s</p></main></html>\n", html.EscapeString(end.says))
	}
}

// goes keeps f in the browser and sends it to the next issuer.
func (r *row) goes(w nethttp.ResponseWriter, q *nethttp.Request, f flow, to string) error {
	text, err := r.seal.close(flowKind, f)
	if err != nil {
		return err
	}
	nethttp.SetCookie(w, &nethttp.Cookie{Name: cookie, Value: text, Path: "/", MaxAge: int(goodFor.Seconds()), Secure: true, HttpOnly: true, SameSite: nethttp.SameSiteLaxMode})
	nethttp.Redirect(w, q, to, nethttp.StatusFound)
	return nil
}

// start opens the ticket of the address in Slack and sends the browser to sign in to the site.
func (r *row) start(ctx context.Context, w nethttp.ResponseWriter, q *nethttp.Request) error {
	var f flow
	if err := r.seal.open(ticketKind, q.URL.Query().Get("t"), &f.ticket); err != nil || !r.clk.Now().Before(f.Until) {
		return stop("This address is not good any more. Type /aiops link in Slack for a new one.")
	}
	p, err := r.way[0].discover(ctx)
	if err != nil {
		return err
	}
	f.State, f.Verifier = rand.Text(), oauth2.GenerateVerifier()
	return r.goes(w, q, f, r.way[0].config(p).AuthCodeURL(f.State, oauth2.S256ChallengeOption(f.Verifier)))
}

// back reads the flow of the browser and the code that an issuer sent it back with.
func (r *row) back(q *nethttp.Request) (f flow, code string, err error) {
	c, err := q.Cookie(cookie)
	if err == nil {
		err = r.seal.open(flowKind, c.Value, &f)
	}
	v := q.URL.Query()
	if err != nil || !r.clk.Now().Before(f.Until) || f.State == "" || subtle.ConstantTimeCompare([]byte(v.Get("state")), []byte(f.State)) != 1 {
		return f, "", stop("This sign-in is not one that began in this browser, or it took too long. Type /aiops link in Slack and try again.")
	}
	if code = v.Get("code"); code == "" {
		return f, "", stop("The sign-in was not finished. Type /aiops link in Slack to try again.")
	}
	return f, code, nil
}

// token exchanges the code at an issuer.
func (r *row) token(ctx context.Context, l *leg, code string, o ...oauth2.AuthCodeOption) (*oauth2.Token, *oidc.Provider, error) {
	p, err := l.discover(ctx)
	if err != nil {
		return nil, nil, err
	}
	t, err := l.config(p).Exchange(ctx, code, o...)
	if err != nil {
		return nil, nil, errors.New("the issuer gives no token: " + brief(err))
	}
	return t, p, nil
}

// site has the code of the identity provider. The token that it stands for goes to the verifiers of the
// site, as in a request with that token: they alone say whose it is, for which tenant, and whether that is
// verified.
func (r *row) site(ctx context.Context, w nethttp.ResponseWriter, q *nethttp.Request) error {
	f, code, err := r.back(q)
	if err != nil {
		return err
	}
	if f.Account != "" {
		return stop("This step is done. Type /aiops link in Slack and try again.")
	}
	t, _, err := r.token(ctx, &r.way[0], code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return err
	}
	credential := t.AccessToken
	if r.cfg.SignIn.Token == "id_token" {
		credential, _ = t.Extra("id_token").(string)
	}
	ask, err := nethttp.NewRequestWithContext(q.Context(), nethttp.MethodGet, startPath, nil)
	if err != nil {
		return err
	}
	ask.Header.Set("Authorization", "Bearer "+credential)
	by, err := r.ids.Verify(q.Context(), ask)
	if err != nil {
		r.log.WarnContext(ctx, "the token of a sign-in is not one that the site takes: its issuer and audience have to be those of a row identity-oidc", "error", err)
		return told{nethttp.StatusForbidden, "This site does not take the account that you signed in with."}
	}
	if !by.Verified() || by.Tenant() != f.Tenant {
		return told{nethttp.StatusForbidden, "The account that you signed in with is not one of the tenant that you asked from."}
	}
	p, err := r.way[1].discover(ctx)
	if err != nil {
		return err
	}
	f.Account, f.Verifier, f.State, f.Nonce = by.Subject(), "", rand.Text(), rand.Text()
	return r.goes(w, q, f, r.way[1].config(p).AuthCodeURL(f.State, oidc.Nonce(f.Nonce)))
}

// slack has the code of Slack. The token has to be signed by Slack for this app and this sign-in, for the
// user who asked, in a workspace of the installation that was asked from.
func (r *row) slack(ctx context.Context, w nethttp.ResponseWriter, q *nethttp.Request) error {
	f, code, err := r.back(q)
	if err != nil {
		return err
	}
	if f.Account == "" {
		return stop("Sign in to this site first. Type /aiops link in Slack and try again.")
	}
	l := &r.way[1]
	t, p, err := r.token(ctx, l, code)
	if err != nil {
		return err
	}
	raw, _ := t.Extra("id_token").(string)
	id, err := p.Verifier(&oidc.Config{ClientID: l.id, Now: r.clk.Now}).Verify(ctx, raw)
	if err != nil {
		return errors.New("the token of Slack does not verify")
	}
	var claims struct {
		Team string `json:"https://slack.com/team_id"`
	}
	if err := id.Claims(&claims); err != nil || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(f.Nonce)) != 1 {
		return errors.New("the token of Slack is not of this sign-in")
	}
	h, err := r.mint.Mint(f.Tenant) // that of the account which the site verified
	if err != nil {
		return err
	}
	as := tenants.With(ctx, h)
	if rec, err := r.dir.Record(as); err != nil || rec.Status != tenants.StatusActive {
		return errors.Join(err, errors.New("the tenant of a sign-in is not active"))
	}
	links, err := r.chat.Links(r.act, surface)
	if err != nil {
		return err
	}
	home, err := links.Holds(as, f.Installation, claims.Team)
	if err != nil {
		return err
	}
	if !home || id.Subject != f.Person {
		return told{nethttp.StatusForbidden, "You signed in to Slack as another user, or in another workspace, than the one who asked. Nothing is linked."}
	}
	issuer, subject, _ := strings.Cut(f.Account, "#")
	err = links.SetLink(as, f.Installation, f.Person, chatsurfaces.Link{Issuer: issuer, Subject: subject, Verified: true})
	if errors.Is(err, chatsurfaces.ErrLinked) {
		return told{nethttp.StatusConflict, "Another Slack user of this workspace has proved to have this account. Nothing is linked."}
	}
	if err != nil {
		return err
	}
	r.log.InfoContext(as, "a user of Slack is linked by signing in", "installation", f.Installation, "user", f.Person)
	return told{nethttp.StatusOK, "Your Slack account is linked. You can close this page."}
}
