// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/load"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// The provider of events that X3 and X4 replace, and the row of the third party that X4 puts in
// its place.
const (
	oldEvents, oldEventsPlugin = "events-outbox", "aiops/events-outbox"
	pullRow                    = "events-pull:events-pull"
)

// The load with its volatile switch: the subscriber refuses, or no event is emitted.
const (
	loadHolds = "- {id: load, config: {rate: 20, ttl: 24h, pause: [consume]}}\n"
	loadMute  = "- {id: load, config: {rate: 20, ttl: 24h, pause: [events]}}\n"
)

// stepX3 replaces events-outbox by the second allowed provider of events, under load (ADR-064
// decision 42). X6 and X7 run on the site that it leaves.
func (e *exit) stepX3(t *testing.T) { e.site.swapsEvents(t, "events-poll", "aiops-test/events-poll") }

// stepX4 replaces events-outbox by the events provider of a third party, on the fresh site
// that fresh makes (ADR-064 decision 42): the author checks the module; the site builds, signs
// and runs a distribution that holds it; the author packs the plugin against the manifest of
// that distribution, and the site installs it; and then the swap goes as in X3.
func (e *exit) stepX4(t *testing.T, fresh func(t *testing.T) *site) {
	defer func() {
		if t.Failed() {
			e.collect() // before the cleanups of t remove the site
		}
		e.fresh, e.freshHome = nil, ""
	}()
	sum := e.checks(t, eventsPull)
	s := fresh(t)
	st := exitenv.WaitState(t, s.home, func(st teststate.State) bool { return st.Ready && exitenv.Active(st, oldEvents) })
	if exitenv.Active(st, "events-poll") {
		t.Error("the fresh site has two providers of events")
	}
	s.delivers(t, 0)
	build := s.takesModule(t, e, eventsPull, sum, fmt.Sprintf(`  providers: {events: [%[1]s]}
  consumers: {sqlDriver: [%[1]s], tenantMint: [%[1]s], moduleTable: [%[1]s], drained: [%[1]s]}
`, eventsPull.plugin), false)
	s.departs(t, build)
	s.installsModule(t, e, eventsPull, build)
	s.swapsEvents(t, pullRow, eventsPull.plugin)
}

// departs holds the signed manifest in build, and profile verify on the site that runs it, to
// each binding that the dist.yaml of X4 adds, and to no other.
func (s *site) departs(t *testing.T, build string) {
	t.Helper()
	d, err := boot.ReadDistribution("distribution.yaml", []byte(exitenv.Read(t, filepath.Join(build, "distribution.yaml"))))
	if err != nil {
		t.Fatal(err)
	}
	adds := map[string]bool{}
	for side, bs := range map[string][]boot.Binding{"providers": d.Site.Providers, "consumers": d.Site.Consumers} {
		for _, b := range bs {
			adds[fmt.Sprintf("the site adds %s of %s: %s", side, b.Key, strings.Join(b.Plugins, ", "))] = true
		}
	}
	says := s.run(t, "profile", "verify")
	for _, want := range []string{"providers of events", "consumers of drained", "consumers of moduleTable", "consumers of sqlDriver", "consumers of tenantMint"} {
		line := "the site adds " + want + ": " + eventsPull.plugin
		if !adds[line] || !slices.Contains(strings.Split(says.Out, "\n"), line) {
			t.Errorf("the signed manifest or profile verify does not say that %s:\n%s", line, says.Out)
		}
	}
	if len(adds) != 5 {
		t.Errorf("the signed manifest has the departures %v, want five", adds)
	}
}

// holds asks PostgreSQL a condition.
func (s *site) holds(t *testing.T, condition string) bool {
	t.Helper()
	got, err := s.Column(t.Context(), "SELECT ("+condition+")::text")
	if err != nil || len(got) != 1 {
		t.Fatalf("%s: %q, %v", condition, got, err)
	}
	return got[0] == "true"
}

// until waits until PostgreSQL answers true to a condition.
func (s *site) until(t *testing.T, what, condition string) {
	t.Helper()
	s.settles(t, what, func() (bool, error) { return s.holds(t, condition), nil })
}

