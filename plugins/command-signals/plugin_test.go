// SPDX-License-Identifier: Apache-2.0

package commandsignals_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/command-signals"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const secret = "the-token-of-an-operator"

// api answers the routes as signal-core does, and keeps what it was asked. TestWhatComesInOnTheBinaryOnDSN of
// cmd/aiopsctl/smokeboot runs the commands against signal-core itself.
type api struct {
	srv *httptest.Server

	mu    sync.Mutex
	asked []string
	body  any                         // of the last request
	fail  func(w http.ResponseWriter) // in place of each answer
}

func newAPI(t *testing.T, serve func(http.Handler) *httptest.Server) *api {
	a := &api{}
	const token = `"id": "00112233445566aa", "name": "alert router", "createdBy": "i#ann", "createdAt": "2026-01-02T03:04:05Z"`
	a.srv = serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		a.body = nil
		_ = json.Unmarshal(b, &a.body)
		a.asked = append(a.asked, r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), "/v1/admin/signals/"))
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "the request is not identified", http.StatusUnauthorized)
			return
		}
		if a.fail != nil {
			a.fail(w)
			return
		}
		answer := map[string]string{
			"POST tokens":                    `{` + token + `, "token": "aiops-in.acme.a-secret"}`,
			"GET tokens":                     `{"tokens": [{` + token + `}]}`,
			"DELETE tokens/00112233445566aa": ``,
			"GET maps/label?row=a":           `{"kind": "label", "row": "a", "version": 3, "labels": [{"to": "", "from": ["instance"], "kind": "host", "stripPort": true}], "by": "i#ann", "at": "2026-01-02T03:04:05Z"}`,
			"GET maps/label":                 `{"kind": "label", "version": 0}`,
			"PUT maps/label":                 `{"kind": "label", "version": 1}`,
			"PUT maps/label?row=a+b":         `{"kind": "label", "row": "a b", "version": 1}`,
			"PUT maps/severity":              `{"kind": "severity", "version": 3}`,
		}
		text, known := answer[a.asked[len(a.asked)-1]]
		switch {
		case !known:
			w.WriteHeader(http.StatusBadRequest)
		case text == "":
			w.WriteHeader(http.StatusNoContent)
		}
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func mountRow(t *testing.T, a *api, cfg map[string]any) (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(t)
	dials, p := dialerfake.New()
	dials.Route("example.com:8081", strings.TrimPrefix(strings.TrimPrefix(a.srv.URL, "https://"), "http://"))
	kerneltest.Mount(root, p)
	return root, root.Plugin(row.Plugin, cfg)
}

