// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
)

// stores stands in for the four stores behind the gateway, the traces store with the two addresses that its
// container has. It notes who writes what, answers the queries of the recordings and those by which the fleet
// is watched, and keeps the configuration of the alert router. test/telemetry reads what the writers send, and
// make s7-exit-compose has the real ones.
type stores struct {
	testing.TB
	srv   map[string]*httptest.Server
	lines func(query string) []stream

	mu     sync.Mutex
	wrote  map[string]bool // the signals that came
	agents map[string]bool // those that a query for the newest series finds
	alerts string          // the configuration of the alert router
}

// stream is one of the logs store, with its lines as a time in nanoseconds and a text.
type stream struct {
	labels map[string]string
	lines  [][2]string
}

// writes are the paths on which an agent writes, by the signal, each with the store that has to get it.
var writes = map[string][2]string{"/api/v1/push": {"metrics", "metrics-store"}, "/loki/api/v1/push": {"logs", "logs-store"},
	"/v1/traces": {"traces", "traces-store.distributor"}, "/push.v1.PusherService/Push": {"profiles", "profiles-store"}}

func newStores(t testing.TB, lines func(string) []stream) *stores {
	s := &stores{TB: t, srv: map[string]*httptest.Server{}, lines: lines, wrote: map[string]bool{}, agents: map[string]bool{}}
	for _, name := range []string{"metrics-store", "logs-store", "traces-store", "traces-store.distributor", "profiles-store"} {
		s.srv[name] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { s.serve(name, w, q) }))
		t.Cleanup(func() { s.srv[name].CloseClientConnections(); s.srv[name].Close() })
	}
	return s
}

func (s *stores) serve(store string, w http.ResponseWriter, q *http.Request) {
	body, err := io.ReadAll(q.Body)
	if err != nil {
		return // the gateway left
	}
	// Whoever asks through the gateway asks as the tenant of the token, and the token stays there.
	if got := q.Header.Values("X-Scope-OrgID"); len(got) != 1 || got[0] != "default" || q.Header.Get("Authorization") != "" {
		s.Errorf("%s is asked %s for the tenants %q, with a credential: %t", store, q.URL.Path, got, q.Header.Get("Authorization") != "")
	}
	if to, is := writes[q.URL.Path]; is {
		if to[1] != store {
			s.Errorf("a write of %s reaches %s", to[0], store)
		}
		s.mu.Lock()
		s.wrote[to[0]] = true
		s.mu.Unlock()
		w.Header().Set("Content-Type", q.Header.Get("Content-Type"))
		return
	}
	asked := q.URL.Query()
	if form, err := url.ParseQuery(string(body)); err == nil && q.Header.Get("Content-Type") == "application/x-www-form-urlencoded" {
		maps.Copy(asked, form)
	}
	w.Header().Set("Content-Type", "application/json")
	say := func(kind string, result any) {
		if err := json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": kind, "result": result}}); err != nil {
			s.Error(err)
		}
	}
	switch {
	case q.Method == http.MethodPost && strings.HasSuffix(q.URL.Path, "/api/v1/alerts"):
		var in struct {
			Config string `yaml:"alertmanager_config"`
		}
		if err := yaml.Unmarshal(body, &in); err != nil || in.Config == "" {
			s.Errorf("the alert router gets no configuration: %v", err)
		}
		s.mu.Lock()
		s.alerts = in.Config
		s.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	case strings.HasSuffix(q.URL.Path, "/query_range") && store == "logs-store":
		out := []any{}
		for _, x := range s.lines(asked.Get("query")) {
			lines := slices.Clone(x.lines)
			slices.SortFunc(lines, func(a, b [2]string) int { return strings.Compare(b[0], a[0]) })
			if asked.Get("direction") == "forward" {
				slices.Reverse(lines)
			}
			out = append(out, map[string]any{"stream": x.labels, "values": lines})
		}
		say("streams", out)
	case strings.HasSuffix(q.URL.Path, "/api/v1/query"):
		// The newest sample of each agent, which the fleet asks for one that fell silent. Any other query finds nothing.
		out := []any{}
		s.mu.Lock()
		for id := range s.agents {
			if now := time.Now().Unix(); strings.Contains(asked.Get("query"), "timestamp(") {
				out = append(out, map[string]any{"metric": map[string]string{"fleet_collector_id": id}, "value": []any{now, fmt.Sprint(now)}})
			}
		}
		s.mu.Unlock()
		say("vector", out)
	default: // what stack-provisioning asks of a store that has nothing
		_, _ = io.WriteString(w, "[]")
	}
}

