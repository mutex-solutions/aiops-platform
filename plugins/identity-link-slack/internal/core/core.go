// SPDX-License-Identifier: Apache-2.0

// Package core is what the row identity-link-slack does (06-c3-chatops-oncall.md section 5.4). This file has
// the row, its answer to identities and the link by address, and signin.go the link by signing in.
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// surface is the name of the surface whose people the row links, which names this row in its linksTo.
const surface = "slack"

// Config is the row config. With no publicURL nobody signs in: the links rest on addresses, and approvals
// are for the API and aiopsctl.
type Config struct {
	// PublicURL is the https address at which the browser of a person reaches the public listener of the
	// site. Slack does not have to reach it.
	PublicURL string `json:"publicURL" title:"Public site URL" description:"HTTPS origin users open in their browsers. Leave blank to disable sign-in."`
	// ClientID and ClientSecret are those of the Slack app, whose redirect URLs have
	// <publicURL>/slack/link/slack.
	ClientID     string `json:"clientID" title:"Client ID" description:"OAuth client ID of the chat app; required when the public site URL is set."`
	ClientSecret string `json:"clientSecret" title:"Client secret" description:"OAuth client secret of the chat app; required when the public site URL is set." aiops:"secret"`
	// URL is the address of Slack: empty for https://slack.com, and another one for a workspace of a
	// government.
	URL string `json:"url" title:"Server URL" description:"Server of this workspace. Leave blank for the public one."`
	// SignIn is the way in to the site.
	SignIn SignIn `json:"signIn" title:"Site sign-in" description:"Identity provider settings used to link a person of the site to a chat user."`
}

// SignIn names the identity provider of the tenant, whose tokens a row identity-oidc checks.
type SignIn struct {
	// Issuer is that of the row identity-oidc, and ClientID and ClientSecret those of a client there whose
	// redirect URLs have <publicURL>/slack/link/site. A public client has no secret.
	Issuer       string `json:"issuer" title:"Identity provider issuer" description:"Issuer URL matching the site's identity provider; required when sign-in is enabled."`
	ClientID     string `json:"clientID" title:"Site client ID" description:"OAuth client ID registered for the site's sign-in callback; required when sign-in is enabled."`
	ClientSecret string `json:"clientSecret" title:"Site client secret" description:"OAuth client secret for site sign-in. Leave blank for a public client." aiops:"secret"`
	// Scopes are asked for beside openid.
	Scopes []string `json:"scopes" title:"Additional scopes" description:"List scopes to request in addition to openid; leave empty for openid alone."`
	// Token says which token the site takes: id_token, whose audience is the client, or access_token, for
	// an API that has an audience of its own.
	Token string `json:"token" default:"id_token" title:"Token type" description:"Defaults to id_token for the client audience; choose access_token for a separate API audience."`
}

// Validate names a field and never its value: one may be a secret.
func Validate(cfg *Config) error {
	if cfg.PublicURL == "" {
		if cfg.ClientID+cfg.ClientSecret+cfg.SignIn.Issuer+cfg.SignIn.ClientID+cfg.SignIn.ClientSecret != "" {
			return errors.New("publicURL is empty, so nobody can sign in: leave out the clients too, or name the address")
		}
		return nil
	}
	u, err := url.Parse(cfg.PublicURL)
	switch {
	case err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.TrimRight(u.Path, "/")+u.RawQuery+u.Fragment != "":
		return errors.New("publicURL must be an https address with a host and no path")
	case cfg.ClientID == "" || cfg.ClientSecret == "":
		return errors.New("clientID and clientSecret must be those of the Slack app")
	case !secure(cfg.site()):
		return errors.New("url must be an https address, or an http one on this host")
	case !secure(cfg.SignIn.Issuer):
		return errors.New("signIn.issuer must be an https address, or an http one on this host")
	case cfg.SignIn.ClientID == "":
		return errors.New("signIn.clientID is empty")
	case cfg.SignIn.Token != "id_token" && cfg.SignIn.Token != "access_token":
		return errors.New("signIn.token is id_token or access_token")
	}
	return nil
}

func (c *Config) site() string { return cmp.Or(c.URL, "https://slack.com") }

func secure(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Host != "" && u.User == nil && u.RawQuery+u.Fragment == "" &&
		(u.Scheme == "https" || u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()))
}

// Apply registers the verifier and the command link and, for a site with an address, the pages of the
// sign-in. It has tenantMint for these pages, to which a browser comes with no identity: the tenant is that
// of the account which the site itself has verified there.
func Apply(c *kernel.Context, cfg *Config) error {
	client := dialer.Client(dialer.Key.Of(c), callTime)
	c.Defer("connections of a sign-in", func(context.Context) error { client.CloseIdleConnections(); return nil })
	r := &row{act: c, cfg: cfg, chat: chatsurfaces.Key.Of(c), ids: identities.Key.Of(c), dir: tenants.Key.Of(c), mint: tenants.MintKey.Of(c), clk: clock.Key.Of(c), http: client, log: kernel.LoggerKey.Of(c).For(c)}
	if cfg.PublicURL != "" {
		if err := r.serves(c, httpdef.Key.Of(c)); err != nil {
			return err
		}
	}
	return errors.Join(r.ids.Register(c, surface, verifier{r}),
		chatsurfaces.CommandsKey.Of(c).Register(c, chatsurfaces.Command{Verb: "link", Summary: "Link your Slack account to your account here, which approvals ask for.", Unlinked: true, Run: r.link}))
}