func file(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// MountCommands mounts the row on a root of its own for the obligations of commands,
// as step 5 of plugin check does.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	a := newAPI(t, httptest.NewServer)
	root, f := mountRow(t, a, map[string]any{"url": a.srv.URL, "tokenFile": file(t, secret+"\n")})
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061
// decision 5).
func TestObligations(t *testing.T) { conformance.Run(t, MountCommands) }

// The help of each command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }

func dispatch(t *testing.T, a *api, cfg map[string]any, env map[string]string, dir string, argv ...string) (code int, out, errOut string) {
	t.Helper()
	root, _ := mountRow(t, a, cfg)
	rec, p := fake.New()
	rec.Dir, rec.Env, rec.Home = dir, env, env["AIOPS_HOME"]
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

// Each command asks its route for what the operator wrote, a map with the version of its file and
// nothing that the route does not know.
func TestCommandsMapToTheirRoutes(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"a.json": `{"kind": "label", "row": "a b", "version": 0, "labels": [{"to": "service", "from": ["app\ud83d\ude00"]}]}`,
		"a.yaml": "kind: severity\nversion: 2\nwords:\n  P1: critical\n", "empty.yaml": "kind: label\nversion: 0\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		argv  []string
		route string
		body  any
	}{
		{[]string{"ingest-token", "create", "--name", "scanner"}, "POST tokens", map[string]any{"name": "scanner"}},
		{[]string{"ingest-token", "list"}, "GET tokens", nil},
		{[]string{"ingest-token", "revoke", "00112233445566aa"}, "DELETE tokens/00112233445566aa", nil},
		{[]string{"label-map", "show"}, "GET maps/label", nil},
		{[]string{"label-map", "apply", "-f", "a.json"}, "PUT maps/label?row=a+b", map[string]any{"version": 0.0, "labels": []any{map[string]any{"to": "service", "from": []any{"app\U0001F600"}}}}},
		{[]string{"label-map", "apply", "-f", filepath.Join(dir, "a.yaml")}, "PUT maps/severity", map[string]any{"version": 2.0, "words": map[string]any{"P1": "critical"}}},
		{[]string{"label-map", "apply", "-f", "empty.yaml"}, "PUT maps/label", map[string]any{"version": 0.0}},
	} {
		a := newAPI(t, httptest.NewServer)
		if code, _, errOut := dispatch(t, a, nil, at(a), dir, c.argv...); code != 0 || !reflect.DeepEqual(a.asked, []string{c.route}) || !reflect.DeepEqual(a.body, c.body) {
			t.Errorf("%q: exit %d, %s; asked %q with %v, want %q with %v", c.argv, code, errOut, a.asked, a.body, c.route, c.body)
		}
	}
	// An id is one segment of the path, whatever is in it.
	a := newAPI(t, httptest.NewServer)
	if code, _, _ := dispatch(t, a, nil, at(a), dir, "ingest-token", "revoke", "../maps/label"); code != 1 || !reflect.DeepEqual(a.asked, []string{"DELETE tokens/..%2Fmaps%2Flabel"}) {
		t.Errorf("an id with a path: exit %d, asked %q", code, a.asked)
	}
}

// A token of an operator goes to a site over TLS that the operator trusts, or stays on this host.
func TestTheTokenStaysOnItsWay(t *testing.T) {
	plain, tls := newAPI(t, httptest.NewServer), newAPI(t, httptest.NewTLSServer)
	token := file(t, "  "+secret+"\n")
	ca := file(t, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tls.srv.Certificate().Raw})))
	const site = "https://example.com:8081"
	for name, c := range map[string]struct {
		a   *api
		cfg map[string]any
		env map[string]string
		err string // "" for a call that is made
	}{
		"the environment":          {plain, nil, at(plain), ""},
		"the config":               {plain, map[string]any{"url": plain.srv.URL + "/", "tokenFile": token}, nil, ""},
		"an authority of the site": {tls, map[string]any{"url": site, "tokenFile": token, "caFile": ca}, nil, ""},
		"another authority":        {tls, map[string]any{"url": site, "tokenFile": token}, nil, "certificate"},
		"no address":               {plain, nil, map[string]string{"AIOPS_API_TOKEN": secret}, "no address of a site"},
		"no token":                 {plain, nil, map[string]string{"AIOPS_API_URL": plain.srv.URL}, "no token of an operator"},
		"two tokens":               {plain, nil, map[string]string{"AIOPS_API_URL": plain.srv.URL, "AIOPS_API_TOKEN": "a b"}, "is no token"},
		"in clear to another host": {plain, nil, map[string]string{"AIOPS_API_URL": "http://example.com:8081", "AIOPS_API_TOKEN": secret}, "in clear"},
		"with a user":              {plain, nil, map[string]string{"AIOPS_API_URL": "https://me@example.com", "AIOPS_API_TOKEN": secret}, "is no address"},
	} {
		c.a.mu.Lock()
		c.a.asked = nil
		c.a.mu.Unlock()
		code, _, errOut := dispatch(t, c.a, c.cfg, c.env, "", "ingest-token", "list")
		if (code == 0) != (c.err == "") || !strings.Contains(errOut, c.err) || strings.Contains(errOut, secret) || (len(c.a.asked) == 1) != (c.err == "") {
			t.Errorf("%s: exit %d, %q after %q; want %q", name, code, errOut, c.a.asked, c.err)
		}
	}
	for name, cfg := range map[string]map[string]any{"a relative token": {"tokenFile": "token"}, "a relative authority": {"caFile": "ca.pem"}, "in clear": {"url": "http://site.example"}} {
		if _, err := row.Plugin.Decode(cfg); err == nil {
			t.Errorf("the row takes the config with %s", name)
		}
	}
}