// delivers waits until the load has taken more than 20 events with a seq above after.
func (s *site) delivers(t *testing.T, after int64) {
	t.Helper()
	s.until(t, "deliveries under load", fmt.Sprintf(`(SELECT count(*) > 20 FROM events_outbox.outbox o JOIN aiops_test__load.results r ON r.source = o.event_id::text WHERE r.via = 'event' AND o.seq > %d)`, after))
}

// number returns the one number that a query answers.
func (s *site) number(t *testing.T, query string) (n int64) {
	t.Helper()
	got, err := s.Column(t.Context(), "SELECT ("+query+")::text")
	if err == nil && len(got) == 1 {
		_, err = fmt.Sscan(got[0], &n)
	}
	if err != nil || len(got) != 1 {
		t.Fatalf("%s: %q, %v", query, got, err)
	}
	return n
}

// writes commits an event for the load in a transaction of tenant that no row of the site
// makes, held open for a second after the emit, so that the emits of the load meet it.
func (s *site) writes(t *testing.T, tenant, payload string) {
	t.Helper()
	if got, err := s.Column(t.Context(), fmt.Sprintf(`WITH t AS MATERIALIZED (SELECT set_config('aiops.tenant', '%s', false) AS tenant),
		e AS MATERIALIZED (SELECT o_seq FROM t, LATERAL events_outbox.emit('aiops-test/nobody', 'load', convert_to('%s' || left(tenant, 0), 'UTF8')))
		SELECT o_seq::text || pg_sleep(1)::text FROM e`, tenant, payload)); err != nil || len(got) != 1 {
		t.Fatalf("emit %s for %s: %q, %v", payload, tenant, got, err)
	}
}

