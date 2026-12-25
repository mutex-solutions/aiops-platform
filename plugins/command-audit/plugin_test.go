// SPDX-License-Identifier: Apache-2.0

package commandaudit_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-audit"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "the-token-of-an-operator"

// site answers with the chain of acme, and with that of the platform on the route of the internal
// listener, as the provider of audit does (ADR-066, the addition on P09).
type site struct {
	srv   *httptest.Server
	chain []audit.Event
	head  audit.Checkpoint

	mu    sync.Mutex
	asked []string // the path and the query of each request
	fail  func(w http.ResponseWriter)
}

// newSite makes a chain of n events, the last of which seals those before it.
func newSite(t *testing.T, n int) *site {
	s := &site{}
	for i := range n {
		r := audit.Record{Actor: "i#ann", Action: "secret.changed", Object: strconv.Itoa(i + 1), Detail: map[string]string{"scope": "acme/p"}}
		if i == n-1 && i > 0 {
			s.head = audit.Checkpoint{Seq: int64(i), Hash: s.after("acme", i)}
			r = s.head.Record()
		}
		s.chain = append(s.chain, audit.Event{Seq: int64(i + 1), At: time.Date(2026, 1, 2, 3, 4, i, 0, time.UTC), Plugin: "aiops/secrets", Row: "secrets", Record: r, Digest: audit.Digest(r.Detail)})
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked = append(s.asked, r.URL.String())
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		tenant := map[string]string{"/v1/audit": "acme", "/v1/admin/audit": "platform"}[r.URL.Path]
		switch {
		case s.fail != nil:
			s.fail(w)
		case r.Method != "GET" || tenant == "" || r.Header.Get("Authorization") != "Bearer "+secret || limit < 1 || limit > audit.MaxPage:
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, s.page(tenant, after, limit)+"\n")
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *site) after(tenant string, n int) (h [32]byte) {
	for _, e := range s.chain[:n] {
		h = audit.Link(h, tenant, e)
	}
	return h
}

func (s *site) page(tenant string, after, limit int) string {
	seal := func(c audit.Checkpoint) map[string]any {
		return map[string]any{"seq": c.Seq, "hash": hex.EncodeToString(c.Hash[:])}
	}
	events := []any{}
	for _, e := range s.chain[after:min(after+limit, len(s.chain))] {
		events = append(events, map[string]any{"seq": e.Seq, "at": e.At, "plugin": e.Plugin, "row": e.Row, "actor": e.Actor, "action": e.Action, "object": e.Object,
			"detail": e.Detail, "digest": hex.EncodeToString(e.Digest[:]), "later": 1})
	}
	prev := s.after(tenant, after)
	b, _ := json.Marshal(map[string]any{"tenant": tenant, "after": after, "prev": hex.EncodeToString(prev[:]), "events": events, "checkpoints": []any{}, "head": seal(s.head)})
	return string(b)
}

// mountRow mounts the row, with the config cfg, and, where s is given, a dialer that reaches it.
func mountRow(t *testing.T, s *site, cfg map[string]any) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	if s != nil {
		dials, p := dialerfake.New()
		dials.Route("site.example:443", strings.TrimPrefix(s.srv.URL, "http://"))
		kerneltest.Mount(root, p)
	}
	return root, root.Plugin(row.Plugin, cfg)
}

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of
// plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newSite(t, 0)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, f := mountRow(t, s, map[string]any{"url": s.srv.URL, "tokenFile": file})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

