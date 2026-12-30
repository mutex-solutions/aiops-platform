// SPDX-License-Identifier: Apache-2.0

// Package surface is the surface of Slack behind plugins/chat-surface-slack (06-c3-chatops-oncall.md
// sections 2 to 5; ADR-066, the addition on the Slack bundle). This file has the row and its connection,
// envelope.go the way of what Slack sends into the one form, tenant.go whose it is, store.go the schema and
// what is read and kept there, and post.go what goes out.
package surface

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack/internal/slackapi"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Name is the name of the surface.
const Name = "slack"

// ModeSocket is the mode of a site of one customer: the app is the customer's own, made from the manifest
// that aiopsctl slack manifest prints, and the row opens the connection to Slack. The mode events, the one
// app of a service for many customers, is a part of the hosted service (08-profiles-roadmap-adrs.md
// section 2.4, S9b; ADR-010).
const ModeSocket = "socket"

// Config is the row config.
type Config struct {
	Mode string `json:"mode" default:"socket" title:"Connection mode" description:"Use socket, a connection that the server opens; this is the default and the only supported mode."`
	// AppToken is the app-level token of the app, xapp-, which opens the connection, and BotToken the token
	// of its bot, xoxb-. The bundle names a secret of the row for each.
	AppToken string `json:"appToken" title:"App token" description:"Required xapp- token with the connections:write scope for opening a Socket Mode connection." aiops:"secret"`
	BotToken string `json:"botToken" title:"Bot token" description:"Required xoxb- token issued when the app is installed in the workspace." aiops:"secret"`
	// Tenant is the owner of the installation that BotToken is of.
	Tenant string `json:"tenant" default:"default" title:"Owning tenant" description:"ID of the tenant that owns this workspace; defaults to the tenant named default."`
	// Pillar is the one whose agent answers where nothing else names one.
	Pillar string `json:"defaultPillar" default:"incident" title:"Default pillar" description:"ID of the pillar that answers when none is specified; defaults to incident."`
	// Channels are the channels that the site binds, all of them: one that leaves the list is bound no more.
	Channels []Channel `json:"channels" title:"Channel bindings" description:"List the channels to bind to pillars; an empty list binds no channels."`
	// LinksTo is the id of the row that says who the people of the workspace are, and is empty for
	// identity-link-slack.
	LinksTo string `json:"linksTo" title:"Identity link row" description:"Row that links the users of the workspace to people of the site. Leave blank for the row shipped with it."`
	// URL is the address of Slack: empty for https://slack.com, and another one for a workspace of a
	// government.
	URL string `json:"url" title:"Server URL" description:"Server of this workspace. Leave blank for the public one."`
	// Pace is the time between two messages in one channel.
	Pace time.Duration `json:"pace" default:"1s" title:"Message interval" description:"Minimum time between outgoing messages in the same channel; defaults to 1s."`
}

// Channel binds a channel by its id, such as C0123456789. The agent of Pillar answers there, and the
// notices of the pillar go there. External lets it be one that is shared with another organisation.
type Channel struct {
	ID       string `json:"id" title:"Channel ID" description:"ID of the channel, not the channel name."`
	Pillar   string `json:"pillar" title:"Channel pillar" description:"Pillar whose agent answers and whose notices reach this channel."`
	External bool   `json:"allowExternal" title:"Allow shared channel" description:"Allow a channel shared with another organization; shared channels are refused by default."`
}