// swapsEvents is the durable swap of events-outbox by the disabled row next of plugin, under
// load and in the running process, by the procedure of ADR-064 decision 30: with a backlog it
// is refused; the emits pause and the backlog drains; and it commits. The operator writes the
// patch, both its lines, into the profile layer, since neither line composes alone, and plugin
// enable of the new provider submits it. A swap that fails leaves the site to the steps after
// it on the provider that it runs.
func (s *site) swapsEvents(t *testing.T, next, plugin string) {
	t.Helper()
	patch := "- {id: " + oldEvents + ", enabled: false}\n- {id: " + next + ", enabled: true}\n"
	says := fmt.Sprintf("durable swap of events: %s (%s) -> %s (%s); Drained() is ", oldEvents, oldEventsPlugin, next, plugin)
	exitenv.Write(t, filepath.Join(s.work, "swap.yml"), patch)
	renders := func(what string, code int, want string) {
		t.Helper()
		if r := s.run(t, "profile", "render", "--profile", siteProfile, "--patch", "swap.yml"); r.Code != code || !strings.Contains(r.ErrOut, want) {
			t.Errorf("%s profile render exits with %d; want %d and %q", what, r.Code, code, want)
		}
	}
	provides := func(id, not string) {
		t.Helper()
		exitenv.WaitState(t, s.home, func(st teststate.State) bool {
			return st.Ready && exitenv.Active(st, id) && !exitenv.Active(st, not) && exitenv.Active(st, "load")
		})
	}
	activations := func() int64 {
		t.Helper()
		return s.number(t, "SELECT count(DISTINCT split_part(id, '-', 1)) FROM aiops_test__load.operations")
	}
	layer := s.layerFile()
	leaves := exitenv.Read(t, layer) // what a swap that fails leaves there
	defer func() {
		if t.Failed() {
			exitenv.Write(t, layer, leaves)
		}
	}()
	provides(oldEvents, next)
	s.delivers(t, 0)
	s.writes(t, "default", "slow before "+next)
	s.writes(t, "another", "another before "+next)
	begun := activations()

	s.layer(t, loadOn, loadHolds)
	s.until(t, "a backlog", "("+undelivered+") > 10")
	renders("with a backlog", 1, "error: "+says+"false in the running process")
	text := exitenv.Read(t, layer)
	exitenv.Write(t, layer, text+patch)
	files := exitenv.HomeAndDirs(t, s.home)
	s.refuses(t, fmt.Sprintf(`Drained() of "events" is false for row %q (%s)`, oldEvents, oldEventsPlugin), "enable", next)
	if changed := exitenv.Changed(files, exitenv.HomeAndDirs(t, s.home)); len(changed) != 0 {
		t.Errorf("the refused swap left other files than before in %q", changed)
	}
	exitenv.Write(t, layer, text)
	provides(oldEvents, next)
	s.same(t)

	s.layer(t, loadHolds, loadMute)
	s.until(t, "true Drained()", "events_outbox.drained()")
	s.until(t, "an operation after the emits paused", "EXISTS (SELECT 1 FROM aiops_test__load.operations o JOIN aiops_test__load.results r ON r.id = o.id WHERE o.wrote = 'jobs,kv' AND r.via = 'job')")
	if n := activations(); n != begun {
		t.Errorf("the switches of the load restarted it: %d activations, %d before", n, begun)
	}
	renders("once drained", 0, "warning: "+says+"true in the running process")
	s.eventsAreWhole(t, "before the swap")
	newest := s.number(t, delivering)
	if newest == 0 {
		t.Error("the jobs provider holds no delivery of " + oldEventsPlugin)
	}
	last := s.number(t, "SELECT max(last) FROM events_outbox.tenant_seq WHERE tenant_id = 'default'")
	exitenv.Write(t, layer, exitenv.Read(t, layer)+patch)
	s.commits(t, "enable", next)
	leaves += patch
	provides(next, oldEvents)
	s.same(t)

	s.layer(t, loadMute, loadOn)
	s.delivers(t, last)
	s.writes(t, "default", "slow after "+next)
	s.writes(t, "another", "another after "+next)
	s.delivers(t, s.number(t, "SELECT max(last) FROM events_outbox.tenant_seq WHERE tenant_id = 'default'"))
	s.layer(t, loadOn, loadMute)
	s.until(t, "true Drained() of the new provider", "events_outbox.drained()")
	s.eventsAreWhole(t, "after the swap")
	for _, payload := range []string{"slow before ", "another before ", "slow after ", "another after "} {
		if tenant := map[bool]string{true: "default", false: "another"}[strings.HasPrefix(payload, "slow")]; !s.holds(t, fmt.Sprintf(
			"(SELECT count(*) = 1 FROM aiops_test__load.results WHERE via = 'event' AND id = '%s' AND tenant_id = '%s')", payload+next, tenant)) {
			t.Errorf("the event %q was not delivered with the handle of its transaction, %s", payload+next, tenant)
		}
	}
	// So the new provider delivered the events after the swap: the old one makes a job for each
	// event that it delivers.
	if n := s.number(t, delivering); n != newest {
		t.Errorf("%s made the job %d after the swap, after its last one %d before", oldEventsPlugin, n, newest)
	}
	s.layer(t, loadMute, loadOn)
	provides(next, oldEvents)
	s.same(t)
	t.Logf("%d events of the outbox, %d operations of the load that emitted", s.number(t, "SELECT count(*) FROM events_outbox.outbox"),
		s.number(t, "SELECT count(*) FROM aiops_test__load.operations WHERE wrote LIKE 'events%'"))
}

const (
	// undelivered counts the events of the outbox that the load has not taken with the id, the
	// tenant and the payload that the outbox holds.
	undelivered = `SELECT count(*) FROM events_outbox.outbox o WHERE o.topic = 'load' AND NOT EXISTS (SELECT 1 FROM aiops_test__load.results r
		WHERE r.via = 'event' AND (r.source, r.tenant_id, r.id) = (o.event_id::text, o.tenant_id, convert_from(o.payload, 'UTF8')))`
	// delivering is the highest id of a job of events-outbox.
	delivering = "SELECT coalesce(max(id), 0) FROM jobs_queue.river_job WHERE scope = '" + oldEventsPlugin + "'"
)

