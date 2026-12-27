// SPDX-License-Identifier: Apache-2.0

package commandcluster_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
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

	row "github.com/mutex-solutions/aiops-platform/plugins/command-cluster"
	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

var update = flag.Bool("update", false, "rewrite the help goldens")

const (
	bootstrap = "aiops-bt.acme.the-bootstrap-token"
	edgeURL   = "https://example.com:8443"
	object    = "/api/v1/namespaces/telemetry/secrets/aiops-agent-client"
)

// world is a gateway with the two routes of an enrolment, as auth-endpoints serves them, and the
// API server of the cluster with its one Secret.
type world struct {
	*testing.T
	edge, api *httptest.Server
	account   string // the directory of the service account
	files     string // the bootstrap token and the authority
	config    map[string]any

	mu      sync.Mutex
	secret  map[string]string // the data of the Secret, nil for none
	version int
	clients map[string]string // the secret of each client that is not revoked
	made    int
	issued  int
	busy    bool // a rotation is under way
	down    bool // the gateway answers 503
	calls   []string
	facts   map[string]any // of the last enrolment
}

func newWorld(t *testing.T) *world {
	w := &world{T: t, clients: map[string]string{}, account: t.TempDir(), files: t.TempDir()}
	w.edge, w.api = httptest.NewTLSServer(http.HandlerFunc(w.serveEdge)), httptest.NewTLSServer(http.HandlerFunc(w.serveAPI))
	t.Cleanup(w.edge.Close)
	t.Cleanup(w.api.Close)
	ca := func(s *httptest.Server) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
	}
	for name, text := range map[string]string{w.account + "/token": "the-account", w.account + "/namespace": "telemetry", w.account + "/ca.crt": ca(w.api),
		w.files + "/token": bootstrap + "\n", w.files + "/ca.pem": ca(w.edge)} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.config = map[string]any{"apiUrl": "https://example.com:6443", "account": w.account, "caFile": w.files + "/ca.pem"}
	return w
}

func (w *world) note(format string, a ...any) { w.calls = append(w.calls, fmt.Sprintf(format, a...)) }

