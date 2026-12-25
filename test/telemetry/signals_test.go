// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// sdkHost is the host_id that the application of the tests sends, as an SDK does.
const sdkHost = "host-id-of-the-sdk"

// writes are the paths on which agents write, each with its store.
var writes = map[string]string{"/api/v1/push": "metrics-store", "/otlp/v1/metrics": "metrics-store", "/loki/api/v1/push": "logs-store", "/otlp/v1/logs": "logs-store",
	"/v1/traces": "traces-store.distributor", "/push.v1.PusherService/Push": "profiles-store"}

// TestAHostBehindTheGateway takes one host through the exit (ADR-068, X2, X3, X4 and X6), with the
// pinned agent and the pinned proxy: install.sh makes it one of the fleet, its four signals reach the
// stores under its tenant with the stamps of ADR-025, and nothing that it writes is lost while the
// signing key turns and while its secret is another one.
func TestAHostBehindTheGateway(t *testing.T) {
	t.Parallel()
	const every5m = "- {id: auth-keys, config: {every: 5m, margin: 5m}}\n" // the least that the row takes
	s := newSite(t, every5m, 0)
	s.until(firstTenant, "the first tenant", saga, "default done")
	h := s.newHost()
	files, err := json.Marshal([]string{filepath.Join(h.root, "var/log/app/*.log")})
	s.must(err)
	features := filepath.Join(filepath.Dir(h.root), "exit.yaml")
	s.must(os.WriteFile(features, []byte("apiVersion: aiops/v1\nkind: AgentFeatures\nmetadata: {name: exit}\nfeatures:\n  hostMetrics: {enabled: true}\n  hostLogs: {enabled: true, journal: false, files: "+
		string(files)+"}\n  otlpReceiver: {enabled: true}\n  ebpfTraces: {enabled: false}\n"), 0o600))
	s.ctl(t, "agent", "features", "apply", "-f", features)
	bootstrap := filepath.Join(filepath.Dir(h.root), "token")
	s.must(os.WriteFile(bootstrap, []byte(s.ctl(t, "agent", "token", "create", "--uses", "2")), 0o600))

	began := time.Now()
	if !t.Run("install", func(t *testing.T) {
		h.install(t, "--edge-url", s.edge, "--token-file", bootstrap, "--attr", "env=prod", "--package-source", "file://"+filepath.Join(filepath.Dir(h.root), "packages"))
		row := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(h.id) + ` +\S+ +host +active +.*$`)
		listed := ""
		for listed == "" && time.Since(began) < 2*time.Minute {
			time.Sleep(time.Second)
			listed = row.FindString(s.ctl(t, "agent", "list"))
		}
		if listed == "" {
			t.Fatalf("the agent is not in agent list within two minutes:\n%s", s.ctl(t, "agent", "list"))
		}
		t.Logf("in agent list %s after the start of install.sh: %s", time.Since(began).Round(time.Second), listed)
	}) {
		return
	}

	// The writes that are counted: a line, a span, an OTLP line and an OTLP number of an application
	// on the host, all through the agent, and one write a second straight at the gateway.
	log, err := os.OpenFile(filepath.Join(h.root, "var/log/app/exit.log"), os.O_WRONLY|os.O_APPEND, 0)
	s.must(err)
	defer log.Close()
	lines := every(t, time.Second, func(n int) { fmt.Fprintf(log, "%s%d\n", mark, n) })
	resource := map[string]string{"service.name": "exit-app", "host.id": sdkHost}
	for end := time.Now().Add(2 * time.Minute); send("http://127.0.0.1:4318", 0, resource) != nil; time.Sleep(time.Second) {
		if time.Now().After(end) {
			t.Fatal("the OTLP receiver of the agent does not answer within two minutes")
		}
	}
	app := every(t, time.Second, func(n int) {
		if err := send("http://127.0.0.1:4318", n, resource); err != nil {
			t.Errorf("the application cannot write to the agent: %v", err)
		}
	})
	raw, err := os.ReadFile(bootstrap)
	s.must(err)
	got, err := s.enrols(string(raw), "writer")
	s.must(err)
	w := &writer{site: s, enrolment: got, answers: map[int]int{}}
	direct := every(t, time.Second, w.write)
	keys := s.watchKeys(got)

	t.Run("four signals under the tenant", func(t *testing.T) { h.fourSignals(t) })
	t.Run("the stamps", func(t *testing.T) { h.stamps(t) })
	t.Run("a tenant that a client names", func(t *testing.T) { h.forged(t) })
	t.Run("the series of the remote configuration", func(t *testing.T) { h.remoteSeries(t) })
	t.Run("a write that is answered 503 comes again", func(t *testing.T) { h.again(t) })

	t.Run("TestANewSecretNeedsNoRestart", func(t *testing.T) {
		starts, pid := h.agent.state()
		old := h.secretOf(t)
		asked := h.install(t, "--re-enrol")
		if h.secretOf(t) == old {
			t.Fatal("install.sh --re-enrol left the old secret")
		}
		s.ctl(t, "agent", "revoke", h.id, "--line", "1", "--older")
		if _, code, err := s.token(h.id, old, "fleet"); err != nil || code != http.StatusUnauthorized {
			t.Errorf("the retired secret is answered %d, %v; want 401", code, err)
		}
		since := time.Now()
		time.Sleep(2*tokens.TTL + time.Minute) // every token that the old secret got has ended, and so has one more
		if s, p := h.agent.state(); s != starts || p != pid {
			t.Errorf("the agent was started %d times and is process %d; before the rotation %d and %d", s, p, starts, pid)
		}
		if strings.Contains(asked, "restart alloy.service") {
			t.Error("install.sh --re-enrol restarts the agent, which goes on without that")
		}
		polls, refused := 0, 0
		for _, c := range h.called() {
			if c.method == "GetConfig" && c.at.After(since.Add(2*tokens.TTL)) {
				if polls++; c.code != http.StatusOK {
					refused++
				}
			}
		}
		if polls < 3 || refused > 0 {
			t.Errorf("past two lives of a token the agent polled %d times, and %d were refused", polls, refused)
		}
		seen := map[string]int{}
		for _, c := range s.stores.calls() {
			if c.at.After(since.Add(2 * tokens.TTL)) {
				seen[c.path]++
			}
		}
		for path := range writes {
			if seen[path] == 0 {
				t.Errorf("no write on %s past two lives of a token", path)
			}
		}
	})

	t.Run("a new signing key loses no write", func(t *testing.T) {
		last := map[string]int{"lines": lines(), "direct": direct()}
		n := app()
		last["spans"], last["app logs"], last["app metrics"] = n, n, n
		end := time.Now().Add(time.Minute)
		for signal, n := range last {
			for len(s.stores.missing(signal, 0, n)) > 0 && time.Now().Before(end) {
				time.Sleep(time.Second)
			}
			if lost := s.stores.missing(signal, 0, n); len(lost) > 0 {
				t.Errorf("%s: %d of %d writes are lost: %v", signal, len(lost), n+1, lost[:min(len(lost), 20)])
			} else {
				t.Logf("%s: each of %d writes arrived", signal, n+1)
			}
		}
		keys.turned(t)
		if w.answers[http.StatusOK] == 0 {
			t.Error("the writer had no answer 200")
		}
		t.Logf("the answers to the writer: %v", w.answers)
		for name, gap := range s.stores.gaps() {
			t.Logf("the longest time between two samples of %s: %s", name, gap)
			if gap > 2*time.Minute-time.Second { // the agent scrapes once a minute
				t.Errorf("a sample of %s is missing", name)
			}
		}
		s.accessLog(t)
	})
}

