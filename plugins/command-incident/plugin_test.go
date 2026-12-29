// SPDX-License-Identifier: Apache-2.0

package commandincident_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-incident"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "the-token-of-a-person"

// api is a site that answers as casefile does, and keeps what it was asked. TestIncidentsOnDSN of
// cmd/aiopsctl/smokeboot runs the commands against the routes themselves.
type api struct {
	srv *httptest.Server

	mu    sync.Mutex
	asked []string // the method, the path with its query, and the body
	fail  func(http.ResponseWriter)
}

func newAPI(t *testing.T) *api {
	t.Helper()
	a := &api{}
	key, err := entity.Parse("service:prod/shop/cart")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	in := incidents.Record{Incident: incidents.Incident{ID: "i1", Key: key}, State: incidents.Open, Title: "HostDown\x1b[2K on cart", Summary: "Every request fails", Pillar: "incident", Priority: "P2", Basis: "down, criticality high", Total: 3, Firing: 2, Opened: at}
	whole := in
	for _, name := range []string{"HostDown", "DiskFull", "Slow"} {
		whole.Members = append(whole.Members, incidents.Alert{Fingerprint: name, Name: name, Firing: name != "Slow", Joined: at})
	}
	whole.Runs = []incidents.Run{{ID: "run-1", State: incidents.RunIncomplete, By: "amy", Flags: []string{"incomplete"}, Text: "It is the disk.", Started: at, AlertsAfter: 2}}
	mux := http.NewServeMux()
	answer := func(code int, v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			if v != nil {
				_ = json.NewEncoder(w).Encode(v)
			}
		}
	}
	mux.HandleFunc("GET /v1/incidents", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") != "" {
			answer(200, map[string]any{"incidents": []any{}})(w, r)
			return
		}
		answer(200, map[string]any{"incidents": []any{in}})(w, r)
	})
	mux.HandleFunc("GET /v1/incidents/{id}", answer(200, whole))
	analysed, half := whole, 0.5
	rca, _ := json.Marshal(incidents.RCA{Summary: "The cart is down.", Cause: "Its disk is full\x1b[2K [r1].", RootCause: incidents.Named{Kind: "service"}, Reference: key, SuspectChangeID: "c-1", SuspectListed: true, Confidence: &half,
		Evidence: []incidents.Evidence{{Result: "r1", Shows: "No space is left.", Found: true, Tool: "tool-logs-query", Query: `{app="cart"}`}, {Result: "r9", Shows: "It says so."}}, FollowUps: []string{"Clear the disk."}})
	analysed.Runs = []incidents.Run{{ID: "run-1", State: incidents.RunComplete, Contract: incidents.RCAv1, Text: string(rca), RCA: rca}}
	mux.HandleFunc("GET /v1/incidents/analysed", answer(200, analysed))
	for _, x := range []struct {
		incident, suspect string
		listed            bool
	}{
		{"external", "ext-1", true},
		{"missing", "ext-missing", true},
		{"unlisted", "ext-1", false},
	} {
		r := analysed
		r.Runs = slices.Clone(analysed.Runs)
		r.Runs[0].RCA, _ = json.Marshal(incidents.RCA{Summary: "The cart is down.", Cause: "Check the rollout.", SuspectChangeID: x.suspect, SuspectListed: x.listed})
		mux.HandleFunc("GET /v1/incidents/"+x.incident, answer(200, r))
	}
	mux.HandleFunc("GET /v1/changes/ext-1", answer(200, map[string]any{
		"id": "ext-1", "source": "argocd", "outcome": "synced", "app": "checkout-prod", "revision": "8f3b2d1",
		"targets": []string{"workload:prod/shop/Deployment/web"}, "at": "2026-01-02T03:55:00+01:00",
	}))
	mux.HandleFunc("GET /v1/incidents/{id}/timeline", func(w http.ResponseWriter, r *http.Request) {
		all := []incidents.Entry{{Seq: 1, At: at, Kind: incidents.TopicOpened, Rule: "open", Text: "The incident opens"}, {Seq: 2, At: at, Kind: incidents.KindRequested, Actor: "amy", Text: "A person asks for an investigation"}}
		if r.URL.Query().Get("after") != "0" {
			all = nil
		}
		answer(200, map[string]any{"entries": all})(w, r)
	})
	mux.HandleFunc("POST /v1/incidents/{id}/ack", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /v1/incidents/{act}", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.PathValue("act"), ":investigate") {
			answer(202, incidents.Run{ID: "run-2", State: incidents.RunWaiting})(w, r)
			return
		}
		w.WriteHeader(204)
	})
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		a.asked = append(a.asked, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(401)
		} else if a.fail != nil {
			a.fail(w)
		} else {
			mux.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *api) seen() []string { a.mu.Lock(); defer a.mu.Unlock(); return slices.Clone(a.asked) }