func (w *world) serveEdge(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id, secret, basic := r.BasicAuth()
	good := basic && w.clients[id] != "" && w.clients[id] == secret
	if w.down {
		rw.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /oauth2/token":
		w.note("token")
		if _ = r.ParseForm(); r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Has("client_secret") {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		if !good {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.PostFormValue("grant_type") != "client_credentials" || r.PostFormValue("scope") != "metrics:write" { // as auth-endpoints has it
			http.Error(rw, `{"error":"invalid_scope"}`, http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(rw, `{"access_token":"x","token_type":"Bearer","expires_in":900}`)
	case "POST /v1/enrol":
		w.facts = nil
		if err := json.NewDecoder(r.Body).Decode(&w.facts); err != nil || w.facts["kind"] != "cluster" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(rw, "the facts are of no cluster", http.StatusBadRequest)
			return
		}
		switch {
		case good && w.busy:
			w.note("rotate-busy")
			http.Error(rw, "a rotation of this agent is under way", http.StatusConflict)
			return
		case good:
			w.note("rotate")
		case r.Header.Get("Authorization") == "Bearer "+bootstrap:
			w.note("enrol")
			w.made++
			id = fmt.Sprintf("acme.%d", w.made)
		default:
			http.Error(rw, "the credential is refused", http.StatusUnauthorized)
			return
		}
		w.issued++
		w.clients[id] = fmt.Sprintf("a-secret-of-%s-%d", id, w.issued)
		_ = json.NewEncoder(rw).Encode(map[string]string{"agentId": id, "clientSecret": w.clients[id], "edgeUrl": edgeURL})
	default:
		rw.WriteHeader(http.StatusNotFound)
	}
}

func (w *world) serveAPI(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer the-account" {
		rw.WriteHeader(http.StatusUnauthorized)
		return
	}
	var in struct {
		Metadata   map[string]any
		Type       string
		StringData map[string]string
	}
	if r.Method != http.MethodGet {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	put := func(how string, code int) {
		w.note("%s", how)
		w.version++
		w.secret = maps.Clone(in.StringData)
		rw.WriteHeader(code)
		_, _ = io.WriteString(rw, "{}")
	}
	switch route := r.Method + " " + r.URL.Path; {
	case route == "GET "+object && w.secret == nil:
		rw.WriteHeader(http.StatusNotFound)
	case route == "GET "+object:
		data := map[string]string{}
		for k, v := range w.secret {
			data[k] = base64.StdEncoding.EncodeToString([]byte(v))
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"kind": "Secret", "metadata": map[string]any{"name": "aiops-agent-client", "resourceVersion": fmt.Sprint(w.version)}, "data": data})
	case route == "POST /api/v1/namespaces/telemetry/secrets" && w.secret == nil && in.Metadata["name"] == "aiops-agent-client":
		put("create", http.StatusCreated)
	case route == "PUT "+object && in.Metadata["resourceVersion"] == fmt.Sprint(w.version):
		put("update", http.StatusOK)
	default:
		rw.WriteHeader(http.StatusForbidden)
	}
}

// took returns the calls since the last time.
func (w *world) took() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.calls
	w.calls = nil
	return out
}

func (w *world) mount() (*kernel.Root, *kernel.Fiber) {
	root := kerneltest.New(w.T)
	dials, p := dialerfake.New()
	dials.Route("example.com:8443", w.edge.Listener.Addr().String())
	dials.Route("example.com:6443", w.api.Listener.Addr().String())
	kerneltest.Mount(root, p)
	return root, root.Plugin(row.Plugin, w.config)
}

// enrol runs the command with the flags of the Job and more.
func (w *world) enrol(more ...string) (code int, said string) {
	w.Helper()
	root, _ := w.mount()
	rec, p := fake.New()
	kerneltest.Mount(root, p)
	if err := root.Settle(w.Context()); err != nil {
		w.Fatal(err)
	}
	var out, errw bytes.Buffer
	argv := append([]string{"agent", "cluster", "enrol", "--edge-url", edgeURL, "--cluster", "prod-east", "--pods", "7", "--token-file", filepath.Join(w.files, "token")}, more...)
	code, _ = rec.Dispatch(w.Context(), argv, commands.Streams{In: strings.NewReader(""), Out: &out, Err: &errw})
	said = out.String() + errw.String()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range append(slices.Collect(maps.Values(w.clients)), bootstrap, "the-account") {
		if strings.Contains(said, s) {
			w.Errorf("a secret is in %q", said)
		}
	}
	return code, said
}

// The table of ADR-005 decision 3: what the Job does for what it finds.
func TestTheJobDoesWhatItFinds(t *testing.T) {
	w := newWorld(t)
	// No Secret.
	if code, said := w.enrol(); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if got := w.took(); !slices.Equal(got, []string{"enrol", "create"}) || w.facts["clusterName"] != "prod-east" || w.facts["podCount"] != 7.0 {
		t.Errorf("with no Secret the job made %q with the facts %v", got, w.facts)
	}
	first := maps.Clone(w.secret)
	if first["client_id"] != "acme.1" || first["client_secret"] != w.clients["acme.1"] || first["edge_url"] != edgeURL {
		t.Errorf("the Secret holds %v", first)
	}
	// A client that gets a token: no use of the bootstrap token, and no write.
	if code, said := w.enrol(); code != 0 || !maps.Equal(w.secret, first) {
		t.Errorf("exit %d: %s", code, said)
	}
	if got := w.took(); !slices.Equal(got, []string{"token"}) {
		t.Errorf("with a good client the job made %q, want one token", got)
	}
	// Another value of the rotation: a new secret of the same client, by that client.
	if code, said := w.enrol("--rotation", "2027-01"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if got := w.took(); !slices.Equal(got, []string{"rotate", "update"}) || w.secret["client_id"] != "acme.1" || w.secret["client_secret"] == first["client_secret"] || w.secret["client_secret"] != w.clients["acme.1"] {
		t.Errorf("a rotation made %q and left %v", got, w.secret)
	}
	if code, said := w.enrol("--rotation", "2027-01"); code != 0 || !slices.Equal(w.took(), []string{"token"}) {
		t.Errorf("the same rotation again: exit %d: %s", code, said)
	}
	// Both secrets are in use, so nothing changes and the next upgrade asks again.
	held := maps.Clone(w.secret)
	w.busy = true
	if code, said := w.enrol("--rotation", "2027-02"); code == 0 || !strings.Contains(said, "a rotation of this cluster is under way") || !maps.Equal(w.secret, held) {
		t.Errorf("a rotation under way: exit %d: %s", code, said)
	}
	w.busy = false
	w.took()
	// A client that is refused.
	delete(w.clients, "acme.1")
	if code, said := w.enrol(); code == 0 || !strings.Contains(said, "revoked") || !strings.Contains(said, "enrol.replace") || !maps.Equal(w.secret, held) {
		t.Errorf("a revoked client: exit %d: %s", code, said)
	}
	if code, said := w.enrol("--rotation", "2027-02"); code == 0 || !strings.Contains(said, "revoked") {
		t.Errorf("a rotation of a revoked client: exit %d: %s", code, said)
	}
	w.took()
	if code, said := w.enrol("--replace"); code != 0 || w.secret["client_id"] != "acme.2" {
		t.Errorf("a replacement: exit %d: %s; the Secret holds %v", code, said, w.secret)
	}
	if got := w.took(); !slices.Equal(got, []string{"token", "enrol", "update"}) {
		t.Errorf("a replacement made %q", got)
	}
}

// What the job cannot tell from a revoked client it does not take for one: it fails, writes nothing
// and spends no use of the token, and the Job runs again.
func TestAGatewayThatDoesNotAnswerChangesNothing(t *testing.T) {
	w := newWorld(t)
	if code, said := w.enrol(); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	held := maps.Clone(w.secret)
	w.took()
	w.down = true
	if code, said := w.enrol("--replace"); code == 0 || strings.Contains(said, "revoked") || len(w.took()) != 0 || !maps.Equal(w.secret, held) {
		t.Errorf("exit %d: %s", code, said)
	}
}

func TestTheJobRefuses(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		more []string
		says string
		code int
	}{
		"an edge in clear":    {[]string{"--edge-url", "http://example.com"}, "https", 2},
		"no number of pods":   {[]string{"--pods", "-1"}, "--pods", 2},
		"no bootstrap token":  {[]string{"--token-file", ""}, "enrol.tokenSecret", 1},
		"a name of no Secret": {[]string{"--secret", "../x"}, "--secret", 2},
	} {
		if code, said := w.enrol(c.more...); code != c.code || !strings.Contains(said, c.says) {
			t.Errorf("%s: exit %d, want %d: %s", name, code, c.code, said)
		}
	}
	w.config["caFile"] = ""
	if code, said := w.enrol(); code != 1 || !strings.Contains(said, "certificate") {
		t.Errorf("a gateway whose authority the job does not have: exit %d: %s", code, said)
	}
	if got := w.took(); len(got) != 0 || w.secret != nil {
		t.Errorf("a refusal made %q and left %v", got, w.secret)
	}
}

// MountCommands mounts the row on a root of its own for the obligations of commands, as step 5 of
// plugin check does. The cluster of the fixtures is enrolled.
func MountCommands(t *testing.T) (conformance.Subject, *kernel.Root) {
	w := newWorld(t)
	w.clients["acme.1"] = "a-secret"
	w.secret = map[string]string{"client_id": "acme.1", "client_secret": "a-secret", "edge_url": edgeURL}
	root, f := w.mount()
	return conformance.Contribution(f, "fixtures"), root
}

// The row keeps the obligations of a command on the cases of its fixtures (ADR-061 decision 5).
func TestObligations(t *testing.T) {
	conformance.Run(t, MountCommands)
}

// The help of the command is the CLI spec (ADR-061 decision 30).
func TestHelp(t *testing.T) { conformance.Help(t, MountCommands, *update) }