// Validate refuses a config with which nothing would come or go. No error holds a token.
func Validate(cfg *Config) error {
	u, err := url.Parse(cfg.site())
	channelID, pillarID := regexp.MustCompile(`^[CG][A-Z0-9]{2,40}$`), regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	switch {
	case cfg.Mode == "events":
		return errors.New("mode: events is a part of the hosted service and not of this release: use socket")
	case cfg.Mode != ModeSocket:
		return errors.New("mode is socket")
	case !strings.HasPrefix(cfg.AppToken, "xapp-"):
		return errors.New("appToken is no app-level token, xapp-: make one in the settings of the app with the scope connections:write, and put it into the secret that the row names")
	case !strings.HasPrefix(cfg.BotToken, "xoxb-"):
		return errors.New("botToken is no token of a bot, xoxb-: install the app into the workspace, and put its token into the secret that the row names")
	case cfg.Tenant == "" || cfg.Tenant == tenants.Platform:
		return fmt.Errorf("tenant: %q is no tenant", cfg.Tenant)
	case !pillarID.MatchString(cfg.Pillar):
		return errors.New("defaultPillar is no id of a pillar")
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery+u.Fragment != "" || u.Scheme != "https" && (u.Scheme != "http" || !here(u.Hostname())):
		return errors.New("url must be an https address, or an http one on this host")
	case cfg.Pace <= 0 || cfg.Pace > time.Minute:
		return errors.New("pace must be above 0 and a minute at the most")
	}
	for i, c := range cfg.Channels {
		if !channelID.MatchString(c.ID) || !pillarID.MatchString(c.Pillar) || slices.ContainsFunc(cfg.Channels[:i], func(o Channel) bool { return o.ID == c.ID }) {
			return fmt.Errorf("channels[%d] needs the id of a channel, such as C0123456789, that is there once, and the id of a pillar", i)
		}
	}
	return nil
}

func (c *Config) site() string { return cmp.Or(c.URL, "https://slack.com") }

func here(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }

// surface is one activation of the row.
type surface struct {
	act      *kernel.Context
	cfg      *Config
	log      *slog.Logger
	db       sql.DB       // under the tenant of a call
	cell     sql.Platform // before the tenant is known, on the platform tables alone
	kv       kv.KV
	kek      kek.KEK
	audit    audit.Audit
	clk      clock.Clock
	comp     composition.Reader
	authz    tenants.Authz
	dial     dialer.Dialer
	http     *http.Client
	mint     tenants.Mint   // for the bindings of each tenant of an installation (whose)
	platform tenants.Handle // under which a token is sealed
	owner    tenants.Handle // whose channels the config binds
	turns    notifiers.Turns
	calls    metrics.Instrument

	mu      sync.Mutex
	outside map[[2]string]asked // of the channels, by installation
}

// Apply registers the surface with its links, and the command by which a person says whose tenant a direct
// message is for: that is a column of this row, which no other row reaches.
func Apply(c *kernel.Context, cfg *Config) error {
	s := &surface{act: c, cfg: cfg, log: kernel.LoggerKey.Of(c).For(c), db: sql.Key.Of(c), cell: sql.PlatformKey.Of(c), kv: kv.Key.Of(c), kek: kek.Key.Of(c), audit: audit.Key.Of(c), clk: clock.Key.Of(c), comp: composition.Key.Of(c),
		authz: tenants.AuthzKey.Of(c), dial: dialer.Key.Of(c), http: dialer.Client(dialer.Key.Of(c), callTime),
		calls: metrics.For(c).Counter("aiops_chat_surface_calls_total", "The calls of the API of the chat service, by method and how they ended.", "method", "outcome")}
	c.Defer("the connections to Slack", func(context.Context) error { s.http.CloseIdleConnections(); return nil })
	var err error
	s.mint, s.outside = tenants.MintKey.Of(c), map[[2]string]asked{}
	if s.platform, err = s.mint.Mint(tenants.Platform); err != nil {
		return err
	}
	if s.owner, err = s.mint.Mint(cfg.Tenant); err != nil {
		return err
	}
	return errors.Join(
		chatsurfaces.CommandsKey.Of(c).Register(c, chatsurfaces.Command{Verb: "tenant", Args: "[<id>]", Summary: "Show or choose the tenant that your direct messages are for.", Run: s.tenant}),
		chatsurfaces.Key.Of(c).Register(c, Name, chatsurfaces.Options{Links: links{s}, LinksTo: cmp.Or(cfg.LinksTo, "identity-link-slack")}, s))
}

// callTime bounds one call of the Web API.
const callTime = 15 * time.Second