// eventFaults are what X3 and X4 hold the events of a site to once it has drained, each as a
// query that counts what breaks it. The ledger is that of the load row: a row for each
// operation, which says whether it emitted, and one for each event that its subscriber took,
// under the tenant of the handle that came with it. The sweep takes an event some minutes after
// its delivery, so the first query sees the events of the last minutes, and the second every
// operation there ever was.
var eventFaults = map[string]string{
	"an event was not delivered with its id, its payload and the handle of its transaction": undelivered,
	"an operation that emitted has no delivery": `SELECT count(*) FROM aiops_test__load.operations o WHERE o.wrote LIKE 'events%'
		AND NOT EXISTS (SELECT 1 FROM aiops_test__load.results r WHERE r.via = 'event' AND (r.tenant_id, r.id) = (o.tenant_id, o.id))`,
	"an operation that did not emit has a delivery": `SELECT count(*) FROM aiops_test__load.operations o JOIN aiops_test__load.results r
		ON r.via = 'event' AND (r.tenant_id, r.id) = (o.tenant_id, o.id) WHERE o.wrote NOT LIKE 'events%'`,
	// PostgreSQL has no time for a commit that it made with track_commit_timestamp off.
	"seq is not the order of the commits in a tenant": `SELECT count(*) FROM (SELECT pg_xact_commit_timestamp(xmin) AS at,
		lag(pg_xact_commit_timestamp(xmin)) OVER (PARTITION BY tenant_id ORDER BY seq) AS prior FROM events_outbox.outbox) o WHERE at IS NULL OR at < prior`,
	"the first deliveries in a tenant are not in the order of seq": `SELECT count(*) FROM (SELECT r.xid, lag(r.xid) OVER (PARTITION BY o.tenant_id ORDER BY o.seq) AS prior
		FROM events_outbox.outbox o JOIN aiops_test__load.results r ON r.via = 'event' AND r.source = o.event_id::text) d WHERE xid < prior`,
}

// eventsAreWhole holds a drained site to eventFaults.
func (s *site) eventsAreWhole(t *testing.T, when string) {
	t.Helper()
	for fault, query := range eventFaults {
		if n := s.number(t, query); n != 0 {
			t.Errorf("%s %s: %d", when, fault, n)
		}
	}
}

