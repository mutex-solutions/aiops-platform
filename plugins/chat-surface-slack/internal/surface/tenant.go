// SPDX-License-Identifier: Apache-2.0

package surface

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack/internal/slackapi"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// sharedKey is the key of a word of this package alone, a *bool: whether an envelope comes from a channel that
// is shared with another organisation. Slack says so beside the channel of an event, the definition has no
// field for it, and nil or nothing is what Slack did not say.
type sharedKey struct{}

// direct reports whether a channel is that of the direct messages of one person.
func direct(channel string) bool { return strings.HasPrefix(channel, "D") }

// talk reports whether a place is a conversation. A command has no thread, and a channel with none is no
// conversation but that of everybody there: what one person asks says nothing of what the next one gets.
func talk(at chatsurfaces.Place) bool { return at.Thread != "" || direct(at.Channel) }

// ResolveTenant reads who has the installation and to whom of them the channel is bound. A channel with no
// binding is of the owner, one that is bound by a tenant that is away of nobody, and a direct message of the
// tenant that the person chose. A channel that is shared with another organisation is of nobody unless its
// binding lets it be.
func (s *surface) ResolveTenant(ctx context.Context, in *chatsurfaces.InboundEnvelope, as chatsurfaces.As) (tenant string, err error) {
	err = s.within(ctx, func(ctx context.Context) error {
		var held installation
		var all, may []string
		var chosen string
		if err := s.cell.InTx(ctx, func(tx sql.Tx) error {
			var found bool
			var err error
			if held, found, err = find(ctx, tx, getInstall, ofInstallation{in.At.Installation}); err != nil {
				return err
			}
			if !found || held.Revoked != nil {
				return fmt.Errorf("%w: the installation is not known, or the app was removed from it", chatsurfaces.ErrDropped)
			}
			if may, err = tenantsOf(ctx, tx, held); err != nil {
				return err
			}
			if !direct(in.At.Channel) {
				all, err = everyone(ctx, tx, held)
				return err
			}
			l, _, err := find(ctx, tx, getLink, ofUser{held.ID, in.Person.ID})
			chosen = l.DM
			return err
		}); err != nil {
			return err
		}
		if direct(in.At.Channel) {
			if tenant = held.Owner; slices.Contains(may, chosen) {
				tenant = chosen
			}
			return nil
		}
		var b binding
		if tenant, b, err = s.whose(ctx, held, all, in.At.Channel); err != nil {
			return err
		}
		if !slices.Contains(may, tenant) {
			return fmt.Errorf("%w: the channel is bound by a tenant whose grant has ended", chatsurfaces.ErrDropped)
		}
		if _, err := as(ctx, tenant); err != nil || b.External {
			return err
		}
		if outside, err := s.shared(ctx, held, in.At); err != nil {
			return err
		} else if outside {
			return fmt.Errorf("%w: the channel is shared with another organisation, and no binding lets it be", chatsurfaces.ErrDropped)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return tenant, nil
}

// everyone returns the owner of the installation and each tenant that has, had or wants a grant of it.
func everyone(ctx context.Context, tx sql.Tx, in installation) ([]string, error) {
	held, err := sql.ExecList(ctx, tx, listGrantees, ofInstallation{in.ID})
	out := []string{in.Owner}
	for _, g := range held {
		if g.Tenant != in.Owner {
			out = append(out, g.Tenant)
		}
	}
	return out, err
}

// whose returns the tenant among all that a channel is of, with its binding: the one that has bound it,
// whether it is there now or not, and else the owner, with none. Each binding is read under a handle of the
// tenant that may have it, which is made for that and leaves this function with nothing.
//
// ponytail: a transaction for each tenant of the installation. Where a workspace has many of them, a table of
// the platform with the tenant of each channel is the cure.
func (s *surface) whose(ctx context.Context, in installation, all []string, channel string) (tenant string, b binding, err error) {
	for _, tenant := range all {
		h, err := s.mint.Mint(tenant)
		if err != nil {
			return "", b, err
		}
		under, found := tenants.With(ctx, h), false
		if err := s.db.InTx(under, func(tx sql.Tx) (err error) {
			b, found, err = find(under, tx, getChannel, ofChannel{in.ID, channel})
			return err
		}); err != nil || found {
			return tenant, b, err
		}
	}
	return in.Owner, b, nil
}

// asked is what Slack said of a channel, and until when that is good.
type asked struct {
	outside bool
	until   time.Time
}

const (
	good   = time.Minute // that what Slack said of a channel is taken for true
	unseen = "I cannot see this channel, so I do not know whether it is shared with another organisation, and nothing was done. Add me with /invite, or ask me in a direct message."
)

// shared reports whether the channel of an envelope is shared with another organisation. Slack says so with
// an event alone, and is asked for a command, a click and a form. In a channel that the app cannot see nobody
// knows, and only the person who is there hears why nothing happens.
func (s *surface) shared(ctx context.Context, in installation, at chatsurfaces.Place) (bool, error) {
	if said, _ := ctx.Value(sharedKey{}).(*bool); said != nil {
		return *said, nil
	}
	key, now := [2]string{in.ID, at.Channel}, s.clk.Now()
	s.mu.Lock()
	was := s.outside[key]
	s.mu.Unlock()
	if now.Before(was.until) {
		return was.outside, nil
	}
	token, err := s.open(ctx, in)
	if err != nil {
		return false, err
	}
	api := s.client(token)
	is, err := api.Shared(ctx, at.Channel)
	s.count(ctx, "conversations.info", err)
	if slackapi.Is(err, append(noChannel(), "missing_scope", "no_permission", "method_not_supported_for_channel_type")...) {
		if at.Back != "" {
			if err := s.answers(ctx, api, at.Back, true, &slackapi.Message{Text: unseen}); err != nil {
				s.log.WarnContext(ctx, "a person does not hear why nothing is done in a channel that the app cannot see", "error", err)
			}
		}
		return false, fmt.Errorf("%w: nobody knows whether the channel is shared with another organisation: %w", chatsurfaces.ErrDropped, err)
	}
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.outside, func(_ [2]string, a asked) bool { return !now.Before(a.until) })
	s.outside[key] = asked{is, now.Add(good)}
	return is, nil
}

// ours reports whether team is a workspace of the installation. Slack does not always say whose somebody
// is, and "" is taken for ours: a stranger is found out by users.info before there is a link.
func (s *surface) ours(ctx context.Context, in installation, team string) (is bool, err error) {
	if team == "" || team == in.Team {
		return true, nil
	}
	if !in.Org {
		return false, nil
	}
	err = s.cell.InTx(ctx, func(tx sql.Tx) error {
		held, err := sql.ExecList(ctx, tx, listWorkspace, ofInstallation{in.ID})
		is = slices.ContainsFunc(held, func(w workspace) bool { return w.Team == team && w.Revoked == nil })
		return err
	})
	return is, err
}

// lives keeps what Slack says of the app itself. An app that is removed has no token here any more. A
// workspace that its organisation adds or takes away is one more, or one less, of the installation.
func (s *surface) lives(ctx context.Context, a arrival) error {
	now := stored(s.clk.Now())
	return s.within(ctx, func(ctx context.Context) error {
		return s.cell.InTx(ctx, func(tx sql.Tx) error {
			held, found, err := find(ctx, tx, getInstall, ofInstallation{a.installation})
			if err != nil || !found {
				return err
			}
			switch a.life {
			case "app_uninstalled", "tokens_revoked":
				if a.life == "tokens_revoked" && !slices.Contains(a.names, held.Bot) {
					return nil // of a person, which this app does not hold
				}
				s.log.ErrorContext(ctx, "the Slack app was removed from the workspace, or its token was revoked: nothing comes or goes until it is installed again and the row has its new token", "installation", held.ID, "tenant", held.Owner)
				return change(ctx, tx, revokeInstall, revocation{ID: held.ID, Token: []byte{}, Revoked: &now})
			case "team_access_granted", "team_access_revoked":
				for _, team := range a.names {
					w := workspace{ID: held.ID, Team: team, Granted: now}
					if a.life == "team_access_revoked" {
						w.Revoked = &now
					}
					if err := change(ctx, tx, putWorkspace, w); err != nil {
						return err
					}
				}
			}
			return nil
		})
	})
}

// tenant is the command of that verb: it shows or keeps which tenant the direct messages of a person are
// for, one of those that have the installation.
func (s *surface) tenant(ctx context.Context, inv *chatsurfaces.Invocation) (reply *chatsurfaces.Reply, err error) {
	say := func(format string, a ...any) {
		reply = &chatsurfaces.Reply{Message: &chatsurfaces.OutboundMessage{Look: chatsurfaces.Notice, To: inv.Person.ID, Only: []string{inv.Person.ID}, Text: fmt.Sprintf(format, a...)}}
	}
	err = s.within(ctx, func(ctx context.Context) error {
		return s.db.InTx(ctx, func(tx sql.Tx) error {
			in, err := s.has(ctx, tx, inv.At.Installation)
			if err != nil {
				return err
			}
			all, err := tenantsOf(ctx, tx, in)
			if err != nil {
				return err
			}
			held, _, err := find(ctx, tx, getLink, ofUser{in.ID, inv.Person.ID})
			if err != nil {
				return err
			}
			want := strings.TrimSpace(inv.Text)
			if want == "" {
				if !slices.Contains(all, held.DM) {
					held.DM = in.Owner
				}
				say("Your direct messages are for the tenant %s.", held.DM)
				return nil
			}
			if !slices.Contains(all, want) {
				return &chatsurfaces.Refusal{Text: "This workspace has no such tenant."}
			}
			say("Your direct messages are for the tenant %s from now on.", want)
			return change(ctx, tx, keepTenant, userTenant{in.ID, inv.Person.ID, want})
		})
	})
	if err != nil {
		return nil, err
	}
	return reply, nil
}
