// SPDX-License-Identifier: Apache-2.0

package agent_test

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	collectorv1 "github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1"
	"google.golang.org/protobuf/proto"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// oracle is the community server of the protocol of the agents (00-decisions.md section 2.1 row
// 6; the register entry fleet-oracle), its release binary run on a port of this machine over a
// database of its own. It knows no agent before its first call: a token of an organisation is
// for every agent that names a cluster and a role, and a pipeline is for all of them.
type oracle struct {
	*testing.T
	bin, dir string
	url      string
	auth     string // the credential of its agents
	db       *relay
	org      string
	session  string // of its operator
	pipeline map[string]any
}

// relay stands between the oracle and its database, so that a case can take the database away.
type relay struct {
	net.Listener
	mu    sync.Mutex
	down  bool
	conns []net.Conn
}

func (r *relay) serve(network, address string) {
	for {
		in, err := r.Accept()
		if err != nil {
			return
		}
		out, err := net.Dial(network, address)
		if err != nil {
			_ = in.Close()
			continue
		}
		r.mu.Lock()
		if r.down {
			_, _ = in.Close(), out.Close()
		}
		r.conns = append(r.conns, in, out)
		r.mu.Unlock()
		for _, c := range [][2]net.Conn{{in, out}, {out, in}} {
			go func() { _, _ = io.Copy(c[0], c[1]); _ = c[0].Close() }()
		}
	}
}

func (r *relay) takeDown(down bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down = down; down {
		for _, c := range r.conns {
			_ = c.Close()
		}
		r.conns = nil
	}
}

// config is that of the oracle. Its beacon would add a pipeline of its own to each answer.
const config = `server: {listen: %q, metrics_listen: %q, base_url: "http://%[1]s", beacon_disabled: true}
database: {url: %[3]q}
security: {encryption_key: %[4]q}
log: {format: text}
`

