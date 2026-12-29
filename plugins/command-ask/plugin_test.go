// SPDX-License-Identifier: Apache-2.0

package commandask_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-ask"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/signin"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "the-token-of-a-person"

// api is a site that answers a question as ask-api does, and keeps what it was asked.
// TestAskOnDSN of cmd/aiopsctl/smokeboot runs the command against the route itself.
type api struct {
	srv *httptest.Server

	mu    sync.Mutex
	asked []asked
	fail  func(w http.ResponseWriter) // in place of each answer
	end   *harnesses.Result
}

type asked struct {
	route, token string
	body         map[string]any
}

func event(w io.Writer, name string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
}

func newAPI(t *testing.T) *api {
	a := &api{end: &harnesses.Result{Run: "run-1", StoppedBy: harnesses.Done, Harness: "harness-native", Answer: &harnesses.Answer{Text: "The disk is full [r1], see [r9].", StoppedBy: harnesses.Done}}}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		q := asked{route: r.Method + " " + r.URL.Path, token: r.Header.Get("Authorization")}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 && json.Unmarshal(b, &q.body) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.asked = append(a.asked, q)
		if r.Method == http.MethodDelete && a.fail == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if a.fail != nil {
			a.fail(w)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		event(w, "run", map[string]string{"run": "run-1"})
		_, _ = io.WriteString(w, ": the run goes on\n\n")
		at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
		event(w, "step", harnesses.Written{Seq: 1, Step: harnesses.Step{ToolCall: &harnesses.ToolCall{ID: "a", Name: "tool-metrics-query", Args: json.RawMessage(`{"operation":"instant"}`)}}})
		event(w, "step", harnesses.Written{Seq: 2, Step: harnesses.Step{ToolResult: &harnesses.ToolResult{CallID: "a", Result: "r1", Tool: "tool-metrics-query", Status: tools.OK, Body: "[r1]\n0",
			Reference: &tools.Reference{Query: "node_filesystem_avail_bytes == 0", From: at, To: at.Add(time.Hour), Link: "https://dash.example/1"}}}})
		event(w, "end", a.end)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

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

// MountCommands mounts the row on a root of its own for the obligations of commands,
// as step 5 of plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	a := newAPI(t)
	root, f := mountRow(t, a, map[string]any{"url": a.srv.URL, "tokenFile": tokenFile(t, secret+"\n")})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061
// decision 5).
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

func TestTheQuestionReachesTheRoute(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want asked
	}{
		{[]string{"ask", "why?"}, asked{"POST /v1/ask", "Bearer " + secret, map[string]any{"question": "why?", "pillar": "", "subject": "", "follows": ""}}},
		{[]string{"ask", "and then?", "--pillar", "compliance", "--about", "service:a", "--follows", "run-0"}, asked{"POST /v1/ask", "Bearer " + secret,
			map[string]any{"question": "and then?", "pillar": "compliance", "subject": "service:a", "follows": "run-0"}}},
		{[]string{"ask", "--run", "run-1"}, asked{"GET /v1/ask/run-1", "Bearer " + secret, nil}},
	} {
		a := newAPI(t)
		code, out, errOut := dispatch(t, a, nil, at(a), c.argv...)
		if code != 0 || !strings.HasPrefix(out, "The disk is full") || len(a.asked) != 1 || !reflect.DeepEqual(a.asked[0], c.want) {
			t.Errorf("%q: exit %d, %q, %s; asked %+v, want %+v", c.argv, code, out, errOut, a.asked, c.want)
		}
	}
}

// What the end of a run says of it reaches the person, and no text of a model changes the terminal.
func TestTheEndOfARun(t *testing.T) {
	for name, c := range map[string]struct {
		end      harnesses.Result
		code     int
		out, err string
	}{
		"another harness": {harnesses.Result{Run: "run-1", StoppedBy: harnesses.Done, Harness: "harness-native", Instead: "harness-external", Answer: &harnesses.Answer{Text: "a\x1b[2Kb"}}, 0, "a\uFFFD[2Kb\n", "in place of harness-external"},
		"a cap":           {harnesses.Result{Run: "run-1", StoppedBy: harnesses.Steps, Answer: &harnesses.Answer{Text: "so far"}}, 0, "so far\n", "incomplete: the run was stopped by steps"},
		"no answer":       {harnesses.Result{Run: "run-1", StoppedBy: harnesses.Failed, Digest: "It read [r1].", Failure: "the far end\x1b"}, 1, "", "It read [r1].\naiopsctl ask --follows run-1 goes on from what it read\n"},
	} {
		a := newAPI(t)
		a.end = &c.end
		code, out, errOut := dispatch(t, a, nil, at(a), "ask", "why?")
		if code != c.code || out != c.out || !strings.Contains(errOut, c.err) || strings.Contains(out+errOut, "\x1b") {
			t.Errorf("%s: exit %d, %q, %q; want %d, %q and %q", name, code, out, errOut, c.code, c.out, c.err)
		}
	}
}

// A person knows from the start how to come back to a run, and may end one.
func TestARunThatGoesOn(t *testing.T) {
	a := newAPI(t)
	if code, _, errOut := dispatch(t, a, nil, at(a), "ask", "why?"); code != 0 || !strings.HasPrefix(errOut, "run run-1: it goes on without this command; --run shows it again, and --cancel ends it\n") {
		t.Errorf("a question: exit %d, %q; want the id of the run first", code, errOut)
	}
	if code, out, errOut := dispatch(t, a, nil, at(a), "ask", "--cancel", "run-1"); code != 0 || out != "" || errOut != "the run run-1 has ended\n" || !reflect.DeepEqual(a.asked[1], asked{"DELETE /v1/ask/run-1", "Bearer " + secret, nil}) {
		t.Errorf("--cancel: exit %d, %q, %q; asked %+v", code, out, errOut, a.asked[1:])
	}
	for _, argv := range [][]string{{"ask", "why?", "--cancel", "run-1"}, {"ask", "--run", "run-1", "--cancel", "run-1"}} {
		if code, _, errOut := dispatch(t, a, nil, at(a), argv...); code != 2 || len(a.asked) != 2 {
			t.Errorf("%q: exit %d, %q; want a usage error", argv, code, errOut)
		}
	}
	a.fail = func(w http.ResponseWriter) { http.Error(w, "another process works the run", http.StatusConflict) }
	if code, _, errOut := dispatch(t, a, nil, at(a), "ask", "--cancel", "run-1"); code != 1 || !strings.Contains(errOut, "another process works the run") {
		t.Errorf("a run elsewhere: exit %d, %q; want why it goes on", code, errOut)
	}
}

func TestARefusalSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(http.ResponseWriter)
		want string
	}{
		"no slot": {func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, "harnesses: every slot of the tenant is taken", 429)
		}, "every slot of the tenant is taken; try again in 60 s"},
		"no identity": {func(w http.ResponseWriter) { http.Error(w, "", 401) }, "has expired"}, "no permission": {func(w http.ResponseWriter) { http.Error(w, "", 403) }, "chat.ask"},
		"no route": {func(w http.ResponseWriter) { http.Error(w, "404 page not found", 404) }, "answers no questions"}, "no run": {func(w http.ResponseWriter) { http.Error(w, "you have no such run", 404) }, "you have no such run"},
		"a redirect": {func(w http.ResponseWriter) { w.Header().Set("Location", "/login"); w.WriteHeader(302) }, "302 Found"}, "a page": {func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") }, "200 OK: <html>"},
		"a stream that ends": {func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			event(w, "run", map[string]string{"run": "run-1"})
		}, "before the run; aiopsctl ask --run run-1"},
		"an error in the stream": {func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			event(w, "run", map[string]string{"run": "run-1"})
			event(w, "error", map[string]string{"error": "a provider restarts: try again"})
		}, "a provider restarts: try again; aiopsctl ask --run run-1"},
	} {
		a := newAPI(t)
		a.fail = c.fail
		if code, out, errOut := dispatch(t, a, nil, at(a), "ask", "why?"); code != 1 || out != "" || !strings.Contains(errOut, c.want) || len(a.asked) != 1 {
			t.Errorf("%s: exit %d, %q, %q after %d calls; want %q", name, code, out, errOut, len(a.asked), c.want)
		}
	}
}

