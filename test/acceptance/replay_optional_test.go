// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"io/fs"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/oncallreplay"
	"github.com/mutex-solutions/aiops-platform/internal/slackreplay"
	external "github.com/mutex-solutions/aiops-platform/plugins/on-call-provider-external"
)

// The far ends of the two optional providers that a map may bind (leg F3): the workspace and the engine in
// memory by which the plugins themselves are tested. No service of the world is asked.

// optional are the ids of the rows of the bundles that the map appends to the profile.
func (r *replay) optional() (rows []string) {
	r.Helper()
	for _, b := range r.m.Bundles {
		text, err := fs.ReadFile(dist.Shipped(), "bundles/"+b+"/bundle.yaml")
		r.check(err)
		for _, m := range regexp.MustCompile(`(?m)^    - (?:\{id: |id: )([a-z0-9-]+)`).FindAllStringSubmatch(string(text), -1) {
			rows = append(rows, m[1])
		}
	}
	if len(r.m.Bundles) > 0 && len(rows) == 0 {
		r.Fatalf("the bundles %q have no row", r.m.Bundles)
	}
	return rows
}

// workspace is the chat of the site. Its users are the operator and the approver.
type workspace struct {
	r *replay
	*slackreplay.Slack
	clicks int
}

const channel = "C0ALARM"

func newWorkspace(r *replay) *workspace {
	w := &workspace{r: r, Slack: slackreplay.New(r)}
	for _, who := range []string{operator, approver} {
		w.Knows(user(who), slackreplay.User{Mail: who + "@example.com"})
	}
	return w
}

func user(who string) string { return "U" + strings.ToUpper(who) }

func (w *workspace) far() map[string]string {
	return map[string]string{"address": w.URL(), "channel": channel, "app": slackreplay.AppToken, "bot": slackreplay.BotToken}
}

// signsIn makes the link of a person one that a sign-in proved, as an approval asks for. The sign-in itself, at
// the issuer of the site and at the chat service, is in the tests of the row that links.
func (w *workspace) signsIn(t *testing.T, who string) {
	t.Helper()
	if _, err := smokeboot.Column(t.Context(), w.r.db, `WITH made AS (INSERT INTO chat_surface_slack.user_link VALUES ('`+slackreplay.Installation+`', '`+user(who)+`', '`+w.r.people.Subject("default", who+"@example.com")+`', 'oidc', true, '', '', now())
		ON CONFLICT (installation_id, slack_user_id) DO UPDATE SET link_method = 'oidc', verified_for_approvals = true RETURNING slack_user_id) SELECT slack_user_id FROM made`); err != nil {
		t.Fatal(err)
	}
}

func (w *workspace) says() (out []said) {
	for _, m := range w.Messages() {
		s := said{at: m.TS, thread: m.Thread, only: m.Only, text: m.Text}
		for _, b := range m.Buttons {
			s.buttons = append(s.buttons, b.Label)
		}
		out = append(out, s)
	}
	return out
}

func (w *workspace) presses(t *testing.T, who string, in said, label string) {
	t.Helper()
	for _, m := range w.Messages() {
		i := slices.IndexFunc(m.Buttons, func(b slackreplay.Button) bool { return b.Label == label })
		if m.TS != in.at || i < 0 {
			continue
		}
		w.clicks++
		at := time.Unix(int64(w.clicks), 0).UTC().Format("150405") + ".1"
		if !w.Send("interactive", "click-"+at, slackreplay.Click(user(who), at, m, m.Buttons[i]), 3*time.Second) {
			t.Fatalf("the click of %s on %s is not acknowledged within three seconds", who, label)
		}
		return
	}
	t.Fatalf("no button %q is on %+v", label, in)
}

// engine is the on-call engine of the site, with one service whose policy asks one person after the other.
type engine struct{ *oncallreplay.Engine }

const (
	policy  = "11111111-1111-4111-8111-111111111111"
	monitor = "22222222-2222-4222-8222-222222222222"
	direct  = "33333333-3333-4333-8333-333333333333"
)

func newEngine(r *replay) *engine {
	e := &engine{oncallreplay.New(r, external.Document)}
	e.Pager(policy, onDuty)
	for _, id := range []string{monitor, direct} {
		e.Watches(id, oncallreplay.Monitor{Href: "https://oncall.example.com/api/v2/heartbeat/" + id, Minutes: 10})
	}
	return e
}

func (e *engine) far() map[string]string {
	return map[string]string{"address": e.URL(), "monitor": monitor, "direct": direct, "key": oncallreplay.Key}
}

func (e *engine) policy() string { return policy }

func (e *engine) alerts(incident string) (out []alert) {
	for _, a := range e.Alerts() {
		if a.Mark == "default/"+incident {
			out = append(out, alert{asked: a.Rang, answered: a.Status == oncallreplay.Acknowledged, over: a.Status == oncallreplay.Closed})
		}
	}
	return out
}

func (e *engine) lapses(incident string) { e.Lapse("default/" + incident) }
func (e *engine) answers(incident, who string) {
	e.Answer("default/"+incident, oncallreplay.Acknowledged, who, "Web")
}

// TestLegF3 is leg F3 on the release binary: the steps of leg A that an optional provider serves, each with
// the map of its provider.
func TestLegF3(t *testing.T) {
	for name, script := range map[string]func(*leg, *replay){
		"chat":    func(x *leg, r *replay) { inAThread(x, r.chat) },
		"on-call": func(x *leg, r *replay) { onCall(x, r.pager, r.beside) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel() // each waits five minutes for its first signing key
			m, err := Read(filepath.Join("providers", name+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			r := newReplay(t, m, "self-host-full")
			script(&leg{T: t, name: "F3", estate: r, m: m, where: name, strict: true}, r)
		})
	}
}

// beside has what the script calls the workload be another one from now on.
func (r *replay) beside(name string) {
	l := r.play.Workload.Labels
	l["workload"] = name
}

// TestAMapOfAnOptionalProvider: each map of an optional provider is the default one but for the role that the
// provider has and its bundle, which no shipped profile lists (leg F3).
func TestAMapOfAnOptionalProvider(t *testing.T) {
	whole, err := Read(filepath.Join("providers", "default.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, role := range map[string]Role{"chat": Chat, "on-call": OnCall} {
		m, err := Read(filepath.Join("providers", name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range Roles() {
			if (m.Rows[x] != whole.Rows[x]) != (x == role) {
				t.Errorf("%s has the row %q for the role %s, and the default map %q", name, m.Rows[x], x, whole.Rows[x])
			}
		}
		r := &replay{TB: t, m: m}
		if !slices.Contains(r.optional(), m.Rows[role]) {
			t.Errorf("the bundles %q of %s do not have the row %s", m.Bundles, name, m.Rows[role])
		}
		profiles, err := fs.Glob(dist.Shipped(), "profiles/*/profile.yaml")
		if err != nil || len(profiles) < 6 {
			t.Fatalf("the profiles are %q, %v", profiles, err)
		}
		for _, p := range profiles {
			text, err := fs.ReadFile(dist.Shipped(), p)
			r.check(err)
			for _, b := range m.Bundles {
				if strings.Contains(string(text), b) {
					t.Errorf("%s lists %s", p, b)
				}
			}
		}
	}
}

// puts makes a request that has to be answered with no content.
func (x *leg) puts(t *testing.T, who, route, body string) {
	t.Helper()
	if code, text := x.ask(t, who, route, body); code != http.StatusNoContent {
		t.Fatalf("%s = %d %s", route, code, text)
	}
}