func newOracle(t *testing.T, bin string) *oracle {
	t.Helper()
	o := &oracle{T: t, bin: bin, dir: t.TempDir()}
	dsn, err := url.Parse(sqlfake.New(t).DSN)
	if err != nil {
		t.Fatal(err)
	}
	q := dsn.Query()
	host, port := cmp.Or(q.Get("host"), dsn.Hostname()), cmp.Or(q.Get("port"), dsn.Port(), "5432")
	network, address := "tcp", net.JoinHostPort(host, port)
	if filepath.IsAbs(host) {
		network, address = "unix", filepath.Join(host, ".s.PGSQL."+port)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o.db = &relay{Listener: l}
	go o.db.serve(network, address)
	t.Cleanup(func() { _ = l.Close(); o.db.takeDown(true) })
	dsn.Host, dsn.RawQuery = l.Addr().String(), "sslmode=disable"

	var free [2]string
	for i := range free {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		free[i] = l.Addr().String()
		defer l.Close()
	}
	o.url = "http://" + free[0]
	text := fmt.Sprintf(config, free[0], free[1], dsn, base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err := os.WriteFile(filepath.Join(o.dir, "config.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	o.run("migrate", "up")
	o.run("dev", "ensure-org", "--name", "acme", "--admin-group-id", "acme")
	token := o.find(`token_id=(\S+) secret=(\S+)`, "token", "create", "--name", "agents", "--org", "acme")
	o.auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(token[1]+":"+token[2]))
	o.session = o.find(`session_id=(\S+)`, "dev", "create-session")[1]
	return o
}

func (o *oracle) command(args ...string) *exec.Cmd {
	c := exec.Command(o.bin, append(args, "--config", filepath.Join(o.dir, "config.yaml"))...)
	c.Env, c.Dir = []string{}, o.dir
	return c
}

func (o *oracle) run(args ...string) string {
	o.Helper()
	b, err := o.command(args...).CombinedOutput()
	if err != nil {
		o.Fatalf("the oracle, %v: %v\n%s", args, err, b)
	}
	return string(b)
}

func (o *oracle) find(pattern string, args ...string) []string {
	o.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(o.run(args...))
	if m == nil {
		o.Fatalf("the oracle says no %s to %v", pattern, args)
	}
	return m
}

// start runs the server and gives every agent a pipeline.
func (o *oracle) start() {
	o.Helper()
	var log buffer
	c := o.command("serve")
	c.Stdout, c.Stderr = &log, &log
	if err := c.Start(); err != nil {
		o.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	o.Cleanup(func() {
		_ = c.Process.Signal(syscall.SIGTERM)
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			_ = c.Process.Kill()
			<-ended
		}
		if o.Failed() {
			o.Logf("the oracle wrote:\n%s", log.String())
		}
	})
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if res, err := http.Get(o.url + "/readyz"); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(end) {
			o.Fatalf("the oracle is not ready:\n%s", log.String())
		}
	}
	o.org = o.manage("AdminService/ListOrgs", map[string]any{})["items"].([]any)[0].(map[string]any)["id"].(string)
	o.pipeline = map[string]any{"orgId": o.org, "name": "own", "source": "ui", "matchers": []string{`role="singleton"`}, "contents": "prometheus.exporter.self \"own\" { }\n"}
	o.pipeline["id"] = o.manage("PipelineService/CreatePipeline", o.pipeline)["id"]
	o.manage("PipelineService/EnablePipeline", map[string]any{"orgId": o.org, "id": o.pipeline["id"]})
}

// publish gives the agents another configuration.
func (o *oracle) publish() {
	o.Helper()
	o.pipeline["contents"] = "prometheus.exporter.self \"next\" { }\n"
	o.manage("PipelineService/UpdatePipeline", o.pipeline)
}

// manage makes a call of the operator.
func (o *oracle) manage(method string, body map[string]any) map[string]any {
	o.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(http.MethodPost, o.url+"/shepherd.mgmt.v1."+method, bytes.NewReader(b))
	r.Header = http.Header{"Content-Type": {"application/json"}, "Cookie": {"shepherd_session=" + o.session}, "X-Requested-With": {"XMLHttpRequest"}}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		o.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	if b, err = io.ReadAll(res.Body); err != nil || res.StatusCode != http.StatusOK || json.Unmarshal(b, &out) != nil {
		o.Fatalf("the oracle answers %s with %d %s, %v", method, res.StatusCode, b, err)
	}
	return out
}

// handler passes the calls of the stand-in to the oracle, whose credential takes the place of the
// token: how an agent proves itself is no part of the protocol.
func (o *oracle) handler() http.Handler {
	to, _ := url.Parse(o.url)
	return &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(to)
		r.Out.URL.Path = strings.TrimPrefix(r.In.URL.Path, "/fleet")
		r.Out.Header.Set("Authorization", o.auth)
	}}
}

// oracleBin is the binary of the oracle, which the target of the Makefile gives.
func oracleBin(t *testing.T) string {
	bin := os.Getenv("AIOPS_ORACLE_BIN")
	if bin == "" {
		t.Skip("AIOPS_ORACLE_BIN is unset; make fleet-oracle sets it to the pinned server")
	}
	if abs, err := filepath.Abs(bin); err == nil {
		bin = abs
	}
	return bin
}

// told is what the calls of an agent say and what is answered, a repetition left out: the hash of
// a poll and a configuration are the number n of the answer that brought it, 0 for none. A mark of
// the case stands for itself.
func told(calls []call) (out []string) {
	hashes := []string{""}
	for _, c := range calls {
		line := c.name
		if c.poll != nil {
			line = fmt.Sprintf("poll with %d", slices.Index(hashes, c.poll.GetHash()))
			if s := c.state(); s != "" {
				line += " " + s
			}
			if c.poll.GetEffectiveConfig() != nil {
				line += " loaded"
			}
		}
		switch {
		case c.code == 0:
		case c.got == nil:
			line += fmt.Sprintf(": %d", c.code)
		case c.got.NotModified:
			line += ": not modified"
		default:
			if !slices.Contains(hashes, c.got.Hash) {
				hashes = append(hashes, c.got.Hash)
			}
			line += fmt.Sprintf(": configuration %d", slices.Index(hashes, c.got.Hash))
		}
		if len(out) == 0 || out[len(out)-1] != line {
			out = append(out, line)
		}
	}
	return out
}

// mark notes in the calls of an agent that a step of the case begins.
func (e *edge) mark(step string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, call{name: step})
}

