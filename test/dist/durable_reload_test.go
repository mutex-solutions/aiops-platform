// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	configrefs "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// durableRows are the rows of a site with the durable leader. The arguments are the role
// prefix and the reference to the DSN of the runtime login.
const durableRows = `- insert:
    - {id: tenants, plugin: aiops/tenant-handle, roles: [api]}
    - {id: postgres, plugin: aiops/sql-postgres, roles: [api], config: {rolePrefix: %[1]s, dsn: "${env:AIOPS_REF_%[2]s}"}}
    - {id: platform, plugin: aiops/sql-platform, roles: [api], config: {rolePrefix: %[1]s, platformDsn: "${env:AIOPS_REF_PLATFORM}", migrationDsn: "${env:AIOPS_REF_MIGRATION}", roleAdminDsn: "${env:AIOPS_REF_ADMIN}"}}
    - {id: durable, plugin: aiops/durable, roles: [api], config: {rolePrefix: %[1]s}}
`

// durableSite makes a database for durableRows and the environment that their references name.
func durableSite(t *testing.T) (*sqlfake.Bundle, map[string]string) {
	t.Helper()
	db := sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for k, login := range map[string]string{"RUNTIME": driver.PrincipalRuntimeLogin, "PLATFORM": driver.PrincipalPlatformLogin, "MIGRATION": driver.PrincipalMigrationLogin, "ADMIN": driver.PrincipalRoleAdmin} {
		dsn, err := smokeboot.BootstrapDSN(db.DSN, db.RolePrefix, login)
		if err != nil {
			t.Fatal(err)
		}
		env["AIOPS_REF_"+k] = dsn
	}
	return db, env
}

// durableDist is the distribution under the limits of the release. The first start of durable
// waits up to bootWait, 5 s by default, for what the rows declare. On a busy machine that
// takes longer than the load deadline of the test distribution, 1 s, which would end that
// start, and a required row that failed stops the boot.
func durableDist(t *testing.T) serve.Distribution {
	t.Helper()
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	d.Limits = boot.DefaultLimits()
	return d
}

// submit has the running process apply its layer files as the operation n, and waits for
// the end of it.
func (p *proc) submit(n int) teststate.State {
	p.t.Helper()
	control := filepath.Join(p.home, "run", "submit.json")
	if err := os.WriteFile(control+".tmp", []byte(fmt.Sprint(n)), 0o600); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Rename(control+".tmp", control); err != nil {
		p.t.Fatal(err)
	}
	return waitState(p.t, p, func(s teststate.State) bool {
		return s.Reload != nil && s.Reload.ID == uint64(n) && s.Reload.Status != "queued" && s.Reload.Status != "running"
	})
}