// writer is an agent that writes numbers by itself, and keeps its token as an agent does.
type writer struct {
	*site
	enrolment
	held    string
	from    time.Time
	answers map[int]int // a status to how often it came
}

// write writes n on the route of the metrics writer until the gateway takes it, for half a minute,
// and names tenants of its own, which the gateway drops.
func (w *writer) write(n int) {
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		if w.held == "" || time.Since(w.from) > tokens.TTL-10*time.Second {
			token, code, err := w.token(w.AgentID, w.ClientSecret, "metrics:write")
			if err != nil || code != http.StatusOK {
				w.answers[-code]++
				continue
			}
			w.held, w.from = token, time.Now()
		}
		code, _, err := w.call("POST", "/api/v1/push", w.held, strconv.Itoa(n))
		w.answers[code]++
		if err == nil && code == http.StatusOK {
			return
		}
		w.held = "" // a 503 of a write route may be an answer to the token
	}
}

// call makes a request behind the gateway that names two tenants of its own.
func (s *site) call(method, path, token, body string) (int, string, error) {
	req, err := http.NewRequestWithContext(s.Context(), method, s.edge+path, strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")
	req.Header["X-Scope-Orgid"] = []string{"another", "a-third"}
	res, err := s.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return res.StatusCode, string(b), err
}

// fourSignals waits until every writer of the agent has written, and looks at what the stores saw.
func (h *host) fourSignals(t *testing.T) {
	missing := func() []string {
		seen := map[string]bool{}
		for _, c := range h.stores.calls() {
			seen[c.path] = true
		}
		return slices.DeleteFunc(slices.Sorted(maps.Keys(writes)), func(p string) bool { return seen[p] })
	}
	for end := time.Now().Add(3 * time.Minute); len(missing()) > 0; time.Sleep(time.Second) {
		if time.Now().After(end) {
			t.Fatalf("no write on %v within three minutes", missing())
		}
	}
	for _, signal := range []string{"lines", "spans", "app logs", "app metrics"} {
		for end := time.Now().Add(time.Minute); len(h.stores.got(signal)) == 0; time.Sleep(time.Second) {
			if time.Now().After(end) {
				t.Errorf("nothing of the %s of the application arrives", signal)
				break
			}
		}
	}
	n := map[string]int{}
	for _, c := range h.stores.calls() {
		if store, ok := writes[c.path]; ok && c.store != store {
			t.Errorf("%s reached %s", c.path, c.store)
		}
		if _, ok := writes[c.path]; ok && (len(c.tenant) != 1 || c.tenant[0] != "default" || c.token) {
			t.Fatalf("a store was sent the tenants %q and a token: %t, on %s", c.tenant, c.token, c.path)
		}
		n[c.path]++
	}
	t.Logf("what the stores were sent, by path: %v", n)
}

// stamps holds each output of a host pipeline to ADR-025 decision 13: the id of the agent and the
// name of the host are on it, and the host id of an SDK arrives as it was sent.
func (h *host) stamps(t *testing.T) {
	time.Sleep(90 * time.Second) // one scrape of every target and a batch of each writer
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	signals, wrong := map[string]int{}, 0
	for o := range h.stores.written() {
		signals[o.signal]++
		want := output{o.signal, o.name, h.id, name, ""}
		if o.name == "exit-app" {
			want.hostID = sdkHost
		}
		if o != want {
			if wrong++; wrong <= 10 {
				t.Errorf("the stores hold %+v, want %+v", o, want)
			}
		}
	}
	for _, s := range []string{"metrics", "logs", "profiles", "spans", "app logs", "app metrics"} {
		if signals[s] == 0 {
			t.Errorf("no output of the signal %s", s)
		}
	}
	t.Logf("outputs by signal: %v, of which %d lack a stamp or have another", signals, wrong)
}

// forged asks a query route as a reader of the tenant that names two others.
func (h *host) forged(t *testing.T) {
	token := h.ctl(t, "service-token", "create", "--name", "exit", "--scope", "metrics:read")
	if code, body, err := h.call("GET", "/prometheus/api/v1/labels", token, ""); err != nil || code != http.StatusOK {
		t.Fatalf("a read = %d %s, %v", code, body, err)
	}
	read := false
	for _, c := range h.stores.calls() {
		read = read || strings.HasSuffix(c.path, "/api/v1/labels")
		if len(c.tenant) != 1 || c.tenant[0] != "default" {
			t.Errorf("%s was sent the tenants %q on %s", c.store, c.tenant, c.path)
		}
	}
	if !read {
		t.Error("the read reached no store")
	}
}

// remoteSeries reads the names under which the exporter of a served block has the series of the
// remote configuration, which the dashboard and the watchdog read (ADR-025 part 5).
func (h *host) remoteSeries(t *testing.T) {
	var names []string
	for o := range h.stores.written() {
		if strings.Contains(o.name, "remotecfg_") {
			names = append(names, o.name)
		}
	}
	slices.Sort(names)
	t.Logf("the series of the remote configuration: %q", names)
	for _, want := range []string{"remotecfg_load_attempts_total", "remotecfg_last_load_successful", "remotecfg_last_load_success_timestamp_seconds", "remotecfg_load_failures_total"} {
		if !slices.ContainsFunc(names, func(n string) bool { return n == want || n == "alloy_"+want }) {
			t.Errorf("no series %s, with the prefix alloy_ or without, reaches the store", want)
		}
	}
}

// again answers the next write on each route with 503, as the gateway does for a token that it does not
// take, and waits until the same write comes again (ADR-068 decision 16).
func (h *host) again(t *testing.T) {
	h.stores.mu.Lock()
	for path := range writes {
		h.stores.refuse[path] = true
	}
	h.stores.mu.Unlock()
	for end := time.Now().Add(4 * time.Minute); len(h.stores.waits()) > 0; time.Sleep(time.Second) {
		if time.Now().After(end) {
			t.Fatalf("a write that was answered 503 has not come again on %v", h.stores.waits())
		}
	}
}

// keyWatch is what the key set and the token endpoint showed over time.
type keyWatch struct {
	mu     sync.Mutex
	sets   []string // the ids of the key set each time that they changed
	signed []string // the id of the key of a fresh token each time that it changed
}

// watchKeys reads the key set behind the gateway and asks for a token every five seconds.
func (s *site) watchKeys(agent enrolment) *keyWatch {
	k := &keyWatch{}
	add := func(list *[]string, v string) {
		k.mu.Lock()
		defer k.mu.Unlock()
		if v != "" && (len(*list) == 0 || (*list)[len(*list)-1] != v) {
			*list = append(*list, v)
			s.Logf("%s after the start of the kernel: %v", time.Since(s.began).Round(time.Second), v)
		}
	}
	every(s.TB, 5*time.Second, func(int) {
		if res, err := s.client.Get(s.edge + "/.well-known/jwks.json"); err == nil {
			var set struct{ Keys []struct{ Kid string } }
			_ = json.NewDecoder(res.Body).Decode(&set)
			res.Body.Close()
			var kids []string
			for _, key := range set.Keys {
				kids = append(kids, key.Kid)
			}
			slices.Sort(kids)
			add(&k.sets, strings.Join(kids, " "))
		}
		if token, _, err := s.token(agent.AgentID, agent.ClientSecret, "metrics:write"); err == nil {
			head, _, _ := strings.Cut(token, ".")
			b, _ := base64.RawURLEncoding.DecodeString(head)
			var h struct{ Kid string }
			_ = json.Unmarshal(b, &h)
			add(&k.signed, h.Kid)
		}
	})
	return k
}

// turned holds that new keys signed while the test wrote, and that a key leaves the set once its
// tokens have ended: the second one did, and the first one signed the service token of forged, which
// lives for a year, so it stays (ADR-068, as built, tokens and auth).
func (k *keyWatch) turned(t *testing.T) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t.Logf("%d keys signed one after the other, and the key set changed %d times", len(k.signed), len(k.sets)-1)
	if len(k.signed) < 3 {
		t.Errorf("only %d keys signed", len(k.signed))
		return
	}
	last := k.sets[len(k.sets)-1]
	if !strings.Contains(last, k.signed[0]) || strings.Contains(last, k.signed[1]) || !strings.Contains(last, k.signed[len(k.signed)-1]) {
		t.Errorf("the keys %q signed, and the key set is %q; want the first one, which holds a service token, and not the second", k.signed, last)
	}
}

// accessLog counts the answers of the gateway by route group, and holds that a write route gave an
// agent nothing that makes it drop its data.
func (s *site) accessLog(t *testing.T) {
	n := map[string]int{}
	for _, line := range bytes.Split([]byte(s.proxy.output()), []byte("\n")) {
		var e struct {
			Group  string
			Status any
		}
		if json.Unmarshal(line, &e) != nil || e.Status == nil {
			continue
		}
		status := fmt.Sprint(e.Status)
		n[e.Group+" "+status]++
		if strings.HasSuffix(e.Group, "-write") && status[0] == '4' && status != "429" {
			t.Errorf("a write route answered %s", status)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(n)) {
		t.Logf("the gateway answered %s: %d times", k, n[k])
	}
	if len(n) == 0 {
		t.Error("the access log of the gateway is empty")
	}
}
