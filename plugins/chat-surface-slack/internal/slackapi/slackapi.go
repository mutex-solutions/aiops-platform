// SPDX-License-Identifier: Apache-2.0

// Package slackapi is what the surface needs of the Slack platform, over slack-go: the one package that
// imports it, so another library is a change of this package alone (06-c3-chatops-oncall.md section 2,
// webapi). This file has the calls of the Web API, blocks.go what a message looks like, and socket.go the
// connection of Socket Mode.
//
// No error holds a token, an address that Slack made for one answer, or a text of a message.
package slackapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/slack-go/slack"
)

// Client calls the Web API with the bot token of one installation.
type Client struct {
	api *slack.Client
	raw string
}

// New returns a client that reaches the site, such as https://slack.com, by hc.
func New(hc *http.Client, site, token string) *Client {
	base := strings.TrimRight(site, "/") + "/api/"
	return &Client{api: slack.New(token, slack.OptionHTTPClient(hc), slack.OptionAPIURL(base), silent()), raw: base}
}

// silent keeps slack-go from writing to the standard error of the process.
func silent() slack.Option { return slack.OptionLog(log.New(io.Discard, "", 0)) }

// Limited says that Slack takes no call of the kind before After.
type Limited struct{ After time.Duration }

func (l *Limited) Error() string { return fmt.Sprintf("slack: too many calls, wait %s", l.After) }

// Refused is an answer of Slack that is an error: Code is its word for it, such as not_in_channel.
type Refused struct{ Code string }

func (r *Refused) Error() string { return "slack: " + r.Code }

// Is reports whether err is a refusal with one of the codes.
func Is(err error, codes ...string) bool {
	var r *Refused
	return errors.As(err, &r) && slices.Contains(codes, r.Code)
}

// said is err with no address in it, since one may be a credential.
func said(err error) error {
	var refused slack.SlackErrorResponse
	var limited *slack.RateLimitedError
	var status slack.StatusCodeError
	var at *url.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &limited):
		return &Limited{max(limited.RetryAfter, time.Second)}
	case errors.As(err, &refused):
		return &Refused{refused.Err}
	case errors.As(err, &status):
		return fmt.Errorf("slack: the answer has the status %d", status.Code)
	case errors.As(err, &at):
		return fmt.Errorf("slack: %w", at.Err)
	}
	return fmt.Errorf("slack: %w", err)
}

// Identity is whose token a client has.
type Identity struct {
	App, Enterprise, Team, Bot string // ids; Team is "" for an app that a whole organisation has
	Org                        bool
}

// Identity asks Slack whose token it is.
func (c *Client) Identity(ctx context.Context) (Identity, error) {
	who, err := c.api.AuthTestContext(ctx)
	if err != nil {
		return Identity{}, said(err)
	}
	bot, err := c.api.GetBotInfoContext(ctx, slack.GetBotInfoParameters{Bot: who.BotID})
	if err != nil {
		return Identity{}, said(err)
	}
	id := Identity{App: bot.AppID, Enterprise: who.EnterpriseID, Team: who.TeamID, Bot: who.UserID}
	if id.App == "" || id.Team == "" || id.Bot == "" {
		return Identity{}, errors.New("slack: the token is of no bot of an app")
	}
	if strings.HasPrefix(id.Team, "E") { // an organisation stands in the place of the workspace
		id.Enterprise, id.Team, id.Org = cmp.Or(id.Enterprise, id.Team), "", true
	}
	return id, nil
}

// Teams returns the workspaces that an organisation has approved the app for.
func (c *Client) Teams(ctx context.Context) (out []string, err error) {
	for cursor := ""; ; {
		teams, next, err := c.api.ListTeamsContext(ctx, slack.ListTeamsParameters{Cursor: cursor})
		if err != nil {
			return nil, said(err)
		}
		for _, t := range teams {
			out = append(out, t.ID)
		}
		if cursor = next; cursor == "" {
			return out, nil
		}
	}
}

// Person is what Slack knows of somebody. Known is false for a bot, for one who has left, and for a
// stranger, who is of another organisation.
type Person struct {
	Team, Mail string
	Known      bool
}

// Person returns what Slack knows of the user id.
func (c *Client) Person(ctx context.Context, id string) (Person, error) {
	u, err := c.api.GetUserInfoContext(ctx, id)
	if Is(said(err), "user_not_found", "user_not_visible") {
		return Person{}, nil
	}
	if err != nil {
		return Person{}, said(err)
	}
	return Person{Team: u.TeamID, Mail: u.Profile.Email, Known: !u.IsBot && !u.IsWorkflowBot && !u.Deleted && !u.IsStranger}, nil
}

// Direct returns the channel of the direct messages with the user.
func (c *Client) Direct(ctx context.Context, user string) (string, error) {
	ch, _, _, err := c.api.OpenConversationContext(ctx, &slack.OpenConversationParameters{Users: []string{user}, ReturnIM: true})
	if err != nil {
		return "", said(err)
	}
	return ch.ID, nil
}

