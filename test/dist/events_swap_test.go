// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// hand is the plugin aiops-test/hand of these tests, linked into no binary. It calls
// atApply as reload begins to apply a generation, which is after the check of Drained()
// with the old provider ACTIVE and before the batch that quiesces it, and it holds
// durablePurge for a test.
type hand struct {
	mu      sync.Mutex
	atApply func()
	purger  durable.Purge
}

const handID = "aiops-test/hand"

func (h *hand) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: handID, Inject: []kernel.Dep{kernel.Need(durable.PurgeKey)},
		Hooks: []kernel.HookUse{reload.Operation.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.purger = durable.PurgeKey.Of(c)
			reload.Operation.On(c, kernel.DefaultStage, func(_ context.Context, op reload.Result) (any, error) {
				h.mu.Lock()
				fn := h.atApply
				h.mu.Unlock()
				if fn != nil && op.Status == reload.Running && op.Stage == reload.StageApply {
					fn()
				}
				return nil, nil
			})
			return nil
		}})
}

// when sets what happens as the next generations begin to apply, nil for nothing.
func (h *hand) when(fn func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.atApply = fn
}

func (h *hand) purge(ctx context.Context, scope string) ([]durable.Dropped, error) {
	h.mu.Lock()
	p := h.purger
	h.mu.Unlock()
	if p == nil {
		return nil, errors.New("the row of durablePurge is not ACTIVE")
	}
	return p.Purge(ctx, scope, "default")
}

// distribution is the test distribution with the plugin, bound to durablePurge.
func (h *hand) distribution(t *testing.T) serve.Distribution {
	t.Helper()
	d := durableDist(t)
	var err error
	keys, p := d.Registry.Keys, h.plugin()
	man := manifestOf(t, p, "durable", "reload")
	if d.Signed, err = trusted.With(d.Signed, dist.ModulePath+"/test/dist", man, `{"durable": {"version": "0.2"}, "reload": {"version": "0.4"}}`); err != nil {
		t.Fatal(err)
	}
	var blobs dist.Module
	blobs, d.Signed = memoryBlob(t, d.Signed)
	if d.Registry, err = dist.Table(dist.Remote(), append(Modules(), dist.Module{Plugin: p, Manifest: man}, blobs)...); err != nil {
		t.Fatal(err)
	}
	d.Registry.Keys = keys
	d.Signed = bind(t, d.Signed, durable.PurgeKey.Name(), p.ID)
	return d
}

