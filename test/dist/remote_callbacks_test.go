// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/examples/caller"
	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	telemetryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/telemetry-probe"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// The remote cases of ADR-064 decisions 3, 33, 39 and 43 on the built binary, with the stores
// of aiops-base: the plugins that use every callback are processes of their own, each an
// installed artifact, and PostgreSQL and the bucket say what each reached.

// The two Go plugins, one plugin under two ids (test/remotewire/internal/callbacks), and the
// Python one, which does the same.
const (
	callbacksA  = "aiops-test/callbacks-a"
	callbacksB  = "aiops-test/callbacks-b"
	callbacksPy = "aiops-test/callbacks-user"
)

// attested are the definitions of the three manifests, as an attestation names them.
const attested = `{"audit": {"version": "0.1", "suite": 2}, "blob": {"version": "0.2", "suite": 1}, "echoers": {"version": "0.2", "suite": 6}, "kv": {"version": "0.2", "suite": 1},
	"metrics": {"version": "0.1", "suite": 1}, "secrets": {"version": "0.2", "suite": 2}, "tracer": {"version": "0.1", "suite": 1}}`

// call is the message of one call of the plugins: To names one of them, and none is all.
type call struct {
	To    string `json:"to,omitempty"`
	Op    string `json:"op,omitempty"` // by default that of the row config, as the two that follow
	Key   string `json:"key,omitempty"`
	Value string `json:"value,omitempty"`
	Fail  bool   `json:"fail,omitempty"`
	Seq   int    `json:"seq"` // the caller makes one round for each text that it has not seen
}

// remoteSite is a purgeSite with the remote plugins of ids, whose rows are enabled.
type remoteSite struct {
	*purgeSite
	ids       []string
	instances map[string]*harness.Instance // of the Go plugins, by id
	calls     int
}

func remoteRow(id string) string { return path.Base(id) + ":row" }

// atOnce is the bound on the records of one export of each remote row. The client of a plugin
// keeps no more than the default of it, so an export passes a lower one alone.
const atOnce = 300

// newRemoteSite boots the site. The config of each row has a call write one key of kv with
// the name of the plugin.
func newRemoteSite(t *testing.T, ids ...string) *remoteSite { return newRemoteSiteWith(t, "", ids...) }

// newRemoteSiteWith is newRemoteSite with the operations of extra on the profile layer.
func newRemoteSiteWith(t *testing.T, extra string, ids ...string) *remoteSite {
	t.Helper()
	s := &remoteSite{ids: ids, instances: map[string]*harness.Instance{}}
	more := "- {id: jobs-queue, config: {softStop: 300ms}}\n- insert:\n    - {id: telemetry-probe, plugin: " + telemetryprobe.ID + ", roles: [api], config: {every: 50ms}}\n" + extra
	for _, id := range ids {
		more += fmt.Sprintf("- {id: %s, enabled: true, config: {op: kv.set, key: shared, value: %s}, intercept: {metrics: {recordsPerExport: %d}}}\n", remoteRow(id), path.Base(id), atOnce)
	}
	s.purgeSite = newPurgeSite(t, more, func(home string) error {
		for _, id := range ids {
			bundle := []byte("- insert:\n    - {id: row, plugin: " + id + ", roles: [api], enabled: false}\n")
			var err error
			if id == callbacksPy {
				err = harness.PythonRemote(t, home, "dev", filepath.Join("..", "..", "python", "tests", "plugins", "callbacks_user"), attested, bundle)
			} else {
				s.instances[id], err = harness.Remote(t, home, "dev", path.Base(id), bundle, attested)
			}
			if err != nil {
				return err
			}
		}
		profile := filepath.Join(home, "profiles", "dev", "profile.yaml")
		b, err := os.ReadFile(profile)
		if err != nil {
			return err
		}
		return os.WriteFile(profile, []byte(strings.Replace(string(b), "]", ", "+strings.Join(ids, ", ")+"]", 1)), 0o644)
	})
	s.active()
	return s
}