// callTime bounds one call to an issuer.
const callTime = 10 * time.Second

type row struct {
	act  *kernel.Context
	cfg  *Config
	chat chatsurfaces.Registry
	ids  identities.Registry
	dir  tenants.Tenants
	mint tenants.Mint
	clk  clock.Clock
	http *http.Client
	log  *slog.Logger
	seal seal
	way  *[2]leg // of the sign-in: the site, then Slack
}

func (r *row) enter() (leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("identity-link-slack after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

// verifier answers for the sender of the envelope that a call works on.
type verifier struct{ r *row }

// Mine reports whether the call works on an envelope of the surface. The request says nothing of it.
func (v verifier) Mine(ctx context.Context, _ *http.Request) bool {
	s, ok := v.r.chat.Sender(ctx)
	return ok && s.Surface == surface
}

// Verify returns the account of the sender, for the tenant that the surface resolved. A person of another
// organisation has none. What the surface or the directory cannot say now is no refusal: chat asks again.
func (v verifier) Verify(ctx context.Context, _ *http.Request) (identities.Claim, error) {
	leave, err := v.r.enter()
	if err != nil {
		return identities.Claim{}, err
	}
	defer leave()
	s, ok := v.r.chat.Sender(ctx)
	if !ok || s.Surface != surface {
		return identities.Claim{}, identities.ErrNotMine
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" || s.Person.External || s.Person.ID == "" {
		return identities.Claim{}, errors.New("the person is of another organisation, or the envelope of no tenant")
	}
	links, err := v.r.chat.Links(v.r.act, surface)
	if err != nil {
		return identities.Claim{}, fmt.Errorf("%w: the links of Slack: %w", identities.ErrUnavailable, err)
	}
	l, err := links.Link(ctx, s.At.Installation, s.Person.ID)
	if errors.Is(err, chatsurfaces.ErrNotLinked) {
		l, err = v.r.first(ctx, links, s)
	}
	switch {
	case errors.Is(err, chatsurfaces.ErrNotLinked), errors.Is(err, chatsurfaces.ErrLinked):
		return identities.Claim{}, errors.New("the person has no account here")
	case err != nil:
		return identities.Claim{}, fmt.Errorf("%w: the links of Slack: %w", identities.ErrUnavailable, err)
	}
	return identities.Claim{Tenant: h.Tenant(), Issuer: l.Issuer, Subject: l.Subject, Verified: l.Verified}, nil
}

// first links a person at the first contact by the address that Slack has, where one account alone of those
// with a role in the tenant goes by that address, whoever its issuer is. Two of them are none: nobody
// guesses who somebody is.
func (r *row) first(ctx context.Context, links chatsurfaces.Links, s chatsurfaces.Sender) (*chatsurfaces.Link, error) {
	mail, err := links.Mail(ctx, s.At.Installation, s.Person.ID)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(mail, "@") {
		return nil, chatsurfaces.ErrNotLinked
	}
	bound, err := r.dir.Bindings(ctx)
	if err != nil {
		return nil, err
	}
	var is []chatsurfaces.Link
	for _, b := range bound {
		issuer, name, _ := strings.Cut(b.Subject, "#")
		if l := (chatsurfaces.Link{Issuer: issuer, Subject: name}); strings.EqualFold(name, mail) && !slices.Contains(is, l) {
			is = append(is, l)
		}
	}
	if len(is) != 1 {
		return nil, chatsurfaces.ErrNotLinked
	}
	if err := links.SetLink(ctx, s.At.Installation, s.Person.ID, is[0]); err != nil {
		if errors.Is(err, chatsurfaces.ErrLinked) {
			if l, again := links.Link(ctx, s.At.Installation, s.Person.ID); again == nil && l != nil && l.Verified {
				return l, nil
			}
		}
		return nil, err
	}
	r.log.InfoContext(ctx, "a user of Slack is linked by address", "installation", s.At.Installation, "user", s.Person.ID)
	return &is[0], nil
}

// link gives a person the way to sign in. The address is good for a while and for this person alone: who
// signs in to Slack there has to be the one who asked.
func (r *row) link(ctx context.Context, inv *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) {
	leave, err := r.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, To: inv.Person.ID, Only: []string{inv.Person.ID}}
	is := "I do not know your account here yet."
	if inv.By.Subject() != "" {
		is = "You are " + inv.By.Subject() + " here, " + map[bool]string{true: "by signing in", false: "by your address"}[inv.By.Verified()] + "."
	}
	if r.cfg.PublicURL == "" {
		m.Text = is + " This site has no sign-in for Slack accounts. Decide on approvals with aiopsctl or the API."
		return &chatsurfaces.Reply{Message: m}, nil
	}
	h, _ := tenants.FromContext(ctx)
	t, err := r.seal.close(ticketKind, ticket{Tenant: h.Tenant(), Installation: inv.At.Installation, Person: inv.Person.ID, Until: r.clk.Now().Add(goodFor)})
	if err != nil {
		return nil, err
	}
	m.Text = is + " Sign in to this site, and then to Slack, to link the two. The button is for you alone, for 15 minutes."
	m.Actions = []chatsurfaces.Action{{Label: "Link my Slack account", URL: r.address(startPath) + "?t=" + url.QueryEscape(t)}}
	return &chatsurfaces.Reply{Message: m}, nil
}