// bind adds a plugin to the bound consumers of a key in a signed manifest, which holds the
// keys and the plugins of each sorted.
func bind(t *testing.T, signed []byte, key, plugin string) []byte {
	t.Helper()
	head, rest, ok := strings.Cut(string(signed), "\n  consumers:\n")
	if !ok {
		t.Fatal("the signed manifest has no bound consumers")
	}
	list, name := map[string][]string{key: {plugin}}, ""
	for rest != "" {
		line, after, _ := strings.Cut(rest, "\n")
		if v, ok := strings.CutPrefix(line, "      - "); ok {
			list[name] = append(list[name], v)
		} else if v, ok := strings.CutPrefix(line, "    "); ok {
			name = strings.TrimSuffix(v, ":")
		} else {
			break
		}
		rest = after
	}
	var names []string
	for k := range list {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString(head + "\n  consumers:\n")
	for _, k := range names {
		slices.Sort(list[k])
		b.WriteString("    " + k + ":\n      - " + strings.Join(list[k], "\n      - ") + "\n")
	}
	return []byte(b.String() + rest)
}

// swapSite is one running process on a database of its own. rows gives its live layer
// beside durableRows, the plugin manager, the hand and what the load needs that no case swaps.
type swapSite struct {
	*proc
	hand
	d       serve.Distribution
	db      *sqlfake.Bundle
	live    string
	submits int
}

func newSwapSite(t *testing.T, rows string) *swapSite {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	s := &swapSite{live: filepath.Join(t.TempDir(), "live.yml")}
	var env map[string]string
	s.db, env = durableSite(t)
	env["AIOPS_REF_KEK"] = strings.Repeat("k", 32)
	s.d = s.distribution(t)
	s.proc = &proc{t: t}
	s.write(s.live, rows)
	s.proc = startDist(t, s.d, env, "smoke", s.live)
	s.ready()
	t.Cleanup(func() {
		if code := s.stop(); code != boot.ExitOK {
			t.Errorf("exit %d", code)
		}
		if t.Failed() {
			t.Logf("stderr:\n%s", s.errb.String())
		}
	})
	return s
}

func (s *swapSite) write(file, rows string) {
	s.t.Helper()
	body := fmt.Sprintf(durableRows, s.db.RolePrefix, "RUNTIME") + `    - {id: hand, plugin: aiops-test/hand, roles: [api]}
    - {id: kek, plugin: aiops/kek-local-file, roles: [api], config: {key: "${env:AIOPS_REF_KEK}"}}
    - {id: secrets, plugin: aiops/secrets, roles: [api]}
    - {id: limiter, plugin: aiops/limiter, roles: [api]}
    - {id: audits, plugin: aiops-test/audit-test, roles: [api]}
    - {id: directory, plugin: aiops-test/tenants-test, roles: [api], config: {tenants: [default]}}
    - {id: identity, plugin: aiops/identity, roles: [api]}
    - {id: http-server, plugin: aiops/http-server, roles: [api], config: {listen: {public: "127.0.0.1:0", internal: "127.0.0.1:0", edge: "127.0.0.1:0"}}}
    - {id: blobs, plugin: ` + memoryBlobID + `, roles: [api]}
` + harness.ManagerRows("[api]") + rows
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// apply submits the live layer with rows and holds the operation to how it ends and to
// what its error says.
func (s *swapSite) apply(what, rows, status, says string) *teststate.Op {
	s.t.Helper()
	s.write(s.live, rows)
	s.submits++
	op := s.submit(s.submits).Reload
	if op.Status != status || !strings.Contains(op.Error, says) || says == "" && op.Error != "" {
		s.t.Fatalf("%s: %+v (rollback %+v); want it %s with %q", what, op, op.Rollback, status, says)
	}
	return op
}

// renders runs aiopsctl profile render on the site with rows, and holds it to its exit code
// and to what it says of a durable swap.
func (s *swapSite) renders(what, rows string, code int, says string) {
	s.t.Helper()
	harness.SiteKey(s.t, s.home) // which the first command that changes a profile makes
	candidate := s.live + ".candidate.yml"
	s.write(candidate, rows)
	if got, stderr := s.render(s.d, candidate); got != code || !strings.Contains(stderr, says) {
		s.t.Errorf("%s: render exits with %d; want %d and %q in:\n%s", what, got, code, says, stderr)
	}
}

// runs waits until each of the rows, written "id plugin", is ACTIVE with its plugin.
func (s *swapSite) runs(rows ...string) {
	s.t.Helper()
	waitState(s.t, s.proc, func(st teststate.State) bool {
		return st.Ready && !slices.ContainsFunc(rows, func(row string) bool {
			return !slices.ContainsFunc(st.Rows, func(r teststate.Row) bool { return r.ID+" "+r.Plugin == row && r.State == "ACTIVE" })
		})
	})
}

// ask returns the one value of a query, as text, which the process is not asked about.
func (s *swapSite) ask(query string) string {
	s.t.Helper()
	got, err := smokeboot.Column(s.t.Context(), s.db, query)
	if err != nil || len(got) != 1 {
		s.t.Fatalf("%s: %q, %v", query, got, err)
	}
	return got[0]
}

// drainBound is how long a query may take to answer true. The delivery that a paused
// subscriber refused three times comes again after 98 s from the first, by the backoff of
// the jobs of events-outbox.
const drainBound = 2 * time.Minute

// until waits for a query to answer true.
func (s *swapSite) until(what, query string) {
	s.t.Helper()
	for end := time.Now().Add(drainBound); s.ask("SELECT ("+query+")::text") != "true"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// emit commits one event of a tenant as another process would, with no row of this one, and
// returns its seq.
func (s *swapSite) emit(tenant, topic, payload string) string {
	s.t.Helper()
	seq, err := smokeboot.Column(context.Background(), s.db, fmt.Sprintf(`WITH t AS MATERIALIZED (SELECT set_config('aiops.tenant', '%s', false) AS tenant)
		SELECT o_seq::text FROM t, LATERAL events_outbox.emit('aiops-test/nobody', '%s', convert_to('%s' || left(tenant, 0), 'UTF8'))`, tenant, topic, payload))
	if err != nil || len(seq) != 1 {
		s.t.Errorf("emit %s to %s: %q, %v", payload, topic, seq, err)
		return ""
	}
	return seq[0]
}

const (
	deliveries = "aiops_test__events_subscriber.deliveries"
	operations = "aiops_test__load.operations"
	// undelivered counts the events that the subscriber has not taken with the id, the seq,
	// the tenant and the payload that the outbox holds.
	undelivered = "SELECT count(*) FROM events_outbox.outbox o WHERE NOT EXISTS (SELECT 1 FROM " + deliveries +
		" d WHERE (d.event_id, d.seq, d.tenant_id, d.topic, d.payload) = (o.event_id::text, o.seq, o.tenant_id, o.topic, o.payload))"
)

// eventsRows are the rows of the swap of events: poll says which of the two providers is
// enabled, pause what the load does not write to, and paused whether the subscriber refuses.
func eventsRows(poll bool, pause string, paused bool) string {
	return fmt.Sprintf(`    - {id: kv, plugin: aiops/kv-postgres, roles: [api]}
    - {id: jobs, plugin: aiops/jobs-queue, roles: [api], config: {softStop: 300ms}}
    - {id: outbox, plugin: aiops/events-outbox, roles: [api], enabled: %t}
    - {id: poll, plugin: aiops-test/events-poll, roles: [api], enabled: %t}
    - {id: load, plugin: aiops-test/load, roles: [api], config: {rate: 20, pause: [%s]}}
    - {id: subscriber, plugin: aiops-test/events-subscriber, roles: [api], config: {paused: %t}}
`, !poll, poll, pause, paused)
}

// The procedure of ADR-064 decision 30 for events, in one process on PostgreSQL, as the exit
// runs it (decision 42, X3): under load and with a backlog, the swap to the second allowed
// provider is false at render and refused at admit; the emits pause, the backlog drains,
// render says true, and the swap commits, but for the one before it, where a write lands
// between the check and the quiesce and the running provider is restored. No event is lost.
func TestEventsSwapOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := newSwapSite(t, eventsRows(false, "", false))
	const (
		old, next = "outbox aiops/events-outbox", "poll aiops-test/events-poll"
		swap      = "durable swap of events: outbox (aiops/events-outbox) -> poll (aiops-test/events-poll); Drained() is "
	)
	s.runs(old, "load aiops-test/load", "subscriber aiops-test/events-subscriber")
	s.until("deliveries under load", "SELECT count(*) > 5 FROM "+deliveries)

	inPlace := func(op *teststate.Op, rows ...string) {
		t.Helper()
		for _, row := range rows {
			if !slices.Contains(op.Applied["committed"], row) || slices.Contains(op.Applied["restarted"], row) {
				t.Errorf("the row %s was not changed in place: %v", row, op.Applied)
			}
		}
		if n := s.ask("SELECT count(DISTINCT split_part(id, '-', 1))::text FROM " + operations); n != "1" {
			t.Errorf("the load ran in %s activations, want the switch to restart nothing", n)
		}
	}
	inPlace(s.apply("pause the subscriber", eventsRows(false, "", true), "passed", ""), "subscriber")
	s.until("a backlog", "SELECT ("+undelivered+") > 10")
	s.renders("with a backlog", eventsRows(true, "", true), 1, "error: "+swap+"false in the running process")
	op := s.apply("swap with a backlog", eventsRows(true, "", true), "rejected", `Drained() of "events" is false for row "outbox" (aiops/events-outbox)`)
	if op.Stage != "admit" || !strings.Contains(op.Error, "--accept-loss events, which is audited") {
		t.Errorf("the refused swap: %+v; want it at admit, with the flag that is unavailable", op)
	}
	s.runs(old)

	inPlace(s.apply("stop the intake", eventsRows(false, "events", false), "passed", ""), "load", "subscriber")
	s.until("true Drained()", "SELECT events_outbox.drained()")
	s.until("a job after the emits paused", "SELECT count(*) > 5 FROM "+operations+" o JOIN aiops_test__load.results r ON r.id = o.id AND r.via = 'job' WHERE o.wrote = 'jobs,kv'")
	drained := eventsRows(true, "events", false)
	s.renders("drained", drained, 0, "warning: "+swap+"true in the running process")

	late := func() { s.emit("default", "load", "late") }
	s.when(late)
	op = s.apply("swap with a write after the check", drained, "rolled back", `Drained() of "events" is false after the quiesce of row "outbox"`)
	s.when(nil)
	if op.Rollback == nil || op.Rollback.Error != "" {
		t.Errorf("the rollback: %+v", op.Rollback)
	}
	s.runs(old, "load aiops-test/load", "subscriber aiops-test/events-subscriber")
	s.until("the delivery of the late event", "SELECT count(*) > 0 FROM "+deliveries+" WHERE payload = 'late'")
	s.until("true Drained() again", "SELECT events_outbox.drained()")

	s.apply("swap", drained, "passed", "")
	s.runs(next, "load aiops-test/load", "subscriber aiops-test/events-subscriber")
	before := s.ask("SELECT max(seq)::text FROM events_outbox.outbox")
	s.apply("resume the intake", eventsRows(true, "", false), "passed", "")
	s.until("deliveries by the new provider", "SELECT count(*) > 20 FROM "+deliveries+" WHERE seq > "+before)
	s.emit("another", "load", "of another tenant")
	s.apply("stop the intake again", eventsRows(true, "events", false), "passed", "")
	s.until("true Drained() of the new provider", "SELECT events_outbox.drained()")

	for what, query := range map[string]string{
		"an event of the outbox was not delivered as it was written": undelivered,
		"an operation that emitted has no event": "SELECT count(*) FROM " + operations + ` o WHERE wrote LIKE 'events%' AND NOT EXISTS (
			SELECT 1 FROM events_outbox.outbox e WHERE convert_from(e.payload, 'UTF8') = o.id AND e.tenant_id = o.tenant_id)`,
		"an operation that did not emit has an event": "SELECT count(*) FROM " + operations + ` o JOIN events_outbox.outbox e ON convert_from(e.payload, 'UTF8') = o.id WHERE wrote NOT LIKE 'events%'`,
		"seq is not the order of the commits": `SELECT count(*) FROM (SELECT payload, lag(payload) OVER (PARTITION BY tenant_id ORDER BY seq) AS prior
			FROM events_outbox.outbox WHERE payload <> 'late') o WHERE payload <= prior`,
		"the first deliveries are not in the order of seq": `SELECT count(*) FROM (SELECT seq, lag(seq) OVER (PARTITION BY tenant_id ORDER BY at) AS prior
			FROM (SELECT tenant_id, seq, min(delivered_at) AS at FROM ` + deliveries + ` GROUP BY tenant_id, seq) f) o WHERE seq <= prior`,
	} {
		if n := s.ask("SELECT (" + query + ")::text"); n != "0" {
			t.Errorf("%s: %s", what, n)
		}
	}
	t.Logf("%s events, %s deliveries", s.ask("SELECT count(*)::text FROM events_outbox.outbox"), s.ask("SELECT count(*)::text FROM "+deliveries))
}