// active waits until every remote row of the site is ACTIVE.
func (s *remoteSite) active() {
	s.t.Helper()
	s.until("the remote rows", func(got harness.Snapshot) bool {
		return !slices.ContainsFunc(s.ids, func(id string) bool { return got.RowState(remoteRow(id)) != "ACTIVE" })
	})
}

// asks makes one round of calls, and returns the reply of each plugin of the site once all
// of them are registered.
func (s *remoteSite) asks(c call) map[string]caller.Reply {
	s.t.Helper()
	var out caller.Outcome
	for end := time.Now().Add(purgeBudget); ; {
		s.calls++
		c.Seq = s.calls
		msg, err := json.Marshal(c)
		if err != nil {
			s.t.Fatal(err)
		}
		s.writes(filepath.Join(s.p.RunDir(), caller.Control), string(msg))
		sum := fmt.Sprintf("%x", sha256.Sum256(msg))
		s.until("the replies to "+string(msg), func(harness.Snapshot) bool {
			out = caller.Outcome{}
			return s.p.ReadJSON(caller.Result, &out) && out.Request == sum
		})
		if !slices.ContainsFunc(s.ids, func(id string) bool { _, ok := out.Echoers[path.Base(id)]; return !ok }) {
			return out.Echoers
		}
		if time.Now().After(end) {
			s.t.Fatalf("the echoers are %v; want one of each of %q", out.Echoers, s.ids)
		}
	}
}

// does makes one call of the plugin id, or of all, which has to pass.
func (s *remoteSite) does(id string, c call) string {
	s.t.Helper()
	if id != "" {
		c.To = path.Base(id)
	}
	got := s.asks(c)
	for name, r := range got {
		if r.Error != "" {
			s.t.Fatalf("%+v of %s: %s", c, name, r.Error)
		}
	}
	return got[path.Base(id)].Reply
}

func (s *remoteSite) wants(id string, c call, want string) {
	s.t.Helper()
	if got := s.does(id, c); got != want {
		s.t.Errorf("%+v of %s = %q, want %q", c, id, got, want)
	}
}

func (s *remoteSite) column(query string, args ...any) []string {
	s.t.Helper()
	got, err := s.Column(s.t.Context(), fmt.Sprintf(query, args...))
	if err != nil {
		s.t.Fatal(err)
	}
	return got
}

// ownPrefix has each plugin of ids write one key of store, kv or blob, with its own name, and
// each read, delete and write its own value and no other. held tells what the store holds of
// the key, as "<scope> <tenant> <value>".
func (s *remoteSite) ownPrefix(store, write string, held func(key string) []string, ids ...string) {
	s.t.Helper()
	key := "shared"
	holds := func(what string, of ...string) {
		s.t.Helper()
		var want []string
		for _, id := range of {
			want = append(want, id+" default "+path.Base(id))
		}
		slices.Sort(want)
		if got := held(key); !slices.Equal(got, want) {
			s.t.Errorf("%s %s holds %q, want %q", what, store, got, want)
		}
	}
	for _, id := range ids {
		s.wants(id, call{Op: store + ".get", Key: key}, "not found")
	}
	for i, id := range ids {
		s.wants(id, call{Op: store + write, Key: key, Value: path.Base(id)}, "")
		holds("after "+id+" wrote,", ids[:i+1]...)
	}
	for i, id := range ids {
		s.wants(id, call{Op: store + ".get", Key: key}, path.Base(id))
		s.wants(id, call{Op: store + ".delete", Key: key}, "")
		s.wants(id, call{Op: store + ".get", Key: key}, "not found")
		holds("after "+id+" deleted,", ids[i+1:]...)
	}
	for _, id := range ids {
		again := call{} // the operation of the row config, which is this write to kv
		if store != "kv" {
			again = call{Op: store + write, Key: key, Value: path.Base(id)}
		}
		s.wants(id, again, "")
	}
	holds("at the end", ids...)
}