// has are the signals that somebody wrote.
func (s *stores) has() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.wrote)
}

func (s *stores) router() string { s.mu.Lock(); defer s.mu.Unlock(); return s.alerts }

// chartAPI is the API server of the cluster as far as the two jobs of the agent chart ask it: one Secret, the
// namespaces and the reports of a scanner. kubetest has the part that the kernel asks.
type chartAPI struct {
	*httptest.Server
	mu   sync.Mutex
	n    int
	kept map[string]kubetest.Object
}

const chartToken = "of-the-jobs-of-the-chart"

func newChartAPI(t testing.TB) *chartAPI {
	c := &chartAPI{kept: map[string]kubetest.Object{}}
	c.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		answer := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
		if q.Header.Get("Authorization") != "Bearer "+chartToken {
			answer(http.StatusUnauthorized, nil)
			return
		}
		switch q.Method {
		case http.MethodPost:
			var o kubetest.Object
			if err := json.NewDecoder(q.Body).Decode(&o); err != nil {
				t.Errorf("an object that nobody can read: %v", err)
				return
			}
			meta, _ := o["metadata"].(map[string]any)
			c.put(q.URL.Path+"/"+fmt.Sprint(meta["name"]), o)
			answer(http.StatusCreated, o)
		case http.MethodGet:
			if o, there := c.kept[q.URL.Path]; there {
				answer(http.StatusOK, o)
				return
			}
			items := []any{}
			for _, p := range slices.Sorted(maps.Keys(c.kept)) {
				if at, _ := filepath.Split(p); at == q.URL.Path+"/" {
					items = append(items, c.kept[p])
				}
			}
			if strings.Contains(q.URL.Path, "/secrets/") {
				answer(http.StatusNotFound, nil)
				return
			}
			answer(http.StatusOK, map[string]any{"kind": "List", "metadata": map[string]string{"resourceVersion": fmt.Sprint(c.n)}, "items": items})
		default:
			t.Errorf("a job of the chart asks %s %s", q.Method, q.URL.Path)
		}
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *chartAPI) put(path string, o kubetest.Object) {
	c.n++
	meta, _ := o["metadata"].(map[string]any)
	meta["resourceVersion"] = fmt.Sprint(c.n)
	if text, is := o["stringData"].(map[string]any); is { // which an API server keeps as data
		data := map[string]any{}
		for k, v := range text {
			data[k] = []byte(fmt.Sprint(v))
		}
		o["data"] = data
		delete(o, "stringData")
	}
	c.kept[path] = o
}

func (c *chartAPI) has(objects map[string]kubetest.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for path, o := range objects {
		c.put(path, o)
	}
}

func (c *chartAPI) authority() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate().Raw}))
}

// atHome are the addresses that the templates of the agent name, on the loopback address of the host. A run has
// several hosts on this one machine, so each has a loopback address of its own, of the same length.
var atHome = []string{"127.0.0.1:12345", "127.0.0.1:4317", "127.0.0.1:4318"}

// hosts counts those of this process, so that no two get one address.
var hosts atomic.Int32

// loopback is an address on which nobody has the ports of the agent.
func loopback(t testing.TB) string {
	t.Helper()
next:
	for {
		n := hosts.Add(1) + 1
		if n > 9 {
			t.Fatal("agents have the ports on every address that was tried")
		}
		var middle [2]byte
		_, _ = rand.Read(middle[:]) // for the other processes of this machine
		is := fmt.Sprintf("127.%d.%d.%d", middle[0]%10, middle[1]%10, n)
		for _, at := range atHome {
			l, err := net.Listen("tcp", strings.Replace(at, "127.0.0.1", is, 1))
			if err != nil {
				continue next
			}
			_ = l.Close()
		}
		return is
	}
}