// mountRow mounts the row, with the config cfg, and a dialer that reaches a.
func mountRow(t *testing.T, a *api, cfg map[string]any) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	dials, p := dialerfake.New()
	dials.Route("site.example:443", strings.TrimPrefix(a.srv.URL, "http://"))
	kerneltest.Mount(root, p)
	return root, root.Plugin(row.Plugin, cfg)
}

func tokenFile(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of
// plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	a := newAPI(t)
	root, f := mountRow(t, a, map[string]any{"url": a.srv.URL, "tokenFile": tokenFile(t, secret+"\n")})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// dispatch runs argv on the row with the config cfg and the environment env.
func dispatch(t *testing.T, a *api, cfg map[string]any, env map[string]string, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, a, cfg)
	rec, p := fake.New()
	rec.Env = env
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{In: strings.NewReader(""), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

func at(a *api) map[string]string {
	return map[string]string{"AIOPS_API_URL": a.srv.URL, "AIOPS_API_TOKEN": secret}
}

// A model answers with the object that it was asked for, and a person reads words.
func TestAnAnalysisIsShownInWords(t *testing.T) {
	a := newAPI(t)
	code, out, errOut := dispatch(t, a, nil, at(a), "incident", "show", "analysed")
	want := `investigation run-1 is complete

The cart is down.

cause
Its disk is full\uFFFD[2K [r1].

root cause  service:prod/shop/cart
suspect     c-1
confidence  0.50, by the word of the model

evidence, 2
  [r1] No space is left.
      tool-logs-query: {app="cart"}
  [r9] It says so.
      the run has no such result

next
  - Clear the disk.
`
	if want = strings.ReplaceAll(want, `\uFFFD`, "\uFFFD"); code != 0 || !strings.HasSuffix(out, want) {
		t.Errorf("exit %d, %q, and the incident is shown as\n%s\nwant its end\n%s", code, errOut, out, want)
	}
}

func TestIncidentShowReportsOnlyAListedExternalSuspect(t *testing.T) {
	const details = `suspect     ext-1
  source    argocd
  outcome   synced
  app       checkout-prod
  revision  8f3b2d1
  at        2026-01-02T02:55:00Z
  target    workload:prod/shop/Deployment/web
`
	for _, x := range []struct {
		incident, want, absent, lookup string
	}{
		{"external", details, "", "GET /v1/changes/ext-1"},
		{"missing", "suspect     ext-missing\n\nevidence, 0\n", "checkout-prod", "GET /v1/changes/ext-missing"},
		{"unlisted", "root cause  unknown\n\nevidence, 0\n", "suspect", ""},
		{"analysed", "suspect     c-1\n", "checkout-prod", ""},
	} {
		t.Run(x.incident, func(t *testing.T) {
			a := newAPI(t)
			code, out, errOut := dispatch(t, a, nil, at(a), "incident", "show", x.incident)
			requests := []string{"GET /v1/incidents/" + x.incident}
			if x.lookup != "" {
				requests = append(requests, x.lookup)
			}
			if code != 0 || errOut != "" || !strings.Contains(out, x.want) || (x.absent != "" && strings.Contains(out, x.absent)) || !slices.Equal(a.seen(), requests) {
				t.Errorf("exit %d, stderr %q, requests %q; got\n%swant %q without %q", code, errOut, a.seen(), out, x.want, x.absent)
			}
		})
	}
}

// Each step of a person reaches its route, and what a sender wrote changes no terminal.
func TestTheRequestsOfTheCommands(t *testing.T) {
	for _, c := range []struct {
		argv  []string
		asked []string
		out   string
	}{
		{[]string{"list"}, []string{"GET /v1/incidents?after=&limit=100&open=true&state="}, "HostDown\uFFFD[2K on cart"},
		{[]string{"list", "--all", "--limit", "1"}, []string{"GET /v1/incidents?after=&limit=1&state="}, "2 of 3"},
		{[]string{"list", "--state", "escalated"}, []string{"GET /v1/incidents?after=&limit=100&state=escalated"}, "P2"},
		{[]string{"show", "i1"}, []string{"GET /v1/incidents/i1"}, "2 alerts and 0 changes arrived after this analysis started and are not accounted for.\nTo investigate again"},
		{[]string{"timeline", "i1"}, []string{"GET /v1/incidents/i1/timeline?after=0", "GET /v1/incidents/i1/timeline?after=2"}, "The incident opens [open]\n"},
		{[]string{"investigate", "i1"}, []string{"POST /v1/incidents/i1:investigate"}, "run-2\n"},
		{[]string{"ack", "i1"}, []string{`POST /v1/incidents/i1/ack`}, ""},
		{[]string{"resolve", "i1", "--fix", "the cache"}, []string{`POST /v1/incidents/i1:resolve {"fix":"the cache"}`}, ""},
		{[]string{"merge", "i1", "--into", "i2"}, []string{`POST /v1/incidents/i1:merge {"into":"i2"}`}, ""},
		{[]string{"rate", "i1", "wrong", "--fix", "it was the cache"}, []string{`POST /v1/incidents/i1:feedback {"fix":"it was the cache","rating":"wrong"}`}, ""},
	} {
		a := newAPI(t)
		code, out, errOut := dispatch(t, a, nil, at(a), append([]string{"incident"}, c.argv...)...)
		if code != 0 || !strings.Contains(out, c.out) || strings.Contains(out, "\x1b") || !slices.Equal(a.seen(), c.asked) {
			t.Errorf("%q: exit %d, %q, %q after %q; want %q with %q", c.argv, code, out, errOut, a.seen(), c.asked, c.out)
		}
	}
}

func TestWhatIsNoRequest(t *testing.T) {
	for _, argv := range [][]string{{"list", "--limit", "0"}, {"list", "--state", "odd"}, {"show"}, {"merge", "i1"}, {"rate", "i1"}, {"rate", "i1", "good"}} {
		a := newAPI(t)
		if code, _, errOut := dispatch(t, a, nil, at(a), append([]string{"incident"}, argv...)...); code != 2 || len(a.seen()) != 0 {
			t.Errorf("%q: exit %d, %q after %q; want a usage error and no request", argv, code, errOut, a.seen())
		}
	}
}

func TestARefusalSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(http.ResponseWriter)
		want string
	}{
		"a storm": {func(w http.ResponseWriter) {
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"error":"it is open, on storm:now"}`)
		}, "it is open, on storm:now"},
		"no store":      {func(w http.ResponseWriter) { w.Header().Set("Retry-After", "5"); http.Error(w, "", 503) }, "try again in 5 s"},
		"no identity":   {func(w http.ResponseWriter) { http.Error(w, "", 401) }, "has expired"},
		"no permission": {func(w http.ResponseWriter) { http.Error(w, "", 403) }, "incidents.act"},
		"no route":      {func(w http.ResponseWriter) { http.Error(w, "", 404) }, "has no incidents"},
		"a redirect":    {func(w http.ResponseWriter) { w.Header().Set("Location", "/login"); w.WriteHeader(302) }, "302 Found"},
		"a page":        {func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") }, "none of /v1/incidents"},
	} {
		a := newAPI(t)
		a.fail = c.fail
		if code, out, errOut := dispatch(t, a, nil, at(a), "incident", "investigate", "i1"); code != 1 || out != "" || !strings.Contains(errOut, c.want) || len(a.seen()) != 1 {
			t.Errorf("%s: exit %d, %q, %q after %d calls; want %q", name, code, out, errOut, len(a.seen()), c.want)
		}
	}
}

// A token goes to a site over TLS or on this host, and to nobody else.
func TestTheTokenStaysOnItsWay(t *testing.T) {
	a := newAPI(t)
	file := tokenFile(t, "  "+secret+"\n")
	for name, c := range map[string]struct {
		cfg map[string]any
		env map[string]string
		err string // "" for a call that is made
	}{
		"the config":               {map[string]any{"url": a.srv.URL + "/", "tokenFile": file}, nil, ""},
		"no address":               {nil, map[string]string{"AIOPS_API_TOKEN": secret}, "no address of a site"},
		"no token":                 {nil, map[string]string{"AIOPS_API_URL": a.srv.URL}, "no token"},
		"two tokens":               {nil, map[string]string{"AIOPS_API_URL": a.srv.URL, "AIOPS_API_TOKEN": "a b"}, "the token is none"},
		"in clear to another host": {nil, map[string]string{"AIOPS_API_URL": "http://site.example:443", "AIOPS_API_TOKEN": secret}, "in clear"},
		"a server with no TLS":     {nil, map[string]string{"AIOPS_API_URL": "https://site.example", "AIOPS_API_TOKEN": secret}, "server gave HTTP response to HTTPS client"},
	} {
		before := len(a.seen())
		code, _, errOut := dispatch(t, a, c.cfg, c.env, "incident", "investigate", "i1")
		if (code == 0) != (c.err == "") || !strings.Contains(errOut, c.err) || strings.Contains(errOut, secret) || (len(a.seen()) > before) != (c.err == "") {
			t.Errorf("%s: exit %d, %q; want %q", name, code, errOut, c.err)
		}
	}
	for name, cfg := range map[string]map[string]any{"a relative file": {"tokenFile": "token"}, "in clear": {"url": "http://site.example"}} {
		root, f := mountRow(t, a, cfg)
		_, p := fake.New()
		kerneltest.Mount(root, p)
		if f.Await(t.Context()) == nil {
			t.Errorf("the row takes the config with %s", name)
		}
	}
}