func (s *remoteSite) ownKV(ids ...string) {
	s.t.Helper()
	s.ownPrefix("kv", ".set", func(key string) []string {
		return s.column(`SELECT scope || ' ' || tenant_id || ' ' || convert_from(value, 'UTF8') FROM kv_postgres.entries WHERE key = '%s' ORDER BY 1`, key)
	}, ids...)
}

func (s *remoteSite) ownBlob(ids ...string) {
	s.t.Helper()
	s.ownPrefix("blob", ".put", func(key string) (out []string) {
		all, err := s.bucket.Objects(s.t.Context())
		if err != nil {
			s.t.Fatal(err)
		}
		for name := range all {
			tenant, rest, _ := strings.Cut(strings.TrimPrefix(name, "aiops/"), "/")
			if scope, ok := strings.CutSuffix(rest, "/"+key); ok {
				v, _, err := s.bucket.Get(s.t.Context(), name)
				if err != nil {
					s.t.Fatal(err)
				}
				out = append(out, scope+" "+tenant+" "+string(v))
			}
		}
		slices.Sort(out)
		return out
	}, ids...)
}

// ownCommit has a call of each plugin write to both stores and fail. Each write is a commit of
// its own, so it stays.
func (s *remoteSite) ownCommit(ids ...string) {
	s.t.Helper()
	for _, id := range ids {
		for _, store := range []string{"kv", "blob"} {
			write := map[string]string{"kv": "kv.set", "blob": "blob.put"}[store]
			got := s.asks(call{To: path.Base(id), Op: write, Key: "kept", Value: "of a failed call", Fail: true})[path.Base(id)]
			if !strings.Contains(got.Error, "the call fails after its operation") {
				s.t.Errorf("the failed call of %s = %+v", id, got)
			}
			s.wants(id, call{Op: store + ".get", Key: "kept"}, "of a failed call")
		}
		if got := s.column(`SELECT convert_from(value, 'UTF8') FROM kv_postgres.entries WHERE scope = '%s' AND key = 'kept'`, id); !slices.Equal(got, []string{"of a failed call"}) {
			s.t.Errorf("the failed call of %s left %q in kv", id, got)
		}
		if got, ok, err := s.bucket.Get(s.t.Context(), "aiops/default/"+id+"/kept"); err != nil || !ok || string(got) != "of a failed call" {
			s.t.Errorf("the failed call of %s left %q, %t, %v in blob", id, got, ok, err)
		}
	}
}

// otherSecrets has each plugin read every name under which the ledger, a plugin of the
// process, wrote a secret in its own scope, and try to write one.
func (s *remoteSite) otherSecrets(ids ...string) {
	s.t.Helper()
	all := func() []string {
		s.t.Helper()
		return s.column(`SELECT scope || ' ' || name || ' ' || md5(ciphertext) FROM secrets.secret ORDER BY 1`)
	}
	names, before := s.column(`SELECT name FROM secrets.secret WHERE scope = '%s' ORDER BY 1`, ledger.ID), all()
	if len(names) != ledger.Secrets {
		s.t.Fatalf("the ledger holds the secrets %q, want %d", names, ledger.Secrets)
	}
	for _, id := range ids {
		for _, name := range names {
			s.wants(id, call{Op: "secrets.get", Key: name}, "not found")
		}
		if got := s.does(id, call{Op: "secrets.put", Key: names[0], Value: "stolen"}); !strings.HasPrefix(got, "client: ") || !strings.HasSuffix(got, `secrets@0.2 has no callback "Put"`) {
			s.t.Errorf("a Put of a secret by %s = %q, want the refusals of the client and of the kernel", id, got)
		}
	}
	if after := all(); !slices.Equal(before, after) {
		s.t.Errorf("the secrets were %q and are %q", before, after)
	}
}