// secretFile is where the configuration of an agent, the served one included, has its secret. A test may write
// no file below /etc, so it reads another path of the same length: in the local configuration by an edit, and
// in the served one by relay, which puts the address of the host in too. The rest is as install.sh leaves it.
const secretFile = "/etc/aiops-agent/client_secret"

// joins runs the two installers: install.sh on a host with the pinned package of the agent, out of a mirror of
// its site, and in the cluster the job of the agent chart that enrols it.
func (r *replay) joins(t *testing.T) (string, string, time.Time) {
	t.Helper()
	began, dir := time.Now(), filepath.Dir(r.state)
	h := &replayedHost{replay: r, root: filepath.Join(dir, "host"), stubs: filepath.Join(dir, "stubs"), ip: loopback(t)}
	features, log := filepath.Join(dir, "features.yaml"), filepath.Join(h.root, "var/log/app/web.log")
	r.check(write(log, ""), write(features, "apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: leg-a}\nfeatures:\n  hostMetrics: {enabled: true}\n  hostLogs: {enabled: true, journal: false, files: ["+
		fmt.Sprintf("%q", log)+"]}\n  otlpReceiver: {enabled: true}\n  ebpfTraces: {enabled: false}\n"))
	_, err := r.ctl(t, admin, "agent", "features", "apply", "-f", features)
	made, failed := r.ctl(t, admin, "agent", "token", "create", "--uses", "2")
	token := filepath.Join(dir, "bootstrap-token")
	r.check(err, failed, write(token, strings.TrimSpace(made)))
	h.install(t, token)
	h.starts(t)
	r.hostID = h.id
	r.stores.mu.Lock()
	r.stores.agents[h.id] = true
	r.stores.mu.Unlock()
	h.works(t, log)

	said := r.job(t, "command-cluster", "agent", "cluster", "enrol", "--edge-url="+r.edge, "--cluster="+r.play.Workload.Labels["cluster"], "--pods=4", "--token-file="+token)
	_, cluster, ok := strings.Cut(said, " is enrolled as ")
	if !ok {
		t.Fatalf("the job of the chart says %q", said)
	}
	r.clusterID = strings.TrimSpace(cluster)
	// An upgrade of the chart runs the job again, which finds the client there.
	if said = r.job(t, "command-cluster", "agent", "cluster", "enrol", "--edge-url="+r.edge, "--cluster="+r.play.Workload.Labels["cluster"], "--pods=4"); !strings.Contains(said, "its client gets a token") {
		t.Errorf("the job of an upgrade says %q", said)
	}
	return h.id, r.clusterID, began
}

// sends sees what the stores were sent.
func (r *replay) sends(_ *testing.T, _ string) map[string]bool { return r.stores.has() }

type replayedHost struct {
	*replay
	root, stubs, id string
	ip              string // its loopback address
}

// The programs of a host that change it. The package manager unpacks below the root of the test.
const (
	stubID      = "#!/bin/sh\necho 0\n"
	stubPackage = `#!/bin/sh
case ${0##*/} in
dpkg-query) [ ! -x "$AIOPS_ROOT/usr/bin/alloy" ] || printf 'install ok installed 1.21.3-1' ;;
dpkg) dpkg-deb -x "$3" "$AIOPS_ROOT" ;;
esac
`
)

