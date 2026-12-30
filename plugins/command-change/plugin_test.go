// SPDX-License-Identifier: Apache-2.0

package commandchange_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-change"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "the-token-of-a-person"

// api is a site that answers as change-hub and approval-surface-api do, and keeps what it was asked.
// TestAskAndDecideWithAiopsctlOnDSN of cmd/aiopsctl/smokeboot runs the commands against the routes themselves.
type api struct {
	srv *httptest.Server

	mu    sync.Mutex
	asked []string // the method, the path with its query, and the body
	fail  func(http.ResponseWriter)

	approves bool // the vote is an approval, and another one is needed
	undoes   bool // the change is the rollback of c0
}

// plan is that of the change c1, with its digest, which the ticket t1 binds to.
func plan(t *testing.T) (changes.Plan, string) {
	t.Helper()
	on, err := entity.Parse("workload:prod/shop/Deployment/web")
	if err != nil {
		t.Fatal(err)
	}
	p := changes.Plan{Executor: "kubernetes", Action: "scale", Target: on, Params: json.RawMessage(`{"replicas":3}`), Resolved: json.RawMessage(`{"uid":"u-1"}`), Tier: 1, Rollback: "scale back"}
	d := p.Digest()
	return p, hex.EncodeToString(d[:])
}

func newAPI(t *testing.T, state changes.State, undoes ...bool) *api {
	t.Helper()
	a := &api{undoes: len(undoes) > 0}
	p, digest := plan(t)
	if a.undoes {
		p.RollbackOf, p.PreState = "c0", json.RawMessage(`{"replicas":9}`)
		d := p.Digest()
		digest = hex.EncodeToString(d[:])
	}
	created := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	change := map[string]any{"id": "c1", "state": string(state), "requester": "issuer#cat", "tier": 1, "digest": digest, "plan": p, "warning": "a controller\x1b[2K undoes it", "created": created, "updated": created}
	ticket := map[string]any{"id": "t1", "digest": digest, "actionClass": "scale", "targets": []any{p.Target, "service:prod/shop/web"}, "requester": "issuer#cat", "asked": 1, "tier": 1, "quorum": 2, "state": "open",
		"warning": "a controller undoes it", "decisions": []any{map[string]any{"subject": "issuer#ann", "vote": "approve", "source": "approval-surface-api", "at": created}}, "created": created, "expires": created.Add(time.Hour)}
	mux := http.NewServeMux()
	answer := func(code int, v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	mux.HandleFunc("POST /v1/changes", answer(201, change))
	mux.HandleFunc("GET /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		states := r.URL.Query()["state"]
		if len(states) > 0 && !slices.Contains(states, string(state)) {
			answer(200, map[string]any{"changes": []any{}})(w, r)
			return
		}
		answer(200, map[string]any{"changes": []any{change}})(w, r)
	})
	mux.HandleFunc("GET /v1/changes/{id}", answer(200, change))
	mux.HandleFunc("GET /v1/changes/ext-1", answer(200, map[string]any{
		"id": "ext-1", "source": "argocd", "outcome": "synced", "app": "checkout-prod", "revision": "8f3b2d1",
		"at": "2026-01-02T04:00:00+01:00", "targets": []any{p.Target, "service:prod/shop/web"},
		"actor": "automation", "summary": "Sync succeeded\x1b[2K",
	}))
	mux.HandleFunc("GET /v1/approvals", answer(200, map[string]any{"approvals": []any{ticket}}))
	mux.HandleFunc("GET /v1/approvals/{id}", answer(200, ticket))
	mux.HandleFunc("POST /v1/approvals/{decision}", func(w http.ResponseWriter, r *http.Request) {
		after := maps.Clone(ticket)
		if after["state"] = "denied"; a.approves {
			after["state"] = "open"
		}
		answer(200, after)(w, r)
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
	a := newAPI(t, changes.PendingApproval)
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

// Each step of a person reaches its route, a vote names the whole digest of the plan that was read, and what
// an object of a cluster says changes no terminal.
func TestTheRequestsOfTheCommands(t *testing.T) {
	_, digest := plan(t)
	const web = "workload:prod/shop/Deployment/web"
	for _, c := range []struct {
		argv  []string
		asked []string
		out   string // of both streams
	}{
		{[]string{"change", "request", "scale", "--target", web, "--params", `{"replicas": 3}`}, []string{`POST /v1/changes {"action":"scale","executor":"kubernetes","params":{"replicas":3},"target":"` + web + `"}`}, "c1\n"},
		{[]string{"change", "request", "poke", "--target", web, "--executor", "noop"}, []string{`POST /v1/changes {"action":"poke","executor":"noop","params":{},"target":"` + web + `"}`}, "warning: a controller\uFFFD[2K undoes it"},
		{[]string{"change", "list", "--state", "pending_approval", "--limit", "1"}, []string{"GET /v1/changes?limit=1&state=pending_approval"}, "c1  pending_approval  L1"},
		{[]string{"change", "show", "c1"}, []string{"GET /v1/changes/c1"}, `{"replicas":3}`},
		{[]string{"approvals", "list"}, []string{"GET /v1/approvals?state=open", "GET /v1/changes?limit=100&state=planned&state=pending_approval&state=approved"}, "t1  scale   " + web},
		{[]string{"approvals", "list", "--all"}, []string{"GET /v1/approvals", "GET /v1/changes?limit=100&state=planned&state=pending_approval&state=approved"}, "issuer#cat"},
		{[]string{"approvals", "show", "t1"}, []string{"GET /v1/approvals/t1", "GET /v1/changes?limit=100&state=planned&state=pending_approval&state=approved"}, "aiopsctl approvals approve t1 --plan " + digest[:12]},
		{[]string{"approvals", "approve", "t1", "--plan", strings.ToUpper(digest[:12])}, []string{"GET /v1/approvals/t1", `POST /v1/approvals/t1:decide {"digest":"` + digest + `","vote":"approve"}`}, "more approvals are needed: 2 in all"},
		{[]string{"approvals", "deny", "t1"}, []string{"GET /v1/approvals/t1", `POST /v1/approvals/t1:decide {"digest":"` + digest + `","vote":"deny"}`}, "the approval t1 is denied"},
	} {
		a := newAPI(t, changes.PendingApproval)
		a.approves = slices.Contains(c.argv, "approve")
		code, out, errOut := dispatch(t, a, nil, at(a), c.argv...)
		if code != 0 || !strings.Contains(out+errOut, c.out) || strings.Contains(out+errOut, "\x1b") || !slices.Equal(a.seen(), c.asked) {
			t.Errorf("%q: exit %d, %q, %q after %q; want %q with %q", c.argv, code, out, errOut, a.seen(), c.asked, c.out)
		}
	}
}

func TestChangeShowReportsAnExternalSync(t *testing.T) {
	a := newAPI(t, changes.PendingApproval)
	code, out, errOut := dispatch(t, a, nil, at(a), "change", "show", "ext-1")
	want := `change      ext-1
source      argocd
outcome     synced
app         checkout-prod
revision    8f3b2d1
at          2026-01-02T03:00:00Z
target      workload:prod/shop/Deployment/web
target      service:prod/shop/web
actor       automation
summary     Sync succeeded�[2K
`
	if code != 0 || errOut != "" || out != want || !slices.Equal(a.seen(), []string{"GET /v1/changes/ext-1"}) {
		t.Errorf("exit %d, stderr %q, requests %q; got\n%swant\n%s", code, errOut, a.seen(), out, want)
	}
}

// Who decides sees all that the vote is on.
func TestAnApprovalShowsItsPlan(t *testing.T) {
	a := newAPI(t, changes.PendingApproval)
	_, out, _ := dispatch(t, a, nil, at(a), "approvals", "show", "t1")
	for _, want := range []string{"scale on workload:prod/shop/Deployment/web\n", "touches     service:prod/shop/web\n", "warning     a controller undoes it\n", "asked by    issuer#cat\n", "vote        approve by issuer#ann", "L1, with 1 of 2 approvals\n",
		"change      c1\n", `parameters  {"replicas":3}` + "\n", "undo        scale back\n", `found       {"uid":"u-1"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// An approval shows its plan while the change is on its way between the waiting states.
func TestAnApprovalShowsItsPlanInPlannedAndApproved(t *testing.T) {
	for _, state := range []changes.State{changes.Planned, changes.Approved} {
		a := newAPI(t, state)
		if _, out, _ := dispatch(t, a, nil, at(a), "approvals", "show", "t1"); !strings.Contains(out, `parameters  {"replicas":3}`) || strings.Contains(out, "of no change that waits now") {
			t.Errorf("approvals show with the change %s writes\n%s", state, out)
		}
		u := newAPI(t, state, true)
		if _, out, _ := dispatch(t, u, nil, at(u), "approvals", "list"); !strings.Contains(out, "rollback of scale") {
			t.Errorf("approvals list with the change %s writes\n%s", state, out)
		}
	}
}

// The plan of a rollback has the action and the parameters of the change that it undoes, and writes neither.
func TestARollbackSaysWhatItWrites(t *testing.T) {
	a := newAPI(t, changes.PendingApproval, true)
	for _, argv := range [][]string{{"approvals", "show", "t1"}, {"change", "show", "c1"}} {
		_, out, _ := dispatch(t, a, nil, at(a), argv...)
		if !strings.HasPrefix(out, "the rollback of scale on workload:prod/shop/Deployment/web\n") || !strings.Contains(out, "undoes      c0\n") || !strings.Contains(out, `writes back {"replicas":9}`+"\n") || strings.Contains(out, "parameters") || strings.Contains(out, "undo  ") {
			t.Errorf("%v writes\n%s", argv, out)
		}
	}
	for _, argv := range [][]string{{"approvals", "list"}, {"change", "list"}} {
		if _, out, _ := dispatch(t, a, nil, at(a), argv...); !strings.Contains(out, "rollback of scale") {
			t.Errorf("%v writes\n%s", argv, out)
		}
	}
}

func TestWhatIsNoRequest(t *testing.T) {
	for _, argv := range [][]string{{"change", "request", "scale"}, {"change", "request", "scale", "--target", "web"}, {"change", "request", "scale", "--target", "cluster:prod", "--params", "[3]"}, {"change", "request", "scale", "--target", "cluster:prod", "--params", "null"},
		{"change", "list", "--limit", "0"}, {"change", "list", "--state", "odd"}, {"change", "show"}, {"approvals", "approve", "t1"}, {"approvals", "approve", "t1", "--plan", "abc"}, {"approvals", "approve", "t1", "--plan", "not-a-digest-of"}} {
		a := newAPI(t, changes.PendingApproval)
		if code, _, errOut := dispatch(t, a, nil, at(a), argv...); code != 2 || len(a.seen()) != 0 {
			t.Errorf("%q: exit %d, %q after %q; want a usage error and no request", argv, code, errOut, a.seen())
		}
	}
	a := newAPI(t, changes.PendingApproval) // a plan that is not the one that somebody read gets no vote
	if code, _, errOut := dispatch(t, a, nil, at(a), "approvals", "approve", "t1", "--plan", "000000000000"); code != 1 || !strings.Contains(errOut, "another plan") || len(a.seen()) != 1 {
		t.Errorf("a vote on another plan: exit %d, %q after %q", code, errOut, a.seen())
	}
}

func TestARefusalSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(http.ResponseWriter)
		want string
	}{
		"the requester": {func(w http.ResponseWriter) { http.Error(w, "approval: who asks has no vote", 403) }, "who asks has no vote"},
		"no dispatcher": {func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "no dispatcher runs", 503)
		}, "no dispatcher runs; try again in 1 s"},
		"an executor": {func(w http.ResponseWriter) {
			http.Error(w, "executors: the action does not take this target: "+strings.Repeat("é", 1000)+" (on record as the change c7)", 400)
		}, "on record as the change c7"},
		"no identity":   {func(w http.ResponseWriter) { http.Error(w, "", 401) }, "has expired"},
		"no permission": {func(w http.ResponseWriter) { http.Error(w, "no", 403) }, "incidents.act"},
		"no change":     {func(w http.ResponseWriter) { http.Error(w, "changes: no such change", 404) }, "no such change"},
		"a redirect":    {func(w http.ResponseWriter) { w.Header().Set("Location", "/login"); w.WriteHeader(302) }, "302 Found"},
		"a page":        {func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") }, "none of /v1/changes"},
	} {
		a := newAPI(t, changes.PendingApproval)
		a.fail = c.fail
		if code, out, errOut := dispatch(t, a, nil, at(a), "change", "show", "c1"); code != 1 || out != "" || !strings.Contains(errOut, c.want) || len(a.seen()) != 1 {
			t.Errorf("%s: exit %d, %q, %q after %d calls; want %q", name, code, out, errOut, len(a.seen()), c.want)
		}
	}
}

// A token goes to a site over TLS or on this host, and to nobody else.
func TestTheTokenStaysOnItsWay(t *testing.T) {
	a := newAPI(t, changes.PendingApproval)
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
		code, _, errOut := dispatch(t, a, c.cfg, c.env, "change", "show", "c1")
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