// dispatch runs argv on the row with the config cfg, in the environment of an operator of s.
func dispatch(t *testing.T, s *site, stdin string, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, s, nil)
	rec, p := fake.New()
	if s != nil {
		rec.Env = map[string]string{"AIOPS_API_URL": s.srv.URL, "AIOPS_API_TOKEN": secret}
	}
	kerneltest.Mount(root, p)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code, _ = rec.Dispatch(t.Context(), argv, commands.Streams{In: strings.NewReader(stdin), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

// An export is every page of the chain, and what audit verify proves with no site beside it.
func TestAnExportVerifies(t *testing.T) {
	s := newSite(t, 450)
	code, out, errOut := dispatch(t, s, "", "audit", "export")
	if code != 0 || strings.Count(out, "\n") != 3 || errOut != "acme: 450 events, sealed up to 449\n" {
		t.Fatalf("audit export: exit %d, %d lines, %q", code, strings.Count(out, "\n"), errOut)
	}
	if want := []string{"/v1/audit?after=0&limit=200", "/v1/audit?after=200&limit=200", "/v1/audit?after=400&limit=200"}; !slices.Equal(s.asked, want) {
		t.Errorf("the site was asked %q, want %q", s.asked, want)
	}
	lines := strings.SplitAfter(out, "\n")
	for name, c := range map[string]struct {
		text, out, err string
	}{
		"as it is":         {out, "acme: 450 events, sealed up to 449\n", ""},
		"an actor":         {strings.Replace(out, "i#ann", "i#eve", 1), "", "does not follow"},
		"a detail":         {strings.Replace(out, `"acme/p"`, `"acme/q"`, 1), "", "does not match its digest"},
		"another tenant":   {strings.ReplaceAll(out, `"tenant":"acme"`, `"tenant":"ucme"`), "", "does not follow"},
		"no last page":     {lines[0] + lines[1], "", "the pages end before the last seal"},
		"a page is left":   {lines[0] + lines[2], "", "does not follow"},
		"no first page":    {lines[1] + lines[2], "acme: 250 events, sealed up to 449\n", ""},
		"nothing":          {"", "", "holds no page"},
		"no JSON":          {out + "x", "", "the page 4 is no page of a chain"},
		"another object":   {`{"tenant":"acme"}`, "", "no hash before it"},
		"a hash too short": {strings.Replace(out, `"prev":"00`, `"prev":"`, 1), "", "no SHA-256"},
	} {
		code, got, errOut := dispatch(t, nil, c.text, "audit", "verify", "-")
		if got != c.out || (code == 0) != (c.err == "") || !strings.Contains(errOut, c.err) {
			t.Errorf("%s: exit %d, %q, %q; want %q, %q", name, code, got, errOut, c.out, c.err)
		}
		if begins := strings.Contains(errOut, "begins behind the event 200"); begins != (name == "no first page") {
			t.Errorf("%s: %q", name, errOut)
		}
	}
}

// --tenant is what the caller expects and no way to another chain: the token says whose it is. That
// of the platform has a route of its own.
func TestTheTokenNamesTheChain(t *testing.T) {
	s := newSite(t, 3)
	for _, c := range []struct{ tenant, path, err string }{
		{"acme", "/v1/audit?after=0&limit=200", ""},
		{"globex", "/v1/audit?after=0&limit=200", "nobody reads the chain of another tenant"},
		{"platform", "/v1/admin/audit?after=0&limit=200", ""},
	} {
		s.asked = nil
		code, out, errOut := dispatch(t, s, "", "audit", "export", "--tenant", c.tenant)
		if (code == 0) != (c.err == "") || (out == "") != (c.err != "") || !strings.Contains(errOut, c.err) || !slices.Equal(s.asked, []string{c.path}) {
			t.Errorf("--tenant %s: exit %d, %q, %q, asked %q", c.tenant, code, out, errOut, s.asked)
		}
	}
}

// What refuses an export says why, and prints nothing.
func TestARefusalSaysWhy(t *testing.T) {
	answer := func(code int, text string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { w.WriteHeader(code); _, _ = io.WriteString(w, text) }
	}
	stuck := newSite(t, 200).page("acme", 0, 200)
	for name, c := range map[string]struct {
		fail func(http.ResponseWriter)
		want string
	}{
		"no identity":    {answer(401, "who"), "has expired"},
		"no permission":  {answer(403, "forbidden"), "lacks the permission"},
		"no route":       {answer(404, "404 page not found"), "serves no such chain"},
		"away":           {answer(503, "the provider restarts: try again"), "503 Service Unavailable"},
		"a redirect":     {func(w http.ResponseWriter) { w.Header().Set("Location", "https://other.example"); w.WriteHeader(302) }, "302 Found"},
		"no page":        {answer(200, "<html>"), "what is no page of a chain"},
		"two lines":      {answer(200, "{}\n{}"), "more than one line"},
		"another page":   {answer(200, strings.Replace(stuck, `"after":0`, `"after":7`, 1)), "the page behind the event 7"},
		"the same again": {answer(200, stuck), "the page behind the event 0, not the one behind 200"},
	} {
		s := newSite(t, 3)
		s.fail = c.fail
		code, out, errOut := dispatch(t, s, "", "audit", "export")
		if code != 1 || !strings.Contains(errOut, c.want) || strings.Contains(errOut, secret) || out != "" && name != "the same again" {
			t.Errorf("%s: exit %d, %q, %q; want %q", name, code, out, errOut, c.want)
		}
	}
	if code, _, errOut := dispatch(t, nil, "", "audit", "export"); code != 1 || !strings.Contains(errOut, "aiops/dialer-guarded") {
		t.Errorf("with no dialer: exit %d, %q", code, errOut)
	}
	for name, cfg := range map[string]map[string]any{"a relative file": {"tokenFile": "token"}, "in clear": {"url": "http://site.example"}} {
		root, f := mountRow(t, nil, cfg)
		_, p := fake.New()
		kerneltest.Mount(root, p)
		if f.Await(t.Context()) == nil {
			t.Errorf("the row takes the config with %s", name)
		}
	}
}

// The case of audit verify in fixtures/commands/run.json is this chain, so that it is one that the
// code writes: run with -update and paste it on a change of the form.
func TestTheFixtureIsAChain(t *testing.T) {
	want, _ := json.Marshal(newSite(t, 3).page("acme", 0, 200) + "\n")
	b, err := os.ReadFile("fixtures/commands/run.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), string(want)) {
		t.Errorf("run.json does not hold %s", fmt.Sprintf("%.200s...", want))
		if *update {
			t.Logf("%s", want)
		}
	}
}