// Each query of eventFaults names the break that it is for, and none finds one in events that
// were delivered as they were committed. The tables are those of the definition and of the load.
func TestEventFaultsOnDSN(t *testing.T) {
	if testing.Short() || os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("it takes the PostgreSQL test store, and infra-suites runs it")
	}
	module, err := plugin.DurableModule(load.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(module.Migrations, "*")
	if len(files) != 1 {
		t.Fatalf("the load has the migrations %q, want one", files)
	}
	tables, err := fs.ReadFile(module.Migrations, files[0])
	if err != nil {
		t.Fatal(err)
	}
	db := sqlfake.New(t)
	exec := func(statements string) {
		t.Helper()
		if err := smokeboot.Exec(t.Context(), db, statements); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA events_outbox; SET search_path = events_outbox; " + events.Outbox.Steps[0].Tables)
	exec("CREATE SCHEMA aiops_test__load; SET search_path = aiops_test__load; " + string(tables))
	s := &site{Probe: residue.Probe{Column: func(ctx context.Context, query string) ([]string, error) { return smokeboot.Column(ctx, db, query) }}}

	const (
		lost, silent, unasked = "an event was not delivered with its id, its payload and the handle of its transaction", "an operation that emitted has no delivery", "an operation that did not emit has a delivery"
		commits, deliveries   = "seq is not the order of the commits in a tenant", "the first deliveries in a tenant are not in the order of seq"
	)
	emits := func(seq int) string {
		return fmt.Sprintf(`INSERT INTO aiops_test__load.operations VALUES ('default', '%[1]d', 'events,jobs,kv');
			INSERT INTO events_outbox.outbox (tenant_id, seq, scope, topic, payload) VALUES ('default', %[1]d, 'aiops-test/load', 'load', '%[1]d')`, seq)
	}
	takes := func(seq int) string {
		return fmt.Sprintf(`INSERT INTO aiops_test__load.results (tenant_id, id, via, source) SELECT tenant_id, '%[1]d', 'event', event_id FROM events_outbox.outbox WHERE seq = %[1]d`, seq)
	}
	if !s.holds(t, "current_setting('track_commit_timestamp') = 'on'") {
		// The test store keeps no time of a commit, as those of the exit do, and the query fails on
		// it. Here a transaction begins after the one before it has ended, so its id grows as the
		// time of its commit would, and stands in for it.
		exec(`CREATE SCHEMA times;
			CREATE FUNCTION times.pg_xact_commit_timestamp(xid) RETURNS timestamptz LANGUAGE sql AS 'SELECT to_timestamp($1::text::float8)';
			DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET search_path = times, pg_catalog', current_database()); END $$`)
	}
	for name, c := range map[string]struct {
		breaks []string // each a transaction of its own
		faults []string
	}{
		"sound":                        {nil, nil},
		"an event is lost":             {[]string{"DELETE FROM aiops_test__load.results WHERE id = '2'"}, []string{lost, silent}},
		"it comes with another id":     {[]string{"UPDATE aiops_test__load.results SET source = 'x' WHERE id = '2'"}, []string{lost}},
		"it comes with another handle": {[]string{"UPDATE aiops_test__load.results SET tenant_id = 'another' WHERE id = '2'"}, []string{lost, silent}},
		"it is swept undelivered":      {[]string{"DELETE FROM aiops_test__load.results WHERE id = '2'; DELETE FROM events_outbox.outbox WHERE seq = 2"}, []string{silent}},
		"an event nobody emitted":      {[]string{"UPDATE aiops_test__load.operations SET wrote = 'jobs,kv' WHERE id = '2'"}, []string{unasked}},
		"a lower seq commits later":    {[]string{emits(5), emits(4), takes(4), takes(5)}, []string{commits}},
		"a lower seq comes later":      {[]string{emits(4), emits(5), takes(5), takes(4)}, []string{deliveries}},
	} {
		exec("TRUNCATE events_outbox.outbox CASCADE; TRUNCATE aiops_test__load.operations, aiops_test__load.results")
		for seq := 1; seq <= 3; seq++ {
			exec(emits(seq))
			exec(takes(seq))
		}
		for _, b := range c.breaks {
			exec(b)
		}
		var got []string
		for fault, query := range eventFaults {
			if s.number(t, query) != 0 {
				got = append(got, fault)
			}
		}
		slices.Sort(got)
		slices.Sort(c.faults)
		if !slices.Equal(got, c.faults) {
			t.Errorf("%s: the faults are %q, want %q", name, got, c.faults)
		}
	}
}

// A container that joins a network while a site builds is named, also when it leaves before the
// build ends.
func TestGuestsAreFound(t *testing.T) {
	dir := t.TempDir()
	exitenv.Write(t, filepath.Join(dir, "docker"), "#!/bin/sh\ntee -a \"$DIR/looks\" < \"$DIR/members\"\n")
	if err := os.Chmod(filepath.Join(dir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIR", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	exitenv.Write(t, filepath.Join(dir, "members"), "database kernel\n")
	looks := func(members string) {
		t.Helper()
		if err := runfile.Write(dir, "members", []byte(members)); err != nil {
			t.Fatal(err)
		}
		for limit := time.Now().Add(30 * time.Second); !strings.HasSuffix(exitenv.Read(t, filepath.Join(dir, "looks")), members); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(limit) {
				t.Fatalf("no look at %q", members)
			}
		}
	}
	for joined, want := range map[string][]string{"kernel database\n": nil, "database builder kernel\n": {"builder"}} {
		end, err := guests(t.Context(), "socket", "store")
		if err != nil {
			t.Fatal(err)
		}
		looks(joined)
		looks("database kernel\n")
		if got, err := end(); err != nil || !slices.Equal(got, want) {
			t.Errorf("with the members %q the watch names %q, %v; want %q", joined, got, err, want)
		}
	}
}

// The third-party provider of X4 passes the suite of events on PostgreSQL with the SDK of this
// checkout, so that a change of the SDK which breaks it fails here and not in the exit alone.
func TestEventsPullSuiteOnDSN(t *testing.T) {
	if testing.Short() || os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("it takes the PostgreSQL test store, and infra-suites runs it")
	}
	testsPass(t, eventsPull)
}