// within takes the lease of a call, whose error is that of its context once that has ended.
func (s *surface) within(ctx context.Context, do func(context.Context) error) error {
	leave, ok := s.act.Enter()
	if !ok {
		return fmt.Errorf("chat-surface-slack after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := do(ctx)
	if err != nil {
		err = cmp.Or(ctx.Err(), err)
	}
	return err
}

// Serve makes the installation of the bot token, and then receives until ctx ends.
func (s *surface) Serve(ctx context.Context, out chatsurfaces.EnvelopeSink) error {
	var home installation
	for wait := time.Second; ; wait = min(2*wait, time.Minute) {
		var err error
		if home, err = s.install(ctx); err == nil {
			break
		}
		if slackapi.Is(err, "invalid_auth", "not_authed", "account_inactive", "token_revoked", "token_expired") {
			return fmt.Errorf("chat-surface-slack: Slack does not take the token of the bot: %w", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.log.WarnContext(ctx, "the installation of the Slack app is not made yet", "again in", wait, "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return slackapi.Socket{HTTP: s.http, Dial: s.dial.DialContext, Site: s.cfg.site(), Token: s.cfg.AppToken, Go: func(name string, work func(context.Context) error) { s.act.Go(name, work) },
		Says: func(err error) {
			if err != nil {
				s.log.WarnContext(ctx, "the connection to Slack", "error", err)
				return
			}
			s.log.InfoContext(ctx, "the connection to Slack stands", "installation", home.ID)
		},
		Take: func(e slackapi.Envelope, ack func() error) {
			s.act.Go("an envelope of Slack", func(context.Context) error { s.take(ctx, out, e, ack); return nil })
		}}.Listen(ctx)
}

// take gives one envelope out and acknowledges it once it is durable, or where nobody has it. Slack sends
// one that is not acknowledged again.
func (s *surface) take(ctx context.Context, out chatsurfaces.EnvelopeSink, e slackapi.Envelope, ack func() error) {
	a, err := s.read(e)
	switch {
	case err != nil: // sent again it would say the same
		s.log.WarnContext(ctx, "an envelope of Slack is of no form that the row knows", "kind", e.Kind, "error", err)
	case a.life != "":
		if err := s.lives(ctx, a); err != nil {
			s.log.WarnContext(ctx, "what became of the Slack app is not kept, and Slack says it again", "event", a.life, "error", err)
			return
		}
	case a.form != nil:
		// The one call before the acknowledgement: what opens the form is good for three seconds.
		if err := s.form(ctx, a); err != nil {
			s.log.WarnContext(ctx, "a form is not shown", "error", err)
		}
	case a.in != nil:
		if a.in.Person.External, err = s.external(ctx, a); err == nil {
			err = out.Send(context.WithValue(ctx, sharedKey{}, a.shared), a.in)
		}
		if err != nil && !errors.Is(err, chatsurfaces.ErrDropped) {
			s.log.WarnContext(ctx, "an envelope is not taken, and Slack sends it again", "kind", a.in.Kind, "error", err)
			return
		}
	}
	if err := ack(); err != nil && ctx.Err() == nil {
		s.log.WarnContext(ctx, "an envelope is not acknowledged, and Slack sends it again", "error", err)
	}
}

// installationID is one word for an app in a workspace or, with no team, in a whole organisation.
func installationID(app, enterprise, team string) string {
	return app + "." + enterprise + "." + team
}

// install asks Slack whose the token is and keeps the installation, its workspaces and the channels of the
// config. An installation that is there keeps its owner.
func (s *surface) install(ctx context.Context) (in installation, err error) {
	api := s.client(s.cfg.BotToken)
	who, err := api.Identity(ctx)
	if err != nil {
		return in, err
	}
	var teams []string
	if who.Org {
		if teams, err = api.Teams(ctx); err != nil {
			return in, err
		}
	}
	id := installationID(who.App, who.Enterprise, who.Team)
	token, err := s.seal(ctx, id, s.cfg.BotToken)
	if err != nil {
		return in, err
	}
	now := stored(s.clk.Now())
	in = installation{ID: id, App: who.App, Owner: s.cfg.Tenant, Enterprise: who.Enterprise, Team: who.Team, Org: who.Org, Bot: who.Bot, Token: token, Pillar: s.cfg.Pillar, Updated: now}
	return in, s.db.InTx(tenants.With(ctx, s.owner), func(tx sql.Tx) error {
		held, found, err := find(ctx, tx, getInstall, ofInstallation{id})
		switch {
		case err != nil:
			return err
		case !found:
			_, err = sql.Exec(ctx, tx, addInstall, in)
		case held.Owner != in.Owner:
			return fmt.Errorf("chat-surface-slack: the installation %s is of another tenant than %q, and an owner stays", id, in.Owner)
		default:
			_, err = sql.Exec(ctx, tx, renewInstall, renewal{ID: id, Bot: in.Bot, Token: token, Pillar: in.Pillar, Updated: now})
		}
		if err != nil {
			return err
		}
		for _, team := range teams {
			if err := change(ctx, tx, putWorkspace, workspace{ID: id, Team: team, Granted: now}); err != nil {
				return err
			}
		}
		bound, err := sql.ExecList(ctx, tx, listChannels, ofInstallation{id})
		if err != nil {
			return err
		}
		for _, b := range bound {
			if !slices.ContainsFunc(s.cfg.Channels, func(c Channel) bool { return c.ID == b.Channel }) {
				if err := change(ctx, tx, dropChannel, ofChannel{id, b.Channel}); err != nil {
					return err
				}
			}
		}
		for _, c := range s.cfg.Channels {
			if err := change(ctx, tx, putChannel, binding{id, c.ID, c.Pillar, c.External}); err != nil {
				return fmt.Errorf("chat-surface-slack: the channel %s: %w", c.ID, err)
			}
		}
		return nil
	})
}

// sealed is the token of an installation in the database: under a data key of its own, which is wrapped for
// the reserved id platform and never for a tenant. So the end of a tenant ends no token that another one
// uses. The seal covers the id of the installation, and a token opens in no other row.
type sealed struct {
	Key   []byte `json:"key"`
	Token []byte `json:"token"`
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *surface) seal(ctx context.Context, id, token string) ([]byte, error) {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // it never fails: the program ends instead
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	wrapped, err := s.kek.Wrap(tenants.With(ctx, s.platform), key)
	if err != nil {
		return nil, err
	}
	return json.Marshal(sealed{wrapped, aead.Seal(nil, nil, []byte(token), []byte(id))})
}

func (s *surface) open(ctx context.Context, in installation) (string, error) {
	var held sealed
	if err := json.Unmarshal(in.Token, &held); err != nil {
		return "", errors.New("chat-surface-slack: the installation has no token")
	}
	key, err := s.kek.Unwrap(tenants.With(ctx, s.platform), held.Key)
	if err != nil {
		return "", fmt.Errorf("chat-surface-slack: the token of an installation: %w", err)
	}
	aead, err := gcm(key)
	if err != nil {
		return "", err
	}
	token, err := aead.Open(nil, nil, held.Token, []byte(in.ID))
	if err != nil {
		return "", errors.New("chat-surface-slack: the token of an installation does not open")
	}
	return string(token), nil
}

// api returns the installation of a place, which the tenant of ctx has, and a client with its token. A
// channel has to be of the tenant too: who keeps a place may keep it for longer than a binding lasts.
func (s *surface) api(ctx context.Context, at chatsurfaces.Place) (in installation, api *slackapi.Client, err error) {
	channel := at.Channel != "" && !direct(at.Channel)
	var all []string
	if err = s.db.InTx(ctx, func(tx sql.Tx) (err error) {
		if in, err = s.has(ctx, tx, at.Installation); err == nil && channel {
			all, err = everyone(ctx, tx, in)
		}
		return err
	}); err != nil {
		return in, nil, err
	}
	if channel {
		if tenant, _, err := s.whose(ctx, in, all, at.Channel); err != nil {
			return in, nil, err
		} else if tenant != tenantOf(ctx) {
			return in, nil, fmt.Errorf("%w: the channel is of another tenant", chatsurfaces.ErrNoPlace)
		}
	}
	token, err := s.open(ctx, in)
	if err != nil {
		return in, nil, err
	}
	return in, s.client(token), nil
}

func (s *surface) client(token string) *slackapi.Client {
	return slackapi.New(s.http, s.cfg.site(), token)
}

// count counts a call of the Web API.
func (s *surface) count(ctx context.Context, method string, err error) {
	outcome := "ok"
	if later := (*slackapi.Limited)(nil); errors.As(err, &later) {
		outcome = "limited"
	} else if err != nil {
		outcome = "failed"
	}
	s.calls.Record(ctx, 1, method, outcome)
}

// later is err in the words of the definition where Slack puts a call off.
func later(err error) error {
	if l := (*slackapi.Limited)(nil); errors.As(err, &l) {
		return &chatsurfaces.Later{After: l.After}
	}
	return err
}