// since returns what the agent told in the step.
func (e *edge) since(step string) []string {
	all := told(e.made(""))
	i := slices.Index(all, step)
	if n := slices.IndexFunc(all[i+1:], func(l string) bool { return strings.HasPrefix(l, "step ") }); n >= 0 {
		all = all[:i+1+n]
	}
	return all[i+1:]
}

// The row and the oracle against each other (00-decisions.md section 2.1 row 6; ADR-068 decision
// 34). One pinned agent runs on each of them through the same steps; then the messages that it
// sent go to both, as they are and changed. What they answer has to be the same, or it stands
// here with the reason, which the table of the decision has too. A difference that ended fails
// the case as a new one does.
func TestTheOracle(t *testing.T) {
	bin, server := pinned(t), oracleBin(t)
	o := newOracle(t, server)
	o.start()
	row, other := newEdge(t), newEdge(t)
	other.behind = o.handler()
	agents := map[*edge]*agent{}
	for _, e := range []*edge{row, other} {
		h := e.enrol("web-1")
		h.publish(quiet())
		agents[e] = &agent{host: h}
	}
	start := func(e *edge) { agents[e] = agents[e].host.start(bin) }
	stop := func(e *edge) { agents[e].stop() }
	outage := func(down bool) { row.down.Store(down); o.db.takeDown(down) }
	none := func(*edge) {}

	for i, s := range []struct {
		name string
		do   func(e *edge) // for each server
		both func()
		row  []string
		// oracle is nil where it says the same.
		oracle []string
	}{
		{name: "a start", do: start, row: []string{
			"RegisterCollector: 200", "poll with 0 UNSET: configuration 1", "poll with 1 APPLIED loaded: not modified",
			"RegisterCollector: 200", "poll with 1: not modified"}},
		// The status is APPLIED as before, so the agent does not say it.
		{name: "another revision", do: none, both: func() {
			next := quiet()
			next["hostMetrics"] = map[string]any{"enabled": false}
			agents[row].publish(next)
			o.publish()
		}, row: []string{"poll with 1: configuration 2", "poll with 2 loaded: not modified", "poll with 2: not modified"}},
		// Each keeps the agent as it runs. The oracle answers from the memory of the replica, for as
		// long as its configuration says; that of the row comes with the hosted service (P2).
		{name: "an outage of the database", do: none, both: func() { outage(true) },
			row: []string{"poll with 2: 503", "poll with 2 FAILED loaded: 503"}, oracle: []string{"poll with 2: not modified"}},
		{name: "a stop in the outage", do: stop, row: []string{"UnregisterCollector: 200"}, oracle: []string{"UnregisterCollector: 503"}},
		{name: "a start in the outage", do: start,
			row:    []string{"RegisterCollector: 200", "poll with 0 UNSET: 503", "poll with 0 FAILED: 503", "RegisterCollector: 200", "poll with 0 FAILED: 503"},
			oracle: []string{"RegisterCollector: 200", "poll with 0 UNSET: configuration 2", "poll with 2 APPLIED loaded: not modified", "RegisterCollector: 200", "poll with 2: not modified"}},
		{name: "the end of the outage", do: none, both: func() { outage(false) },
			row:    []string{"poll with 0 FAILED: configuration 2", "poll with 2 APPLIED loaded: not modified", "poll with 2: not modified"},
			oracle: []string{"poll with 2: not modified"}},
		{name: "a stop", do: stop, row: []string{"UnregisterCollector: 200"}},
	} {
		step := fmt.Sprintf("step %d, %s", i, s.name)
		if s.both != nil {
			s.both()
		}
		for _, e := range []*edge{row, other} {
			e.mark(step)
			s.do(e)
		}
		for _, side := range []struct {
			of   string
			e    *edge
			want []string
		}{{"the row", row, s.row}, {"the oracle", other, s.oracle}} {
			if side.want == nil {
				side.want = s.row
			}
			side.e.eventually(time.Minute, step+": "+side.of+" and its agent", func() bool { return len(side.e.since(step)) >= len(side.want) })
			if got := side.e.since(step); !slices.Equal(got, side.want) {
				t.Errorf("%s: %s and its agent say\n\t%s\nwant\n\t%s", step, side.of, strings.Join(got, "\n\t"), strings.Join(side.want, "\n\t"))
			}
		}
	}
	exchanges(t, row, other, o, row.made("RegisterCollector")[0], row.made("GetConfig")[0])
}