// ownChain has each plugin of ids append to the audit chain (ADR-041 decision 13; ADR-066 decision
// 11), and fail its call after it: the record is a commit of its own in the chain of the tenant of
// the connection, under the plugin and the row that the provider wrote, and under no name that the
// plugin gives.
func (s *remoteSite) ownChain(ids ...string) {
	s.t.Helper()
	of := func(object string) []string {
		return s.column(`SELECT concat_ws(' ', tenant_id, plugin, row_id, actor, action, detail::json->>'by') FROM audit_chain.audit_event WHERE object = '%s' ORDER BY seq`, object)
	}
	for _, id := range ids {
		object := "chain of " + path.Base(id)
		got := s.asks(call{To: path.Base(id), Op: "audit.append", Key: "acme.synced", Value: object, Fail: true})[path.Base(id)]
		if !strings.Contains(got.Error, "the call fails after its operation") {
			s.t.Errorf("the append of %s = %+v", id, got)
		}
		if got, want := of(object), []string{"default " + id + " " + remoteRow(id) + " somebody acme.synced " + path.Base(id)}; !slices.Equal(got, want) {
			s.t.Errorf("the chain holds %q for %s, want %q", got, id, want)
		}
		got = s.asks(call{To: path.Base(id), Op: "audit.append", Key: "chain.sealed", Value: "forged by " + id})[path.Base(id)]
		if !strings.Contains(got.Error, "belongs to the provider") || len(of("forged by "+id)) != 0 {
			s.t.Errorf("a seal that %s writes: %+v and %q in the chain", id, got, of("forged by "+id))
		}
	}
}

// outsideUses has each plugin of ids, whose manifest does not list tenants, ask for the record
// of the tenant, which check 9 refuses at the handshake entry of its session.
func (s *remoteSite) outsideUses(ids ...string) {
	s.t.Helper()
	for _, id := range ids {
		if got := s.does(id, call{Op: "tenants.info"}); !strings.Contains(got, "uses lists no key of tenants at 0.2") {
			s.t.Errorf("the callback of tenants by %s = %q, want the refusal of check 9", id, got)
		}
	}
}

// watches waits until ok holds of the series and the spans whose names have the prefix.
func (s *remoteSite) watches(what, prefix string, ok func(telemetryprobe.State) bool) telemetryprobe.State {
	s.t.Helper()
	s.writes(filepath.Join(s.p.RunDir(), telemetryprobe.Watch), prefix)
	var got telemetryprobe.State
	if _, held := s.p.Until(purgeBudget, func(harness.Snapshot) bool {
		got = telemetryprobe.State{}
		return s.p.ReadJSON(telemetryprobe.File, &got) && got.Watch == prefix && ok(got)
	}); !held {
		s.t.Fatalf("timed out waiting for %s; the probe has %d series and %d spans: %.2000v", what, len(got.Watched), len(got.Traced), got.Watched)
	}
	return got
}

// values are the series of one metric by "<plugin> <tenant> <other labels>".
func values(all []metrics.Series, name string) map[string]float64 {
	out := map[string]float64{}
	for _, one := range all {
		if one.Name != name {
			continue
		}
		words, has := []string{"-", "-"}, map[string]int{metrics.LabelPlugin: 0, metrics.LabelTenant: 1}
		for _, l := range one.Labels {
			if i, ok := has[l.Key]; ok {
				words[i] = l.Value
			} else {
				words = append(words, l.Value)
			}
		}
		out[strings.Join(words, " ")] = one.Value
	}
	return out
}

const (
	callsTotal   = "aiops_callbacks_calls_total"
	droppedTotal = "aiops_remote_dropped_total"
)