// With no address the site is the process on the home, known by the one certificate in its run/admin.json.
func TestTheSiteOnThisHome(t *testing.T) {
	a, other := newAPI(t, httptest.NewTLSServer), newAPI(t, httptest.NewUnstartedServer)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mine := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, mine, mine, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	other.srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	other.srv.StartTLS()
	for name, c := range map[string]struct {
		on   *api // who listens on the port that the file names
		text func(port string, der []byte) string
		err  string
	}{
		"the process":     {a, announced, ""},
		"another process": {other, announced, "another process listens"},
		"no certificate":  {a, func(port string, _ []byte) string { return `{"port": ` + port + `}` }, "no certificate"},
		"no process":      {a, nil, "no address of a site"},
	} {
		home := t.TempDir()
		if c.text != nil {
			_, port, _ := net.SplitHostPort(strings.TrimPrefix(c.on.srv.URL, "https://"))
			run := filepath.Join(home, "run")
			if err := errors.Join(os.Mkdir(run, 0o700), os.WriteFile(filepath.Join(run, "admin.json"), []byte(c.text(port, a.srv.Certificate().Raw)), 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		code, _, errOut := dispatch(t, a, nil, map[string]string{"AIOPS_HOME": home, "AIOPS_API_TOKEN": secret}, "", "ingest-token", "list")
		if (code == 0) != (c.err == "") || !strings.Contains(errOut, c.err) || len(other.asked) > 0 {
			t.Errorf("%s: exit %d, %q; want %q", name, code, errOut, c.err)
		}
	}
}

func announced(port string, der []byte) string {
	b, _ := json.Marshal(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	return `{"port": ` + port + `, "certificate": ` + string(b) + `}`
}

// What refuses a call says why, and an answer that is none of the routes is an error.
func TestARefusalSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(http.ResponseWriter)
		want string
	}{
		"the route": {func(w http.ResponseWriter) {
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"error": "signals: the map was changed since"}`)
		}, "409 Conflict: signals: the map was changed since"},
		"no permission":       {func(w http.ResponseWriter) { http.Error(w, "forbidden", 403) }, "secrets.write"},
		"the public listener": {func(w http.ResponseWriter) { http.Error(w, "404 page not found", 404) }, "internal listener"},
		"away":                {func(w http.ResponseWriter) { http.Error(w, "the owner of the route is not active", 503) }, "503 Service Unavailable: the owner"},
		"a redirect":          {func(w http.ResponseWriter) { w.Header().Set("Location", "/login"); w.WriteHeader(302) }, "302 Found"},
		"a page":              {func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>") }, "not of the routes of signals"},
		"no token":            {func(w http.ResponseWriter) { _, _ = io.WriteString(w, "{}") }, "answers no token"},
	} {
		a := newAPI(t, httptest.NewServer)
		a.fail = c.fail
		if code, out, errOut := dispatch(t, a, nil, at(a), "", "ingest-token", "create", "--name", "x"); code != 1 || out != "" || !strings.Contains(errOut, c.want) || len(a.asked) != 1 {
			t.Errorf("%s: exit %d, %q, %q after %d calls; want %q", name, code, out, errOut, len(a.asked), c.want)
		}
	}
	a := newAPI(t, httptest.NewServer)
	a.fail = func(w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"tokens": [{"id": "1", "name": "a\u001b[2K"}]}`)
	}
	if _, out, _ := dispatch(t, a, nil, at(a), "", "ingest-token", "list"); strings.Contains(out, "\x1b") {
		t.Errorf("a name changes the terminal: %q", out)
	}
}