// talker makes the calls of one more agent to one of the servers, in the bytes and with the header
// that the pinned agent sent in its first registration and its first poll.
type talker struct {
	host
	o                   *oracle // nil for the row
	registers, polls    call
	base, authorization string
	cluster             string // that it names: the oracle has one configuration for each
	hash                string // of the configuration that was answered last
}

func (e *edge) talker(o *oracle, name string, registers, polls call) *talker {
	e.Helper()
	k := &talker{host: e.enrol(name), cluster: name, o: o, registers: registers, polls: polls}
	if o != nil {
		k.base, k.authorization = o.url, o.auth
		return k
	}
	token, err := e.tokens.Token(e.Context(), k.id, k.secret, []string{"fleet"})
	if err != nil {
		e.Fatal(err)
	}
	k.base, k.authorization = "http://"+e.direct+"/fleet", "Bearer "+token
	return k
}

func (k *talker) outage(down bool) {
	if k.down.Store(down); k.o != nil {
		k.o.db.takeDown(down)
	}
}

// send makes a call and returns "ok" or the code of the error, and that of HTTP where the answer is
// none of the protocol.
func (k *talker) send(method, name string, body []byte, header map[string]string) (string, []byte) {
	k.Helper()
	r, err := http.NewRequest(method, k.base+"/collector.v1.CollectorService/"+name, bytes.NewReader(body))
	if err != nil {
		k.Fatal(err)
	}
	r.Header = k.polls.head.Clone()
	r.Header.Set("Authorization", k.authorization)
	for name, value := range header {
		if r.Header.Set(name, value); value == "" {
			r.Header.Del(name)
		}
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		k.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		k.Fatal(err)
	}
	b = plain(k, res.Header, b)
	if res.StatusCode == http.StatusOK {
		return "ok", b
	}
	var e struct{ Code string }
	if json.Unmarshal(b, &e) != nil || e.Code == "" {
		return fmt.Sprint(res.StatusCode), nil
	}
	return e.Code, nil
}