// Enable a SQL row in the running profile. A failed candidate may expand but
// never drop its schema; restoration must detach it and a retry must reuse it.
func TestDurableReloadOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	ctx := t.Context()
	db, env := durableSite(t)
	live := filepath.Join(t.TempDir(), "live.yml")
	write := func(enabled, fail bool) {
		body := fmt.Sprintf(durableRows, db.RolePrefix, "RUNTIME") + fmt.Sprintf("    - {id: ledger, plugin: aiops-test/durable-toy, roles: [api], enabled: %t}\n", enabled)
		if fail {
			body += "- {id: flaky, enabled: true}\n"
		}
		if err := os.WriteFile(live, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(false, false)
	p := startDist(t, durableDist(t), env, "smoke", live)
	p.ready()
	defer func() {
		if code := p.stop(); code != boot.ExitOK {
			t.Errorf("exit %d", code)
		}
	}()
	waitState(t, p, func(s teststate.State) bool {
		for _, r := range s.Rows {
			if r.ID == "durable" {
				return s.Ready && r.State == "ACTIVE"
			}
		}
		return false
	})
	const id = "aiops-test/durable-toy"
	if version, _, _, err := smokeboot.InspectSchema(ctx, db, id, "toy_durable"); err != nil || version != 0 {
		t.Fatalf("disabled plugin provisioned at boot: version=%d %v", version, err)
	}
	for i, step := range []struct{ enable, fail bool }{{true, true}, {true, false}, {false, false}, {true, false}} {
		write(step.enable, step.fail)
		s := p.submit(i + 1)
		want := "passed"
		if step.fail {
			want = "rolled back"
		}
		if s.Reload.Status != want {
			t.Fatalf("operation %d: %+v", i+1, s.Reload)
		}
		active := false
		for _, v := range s.Reload.Verdict {
			if v.ID == "ledger" && v.State == "ACTIVE" && v.Outcome == "pass" {
				active = true
			}
		}
		if active != step.enable {
			t.Fatalf("ledger ACTIVE=%t, want %t at verdict: %+v", active, step.enable, s.Reload.Verdict)
		}
		version, detached, kept, err := smokeboot.InspectSchema(ctx, db, id, "toy_durable")
		if err != nil || version != 1 || detached != step.fail || !kept {
			t.Fatalf("operation %d: version=%d detached=%t kept=%t: %v", i+1, version, detached, kept, err)
		}
	}
}

// A boot that stops since sql-postgres withholds its keys names what the database lacks for
// each row that waits: with another rolePrefix than that of the rows that make the roles, and
// in a process without the durable leader on a database where none has led.
func TestBootNamesWhatTheDatabaseLacksOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	for name, c := range map[string]struct {
		old, with func(prefix string) string
		role      func(prefix string) string
	}{
		"a wrong prefix": {
			func(p string) string { return "sql-postgres, roles: [api], config: {rolePrefix: " + p },
			func(string) string { return "sql-postgres, roles: [api], config: {rolePrefix: other_" },
			func(string) string { return "other_p_aiops_test__durable_toy" }},
		"no leader": {
			func(p string) string {
				return "    - {id: durable, plugin: aiops/durable, roles: [api], config: {rolePrefix: " + p + "}}\n"
			},
			func(string) string { return "" },
			func(p string) string { return p + "p_aiops_test__durable_toy" }},
	} {
		t.Run(name, func(t *testing.T) {
			db, env := durableSite(t)
			rows := fmt.Sprintf(durableRows, db.RolePrefix, "RUNTIME")
			if !strings.Contains(rows, c.old(db.RolePrefix)) {
				t.Fatalf("the rows hold no %q:\n%s", c.old(db.RolePrefix), rows)
			}
			rows = strings.Replace(rows, c.old(db.RolePrefix), c.with(db.RolePrefix), 1) + fmt.Sprintf(ledgerRow, true) +
				"- {id: tenants, required: true}\n- {id: postgres, required: true}\n- {id: ledger, required: true}\n"
			live := filepath.Join(t.TempDir(), "live.yml")
			if err := os.WriteFile(live, []byte(rows), 0o600); err != nil {
				t.Fatal(err)
			}
			p := startDist(t, durableDist(t), env, "smoke", live)
			select {
			case code := <-p.done:
				if code != boot.ExitRequired {
					t.Errorf("exit %d, want %d", code, boot.ExitRequired)
				}
			case <-p.out.ready:
				t.Error("the site is ready")
				p.stop()
			}
			says := fmt.Sprintf("sql-postgres: the database has no role %q", c.role(db.RolePrefix))
			i := slices.IndexFunc(p.readStatus().Rows, func(r serve.StatusRow) bool { return r.ID == "ledger" })
			if i < 0 || !strings.Contains(strings.Join(p.readStatus().Rows[i].WaitsFor, " "), says) || !strings.Contains(p.errb.String(), says) {
				t.Errorf("the status holds %+v, want the ledger to wait for %q; stderr:\n%s", p.readStatus().Rows, says, p.errb.String())
			}
		})
	}
}