// With nothing in the environment the site and the token are those of aiopsctl login.
func TestTheSignInIsUsed(t *testing.T) {
	a, env := newAPI(t), map[string]string{"HOME": t.TempDir()}
	inv := commands.Invocation{Env: func(name string) (string, bool) { v, ok := env[name]; return v, ok }}
	dir, unlock, err := signin.Lock(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	at, err := signin.Address(a.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(signin.Kept{Token: secret, Ends: time.Now().Add(time.Hour)})
	if err := errors.Join(err, signin.Write(signin.File(dir, at), b), signin.Write(signin.Last(dir), []byte(at.String()))); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := dispatch(t, a, nil, env, "ask", "why?"); code != 0 || len(a.asked) != 1 || a.asked[0].token != "Bearer "+secret {
		t.Errorf("exit %d, %s; asked %+v", code, errOut, a.asked)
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
		a.mu.Lock()
		a.asked = nil
		a.mu.Unlock()
		code, _, errOut := dispatch(t, a, c.cfg, c.env, "ask", "why?")
		if (code == 0) != (c.err == "") || !strings.Contains(errOut, c.err) || strings.Contains(errOut, secret) || len(a.asked) == 1 != (c.err == "") {
			t.Errorf("%s: exit %d, %q after %d calls; want %q", name, code, errOut, len(a.asked), c.err)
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