// ownSeries has each plugin make one counter, one span and one line of log. Each carries the
// id of the plugin, and none that of the proxy.
func (s *remoteSite) ownSeries(key string, ids ...string) {
	s.t.Helper()
	want := map[string]float64{}
	for _, id := range ids {
		s.does(id, call{Op: "telemetry", Key: key})
		want[id+" default "+key] = 1
	}
	of := func(st telemetryprobe.State) map[string]float64 {
		got := values(st.Watched, callsTotal)
		maps.DeleteFunc(got, func(k string, _ float64) bool { return !strings.HasSuffix(k, " "+key) })
		return got
	}
	spans := func(st telemetryprobe.State) (out []string) {
		for _, one := range st.Traced {
			if one.Name == "aiops_callbacks_call" && slices.ContainsFunc(one.Attrs, func(a tracer.Attr) bool { return a.Key == "key" && a.Value == key }) {
				out = append(out, one.Plugin+" "+one.Tenant)
			}
		}
		slices.Sort(out)
		return out
	}
	got := s.watches("a series and a span of each plugin", "aiops_", func(st telemetryprobe.State) bool { return len(of(st)) >= len(ids) && len(spans(st)) >= len(ids) })
	var named []string
	for _, id := range ids {
		named = append(named, id+" default")
	}
	slices.Sort(named)
	if series := of(got); !maps.Equal(series, want) {
		s.t.Errorf("the series are %v, want %v", series, want)
	}
	if traced := spans(got); !slices.Equal(traced, named) {
		s.t.Errorf("the spans are of %q, want %q", traced, named)
	}
	for _, one := range got.Watched {
		if slices.Contains(one.Labels, metrics.Attr{Key: metrics.LabelPlugin, Value: aiopsremote.ID}) {
			s.t.Errorf("the series %s is of %s: %v", one.Name, aiopsremote.ID, one.Labels)
		}
	}
	s.until("a line of each plugin", func(got harness.Snapshot) bool {
		lines := map[string]int{}
		for line := range strings.Lines(got.Output) {
			for _, id := range ids {
				if strings.Contains(line, "callbacks telemetry "+key) && strings.Contains(line, id) {
					lines[id]++
				}
			}
		}
		return len(lines) == len(ids)
	})
}

// durableKinds are the kinds of the namespaces of each plugin in the registry of durable.
var durableKinds = []string{"blob", "kv", "secrets"}

// dropped is what the proxy of the plugin id counted, by its reason.
func dropped(st telemetryprobe.State, id string) map[string]float64 {
	out := map[string]float64{}
	for k, v := range values(st.Watched, droppedTotal) {
		if words := strings.Fields(k); words[0] == id {
			out[words[len(words)-1]] = v
		}
	}
	return out
}

// bounds gives the row of id other bounds, as an operator does, and with it a new activation.
// The generation that brings them also enables a row that no other case uses: a disable of a
// remote row revokes the credential of its instance.
func (s *remoteSite) bounds(id, of string) {
	s.t.Helper()
	b, err := os.ReadFile(s.patch)
	if err != nil {
		s.t.Fatal(err)
	}
	s.writes(s.patch, string(b)+"- {id: "+remoteRow(id)+", intercept: {metrics: {"+of+"}}}\n")
	s.row("enable", keepsTwoRow)
	s.active()
}

// mounts are the fibers of the remote rows by their plugins: of the fibers of one the first,
// since the others are its children, which come and go with an activation.
func (s *remoteSite) mounts(got harness.Snapshot) map[string]uint64 {
	out := map[string]uint64{}
	for _, f := range got.Kernel {
		if id, ok := out[f.Plugin]; slices.Contains(s.ids, f.Plugin) && (!ok || f.ID < id) {
			out[f.Plugin] = f.ID
		}
	}
	return out
}