func (h *replayedHost) install(t *testing.T, token string) {
	t.Helper()
	pkg := pinned(t, "AIOPS_AGENT_PACKAGE")
	dir := filepath.Dir(h.root)
	release, err := os.ReadFile("/etc/os-release")
	var random [16]byte
	_, _ = rand.Read(random[:]) // it never fails
	h.check(err, write(filepath.Join(h.root, "etc/machine-id"), hex.EncodeToString(random[:])+"\n"), write(filepath.Join(h.root, "etc/os-release"), string(release)),
		os.MkdirAll(filepath.Join(h.root, "var/lib/alloy/data"), 0o755), os.Symlink("/sys", filepath.Join(h.root, "sys")),
		os.MkdirAll(filepath.Join(dir, "packages"), 0o755), os.Symlink(pkg, filepath.Join(dir, "packages", "alloy-1.21.3-1.amd64.deb")), os.MkdirAll(h.stubs, 0o755))
	for name, text := range map[string]string{"id": stubID, "dpkg": stubPackage, "dpkg-query": stubPackage, "systemctl": stubPackage} {
		h.check(os.WriteFile(filepath.Join(h.stubs, name), []byte(text), 0o755))
	}
	cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(repo(), "agent", "install", "install.sh"), "--edge-url", h.edge, "--token-file", token, "--attr", "env=prod",
		"--package-source", "file://"+filepath.Join(dir, "packages"))
	cmd.Env = append(os.Environ(), "AIOPS_ROOT="+h.root, "PATH="+h.stubs+":"+os.Getenv("PATH"), "CURL_CA_BUNDLE="+h.state+"/tls/ca.pem")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if h.id = h.env("etc/aiops-agent/agent.env")["AIOPS_AGENT_ID"]; h.id == "" {
		t.Fatal("install.sh left no id of the agent")
	}
}

// env reads an environment file of the unit of the agent.
func (h *replayedHost) env(name string) map[string]string {
	b, err := os.ReadFile(filepath.Join(h.root, name))
	h.check(err)
	out := map[string]string{}
	for l := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		out[k] = v
	}
	return out
}

