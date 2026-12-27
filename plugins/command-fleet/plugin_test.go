// SPDX-License-Identifier: Apache-2.0

package commandfleet_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-fleet"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "the-token-of-an-operator"

// api is a site that answers each method as the management API does, in JSON, and keeps what it was
// asked. TestTheCommandsOnTheBinary of cmd/aiopsctl/smokeboot runs the commands against the API itself.
type api struct {
	srv *httptest.Server

	mu    sync.Mutex
	asked []asked
	fail  func(w http.ResponseWriter) // in place of each answer
}

type asked struct {
	method, token string
	body          map[string]any
}

func newAPI(t *testing.T) *api {
	a := &api{}
	const at = `"expiresAt": "2026-01-02T03:04:05Z"`
	agent := func(id, name string) string {
		return fmt.Sprintf(`{"id": %q, "name": %q, "kind": "host", "version": "v1.21.3", "configState": "APPLIED", "lastSeen": "2026-01-02T03:04:05Z", "later": 1}`, id, name)
	}
	answers := map[string]func(map[string]any) string{
		"ListAgents": func(r map[string]any) string {
			if r["pageToken"] == nil {
				return `{"agents": [` + agent("acme.a-1", "web-1") + `]}`
			}
			return `{}`
		},
		"GetAgent": func(map[string]any) string {
			return `{"agent": ` + agent("acme.a-1", "web-1") + `, "lines": [{"number": 1}]}`
		},
		"RevokeAgent": func(map[string]any) string { return `{}` },
		"PutPipeline": func(map[string]any) string { return `{"pipeline": {"name": "base", "revision": 4, "parsed": 2}}` },
		"ListRevisions": func(map[string]any) string {
			return `{"revisions": [{"name": "base", "revision": 2, "operation": "restore", "author": "ann"}, {"name": "base", "revision": 1, "operation": "create"}]}`
		},
		"RestoreRevision":      func(map[string]any) string { return `{"pipeline": {"name": "base", "revision": 4, "parsed": 2}}` },
		"CreateBootstrapToken": func(map[string]any) string { return `{"id": "bt-1", "token": "aiops-bt.acme.a-secret", ` + at + `}` },
		"RevokeBootstrapToken": func(map[string]any) string { return `{}` },
		"CreateServiceToken":   func(map[string]any) string { return `{"id": "st-1", "token": "a-service-token", ` + at + `}` },
		"RevokeServiceToken":   func(map[string]any) string { return `{}` },
	}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		q := asked{method: strings.TrimPrefix(r.URL.Path, "/aiops.fleet.v1.FleetService/"), token: r.Header.Get("Authorization")}
		b, _ := io.ReadAll(r.Body)
		answer := answers[q.method]
		if json.Unmarshal(b, &q.body) != nil || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || answer == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.asked = append(a.asked, q)
		if a.fail != nil {
			a.fail(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answer(q.body))
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *api) last(t *testing.T) asked {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.asked) == 0 {
		t.Fatal("the API was not asked")
	}
	return a.asked[len(a.asked)-1]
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

// dispatch runs argv on the row with the config cfg and the environment env, in dir.
func dispatch(t *testing.T, a *api, cfg map[string]any, env map[string]string, dir string, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, a, cfg)
	rec, p := fake.New()
	rec.Dir, rec.Env = dir, env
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

// Each command sends the message of its method, and the token of the operator as a bearer token.
func TestCommandsMapToTheirCalls(t *testing.T) {
	dir := t.TempDir()
	const document = `{"apiVersion":"aiops/v1","kind":"AgentFeatures","metadata":{"name":"base","since":"2026-01-02"},"features":{}}`
	for name, text := range map[string]string{"a.json": document, "a.yaml": "apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: base, since: 2026-01-02}\nfeatures: {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		argv   []string
		method string
		body   map[string]any
	}{
		{[]string{"agent", "list"}, "ListAgents", map[string]any{"pageSize": 500.0}},
		{[]string{"agent", "list", "acme.a-1"}, "GetAgent", map[string]any{"id": "acme.a-1"}},
		{[]string{"agent", "revoke", "acme.a-1"}, "RevokeAgent", map[string]any{"id": "acme.a-1"}},
		{[]string{"agent", "revoke", "acme.a-1", "--line", "2", "--older"}, "RevokeAgent", map[string]any{"id": "acme.a-1", "line": 2.0, "older": true}},
		{[]string{"agent", "token", "create"}, "CreateBootstrapToken", map[string]any{"ttlSeconds": "3600", "maxUses": 1.0}},
		{[]string{"agent", "token", "create", "--ttl", "24h", "--uses", "50", "--cidr", "192.0.2.0/24", "--attr", "env=prod", "--attr", "note=a=b"}, "CreateBootstrapToken",
			map[string]any{"ttlSeconds": "86400", "maxUses": 50.0, "cidr": "192.0.2.0/24", "attributes": map[string]any{"env": "prod", "note": "a=b"}}},
		{[]string{"agent", "token", "revoke", "bt-1"}, "RevokeBootstrapToken", map[string]any{"id": "bt-1"}},
		{[]string{"agent", "features", "apply", "-f", "a.json"}, "PutPipeline", map[string]any{"document": document}},
		{[]string{"agent", "features", "apply", "-f", filepath.Join(dir, "a.json"), "--validate-only", "--disabled"}, "PutPipeline", map[string]any{"document": document, "validateOnly": true, "disabled": true}},
		{[]string{"agent", "features", "history", "base"}, "ListRevisions", map[string]any{"name": "base", "pageSize": 100.0}},
		{[]string{"agent", "features", "restore", "base", "3", "--validate-only"}, "RestoreRevision", map[string]any{"name": "base", "revision": 3.0, "validateOnly": true}},
		{[]string{"service-token", "create", "--name", "dashboards", "--scope", "metrics:read", "--scope", "logs:read", "--life", "720h"}, "CreateServiceToken",
			map[string]any{"name": "dashboards", "scopes": []any{"metrics:read", "logs:read"}, "lifeSeconds": "2592000"}},
		{[]string{"service-token", "revoke", "st-1"}, "RevokeServiceToken", map[string]any{"id": "st-1"}},
	} {
		a := newAPI(t)
		code, _, errOut := dispatch(t, a, nil, at(a), dir, c.argv...)
		if got := a.last(t); code != 0 || got.method != c.method || !reflect.DeepEqual(got.body, c.body) || got.token != "Bearer "+secret {
			t.Errorf("%q: exit %d, %s; asked %+v, want %s %v", c.argv, code, errOut, got, c.method, c.body)
		}
	}
	a := newAPI(t)
	if code, out, errOut := dispatch(t, a, nil, at(a), dir, "agent", "features", "apply", "-f", "a.yaml", "-f", "a.json", "--validate-only"); code != 0 || strings.Count(out, "base would be at revision 4") != 2 {
		t.Fatalf("exit %d, %q, %s", code, out, errOut)
	}
	var fromYAML, fromJSON any
	if err := json.Unmarshal([]byte(a.asked[0].body["document"].(string)), &fromYAML); err != nil {
		t.Fatal(err)
	}
	if _ = json.Unmarshal([]byte(document), &fromJSON); !reflect.DeepEqual(fromYAML, fromJSON) {
		t.Errorf("the YAML is %v, want %v", fromYAML, fromJSON)
	}
}

// A token goes to a site over TLS or on this host, and to nobody else. The environment goes before
// the config of the row.
func TestTheTokenStaysOnItsWay(t *testing.T) {
	a := newAPI(t)
	file := tokenFile(t, "  "+secret+"\n")
	for name, c := range map[string]struct {
		cfg map[string]any
		env map[string]string
		err string // "" for a call that is made
	}{
		"the environment":            {nil, at(a), ""},
		"the config":                 {map[string]any{"url": a.srv.URL + "/", "tokenFile": file}, nil, ""},
		"the environment goes first": {map[string]any{"url": "https://other.example", "tokenFile": filepath.Join(t.TempDir(), "absent")}, at(a), ""},
		"no address":                 {nil, map[string]string{"AIOPS_API_TOKEN": secret}, "no address of a site"},
		"no token":                   {nil, map[string]string{"AIOPS_API_URL": a.srv.URL}, "no token of an operator"},
		"an empty token":             {nil, map[string]string{"AIOPS_API_URL": a.srv.URL, "AIOPS_API_TOKEN": " \n"}, "no token of an operator"},
		"two tokens":                 {nil, map[string]string{"AIOPS_API_URL": a.srv.URL, "AIOPS_API_TOKEN": "a b"}, "is no token"},
		"in clear to another host":   {nil, map[string]string{"AIOPS_API_URL": "http://site.example:443", "AIOPS_API_TOKEN": secret}, "in clear"},
		"with a user":                {nil, map[string]string{"AIOPS_API_URL": "https://me@site.example", "AIOPS_API_TOKEN": secret}, "is no address"},
		"no URL":                     {nil, map[string]string{"AIOPS_API_URL": "site.example", "AIOPS_API_TOKEN": secret}, "is no address"},
		"a server with no TLS":       {nil, map[string]string{"AIOPS_API_URL": "https://site.example", "AIOPS_API_TOKEN": secret}, "server gave HTTP response to HTTPS client"},
	} {
		a.mu.Lock()
		a.asked = nil
		a.mu.Unlock()
		code, _, errOut := dispatch(t, a, c.cfg, c.env, "", "agent", "revoke", "acme.a-1")
		if (code == 0) != (c.err == "") || !strings.Contains(errOut, c.err) || strings.Contains(errOut, secret) {
			t.Errorf("%s: exit %d, %q; want %q", name, code, errOut, c.err)
		}
		if made := len(a.asked) == 1; made != (c.err == "") {
			t.Errorf("%s: the call was made: %v", name, made)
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

// What refuses a call says why: the API with a code and a text, and the server before it with a
// status alone. No redirect is followed, and an answer that is none of the API is an error.
func TestARefusalSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(http.ResponseWriter)
		want string
	}{
		"the API": {func(w http.ResponseWriter) {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"code": "not_found", "message": "fleet: no such agent"}`)
		}, "not_found: fleet: no such agent"},
		"no identity":   {func(w http.ResponseWriter) { http.Error(w, "the request is not identified", 401) }, "has expired"},
		"no permission": {func(w http.ResponseWriter) { http.Error(w, "forbidden", 403) }, "fleet.write"},
		"no fleet":      {func(w http.ResponseWriter) { http.Error(w, "404 page not found", 404) }, "no fleet"},
		"away":          {func(w http.ResponseWriter) { http.Error(w, "the owner of the route is not active", 503) }, "503 Service Unavailable: the owner of the route is not active"},
		"a redirect":    {func(w http.ResponseWriter) { w.Header().Set("Location", "/login"); w.WriteHeader(302) }, "302 Found"},
		"a page":        {func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") }, "no message of aiops.fleet.v1"},
	} {
		a := newAPI(t)
		a.fail = c.fail
		if code, out, errOut := dispatch(t, a, nil, at(a), "", "agent", "token", "create"); code != 1 || out != "" || !strings.Contains(errOut, c.want) || len(a.asked) != 1 {
			t.Errorf("%s: exit %d, %q, %q after %d calls; want %q", name, code, out, errOut, len(a.asked), c.want)
		}
	}
}

// A list goes over every page, and what an agent says of itself changes no terminal.
func TestAListIsWholeAndPlain(t *testing.T) {
	a := newAPI(t)
	page := 0
	a.fail = func(w http.ResponseWriter) {
		page++
		next := `, "nextPageToken": "acme.a-` + fmt.Sprint(page) + `"`
		if page == 4 {
			next = ""
		}
		_, _ = fmt.Fprintf(w, `{"agents": [{"id": "acme.a-%d", "name": "web\u001b[2K", "kind": %q, "revoked": %v, "inactive": true, "lastSeen": %q}]%s}`, page, map[bool]string{true: "cluster", false: "host"}[page == 4], page == 1, map[bool]string{true: "2026-01-02T03:04:05Z"}[page == 2], next)
	}
	code, out, errOut := dispatch(t, a, nil, at(a), "", "agent", "list")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 5 || strings.Contains(out, "\x1b") || !strings.Contains(lines[1], "revoked") || !strings.Contains(lines[2], "inactive") || !strings.Contains(lines[3], "never seen") || !strings.Contains(lines[4], "enrolled") {
		t.Errorf("exit %d, %q, %s", code, lines, errOut)
	}
	var tokens []any
	for _, q := range a.asked {
		tokens = append(tokens, q.body["pageToken"])
	}
	if !slices.Equal(tokens, []any{nil, "acme.a-1", "acme.a-2", "acme.a-3"}) {
		t.Errorf("the pages were asked with %v", tokens)
	}
}

// The history of a pipeline goes over every page, the newest revision first, and a restore names one
// of them.
func TestTheHistoryOfAPipelineIsWhole(t *testing.T) {
	a := newAPI(t)
	a.fail = func(w http.ResponseWriter) {
		var all []string
		from := 250
		if before, there := a.asked[len(a.asked)-1].body["before"].(float64); there {
			from = int(before) - 1
		}
		for n := from; n > max(0, from-100); n-- {
			all = append(all, fmt.Sprintf(`{"name": "base", "revision": %d, "operation": "update", "author": "ann\u001b[2K", "disabled": %v}`, n, n == 1))
		}
		_, _ = fmt.Fprintf(w, `{"revisions": [%s]}`, strings.Join(all, ","))
	}
	code, out, errOut := dispatch(t, a, nil, at(a), "", "agent", "features", "history", "base")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 251 || strings.Contains(out, "\x1b") || !strings.HasPrefix(lines[1], "250 ") || !strings.HasPrefix(lines[250], "1 ") || !strings.Contains(lines[250], "false") {
		t.Fatalf("exit %d, %d lines, %s", code, len(lines), errOut)
	}
	if len(a.asked) != 3 || a.asked[0].method != "ListRevisions" || a.asked[2].body["before"] != 51.0 {
		t.Errorf("the pages were asked with %v", a.asked)
	}
	for _, n := range []string{"0", "-1", "x", "4294967296"} {
		if code, _, errOut := dispatch(t, a, nil, at(a), "", "agent", "features", "restore", "base", n); code != 2 || len(a.asked) != 3 {
			t.Errorf("a restore of the revision %s: exit %d, %s", n, code, errOut)
		}
	}
}