func TestRemoteCallbacksOnDSN(t *testing.T) {
	purgeStores(t)
	ids := []string{callbacksA, callbacksB}
	if os.Getenv("AIOPS_PYTHON") != "" {
		ids = append(ids, callbacksPy)
	}
	s := newRemoteSite(t, ids...)
	run := func(name string, of func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			was := s.t
			defer func() { s.t = was }()
			s.t = t
			of(t)
		})
	}

	run("kv-own-prefix", func(t *testing.T) { s.ownKV(callbacksA, callbacksB) })
	run("blob-own-prefix", func(t *testing.T) { s.ownBlob(callbacksA, callbacksB) })
	run("own-commit", func(t *testing.T) { s.ownCommit(callbacksA, callbacksB) })
	run("secrets-other-scope", func(t *testing.T) {
		s.row("enable", keepsRow)
		s.fills(ledger.ID, ledgerSchema, true)
		s.otherSecrets(callbacksA, callbacksB)
	})
	run("own-chain", func(t *testing.T) { s.ownChain(callbacksA, callbacksB) })
	run("outside-uses", func(t *testing.T) { s.outsideUses(callbacksA, callbacksB) })
	run("series-own-id", func(t *testing.T) { s.ownSeries("own", callbacksA, callbacksB) })
	run("durable-entries", func(t *testing.T) {
		for _, id := range []string{callbacksA, callbacksB} {
			s.records("while its row runs", id, "active", durableKinds...)
		}
		if got := s.column(`SELECT concat_ws(' ', plugin_id, scope, tenant, kind, name) FROM durable.durable_namespace WHERE concat(plugin_id, scope, name) ~ '%s|callbacks-[ab]' ORDER BY 1`, aiopsremote.ID); len(got) != 2*len(durableKinds) ||
			slices.ContainsFunc(got, func(l string) bool {
				w := strings.Fields(l)
				return w[0] != w[1] || w[2] != "default" || w[4] != w[0]
			}) {
			t.Errorf("the registry of durable holds %q", got)
		}
	})
	run("python", func(t *testing.T) {
		if len(ids) < 3 {
			t.Skip("AIOPS_PYTHON is not set: the Python instance needs the pinned interpreter")
		}
		for _, op := range []string{"kv.delete", "blob.delete"} { // what the Go plugins left
			s.does("", call{Op: op, Key: "shared"})
		}
		s.ownKV(ids...)
		s.ownBlob(ids...)
		s.ownCommit(callbacksPy)
		s.ownChain(callbacksPy)
		s.otherSecrets(callbacksPy)
		s.outsideUses(callbacksPy)
		s.ownSeries("python", ids...)
		s.records("while its row runs", callbacksPy, "active", durableKinds...)
	})
	run("restart", func(t *testing.T) { s.restart() })
	run("past-each-bound", func(t *testing.T) { s.pastEachBound() }) // the last: it leaves the second plugin a bound that the others would pass
}

// pastEachBound passes each bound on what an instance sends. What passes one is dropped and
// counted in a series of the row, and the row runs on.
func (s *remoteSite) pastEachBound() {
	s.t.Helper()
	const points, series = 2*atOnce + 100, 200 // series is remoteSeries of the limits of the site
	past := func(bound string, n int) { s.does(callbacksA, call{Op: "past", Key: bound, Value: fmt.Sprint(n)}) }
	of := func(st telemetryprobe.State, name string) (n int, sum float64) { // of the first plugin
		for k, v := range values(st.Watched, name) {
			if strings.HasPrefix(k, callbacksA+" ") {
				n, sum = n+1, sum+v
			}
		}
		return n, sum
	}
	past("records", points)
	s.watches("each point of the export recorded or dropped", "aiops_", func(st telemetryprobe.State) bool {
		_, recorded := of(st, "aiops_callbacks_records_total")
		lost := dropped(st, callbacksA)["records"]
		return lost > 0 && recorded+lost == points
	})
	for _, bound := range []string{"keys", "value", "name"} {
		past(bound, 1)
		s.watches("the drop of "+bound, "aiops_", func(st telemetryprobe.State) bool { return dropped(st, callbacksA)[bound] == 1 })
	}
	const more = 5
	room := series
	for _, one := range s.watches("the series so far", "aiops_callbacks_", func(telemetryprobe.State) bool { return true }).Watched {
		if slices.Contains(one.Labels, metrics.Attr{Key: metrics.LabelPlugin, Value: callbacksA}) {
			room--
		}
	}
	past("series", room+more)
	got := s.watches("the drop of the series", "aiops_", func(st telemetryprobe.State) bool { return dropped(st, callbacksA)["series"] == more })
	if n, sum := of(got, "aiops_callbacks_series_total"); n != room || sum != float64(room) {
		s.t.Errorf("the metric has %d series of %v in all, want %d of one", n, sum, room)
	}
	for _, name := range []string{"aiops_callbacks_keys_total", "aiops_callbacks_value_total"} {
		if n, _ := of(got, name); n != 0 {
			s.t.Errorf("the metric %s, past a bound, has %d series", name, n)
		}
	}
	if _, wrote := dropped(got, callbacksA)["none"]; wrote {
		s.t.Error("the plugin wrote the series of what the proxy dropped")
	}

	// The streams of an instance are three, each sent once a second, so one export a second is
	// too few for them.
	s.bounds(callbacksB, "exportsPerSecond: 1")
	for end := time.Now().Add(purgeBudget); ; {
		s.does(callbacksB, call{Op: "telemetry", Key: "rate"})
		if st := s.watches("the series of the drops", "aiops_", func(telemetryprobe.State) bool { return true }); dropped(st, callbacksB)["rate"] > 0 {
			break
		}
		if time.Now().After(end) {
			s.t.Fatal("no export passed the rate")
		}
	}

	// The activation of each row is the one that dropped: its series are there, and it answers.
	s.active()
	st := s.watches("the series of the first plugin", "aiops_", func(telemetryprobe.State) bool { return true })
	if n, _ := of(st, "aiops_callbacks_series_total"); n != room {
		s.t.Errorf("after every drop the metric has %d series, want %d", n, room)
	}
	for _, id := range []string{callbacksA, callbacksB} {
		s.wants(id, call{Op: "kv.get", Key: "shared"}, path.Base(id))
	}
}

