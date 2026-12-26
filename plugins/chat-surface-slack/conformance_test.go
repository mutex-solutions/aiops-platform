// SPDX-License-Identifier: Apache-2.0

package chatsurfaceslack_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/slackreplay"
	chatsurfaceslack "github.com/mutex-solutions/aiops-platform/plugins/chat-surface-slack"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The channels of the workspace: two that somebody talks in, and those of the pillar incident.
const (
	ofAcme, ofGlobex     = "C0ACME", "C0GLOBEX"
	acmeAlarm, globAlarm = "C0ACMEALARM", "C0GLOBALARM"
)

// site is one process with the row over its schema on PostgreSQL, a workspace of Slack in memory, and the
// fakes of the other definitions. The installation is acme's, and globex has a grant and two channels.
type site struct {
	*testing.T
	root    *kernel.Root
	row     *kernel.Fiber
	slack   *slackreplay.Slack
	clock   *clockfake.Clock
	tenants *tenantsfake.Fake
	driver  driver.Driver   // of the role of the row
	around  []kernel.Plugin // what outlives a process
}

// exec and column reach the tables as the row does, for one tenant.
func (s *site) exec(tenant, query string, args ...any) {
	s.Helper()
	ctx := tenantsfake.As(s.Context(), tenant)
	if err := s.driver.InTx(ctx, func(tx sql.Tx) error {
		return s.driver.As(tx, func(ctx context.Context) error { _, err := s.driver.Pgx(tx).Exec(ctx, query, args...); return err })
	}); err != nil {
		s.Fatal(err)
	}
}

func (s *site) column(tenant, query string, args ...any) string {
	s.Helper()
	var out []string
	ctx := tenantsfake.As(s.Context(), tenant)
	if err := s.driver.InTx(ctx, func(tx sql.Tx) error {
		return s.driver.As(tx, func(ctx context.Context) error {
			rows, err := s.driver.Pgx(tx).Query(ctx, query, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var v string
				if err := rows.Scan(&v); err != nil {
					return err
				}
				out = append(out, v)
			}
			return rows.Err()
		})
	}); err != nil {
		s.Fatal(err)
	}
	return strings.Join(out, "; ")
}

func config(slack *slackreplay.Slack, change map[string]any) map[string]any {
	cfg := map[string]any{"appToken": slackreplay.AppToken, "botToken": slackreplay.BotToken, "url": slack.URL(), "tenant": "acme", "pace": "1ms",
		"channels": []any{map[string]any{"id": acmeAlarm, "pillar": "incident"}}}
	for k, v := range change {
		cfg[k] = v
	}
	return cfg
}

// newSite makes what a process of the site stands on.
func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, slack: slackreplay.New(t)}
	db := sqlfake.For(t, chatsurfaceslack.Plugin)
	kerneltest.Mount(kerneltest.New(t), db.Plugin, kernel.Define(kernel.Plugin{ID: "aiops-test/tables", Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error { s.driver = driver.DriverKey.Of(c); return nil }}))
	var clk, people kernel.Plugin
	s.clock, clk = clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	s.tenants, people = tenantsfake.New()
	comp, rows := compositionfake.New()
	var g composition.Generation
	g.Scope = composition.ScopeProcess
	for _, id := range []string{"incident", "change"} {
		g.Rows = append(g.Rows, composition.Row{ID: harnesses.PillarRow(id), State: kernel.Active})
	}
	comp.Commit(g)
	_, store := kvfake.NewWith(s.clock.Now)
	_, keks := kekfake.New()
	_, dial := dialerfake.New()
	_, chain := auditfake.New()
	s.around = []kernel.Plugin{db.Plugin, clk, people, rows, store, keks, dial, chain}
	return s
}

// starts mounts everything but a dispatcher, for which the row waits.
func (s *site) starts(change map[string]any) {
	s.Helper()
	s.root = kerneltest.New(s.T)
	kerneltest.Mount(s.root, s.around...)
	s.row = s.root.Plugin(chatsurfaceslack.Plugin, config(s.slack, change))
}

// dispatched is a process with the recording dispatcher, over which the tests see what the row gives out,
// once the connection stands.
func dispatched(s *site, change map[string]any) *fake.Fake {
	s.Helper()
	before := s.slack.Opened()
	s.starts(change)
	rec, p := fake.New()
	kerneltest.Mount(s.root, p)
	if err := s.row.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.until("the connection", func() bool { return s.slack.Opened() > before })
	return rec
}