// starts runs the agent as its unit does, until the test ends. The command of the unit is held to its form by
// test/telemetry.
func (h *replayedHost) starts(t *testing.T) {
	t.Helper()
	var random [8]byte
	_, _ = rand.Read(random[:])
	secret := ("/dev/shm/aiops-leg-a-" + hex.EncodeToString(random[:]))[:len(secretFile)]
	h.check(os.Symlink(h.root+secretFile, secret))
	h.Cleanup(func() { _ = os.Remove(secret) })
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { h.pass(w, q, secret) }))
	h.Cleanup(func() { relay.CloseClientConnections(); relay.Close() })

	facts := exec.CommandContext(t.Context(), "sh", filepath.Join(h.root, "usr/local/libexec/aiops-agent/facts.sh"))
	facts.Env = append(os.Environ(), "AIOPS_ROOT="+h.root)
	if out, err := facts.CombinedOutput(); err != nil {
		t.Fatalf("facts.sh: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(h.root, "etc/alloy/config.alloy"))
	h.check(err)
	text := string(b)
	for old, now := range map[string]string{secretFile: secret, `sys.env("AIOPS_EDGE_URL") + "/fleet"`: fmt.Sprintf("%q", relay.URL+"/fleet"), `"1m"`: `"10s"`} {
		if strings.Count(text, old) != 1 {
			t.Fatalf("the configuration of the host has %d times %q, want one", strings.Count(text, old), old)
		}
		text = strings.Replace(text, old, now, 1)
	}
	config := filepath.Join(h.root, "config.alloy")
	h.check(os.WriteFile(config, []byte(text), 0o600))
	cmd := proc.Command(context.Background(), filepath.Join(h.root, "usr/bin/alloy"), "run", "--disable-reporting", "--server.http.listen-addr="+h.ip+":12345", "--storage.path="+filepath.Join(h.root, "var/lib/alloy/data"), config)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SSL_CERT_FILE=" + h.state + "/tls/ca.pem"}
	for _, name := range []string{"etc/aiops-agent/agent.env", "run/aiops-agent/facts.env"} {
		for k, v := range h.env(name) {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	h.runs("the agent", cmd)
}

// pass hands a call of the agent to the gateway, and the answer back with the path of the secret here.
func (h *replayedHost) pass(w http.ResponseWriter, q *http.Request, secret string) {
	out, err := http.NewRequestWithContext(q.Context(), q.Method, h.edge+q.URL.Path, q.Body)
	if err != nil {
		h.Error(err)
		return
	}
	out.Header, out.ContentLength = q.Header.Clone(), q.ContentLength
	out.Header.Set("Accept-Encoding", "identity") // or the path could not be found in the answer
	res, err := h.client.Do(out)
	if err != nil {
		http.Error(w, "no gateway", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		http.Error(w, "no gateway", http.StatusBadGateway)
		return
	}
	maps.Copy(w.Header(), res.Header)
	w.WriteHeader(res.StatusCode)
	body = bytes.ReplaceAll(body, []byte(secretFile), []byte(secret))
	for _, at := range atHome {
		body = bytes.ReplaceAll(body, []byte(at), []byte(strings.Replace(at, "127.0.0.1", h.ip, 1)))
	}
	_, _ = w.Write(body)
}

// works has an application on the host write a line each second and send a span over OTLP, until the test ends.
func (h *replayedHost) works(t *testing.T, log string) {
	t.Helper()
	f, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0)
	h.check(err)
	stop, done := make(chan struct{}), make(chan struct{})
	h.Cleanup(func() { close(stop); <-done; _ = f.Close() })
	go func() {
		defer close(done)
		for n := 1; ; n++ {
			_, _ = fmt.Fprintf(f, "request %d is served\n", n)
			at := time.Now().UnixNano()
			span := fmt.Sprintf(`{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"web"}}]},"scopeSpans":[{"spans":[{"traceId":"%032x","spanId":"%016x","name":"GET /","kind":2,"startTimeUnixNano":"%d","endTimeUnixNano":"%d"}]}]}]}`, n, n, at, at)
			if res, err := http.Post("http://"+h.ip+":4318/v1/traces", "application/json", strings.NewReader(span)); err == nil { // the receiver is there once the first configuration is served
				_ = res.Body.Close()
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

// liveOn runs the part that a maintainer starts by hand on the site of a replay on which leg A has passed. The
// commands of its map ask a server of this test, which does on the estate what the replay does there. So that
// script has run, and what it lacks is a real estate.
func liveOn(t *testing.T, r *replay, cluster string) {
	t.Helper()
	ctl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		do, there := map[string]func(){"/deploy": func() { r.deploys(t) }, "/scan": func() { r.scans(t) },
			"/break-workload": func() { r.breaks(t, workload) }, "/heal-workload": func() { r.heals(t, workload) },
			"/break-host": func() { r.breaks(t, host) }, "/heal-host": func() { r.heals(t, host) }}[q.URL.Path]
		if there {
			do()
		}
		_, _ = io.WriteString(w, "done")
	}))
	defer ctl.Close()
	dir := t.TempDir()
	put := func(name, text string) string {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	m := *r.m
	m.Name, m.Live = "default, on a site that is up", &Live{API: r.api, Ctl: command(t, "aiopsctl"), Home: r.p.Home, Tokens: map[string]string{}, Workload: r.broken(workload),
		Weights: "recorded", Commands: map[string][]string{}, Signals: map[string]Look{}, Reader: put("reader", r.readerDSN)}
	for who, name := range map[string]string{"admin": admin, "operator": operator, "approver": approver} {
		m.Live.Tokens[who] = put(who+".token", r.people.Token("default", name))
	}
	m.Live.Agents.Host, m.Live.Agents.Cluster = r.hostID, cluster
	for _, step := range Steps()[2:] {
		m.Live.Commands[step] = []string{"curl", "-sSf", "-X", "POST", ctl.URL + "/" + step}
	}
	ca := filepath.Join(r.state, "tls", "ca.pem")
	for signal, look := range map[string]Look{"metrics": {URL: "/prometheus/api/v1/query?query=timestamp(up)", Finds: `"fleet_collector_id":"{{.Host}}"`},
		"logs": {URL: "/loki/api/v1/query_range?query=%7Bevidence%3D%22change%22%2Cfleet_collector_id%3D%22{{.Host}}%22%7D&start=1&end=2", Finds: `"values":`}} {
		token, err := r.run(admin, r.api, "service-token", "create", "--name", "live-"+signal, "--scope", signal+":read")
		if err != nil {
			t.Fatal(err)
		}
		m.Live.Signals[signal] = Look{URL: r.edge + look.URL, Token: put(signal+".token", token), CA: ca, Finds: look.Finds}
	}
	for _, signal := range []string{"traces", "profiles"} { // of which the stand-ins answer no query
		m.Live.Signals[signal] = Look{URL: ctl.URL + "/" + signal, Finds: "done"}
	}
	b, err := yaml.Marshal(&m)
	if err != nil {
		t.Fatal(err)
	}
	read, err := Read(filepath.Join(dir, put("map.yaml", string(b))))
	if err != nil {
		t.Fatal(err)
	}
	runLive(t, read, "dev-by-the-live-script") // which no record of a real site is called
}

// scriptFiles are those that name the parts of a site by their roles alone. What stands in for something
// speaks its protocol, and so may name it.
var scriptFiles = []string{"provider_map.go", "leg_a_test.go", "leg_b_test.go", "leg_c_test.go", "leg_d_test.go", "leg_f_test.go", "live_test.go", "release_test.go"}

// TestNoScriptNamesAnUpstream (U1): no script holds a name of the register of the upstreams.
func TestNoScriptNamesAnUpstream(t *testing.T) {
	var register struct {
		Entries []struct{ Names []string }
	}
	b, err := os.ReadFile(filepath.Join(repo(), "tools", "upstream-components.yaml"))
	if err := errors.Join(err, yaml.Unmarshal(b, &register)); err != nil {
		t.Fatal(err)
	}
	// Words of the language that are names too, the line of the licence, and the driver by which the tests of
	// the repository read its database.
	common := []string{"go", "golang", "checkout", "kind", "packaging", "spdx", "pgx"}
	n := 0
	for _, file := range scriptFiles {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range register.Entries {
			for _, name := range e.Names {
				if n++; slices.Contains(common, name) {
					continue
				}
				if m := regexp.MustCompile(`(?i)(^|[^a-z0-9])` + regexp.QuoteMeta(name) + `([^a-z0-9]|$)`).FindString(string(text)); m != "" {
					t.Errorf("%s names %q", file, strings.TrimSpace(m))
				}
			}
		}
	}
	if n < 300 {
		t.Errorf("only %d names were looked for", n)
	}
}

// TestTheDefaultMap: each role of the default map has a row of the two profiles that leg A runs on, so none is
// of an optional upstream plugin, whose bundles no profile lists; and no on-call provider and no chat surface is
// bound (leg F2). A map that leaves a role out, or binds one that is none, is refused.
func TestTheDefaultMap(t *testing.T) {
	m, err := Read(filepath.Join("providers", "default.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Rows[OnCall] != "" || m.Rows[Chat] != "" || m.Live != nil {
		t.Errorf("the default map binds %q and %q", m.Rows[OnCall], m.Rows[Chat])
	}
	for _, profile := range []string{"self-host-full", "dev"} {
		var p struct{ Bundles []string }
		b, err := os.ReadFile(filepath.Join(repo(), "dist", "profiles", profile, "profile.yaml"))
		if err := errors.Join(err, yaml.Unmarshal(b, &p)); err != nil {
			t.Fatal(err)
		}
		listed := ""
		for _, name := range p.Bundles {
			b, err := os.ReadFile(filepath.Join(repo(), "dist", "bundles", name, "bundle.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			listed += string(b)
		}
		for _, role := range Roles() {
			row := m.Rows[role][strings.LastIndex(m.Rows[role], ":")+1:]
			if row != "" && !regexp.MustCompile(`\bid: `+regexp.QuoteMeta(row)+`[,\s]`).MatchString(listed) {
				t.Errorf("%s: no bundle of %s has the row %s", role, profile, row)
			}
		}
	}
	text, err := os.ReadFile(filepath.Join("providers", "default.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ old, new, says string }{
		"a role that is left out": {"  harness: harness-native\n", "", "which row has the role harness"},
		"a role with no row":      {"  logs: tool-logs-query\n", "  logs: \"\"\n", "no row has the role logs"},
		"no role":                 {"  chat: \"\"\n", "  chat: \"\"\n  pager: x\n", "pager is no role"},
		"a key that is none":      {"recordings:", "recording:", "recording"},
	} {
		file := filepath.Join(t.TempDir(), "map.yaml")
		if err := os.WriteFile(file, []byte(strings.Replace(string(text), c.old, c.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(file); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want an error that says %q", name, err, c.says)
		}
	}
}