// restart kills an instance. The row connects again to the one that comes in its place, with
// no new mount, and has its data and none of its old series.
func (s *remoteSite) restart() {
	s.t.Helper()
	s.does("", call{Op: "kv.set", Key: "after", Value: "a restart"})
	before := s.until("the fibers of the proxy", func(got harness.Snapshot) bool { return got.HaveKernel && len(s.mounts(got)) == len(s.ids) })
	s.ownSeries("before", callbacksA, callbacksB)
	if err := s.instances[callbacksA].Restart(); err != nil {
		s.t.Fatal(err)
	}
	// Until the proxy has the new instance the calls fail or find no echoer.
	for end := time.Now().Add(purgeBudget); ; {
		got := s.asks(call{To: path.Base(callbacksA), Op: "kv.get", Key: "after"})[path.Base(callbacksA)]
		if got.Reply == "a restart" {
			break
		}
		if time.Now().After(end) {
			s.t.Fatalf("after its instance restarted the plugin answers %+v", got)
		}
	}
	s.does(callbacksA, call{Op: "telemetry", Key: "after"})
	got := s.watches("the series of the new instance", "aiops_callbacks_", func(st telemetryprobe.State) bool {
		_, ok := values(st.Watched, callsTotal)[callbacksA+" default after"]
		return ok
	})
	for _, one := range got.Watched {
		if slices.Contains(one.Labels, metrics.Attr{Key: metrics.LabelPlugin, Value: callbacksA}) && (one.Name != callsTotal || !slices.Contains(one.Labels, metrics.Attr{Key: "key", Value: "after"})) {
			s.t.Errorf("the series %s %v outlived the instance that sent it", one.Name, one.Labels)
		}
	}
	if _, ok := values(got.Watched, callsTotal)[callbacksB+" default before"]; !ok {
		s.t.Errorf("the series of the other plugin left too: %v", values(got.Watched, callsTotal))
	}
	s.active()
	after := s.until("the fibers of the proxy", func(got harness.Snapshot) bool { return got.HaveKernel })
	if a, b := s.mounts(before), s.mounts(after); !maps.Equal(a, b) {
		s.t.Errorf("the fibers of the remote rows were %v and are %v; want no new mount", a, b)
	}
	s.presents("after the restart", callbacksA, residue.Entry, residue.Object)
}