// shares gives globex a grant of the installation and two channels of it.
func (s *site) shares() {
	s.Helper()
	s.exec("globex", `INSERT INTO chat_surface_slack.installation_grant VALUES ($1, 'globex', 'approved', 'olga', 'alice', now())`, slackreplay.Installation)
	s.exec("globex", `INSERT INTO chat_surface_slack.channel_binding VALUES ('globex', $1, $2, 'change', false), ('globex', $1, $3, 'incident', false)`, slackreplay.Installation, ofGlobex, globAlarm)
}

// ends disposes the process.
func (s *site) ends() {
	s.Helper()
	if err := s.root.Close(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.until("the end of the connection", func() bool { return !s.slack.Connected() })
}

func (s *site) until(what string, is func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("not within 20 s: %s", what)
		}
	}
}

// The suite runs on the row itself: what it receives comes over Socket Mode, and what it posts is read in
// the workspace.
func TestConformance(t *testing.T) { conformance.Run(t, MountChatsurfaces) }

// MountChatsurfaces is the mount that step 5 of plugin check looks up by its name.
func MountChatsurfaces(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t)
	dispatched(s, nil) // a process before this one made the installation
	s.shares()
	s.ends()
	s.starts(nil)
	n := 0
	return conformance.Contribution(s.row, conformance.Far{
		At: func(tenant, thread string) chatsurfaces.Place {
			channel := map[string]string{"acme": ofAcme, "globex": ofGlobex}[tenant]
			return chatsurfaces.Place{Installation: slackreplay.Installation, Channel: channel, Thread: thread}
		},
		Bound: func(tenant string) chatsurfaces.Place {
			return chatsurfaces.Place{Installation: slackreplay.Installation, Channel: map[string]string{"acme": acmeAlarm, "globex": globAlarm}[tenant]}
		},
		Deliver: func(t *testing.T, in chatsurfaces.InboundEnvelope, forged bool) conformance.Ack {
			if forged { // the row opens the connection itself, and nobody else has a way in
				return conformance.Ack{}
			}
			n++
			kind, payload := sent(in)
			ok := s.slack.Send(kind, fmt.Sprint("envelope-", n), payload, 2*time.Second)
			return conformance.Ack{OK: ok, NoRetry: ok}
		},
		Messages: func() (out []conformance.Message) {
			for _, m := range s.slack.Messages() {
				got := conformance.Message{Ref: chatsurfaces.MessageRef{At: chatsurfaces.Place{Installation: slackreplay.Installation, Channel: m.Channel, Thread: m.Thread}, ID: m.TS}, Text: m.Text}
				for _, b := range m.Buttons {
					got.Text += b.Label + "\n"
				}
				if m.Only != "" {
					got.Only = []string{m.Only}
				}
				out = append(out, got)
			}
			return out
		},
	}), s.root
}

// sent is an envelope in the form of Slack.
func sent(in chatsurfaces.InboundEnvelope) (kind string, payload map[string]any) {
	team := slackreplay.Team
	if in.At.Installation != slackreplay.Installation {
		team = "T0GONE"
	}
	whose := team
	if in.Person.External {
		whose = "T0OTHER"
	}
	switch in.Kind {
	case chatsurfaces.Typed:
		return "slash_commands", map[string]any{"command": "/aiops", "api_app_id": slackreplay.App, "team_id": team, "user_id": in.Person.ID, "channel_id": in.At.Channel, "thread_ts": in.At.Thread,
			"text": in.Verb + " " + in.Text, "is_enterprise_install": "false"}
	case chatsurfaces.Click:
		payload = slackreplay.Click(in.Person.ID, in.Key, slackreplay.Message{Channel: in.At.Channel, TS: in.Message.ID, Thread: in.At.Thread}, slackreplay.Button{ID: in.Verb + "#0", Value: in.Ref})
		payload["user"] = map[string]any{"id": in.Person.ID, "team_id": whose}
		return "interactive", payload
	case chatsurfaces.Stop:
		return "events_api", slackreplay.Event(in.Key, map[string]any{"type": "agent_session_stopped", "channel": in.At.Channel, "thread_ts": in.At.Thread, "user": in.Person.ID, "event_ts": "1.1"})
	}
	payload = slackreplay.Event(in.Key, map[string]any{"type": "app_mention", "channel": in.At.Channel, "thread_ts": in.At.Thread, "ts": "1760000001.000100", "user": in.Person.ID, "user_team": whose,
		"text": strings.TrimSpace("<@" + slackreplay.Bot + "> " + in.Pillar + " " + in.Text)})
	payload["authorizations"].([]any)[0].(map[string]any)["team_id"] = team
	return "events_api", payload
}