func marshal(t testing.TB, m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// attrs are those of the agent, but for its cluster.
func (k *talker) attrs(of map[string]string) map[string]string {
	out := maps.Clone(of)
	out["cluster"] = k.cluster
	return out
}

func (k *talker) register(change func(*registration)) string {
	k.Helper()
	m := &registration{}
	if err := proto.Unmarshal(k.registers.body, m); err != nil {
		k.Fatal(err)
	}
	m.Id, m.LocalAttributes = k.id, k.attrs(m.LocalAttributes)
	if change != nil {
		change(m)
	}
	code, _ := k.send(http.MethodPost, "RegisterCollector", marshal(k, m), nil)
	return code
}

func (k *talker) unregister(id string) string {
	k.Helper()
	code, _ := k.send(http.MethodPost, "UnregisterCollector", marshal(k, &collectorv1.UnregisterCollectorRequest{Id: id}), nil)
	return code
}

// message is the next poll: it has the hash that was answered last and no status.
func (k *talker) message(change func(*question)) []byte {
	k.Helper()
	m := proto.Clone(k.polls.poll).(*question)
	m.Id, m.LocalAttributes, m.Hash, m.RemoteConfigStatus = k.id, k.attrs(m.LocalAttributes), k.hash, nil
	if change != nil {
		change(m)
	}
	return marshal(k, m)
}

func (k *talker) poll(change func(*question)) string {
	k.Helper()
	code, b := k.send(http.MethodPost, "GetConfig", k.message(change), nil)
	if code != "ok" {
		return code
	}
	got := &collectorv1.GetConfigResponse{}
	if err := proto.Unmarshal(b, got); err != nil {
		k.Fatal(err)
	}
	return k.take(got)
}

// take reads an answer. What it says has to hold in itself: there is a hash, that of a
// configuration is of its text, and with not modified comes the hash of the agent and no text.
func (k *talker) take(got *collectorv1.GetConfigResponse) string {
	k.Helper()
	if got.Content == "" && got.Hash == "" {
		return "nothing"
	}
	if got.NotModified {
		if got.Content != "" || got.Hash != k.hash {
			k.Errorf("the answer is %v, and the agent has the hash %s", got, k.hash)
		}
		return "not modified"
	}
	if sum := sha256.Sum256([]byte(got.Content)); got.Content == "" || got.Hash != hex.EncodeToString(sum[:]) {
		k.Errorf("the hash of %q is %s", got.Content, got.Hash)
	}
	k.hash = got.Hash
	return "configuration"
}

func status(state collectorv1.RemoteConfigStatuses, message string) func(*question) {
	return func(m *question) {
		m.RemoteConfigStatus = &collectorv1.RemoteConfigStatus{Status: state, ErrorMessage: message}
	}
}

// kept is what the inventory has of the agent.
func (k *talker) kept() string {
	k.Helper()
	if k.o == nil {
		a := k.row()
		return strings.TrimSpace(fmt.Sprintf("%s %s %s %s %s", a.Name, a.Version, a.LocalAttributes["env"], a.Config.State, a.Config.Error))
	}
	for _, c := range k.o.manage("FleetService/ListCollectors", map[string]any{"orgId": k.o.org})["items"].([]any) {
		if c := c.(map[string]any); c["cluster"] == k.cluster {
			got := k.o.manage("FleetService/GetCollector", map[string]any{"orgId": k.o.org, "id": c["id"]})
			all, _ := got["instances"].([]any)
			if len(all) == 0 {
				return "nothing"
			}
			var a struct {
				Name, AlloyVersion, RemoteConfigStatus, RemoteConfigError string
				LocalAttributes                                           map[string]string
			}
			b, _ := json.Marshal(all[0])
			if err := json.Unmarshal(b, &a); err != nil {
				k.Fatal(err)
			}
			return strings.TrimSpace(fmt.Sprintf("%s %s %s %s %s", a.Name, a.AlloyVersion, a.LocalAttributes["env"], a.RemoteConfigStatus, a.RemoteConfigError))
		}
	}
	return "nothing"
}

// exchange is what one agent does and what each server says to it.
type exchange struct {
	name string
	do   func(k *talker) []string
	row  string
	// oracle is "" where it says the same, and otherwise why has the reason.
	oracle, why string
}

type (
	registration = collectorv1.RegisterCollectorRequest
	question     = collectorv1.GetConfigRequest
)

func exchanges(t *testing.T, row, other *edge, o *oracle, registers, polls call) {
	const (
		applied = collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_APPLIED
		failed  = collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_FAILED
	)
	loaded := func(text string) func(*question) {
		return func(m *question) {
			m.EffectiveConfig = &collectorv1.EffectiveConfig{ConfigMap: &collectorv1.AgentConfigMap{ConfigMap: map[string]*collectorv1.AgentConfigFile{"": {Body: []byte(text), ContentType: "text/plain"}}}}
		}
	}
	sends := func(method string, body func(k *talker) []byte, header map[string]string) func(*talker) []string {
		return func(k *talker) []string {
			code, _ := k.send(method, "GetConfig", body(k), header)
			return []string{code}
		}
	}
	text := func(s string) func(*talker) []byte { return func(*talker) []byte { return []byte(s) } }
	packed := func(change func(*question)) func(*talker) []byte {
		return func(k *talker) []byte {
			var out bytes.Buffer
			z := gzip.NewWriter(&out)
			_, _ = z.Write(k.message(change))
			_ = z.Close()
			return out.Bytes()
		}
	}
	over := loaded(strings.Repeat("a", fleet.MaxEffective))

	all := []exchange{
		{name: "a registration made twice", do: func(k *talker) []string { return []string{k.register(nil), k.register(nil), k.kept()} },
			row: "ok, ok, <host> v1.21.3 prod"},
		{name: "a registration with no name behind one", do: func(k *talker) []string {
			return []string{k.register(func(m *registration) { m.Name = "db-1" }), k.register(func(m *registration) { m.Name = "" }), k.kept()}
		}, row: "ok, ok, db-1 v1.21.3 prod"},
		{name: "other attributes at a registration and at a poll", do: func(k *talker) []string {
			return []string{k.register(nil), k.register(func(m *registration) { m.LocalAttributes["env"] = "test" }), k.kept(), k.poll(nil), k.kept()}
		}, row: "ok, ok, <host> v1.21.3 test, configuration, <host> v1.21.3 prod"},
		{name: "polls with no registration", do: func(k *talker) []string {
			return []string{k.poll(nil), k.poll(nil), k.poll(func(m *question) { m.Hash = "another" }), k.poll(func(m *question) { m.Hash = "" })}
		}, row: "configuration, not modified, configuration, configuration"},
		{name: "a status, and silence behind it", do: func(k *talker) []string {
			return []string{k.register(nil), k.poll(nil), k.poll(status(applied, "")), k.poll(nil), k.kept(), k.poll(status(failed, "no such component")), k.poll(nil), k.kept()}
		}, row: "ok, configuration, not modified, not modified, <host> v1.21.3 prod APPLIED, not modified, not modified, <host> v1.21.3 prod FAILED no such component"},
		{name: "what was loaded, with no status, behind a failure", do: func(k *talker) []string {
			return []string{k.register(nil), k.poll(nil), k.poll(status(failed, "no such component")), k.poll(loaded("x")), k.kept()}
		}, row: "ok, configuration, not modified, not modified, <host> v1.21.3 prod FAILED no such component", oracle: "ok, configuration, not modified, not modified, <host> v1.21.3 prod APPLIED",
			why: "a field that is not sent is unchanged, and the pinned agent sends both here"},
		{name: "a state that the protocol has not", do: func(k *talker) []string {
			return []string{k.register(nil), k.poll(nil), k.poll(status(applied, "")), k.poll(status(9, "")), k.kept()}
		}, row: "ok, configuration, not modified, not modified, <host> v1.21.3 prod APPLIED", oracle: "ok, configuration, not modified, not modified, <host> v1.21.3 prod 9",
			why: "a reader of the inventory knows four states"},
		{name: "a stop, made twice, and a poll", do: func(k *talker) []string {
			return []string{k.register(nil), k.unregister(k.id), k.unregister(k.id), k.kept(), k.poll(nil), k.kept()}
		}, row: "ok, ok, ok, <host> v1.21.3 prod, configuration, <host> v1.21.3 prod", oracle: "ok, ok, ok, nothing, configuration, <host> v1.21.3 prod",
			why: "an operator looks for a host that is down (04 section 3.5)"},
		{name: "calls with no id", do: func(k *talker) []string {
			return []string{k.register(func(m *registration) { m.Id = "" }), k.poll(func(m *question) { m.Id = "" }), k.unregister("")}
		}, row: "permission_denied, permission_denied, permission_denied", oracle: "invalid_argument, invalid_argument, invalid_argument",
			why: "no id is another one than that of the token; to an agent each code is the same error"},
		{name: "calls for another agent", do: func(k *talker) []string {
			return []string{k.register(func(m *registration) { m.Id = "another" }), k.poll(func(m *question) { m.Id = "another" }), k.unregister("another")}
		}, row: "permission_denied, permission_denied, permission_denied", oracle: "ok, configuration, ok",
			why: "a credential of ours is of one agent, and that of the oracle is of all agents of an organisation"},
		{name: "calls with no credential and with a wrong one", do: func(k *talker) []string {
			none, _ := k.send(http.MethodPost, "GetConfig", k.message(nil), map[string]string{"Authorization": ""})
			wrong, _ := k.send(http.MethodPost, "GetConfig", k.message(nil), map[string]string{"Authorization": "Bearer x"})
			return []string{none, wrong}
		}, row: "unauthenticated, unauthenticated"},
		{name: "a message over 8 MiB", do: sends(http.MethodPost, func(k *talker) []byte { return k.message(over) }, nil), row: "resource_exhausted"},
		{name: "a message over 8 MiB when it is unpacked", do: sends(http.MethodPost, packed(over), map[string]string{"Content-Encoding": "gzip"}), row: "resource_exhausted"},
		{name: "a message that is packed", do: sends(http.MethodPost, packed(nil), map[string]string{"Content-Encoding": "gzip"}), row: "ok"},
		{name: "a body that is no message", do: sends(http.MethodPost, text("\xff"), nil), row: "invalid_argument"},
		{name: "another type of content", do: sends(http.MethodPost, text("x"), map[string]string{"Content-Type": "text/plain"}), row: "415"},
		{name: "a poll as GET", do: sends(http.MethodGet, text(""), nil), row: "404", oracle: "405",
			why: "neither takes the form with GET, which a client has to choose and the pinned agent does not"},
		{name: "attributes in the deprecated field alone", do: func(k *talker) []string {
			return []string{k.register(func(m *registration) { m.Attributes, m.LocalAttributes = m.LocalAttributes, nil }), k.kept()}
		}, row: "ok, <host>", oracle: "ok, <host> v1.21.3 prod",
			why: "no agent that this release installs sends the field"},
		{name: "no attributes", do: func(k *talker) []string {
			return []string{k.register(func(m *registration) { m.LocalAttributes = nil }), k.poll(func(m *question) { m.LocalAttributes = nil })}
		}, row: "ok, nothing", oracle: "invalid_argument, invalid_argument",
			why: "the oracle has rules of its own for a cluster and a role; ours needs the system of the host to compose, and says so with an answer that changes nothing"},
		{name: "a zero byte in an attribute", do: func(k *talker) []string {
			return []string{k.register(func(m *registration) { m.LocalAttributes["env"] = "a\x00b" }), k.kept()}
		}, row: "ok, <host> v1.21.3 ab", oracle: "invalid_argument, nothing",
			why: "an agent whose registration fails polls no more, so the byte is cut"},
		{name: "an outage of the database", do: func(k *talker) []string {
			unknown := k.edge.talker(k.o, "unknown-"+k.cluster, k.registers, k.polls)
			out := []string{k.register(nil), k.poll(nil)}
			k.outage(true)
			out = append(out, k.poll(nil), k.poll(func(m *question) { m.Hash = "" }), k.register(nil), k.unregister(k.id), unknown.poll(nil), unknown.register(nil), unknown.unregister(unknown.id))
			k.outage(false)
			k.eventually(30*time.Second, "an answer behind the outage", func() bool { return k.poll(nil) == "not modified" })
			return append(out, unknown.poll(nil))
		}, row: "ok, configuration, unavailable, unavailable, ok, ok, unavailable, ok, ok, configuration",
			oracle: "ok, configuration, not modified, configuration, ok, unavailable, unavailable, unavailable, unavailable, configuration",
			why:    "a registration never fails (00 section 2.1 row 6), where the oracle knows an agent for a time only; the memory of what was served comes with the hosted service"},
	}
	for name, f := range forms(t) {
		all = append(all, exchange{name: "the calls in the form " + name, do: func(k *talker) (out []string) {
			c, refused := f.client(k.base, k.authorization), f.client(k.base, "Bearer x")
			attrs := k.attrs(k.polls.poll.LocalAttributes)
			_, err := c.RegisterCollector(k.Context(), connect.NewRequest(&registration{Id: k.id, LocalAttributes: attrs}))
			out = append(out, fmt.Sprint(err))
			for range 2 {
				res, err := c.GetConfig(k.Context(), connect.NewRequest(&question{Id: k.id, Hash: k.hash, LocalAttributes: attrs}))
				if err != nil {
					return append(out, err.Error())
				}
				out = append(out, k.take(res.Msg))
			}
			_, err = c.UnregisterCollector(k.Context(), connect.NewRequest(&collectorv1.UnregisterCollectorRequest{Id: k.id}))
			out = append(out, fmt.Sprint(err))
			_, err = refused.GetConfig(k.Context(), connect.NewRequest(&question{Id: k.id, LocalAttributes: attrs}))
			return append(out, connect.CodeOf(err).String())
		}, row: "<nil>, configuration, not modified, <nil>, unauthenticated"})
	}
	hostname, _ := os.Hostname()
	for i, x := range all {
		if (x.oracle == "") != (x.why == "") || x.oracle == x.row {
			t.Errorf("%s: a difference has another answer and a reason", x.name)
		}
		for _, side := range []struct {
			name string
			e    *edge
			o    *oracle
			want string
		}{{"the row", row, nil, x.row}, {"the oracle", other, o, cmp.Or(x.oracle, x.row)}} {
			k := side.e.talker(side.o, fmt.Sprint("exchange-", i), registers, polls)
			if got := strings.ReplaceAll(strings.Join(x.do(k), ", "), hostname, "<host>"); got != side.want {
				t.Errorf("%s: %s says\n\t%s\nwant\n\t%s", x.name, side.name, got, side.want)
			}
		}
	}
}
