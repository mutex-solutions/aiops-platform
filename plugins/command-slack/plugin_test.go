// SPDX-License-Identifier: Apache-2.0

package commandslack_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"slices"
	"strings"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-slack"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of
// plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(row.Plugin, nil), "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

func dispatch(t *testing.T, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root := kerneltest.New(t)
	rec, p := fake.New()
	kerneltest.Mount(root, p, row.Plugin)
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), append([]string{"slack", "manifest"}, argv...), commands.Streams{In: strings.NewReader(""), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

// The manifest has what the table of 06-c3-chatops-oncall.md section 5.2 has, and asks for no more: each
// scope is one that a person has to grant.
func TestManifest(t *testing.T) {
	type form struct {
		Features map[string]json.RawMessage `json:"features"`
		OAuth    struct {
			Redirects []string `json:"redirect_urls"`
			Scopes    struct{ Bot, User []string }
		} `json:"oauth_config"`
		Settings struct {
			Events struct {
				Bot []string `json:"bot_events"`
				URL string   `json:"request_url"`
			} `json:"event_subscriptions"`
			Socket bool `json:"socket_mode_enabled"`
		} `json:"settings"`
	}
	read := func(argv ...string) (f form) {
		t.Helper()
		code, out, errOut := dispatch(t, argv...)
		if err := json.Unmarshal([]byte(out), &f); code != 0 || err != nil {
			t.Fatalf("%v: exit %d, %v: %s%s", argv, code, err, out, errOut)
		}
		return f
	}
	f := read()
	bot := []string{"app_mentions:read", "channels:read", "chat:write", "chat:write.customize", "commands", "groups:read", "im:history", "im:write", "mpim:read", "users:read", "users:read.email"}
	if !slices.Equal(f.OAuth.Scopes.Bot, bot) || len(f.OAuth.Scopes.User)+len(f.OAuth.Redirects) != 0 {
		t.Errorf("the scopes are %+v", f.OAuth)
	}
	if !f.Settings.Socket || f.Settings.Events.URL != "" || len(f.Settings.Events.Bot) != 10 || !slices.Contains(f.Settings.Events.Bot, "agent_session_stopped") {
		t.Errorf("the settings are %+v", f.Settings)
	}
	if f.Features["agent_view"] == nil || f.Features["assistant_view"] != nil || strings.Count(string(f.Features["slash_commands"]), `"command"`) != 1 {
		t.Errorf("the features are %s", f.Features)
	}
	f = read("--read-threads", "--public-url", "https://aiops.example.com/", "--name", "Ops")
	if !slices.Equal(f.OAuth.Scopes.Bot, append(bot, "channels:history", "groups:history")) || !slices.Equal(f.OAuth.Redirects, []string{"https://aiops.example.com/slack/link/slack"}) || !slices.Equal(f.OAuth.Scopes.User, []string{"openid"}) {
		t.Errorf("with a sign-in and threads the scopes are %+v", f.OAuth)
	}
	for _, bad := range [][]string{{"--name", ""}, {"--name", strings.Repeat("x", 36)}, {"--public-url", "http://aiops.example.com"}, {"--public-url", "https://aiops.example.com/x"}, {"--mode", "events"}} {
		if code, out, _ := dispatch(t, bad...); code != 2 || out != "" {
			t.Errorf("%v: exit %d, %q", bad, code, out)
		}
	}
}
