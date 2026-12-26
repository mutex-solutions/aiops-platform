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
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// A generation that takes kv-postgres away and restarts sql-postgres quiesces both at
// once. The last Drained() of kv-postgres then reads its store through a row that takes no
// other call, and an empty store lets the swap pass (ADR-064 decision 30).
func TestKVSwapThatRestartsItsDatabaseOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	db, env := durableSite(t)
	sep := "?"
	if strings.Contains(env["AIOPS_REF_RUNTIME"], "?") {
		sep = "&"
	}
	env["AIOPS_REF_RESTARTED"] = env["AIOPS_REF_RUNTIME"] + sep + "application_name=restarted"
	live := filepath.Join(t.TempDir(), "live.yml")
	write := func(provider, runtime string) {
		body := fmt.Sprintf(durableRows, db.RolePrefix, runtime) + fmt.Sprintf(`    - {id: swapped-kv, plugin: %s, roles: [api]}
    - {id: swapped-kv-probe, plugin: aiops-test/kv-probe, roles: [api]}
`, provider)
		if err := os.WriteFile(live, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("aiops/kv-postgres", "RUNTIME")
	p := startDist(t, durableDist(t), env, "smoke", live)
	p.ready()
	defer func() {
		if code := p.stop(); code != boot.ExitOK {
			t.Errorf("exit %d; stderr:\n%s", code, p.errb.String())
		}
	}()
	runs := func(s teststate.State, provider string) bool {
		n := 0
		for _, r := range s.Rows {
			if r.State == "ACTIVE" && (r.ID == "swapped-kv" && r.Plugin == provider || r.ID == "swapped-kv-probe") {
				n++
			}
		}
		return s.Ready && n == 2
	}
	waitState(t, p, func(s teststate.State) bool { return runs(s, "aiops/kv-postgres") })
	write("aiops-test/kv-test", "RESTARTED")
	for i, step := range []struct {
		held               bool
		status, says, runs string
	}{
		{true, "rejected", "is false for row", "aiops/kv-postgres"},
		{false, "passed", "", "aiops-test/kv-test"},
	} {
		if err := smokeboot.HoldKVEntry(t.Context(), db, step.held); err != nil {
			t.Fatal(err)
		}
		s := p.submit(i + 1)
		if s.Reload.Status != step.status || !strings.Contains(s.Reload.Error, step.says) || step.says == "" && s.Reload.Error != "" {
			t.Fatalf("operation %d: %+v (rollback %+v)", i+1, s.Reload, s.Reload.Rollback)
		}
		waitState(t, p, func(s teststate.State) bool { return runs(s, step.runs) })
	}
}

// A swap that the layers make while no process runs is refused at the next start, before a row
// mounts, and profile render says so before it: the entries that the consumers wrote would be
// out of their reach, and out of that of a purge, with nobody to ask Drained(). The site starts
// with the provider that kept them, and swaps in the running process. A provider that waits for
// its database at the verdict of the boot is in the record from when it starts (ADR-064 decision
// 30).
func TestKVSwapOfAStoppedSiteOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	const old, next = "aiops/kv-postgres", "aiops-test/kv-test"
	db, env := durableSite(t)
	live, d := filepath.Join(t.TempDir(), "live.yml"), durableDist(t)
	write := func(provider string) {
		body := fmt.Sprintf(durableRows, db.RolePrefix, "RUNTIME") + fmt.Sprintf(`    - {id: swapped-kv, plugin: %s, roles: [api]}
    - {id: swapped-kv-probe, plugin: aiops-test/kv-probe, roles: [api]}
`, provider)
		if err := os.WriteFile(live, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hold := func(held bool) {
		if err := smokeboot.HoldKVEntry(t.Context(), db, held); err != nil {
			t.Fatal(err)
		}
	}
	stop := func(p *proc) {
		if code := p.stop(); code != boot.ExitOK {
			t.Errorf("exit %d; stderr:\n%s", code, p.errb.String())
		}
	}
	login := func(may string) {
		if err := smokeboot.Exec(t.Context(), db, "ALTER ROLE "+db.RolePrefix+"s_runtime_login "+may); err != nil {
			t.Fatal(err)
		}
	}
	write(old)
	login("NOLOGIN")
	p := startDist(t, d, env, "smoke", live)
	p.ready()
	stores := filepath.Join(p.home, "run", serve.StoresFile)
	if data, err := os.ReadFile(stores); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("with no provider ACTIVE the record is %s, %v; want none", data, err)
	}
	login("LOGIN")
	poll(t, "the record of a provider that starts after the boot", func() bool {
		data, _ := os.ReadFile(stores)
		return strings.Contains(string(data), old)
	})
	hold(true)
	stop(p)

	write(next)
	const says = "durable swap of kv: " + old + " -> " + next + ": Drained() of \"kv\" is not evaluated"
	if code, stderr := p.render(d, live); code != 1 || !strings.Contains(stderr, "error: "+says) {
		t.Errorf("render of the stopped site exits with %d; want 1 and %q in:\n%s", code, says, stderr)
	}
	p = startHome(t, d, p.home, env, "smoke", live)
	select {
	case code := <-p.done:
		if code != boot.ExitRefused || !strings.Contains(p.errb.String(), says) {
			t.Errorf("the start exits with %d; want %d and %q in:\n%s", code, boot.ExitRefused, says, p.errb.String())
		}
	case <-p.out.ready:
		t.Error("the site starts on another store than the one that holds its entries")
		stop(p)
	}

	write(old)
	p = startHome(t, d, p.home, env, "smoke", live)
	p.ready()
	hold(false)
	write(next)
	if s := p.submit(1); s.Reload.Status != "passed" {
		t.Errorf("the swap in the running process: %+v", s.Reload)
	}
	stop(p)
	p = startHome(t, d, p.home, env, "smoke", live)
	p.ready()
	stop(p)
}

// kvRows are the rows of the swap of kv: provider is the plugin of the row kv and its
// config, and load the config of the load row, which is not composed where it is empty.
func kvRows(provider, load string) string {
	rows := fmt.Sprintf(`    - {id: kv, plugin: %s, roles: [api]}
    - {id: jobs, plugin: aiops/jobs-queue, roles: [api], config: {softStop: 300ms}}
    - {id: outbox, plugin: aiops/events-outbox, roles: [api]}
`, provider)
	if load != "" {
		rows += "    - {id: load, plugin: aiops-test/load, roles: [api], config: {" + load + "}}\n"
	}
	return rows
}

// The swap of kv on the real store, with the entries of the load row (ADR-064 decision 29):
// refused while entries are held and while only expired ones are left, restored when an
// entry lands between the check and the quiesce, and admitted after the sweep. A purge of
// the scope of the load after it leaves nothing of that scope in either store.
func TestKVSwapOnDSN(t *testing.T) {
	if besideOthers(t) {
		return
	}
	const (
		old, next     = "aiops/kv-postgres, config: {sweepEvery: 1h}", "aiops-test/kv-test"
		swept         = "aiops/kv-postgres, config: {sweepEvery: 200ms}"
		oldRow        = "kv aiops/kv-postgres"
		load, loadRow = "ttl: 1s", "load aiops-test/load"
		paused        = "ttl: 1s, pause: [kv]"
		held          = `Drained() of "kv" is false for row "kv" (aiops/kv-postgres)`
		entries       = "kv_postgres.entries"
	)
	s := newSwapSite(t, kvRows(old, load))
	s.runs(oldRow, loadRow)
	s.until("entries of the load", "SELECT count(*) > 5 FROM "+entries+" WHERE scope = 'aiops-test/load' AND tenant_id = 'default'")
	s.apply("swap with entries", kvRows(next, load), "rejected", held)

	s.apply("stop the intake", kvRows(old, paused), "passed", "")
	s.until("expired entries alone", "SELECT count(*) > 0 AND count(*) FILTER (WHERE expires_at IS NULL OR expires_at > now()) = 0 FROM "+entries)
	if op := s.apply("swap with expired entries", kvRows(next, paused), "rejected", held); op.Stage != "admit" || !strings.Contains(op.Error, "--accept-loss kv, which is audited") {
		t.Errorf("the refused swap: %+v; want it at admit, with the flag that is unavailable", op)
	}
	s.runs(oldRow)
	s.apply("sweep", kvRows(swept, paused), "passed", "")
	s.until("an empty store", "SELECT count(*) = 0 FROM "+entries)

	hold := func(held bool) {
		if err := smokeboot.HoldKVEntry(context.Background(), s.db, held); err != nil {
			t.Errorf("hold an entry %t: %v", held, err)
		}
	}
	s.when(func() { hold(true) })
	op := s.apply("swap with a write after the check", kvRows(next, paused), "rolled back", `Drained() of "kv" is false after the quiesce of row "kv"`)
	s.when(nil)
	if op.Rollback == nil || op.Rollback.Error != "" {
		t.Errorf("the rollback: %+v", op.Rollback)
	}
	s.runs(oldRow, loadRow)
	hold(false)

	s.apply("swap", kvRows(next, paused), "passed", "")
	s.runs("kv aiops-test/kv-test", loadRow)
	s.apply("resume the intake", kvRows(next, "ttl: 1h"), "passed", "")
	wrote := s.ask("SELECT count(*)::text FROM " + operations + " WHERE wrote LIKE '%kv'")
	s.until("entries in the new store", "SELECT count(*) > "+wrote+" + 5 FROM "+operations+" WHERE wrote LIKE '%kv'")

	const back = "durable swap of kv: kv (aiops-test/kv-test) -> kv (aiops/kv-postgres); Drained() is "
	if _, err := s.purge(t.Context(), "aiops-test/load"); !errors.Is(err, durable.ErrInUse) {
		t.Errorf("the purge of a scope with a row = %v", err)
	}
	s.apply("remove the load", kvRows(next, ""), "passed", "")
	s.renders("before the purge", kvRows(old, ""), 1, "error: "+back+"false in the running process")
	dropped, err := s.purge(t.Context(), "aiops-test/load")
	if err != nil || !slices.Contains(dropped, durable.Dropped{Kind: durable.KindKV, Name: "aiops-test/load"}) {
		t.Fatalf("the purge = %v, %v", dropped, err)
	}
	s.renders("after the purge", kvRows(old, ""), 0, "warning: "+back+"true in the running process")
	if n := s.ask("SELECT count(*)::text FROM " + entries); n != "0" {
		t.Errorf("the old store holds %s entries", n)
	}
	if s.ask("SELECT (to_regnamespace('aiops_test__load') IS NULL)::text") != "true" {
		t.Error("the schema of the load is there after its purge")
	}
}