// Shared reports whether a channel is shared with another organisation.
func (c *Client) Shared(ctx context.Context, channel string) (bool, error) {
	ch, err := c.api.GetConversationInfoContext(ctx, &slack.GetConversationInfoInput{ChannelID: channel})
	if err != nil {
		return false, said(err)
	}
	return ch.IsExtShared, nil
}

// At is where a message goes: a channel, and the thread there, "" for none. Team is the workspace that the
// app of an organisation means by it, "" for an app of one workspace.
type At struct{ Channel, Thread, Team string }

// options are the options of a call of method, m with it. slack-go has none for the workspace.
func (c *Client) options(method string, at At, m *Message) []slack.MsgOption {
	out := m.options()
	if at.Thread != "" && method != "chat.update" {
		out = append(out, slack.MsgOptionTS(at.Thread))
	}
	if at.Team != "" {
		out = append(out, slack.UnsafeMsgOptionEndpoint(c.raw+method, func(v url.Values) { v.Set("client_context_team_id", at.Team) }))
	}
	return out
}

// Post posts m and returns the id of the message.
func (c *Client) Post(ctx context.Context, at At, m *Message) (ts string, err error) {
	_, ts, err = c.api.PostMessageContext(ctx, at.Channel, c.options("chat.postMessage", at, m)...)
	return ts, said(err)
}

// Whisper posts m for the user alone.
func (c *Client) Whisper(ctx context.Context, at At, user string, m *Message) (ts string, err error) {
	ts, err = c.api.PostEphemeralContext(ctx, at.Channel, user, c.options("chat.postEphemeral", at, m)...)
	return ts, said(err)
}

// Update puts m in the place of the message ts.
func (c *Client) Update(ctx context.Context, at At, ts string, m *Message) error {
	_, _, _, err := c.api.UpdateMessageContext(ctx, at.Channel, ts, c.options("chat.update", at, m)...)
	return said(err)
}

// Answer posts m by the address that Slack gave with a command or a click, which reaches a channel that the
// app is not in. alone shows it to the person of that command alone.
func (c *Client) Answer(ctx context.Context, address string, alone bool, m *Message) error {
	kind := slack.ResponseTypeInChannel
	if alone {
		kind = slack.ResponseTypeEphemeral
	}
	_, _, err := c.api.PostMessageContext(ctx, "", append(m.options(), slack.MsgOptionResponseURL(address, kind))...)
	return said(err)
}

// Start opens a message that grows and is for the user, a member of team. Grow adds to it, and Stop ends it.
func (c *Client) Start(ctx context.Context, at At, user, team, as, text string) (ts string, err error) {
	out := []slack.MsgOption{slack.MsgOptionTS(at.Thread), slack.MsgOptionRecipientUserID(user), slack.MsgOptionRecipientTeamID(team), slack.MsgOptionMarkdownText(calm(text))}
	if as != "" {
		out = append(out, slack.MsgOptionUsername(as))
	}
	_, ts, err = c.api.StartStreamContext(ctx, at.Channel, out...)
	return ts, said(err)
}

// Grow adds text to the message ts that Start opened.
func (c *Client) Grow(ctx context.Context, channel, ts, text string) error {
	_, _, err := c.api.AppendStreamContext(ctx, channel, ts, slack.MsgOptionMarkdownText(calm(text)))
	return said(err)
}

// Stop ends the message ts that Start opened.
func (c *Client) Stop(ctx context.Context, channel, ts string) error {
	_, _, err := c.api.StopStreamContext(ctx, channel, ts)
	return said(err)
}

// Status shows the state of the conversation at a thread, which the user began, and names a new one.
func (c *Client) Status(ctx context.Context, at At, state, user, title string) error {
	_, err := c.api.SetAgentSessionStatusContext(ctx, slack.AgentSessionSetStatusParameters{Status: state, ChannelID: at.Channel, ThreadTS: at.Thread, InitiatorUserID: user, Title: title})
	return said(err)
}

// Rename names the conversation at a thread.
func (c *Client) Rename(ctx context.Context, at At, title string) error {
	_, err := c.api.RenameAgentSessionContext(ctx, slack.AgentSessionRenameParameters{Title: title, ChannelID: at.Channel, ThreadTS: at.Thread})
	return said(err)
}

// Input is one line of a form.
type Input struct {
	Name     string `json:"n"`
	Label    string `json:"l"`
	Optional bool   `json:"o,omitempty"`
}

// OpenForm shows a form to the person of a click, whose trigger is good for three seconds. note comes back
// with what the person typed.
func (c *Client) OpenForm(ctx context.Context, trigger, title, note string, lines []Input) error {
	form := slack.ModalViewRequest{Type: slack.VTModal, Title: plain(cut(title, 24)), Submit: plain("Send"), Close: plain("Cancel"), PrivateMetadata: note}
	for _, l := range lines {
		in := slack.NewInputBlock(l.Name, plain(cut(l.Label, 2000)), nil, slack.NewPlainTextInputBlockElement(nil, l.Name))
		in.Optional = l.Optional
		form.Blocks.BlockSet = append(form.Blocks.BlockSet, in)
	}
	_, err := c.api.OpenViewContext(ctx, trigger, form)
	return said(err)
}