// ledgerSite is a site whose live layer holds the ledger row as a test sets it.
type ledgerSite struct {
	t    *testing.T
	db   *sqlfake.Bundle
	env  map[string]string
	live string
}

const (
	ledgerID = "aiops-test/durable-toy"
	// requireDurable has the boot stop where durable is not ACTIVE.
	requireDurable = "- {id: tenants, required: true}\n- {id: platform, required: true}\n- {id: durable, required: true}\n"
	ledgerRow      = "    - {id: ledger, plugin: aiops-test/durable-toy, roles: [api], enabled: %t}\n"
	kvRow          = "    - {id: kvp, plugin: aiops/kv-postgres, roles: [api]}\n"
	probeRow       = "    - {id: probe, plugin: aiops-test/sql-probe, roles: [api], enabled: true}\n"
)

func newLedgerSite(t *testing.T) *ledgerSite {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	s := &ledgerSite{t: t, live: filepath.Join(t.TempDir(), "live.yml")}
	s.db, s.env = durableSite(t)
	return s
}

// write sets the live layer: the rows of durableRows, durable required, and more.
func (s *ledgerSite) write(more string) {
	s.t.Helper()
	body := fmt.Sprintf(durableRows, s.db.RolePrefix, "RUNTIME") + more + requireDurable
	if err := os.WriteFile(s.live, []byte(body), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// replace changes one thing in the live layer.
func (s *ledgerSite) replace(old, with string) {
	s.t.Helper()
	b, err := os.ReadFile(s.live)
	if err == nil {
		err = os.WriteFile(s.live, []byte(strings.Replace(string(b), old, with, 1)), 0o600)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *ledgerSite) boot() *proc {
	s.t.Helper()
	p := startDist(s.t, durableDist(s.t), s.env, "smoke", s.live)
	p.ready()
	return p
}

func (s *ledgerSite) stop(p *proc) {
	s.t.Helper()
	if code := p.stop(); code != boot.ExitOK {
		s.t.Errorf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}

// want holds the registry to a detached or an attached ledger whose table is there.
func (s *ledgerSite) want(what string, detached bool) {
	s.t.Helper()
	poll(s.t, fmt.Sprintf("%s: a ledger with its table, detached %t", what, detached), func() bool {
		version, got, kept, err := smokeboot.InspectSchema(s.t.Context(), s.db, ledgerID, "toy_durable")
		return err == nil && version == 1 && got == detached && kept
	})
}

// rowStatus returns the row id as the status file has it.
func (p *proc) rowStatus(id string) serve.StatusRow {
	p.t.Helper()
	for _, r := range p.readStatus().Rows {
		if r.ID == id {
			return r
		}
	}
	return serve.StatusRow{}
}

// ADR-064 decision 9: disable keeps and remove detaches, both with the data, at a reload and
// at the start of a leader; a row that is back is attached again and runs.
func TestRemoveDetachesDisableKeepsOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := newLedgerSite(t)
	on, off := fmt.Sprintf(ledgerRow, true), fmt.Sprintf(ledgerRow, false)
	s.write(on)
	p := s.boot()
	s.want("at boot", false)
	for i, step := range []struct {
		what, row string
		detached  bool
	}{{"disabled", off, false}, {"removed", "", true}, {"back", on, false}, {"removed again", "", true}, {"back, disabled", off, true}} {
		s.write(step.row)
		if got := p.submit(i + 1); got.Reload.Status != "passed" {
			t.Fatalf("%s: %+v", step.what, got.Reload)
		}
		s.want(step.what, step.detached)
		poll(t, step.what+": the status of the row", func() bool { return (p.rowStatus("ledger").State == "ACTIVE") == (step.row == on) })
	}
	s.stop(p)
	for _, step := range []struct {
		what, row string
		detached  bool
	}{{"at a start with the row", on, false}, {"at a start with the row disabled", off, false}, {"at a start with no row", "", true}} {
		s.write(step.row)
		p := s.boot()
		s.want(step.what, step.detached)
		s.stop(p)
	}
}

// A second worker of a site finds the lock held, boots and serves the rows whose schemas
// are applied, although durable is required and its key is withheld (ADR-064 decision 9).
func TestStandbyBootsAndServesOnDSN(t *testing.T) {
	s := newLedgerSite(t)
	s.write(fmt.Sprintf(ledgerRow, true))
	leader := s.boot()
	defer s.stop(leader)
	standby := s.boot()
	defer s.stop(standby)
	for _, id := range []string{"durable", "ledger"} {
		if got := standby.rowStatus(id); got.State != "ACTIVE" || len(got.WaitsFor) != 0 {
			t.Errorf("the standby has %s %s, waiting for %q; want ACTIVE", id, got.State, got.WaitsFor)
		}
	}
}

// A site whose database does not answer does not boot (ADR-064 decision 35).
func TestDurableFailsBootWhenDatabaseIsDown(t *testing.T) {
	env := map[string]string{}
	for _, k := range []string{"RUNTIME", "PLATFORM", "MIGRATION", "ADMIN"} {
		env["AIOPS_REF_"+k] = "postgres://nobody@localhost/none?sslmode=disable&host=" + t.TempDir()
	}
	live := filepath.Join(t.TempDir(), "live.yml")
	if err := os.WriteFile(live, []byte(fmt.Sprintf(durableRows, "site_", "RUNTIME")+requireDurable), 0o600); err != nil {
		t.Fatal(err)
	}
	p := startEnv(t, env, "smoke", live)
	if code := p.wait(); code != boot.ExitRequired || !strings.Contains(p.errb.String(), "leadership lock") {
		t.Errorf("exit %d, want %d for a required row that failed; stderr:\n%s", code, boot.ExitRequired, p.errb.String())
	}
}

// A migration that outlasts the load deadline costs its own row its start, and no more: the
// process boots, durable, which is required, is ACTIVE, and so are the rows behind it, a
// required one and an optional one. The row follows when its migration is done.
func TestSlowMigrationDoesNotStopBootOnDSN(t *testing.T) {
	s := newLedgerSite(t)
	if err := smokeboot.Exec(t.Context(), s.db, fmt.Sprintf(`CREATE SCHEMA aiops_test__durable_toy AUTHORIZATION %ss_migration_owner`, s.db.RolePrefix)); err != nil {
		t.Fatal(err)
	}
	// The migration waits for an open transaction that makes the table of the ledger.
	open, end := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = smokeboot.Exec(open, s.db, `BEGIN; CREATE TABLE aiops_test__durable_toy.toy_durable (); SELECT pg_sleep(600)`)
	}()
	defer func() { end(); <-ended }()
	poll(t, "the open transaction", func() bool {
		return smokeboot.Exec(t.Context(), s.db, `DO $$ BEGIN ASSERT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'); END $$`) == nil
	})
	s.write(fmt.Sprintf(ledgerRow, true) + kvRow + probeRow + "- {id: kvp, required: true}\n- {id: postgres, required: true}\n")
	p := startDist(t, durableDist(t), s.env, "smoke", s.live)
	p.ready()
	defer s.stop(p)
	for _, id := range []string{"durable", "kvp", "probe"} {
		if got := p.rowStatus(id); got.State != "ACTIVE" {
			t.Errorf("%s is %s, waiting for %q; want ACTIVE", id, got.State, got.WaitsFor)
		}
	}
	if got := p.rowStatus("ledger"); got.State != "PENDING" || len(got.WaitsFor) != 1 || !strings.Contains(got.WaitsFor[0], "bootWait") {
		t.Errorf("the ledger is %s, waiting for %q; want PENDING for its migration", got.State, got.WaitsFor)
	}
	end()
	poll(t, "an ACTIVE ledger", func() bool { return p.rowStatus("ledger").State == "ACTIVE" })
}

// A resolver that keeps its secrets in kv gets the schema of kv from the leader, which needs
// the row whose DSN is a secret. That row fails at once with the way round, on a fresh
// database where every row would wait for good, and also where the schemas are made, which
// one new version would stop.
func TestSecretRefBehindTheLeaderNamesTheCycleOnDSN(t *testing.T) {
	s := newLedgerSite(t)
	toy := kernel.Define(kernel.Plugin{ID: "aiops-test/toy-secrets", Inject: []kernel.Dep{kernel.Need(configrefs.ResolversKey), kernel.Need(kv.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return configrefs.ResolversKey.Of(c).Register(c, "secret", func(context.Context, kernel.Entry, string, string) (string, error) {
				return s.env["AIOPS_REF_PLATFORM"], nil
			})
		}})
	d := durableDist(t)
	keys, man := d.Registry.Keys, manifestOf(t, toy, "configrefs", "kv")
	var err error
	if d.Signed, err = trusted.With(d.Signed, dist.ModulePath+"/test/dist", man, `{"configrefs": {"version": "0.2"}, "kv": {"version": "0.2"}}`); err != nil {
		t.Fatal(err)
	}
	if d.Registry, err = dist.Table(dist.Remote(), append(Modules(), dist.Module{Plugin: toy, Manifest: man})...); err != nil {
		t.Fatal(err)
	}
	d.Registry.Keys = keys
	d.Signed = []byte(strings.Replace(string(d.Signed), "\n    configRefsResolvers:\n      - aiops/secrets\n", "\n    configRefsResolvers:\n      - aiops-test/toy-secrets\n      - aiops/secrets\n", 1))
	const more = kvRow + "    - {id: toysecrets, plugin: aiops-test/toy-secrets, roles: [api]}\n"
	rows := fmt.Sprintf(durableRows, s.db.RolePrefix, "RUNTIME") + more
	for _, made := range []bool{false, true} {
		if made { // by a boot whose DSN is no secret
			if err := os.WriteFile(s.live, []byte(rows), 0o600); err != nil {
				t.Fatal(err)
			}
			p := startDist(t, d, s.env, "smoke", s.live)
			p.ready()
			poll(t, "the schema of kv", func() bool { return p.rowStatus("toysecrets").State == "ACTIVE" })
			s.stop(p)
		}
		if err := os.WriteFile(s.live, []byte(strings.Replace(rows, "${env:AIOPS_REF_PLATFORM}", "${secret:platform}", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		p := startDist(t, d, s.env, "smoke", s.live)
		p.ready()
		if got := p.rowStatus("platform"); got.State != "FAILED" || !strings.Contains(p.errb.String(), "cycle: toysecrets needs kvp, kvp gets its schema from durable, durable needs platform") {
			t.Errorf("with the schemas made %t the row with the secret is %s; stderr:\n%s", made, got.State, p.errb.String())
		}
		s.stop(p)
	}
}

// A durable row that is mounted again while the database is away waits for it, as one does
// that loses its session: restart-policy would give up on a row that fails. The operation
// that mounted it is rolled back, since this process led before it, and what it restores
// waits in the same way. Meanwhile the status says why.
func TestDurableRemountedInAnOutageOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := newLedgerSite(t)
	s.env["AIOPS_REF_PLATFORM2"] = s.env["AIOPS_REF_PLATFORM"] + "&application_name=other"
	s.write(fmt.Sprintf(ledgerRow, true))
	p := s.boot()
	defer s.stop(p)
	login := s.db.RolePrefix + "s_platform_login"
	exec := func(q string) {
		t.Helper()
		if err := smokeboot.Exec(t.Context(), s.db, fmt.Sprintf(q, login)); err != nil {
			t.Fatal(err)
		}
	}
	// The sessions of this process stay, and the new generation ends them, so that it leads until the
	// operation takes them: one that learned of the outage before would have the operation pass.
	exec(`ALTER ROLE %s NOLOGIN`)
	s.replace("AIOPS_REF_PLATFORM}", "AIOPS_REF_PLATFORM2}")
	if got := p.submit(1); got.Reload.Status != "rolled back" {
		t.Errorf("the operation in the outage: %s %s", got.Reload.Status, got.Reload.Error)
	}
	poll(t, "an ACTIVE durable that says why it does not lead", func() bool {
		got := p.rowStatus("durable")
		return got.State == "ACTIVE" && len(got.WaitsFor) == 1 && strings.Contains(got.WaitsFor[0], "not permitted to log in")
	})
	exec(`ALTER ROLE %s LOGIN`)
	// The process accepts a submission once it holds the lock of the committer again.
	waitState(t, p, func(s teststate.State) bool { return s.Ready })
	// The leader makes what a new row declares, so it leads again.
	s.write(fmt.Sprintf(ledgerRow, true) + probeRow)
	n := 1
	poll(t, "a leader after the outage", func() bool { n++; return p.submit(n).Reload.Status == "passed" })
	poll(t, "a durable that waits for nothing", func() bool { return len(p.rowStatus("durable").WaitsFor) == 0 })
}

// A reload that brings a DSN with which durable can never lead, while the database is well,
// fails its verdict with the reason, and the old DSN leads again.
func TestReloadWithAWrongDSNIsRolledBackOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := newLedgerSite(t)
	good := s.env["AIOPS_REF_PLATFORM"]
	s.env["AIOPS_REF_LOGIN"] = strings.Replace(good, "_platform_login", "_no_such_login", 1)
	u, err := url.Parse(good)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("host", t.TempDir())
	u.RawQuery = q.Encode()
	s.env["AIOPS_REF_HOST"] = u.String()
	s.write(fmt.Sprintf(ledgerRow, true))
	p := s.boot()
	defer s.stop(p)
	n := 0
	for ref, why := range map[string]string{"LOGIN": "SQLSTATE 28", "HOST": "no such file"} {
		s.replace("AIOPS_REF_PLATFORM}", "AIOPS_REF_"+ref+"}")
		n++
		got := p.submit(n)
		i := slices.IndexFunc(got.Reload.Verdict, func(r teststate.Verdict) bool { return r.ID == "durable" })
		if got.Reload.Status != "rolled back" || i < 0 || got.Reload.Verdict[i].Outcome != "fail" || !strings.Contains(got.Reload.Verdict[i].Detail, why) {
			t.Errorf("a wrong %s: %+v; want it rolled back since %s", ref, got.Reload, why)
		}
		s.replace("AIOPS_REF_"+ref+"}", "AIOPS_REF_PLATFORM}")
	}
	s.write(fmt.Sprintf(ledgerRow, true) + probeRow)
	if got := p.submit(n + 1); got.Reload.Status != "passed" {
		t.Errorf("a new row with the old DSN: %+v", got.Reload)
	}
	poll(t, "an ACTIVE row that the old DSN made", func() bool { return p.rowStatus("probe").State == "ACTIVE" })
}

// The operator reads why a row waits for the leader: in the verdict of the operation that
// enabled it, and in the status of a process that runs with it.
func TestRefusedMigrationIsNamedToTheOperatorOnDSN(t *testing.T) {
	s := newLedgerSite(t)
	const why = `relation "toy_durable" already exists`
	if err := smokeboot.Exec(t.Context(), s.db, fmt.Sprintf(`CREATE SCHEMA aiops_test__durable_toy AUTHORIZATION %[1]ss_migration_owner;
		CREATE TABLE aiops_test__durable_toy.toy_durable (); ALTER TABLE aiops_test__durable_toy.toy_durable OWNER TO %[1]ss_migration_owner`, s.db.RolePrefix)); err != nil {
		t.Fatal(err)
	}
	s.write("")
	p := s.boot()
	s.write(fmt.Sprintf(ledgerRow, true))
	got := p.submit(1)
	i := slices.IndexFunc(got.Reload.Verdict, func(r teststate.Verdict) bool { return r.ID == "ledger" })
	if got.Reload.Status != "rolled back" || i < 0 || !strings.Contains(got.Reload.Verdict[i].Detail, why) {
		t.Errorf("the operation: %+v; want it rolled back with the reason of the ledger", got.Reload)
	}
	s.stop(p)
	p = s.boot()
	defer s.stop(p)
	if got := p.rowStatus("ledger"); got.State != "PENDING" || len(got.WaitsFor) != 1 || !strings.Contains(got.WaitsFor[0], why) {
		t.Errorf("the status has the ledger %s, waiting for %q; want PENDING for the refusal", got.State, got.WaitsFor)
	}
}

// One patch enables the toy stateful plugin and the second provider of events in a running
// process, on a site that had no provider of events: durable makes the schema of the one, and
// the outbox of the definition with the rights of the other, before the verdict. A candidate
// that is restored leaves both, recorded detached, and a later one takes them up again
// (ADR-064 decision 28).
func TestEnableEventsPollLiveOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	// Check 8 refuses a bound key whose every provider is disabled, so the row of the
	// provider comes with the patch.
	on := fmt.Sprintf(ledgerRow, true) + `    - {id: poll, plugin: aiops-test/events-poll, roles: [api]}
    - {id: subscriber, plugin: aiops-test/events-subscriber, roles: [api], config: {topic: news}}
`
	s := newSwapSite(t, fmt.Sprintf(ledgerRow, false))
	s.runs("durable aiops/durable")
	const outbox = "SELECT (to_regnamespace('events_outbox') IS NOT NULL)::text"
	if s.ask(outbox) != "false" {
		t.Fatal("a site with no provider of events has an outbox")
	}
	registry := func(what, state string) {
		t.Helper()
		for table, query := range map[string]string{
			"schemas":   "SELECT state FROM durable.durable_schema WHERE plugin_id = 'aiops-test/durable-toy'",
			"providers": "SELECT state FROM durable.durable_owned WHERE key = 'events' AND plugin_id = 'aiops-test/events-poll'",
		} {
			if got := s.ask(query); got != state {
				t.Errorf("%s: the registry of %s says %s, want %s", what, table, got, state)
			}
		}
		if s.ask(outbox) != "true" {
			t.Errorf("%s: the outbox of the definition is gone", what)
		}
		// The rights of the provider in the outbox follow its record.
		role := s.db.RolePrefix + "p_aiops_test__events_poll"
		if got, want := s.ask("SELECT has_function_privilege('"+role+"', 'events_outbox.emit(text,text,bytea)', 'EXECUTE')::text"), fmt.Sprint(state == "active"); got != want {
			t.Errorf("%s: %s may emit: %s, want %s", what, role, got, want)
		}
	}
	op := s.apply("a candidate that fails", on+"- {id: flaky, enabled: true}\n", "rolled back", "failed verdict")
	if op.Rollback == nil || op.Rollback.Error != "" {
		t.Errorf("the rollback: %+v", op.Rollback)
	}
	registry("after the restoration", "detached")

	op = s.apply("enable both", on, "passed", "")
	for _, id := range []string{"ledger", "poll", "subscriber"} {
		if !slices.ContainsFunc(op.Verdict, func(v teststate.Verdict) bool { return v.ID == id && v.State == "ACTIVE" && v.Outcome == "pass" }) {
			t.Errorf("%s is not ACTIVE at the verdict: %+v", id, op.Verdict)
		}
	}
	registry("after the commit", "active")
	if n := s.emit("default", "news", "x"); n != "1" {
		t.Errorf("the first event has seq %s", n)
	}
	s.until("a delivery by the provider that was enabled", "SELECT count(*) = 1 FROM "+deliveries+" WHERE seq = 1 AND tenant_id = 'default'")
}
