// SPDX-License-Identifier: Apache-2.0

// Package commandslack is the row command-slack of the optional bundle aiops-chatops-slack-cli: the command
// slack manifest (06-c3-chatops-oncall.md section 5.2; ADR-061 decision 40). It prints the manifest from
// which a customer makes an app of his own in his own workspace, whose tokens the row chat-surface-slack
// then has. It reads nothing and reaches nothing.
package commandslack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-slack"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return commands.Key.Of(c).Register(c, commands.Spec{Path: []string{"slack", "manifest"}, Summary: "Print the manifest of a Slack app for this site.",
			Flags: []commands.Flag{
				{Name: "name", Kind: commands.String, Value: "<name>", Default: "AIOps", Usage: "the name of the app in your workspace, 35 characters at most"},
				{Name: "public-url", Kind: commands.String, Value: "<url>", Usage: "the https address of the site for the browsers of your people, which signs them in for approvals; none leaves approvals to aiopsctl and the API"},
				{Name: "read-threads", Kind: commands.Bool, Usage: "let the app read the threads of channels that it is in"},
			}}, command{})
	},
})

// manifest is the form of the platform, as far as the app needs it.
type manifest struct {
	Display struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"display_information"`
	Features struct {
		Agent struct {
			Description string `json:"agent_description"`
		} `json:"agent_view"`
		Bot struct {
			Name   string `json:"display_name"`
			Online bool   `json:"always_online"`
		} `json:"bot_user"`
		Commands []slash `json:"slash_commands"`
	} `json:"features"`
	OAuth struct {
		Redirects []string `json:"redirect_urls,omitempty"`
		Scopes    struct {
			Bot  []string `json:"bot"`
			User []string `json:"user,omitempty"`
		} `json:"scopes"`
	} `json:"oauth_config"`
	Settings struct {
		Events struct {
			Bot []string `json:"bot_events"`
		} `json:"event_subscriptions"`
		Interactivity struct {
			Enabled bool `json:"is_enabled"`
		} `json:"interactivity"`
		Socket bool `json:"socket_mode_enabled"`
	} `json:"settings"`
}

type slash struct {
	Command     string `json:"command"`
	Description string `json:"description"`
	Hint        string `json:"usage_hint"`
	Escape      bool   `json:"should_escape"`
}

type command struct{}

// Run prints the manifest of an app in Socket Mode, the one mode of this release: the site opens the
// connection, and Slack needs no address of it.
func (command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := strings.TrimSpace(inv.Value("name"))
	if name == "" || len([]rune(name)) > 35 {
		return fmt.Errorf("%w: --name has 1 to 35 characters", commands.ErrUsage)
	}
	var m manifest
	m.Display.Name, m.Display.Description = name, "Asks the agents of your AIOps site, and shows its incidents and approvals."
	m.Features.Agent.Description = "Ask why something is slow or broken, follow an incident, and approve a change."
	m.Features.Bot.Name, m.Features.Bot.Online = name, true
	m.Features.Commands = []slash{{Command: "/aiops", Description: "Ask an agent, or act on an incident", Hint: "help"}}
	m.OAuth.Scopes.Bot = []string{"app_mentions:read", "channels:read", "chat:write", "chat:write.customize", "commands", "groups:read", "im:history", "im:write", "mpim:read", "users:read", "users:read.email"}
	if inv.Bool("read-threads") {
		m.OAuth.Scopes.Bot = append(m.OAuth.Scopes.Bot, "channels:history", "groups:history")
	}
	if site := inv.Value("public-url"); site != "" {
		u, err := url.Parse(site)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.TrimRight(u.Path, "/")+u.RawQuery+u.Fragment != "" {
			return fmt.Errorf("%w: --public-url is an https address with a host and no path", commands.ErrUsage)
		}
		m.OAuth.Redirects = []string{"https://" + u.Host + "/slack/link/slack"} // of the row identity-link-slack
		m.OAuth.Scopes.User = []string{"openid"}
	}
	m.Settings.Events.Bot = []string{"app_mention", "message.im", "app_home_opened", "agent_session_stopped", "agent_session_title_changed", "app_context_changed", "app_uninstalled", "tokens_revoked",
		"team_access_granted", "team_access_revoked"}
	m.Settings.Interactivity.Enabled, m.Settings.Socket = true, true
	e := json.NewEncoder(inv.Out)
	e.SetIndent("", "  ")
	_, said := fmt.Fprintln(inv.Err, "Make the app at https://api.slack.com/apps from this manifest and install it. Then make an app-level token with the scope connections:write, and put both tokens into the secrets of the row chat-surface-slack.")
	return errors.Join(e.Encode(m), said)
}
