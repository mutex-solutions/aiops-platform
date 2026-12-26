// SPDX-License-Identifier: Apache-2.0

package recomposition

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/plugins/readiness"
	"github.com/mutex-solutions/aiops-platform/plugins/reload"
	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	loaderfake "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0/fake"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// The committer of one process (ADR-065 decisions 6 and 9). The cases of the lock run the
// built binary on a PostgreSQL server, two processes on one database among them. Those of
// the audit chain and of the judges run the two rows, reload and readiness, in this process:
// the test distribution has no provider of audit that a test can read, and no row that
// mounts rows of its own.

// commitLock is the advisory lock of the committer as pg_locks shows a key of 64 bits.
const commitLock = `locktype = 'advisory' AND objsubid = 1 AND classid = 97 AND objid = 1768910963
	AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`

// site is a database with the rows of a process that commits on it.
type site struct {
	t     *testing.T
	db    *sqlfake.Bundle
	patch string // the file with the row of sql-platform
	env   []string
}

func newSite(t *testing.T) *site {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	s := &site{t: t, db: sqlfake.New(t), patch: filepath.Join(t.TempDir(), "platform.yml")}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	for name, login := range map[string]string{"PLATFORM": driver.PrincipalPlatformLogin, "MIGRATION": driver.PrincipalMigrationLogin, "ADMIN": driver.PrincipalRoleAdmin} {
		dsn, err := smokeboot.BootstrapDSN(s.db.DSN, s.db.RolePrefix, login)
		if err != nil {
			t.Fatal(err)
		}
		s.env = append(s.env, "AIOPS_REF_"+name+"="+dsn)
	}
	s.env = append(s.env, "AIOPS_REF_NOWHERE=postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err := os.WriteFile(s.patch, []byte("- insert:\n    - "+s.row("PLATFORM", "ADMIN", "plugin: aiops/sql-platform, roles: [api], ")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

// row is the row of sql-platform with the logins that the two references name.
func (s *site) row(platform, admin, more string) string {
	return fmt.Sprintf(`{id: platform, %sconfig: {rolePrefix: %s, platformDsn: "${env:AIOPS_REF_%s}", migrationDsn: "${env:AIOPS_REF_MIGRATION}", roleAdminDsn: "${env:AIOPS_REF_%s}"}}`,
		more, s.db.RolePrefix, platform, admin)
}

// holders are the backends that hold the lock of the committer.
func (s *site) holders(granted bool) []string {
	s.t.Helper()
	pids, err := smokeboot.Column(s.t.Context(), s.db, fmt.Sprintf("SELECT pid::text FROM pg_locks WHERE %s AND granted = %t", commitLock, granted))
	if err != nil {
		s.t.Fatal(err)
	}
	return pids
}

func (s *site) one() string {
	s.t.Helper()
	pids := s.holders(true)
	if len(pids) != 1 {
		s.t.Fatalf("the backends %v hold the lock of the committer, want one", pids)
	}
	return pids[0]
}

// ready waits until the process is ready.
func (w *world) ready(what string) {
	w.t.Helper()
	if s, ok := w.p.Until(budget, func(s harness.Snapshot) bool { return s.Status.Ready && s.State.Ready }); !ok {
		w.t.Fatalf("%s: the process is not ready: %+v", what, s.Status)
	}
}

// refused submits a generation and waits until reload refuses it with composer in the reason.
func (w *world) refused(marker string) {
	w.t.Helper()
	if err := w.p.Submit(marker); err != nil {
		w.t.Fatal(err)
	}
	if s, ok := w.p.Until(budget, func(s harness.Snapshot) bool { return strings.Contains(s.SubmitError, "composer") }); !ok {
		w.t.Fatalf("a submission with no commit lock was not refused by a reason that names composer: %q", s.SubmitError)
	}
}

// passes submits the live layer body and fails the test unless the generation passes.
func (w *world) passes(body string) {
	w.t.Helper()
	if s := w.verdictOf(w.submitBody(body, "")); s.State.Reload.Status != "passed" {
		w.t.Fatalf("operation: %+v", s.State.Reload)
	}
}

// Two processes run one profile on one database. The first one holds the lock, is ready and
// commits. The second is not ready, says that several processes need composer, and takes no
// submission; it goes on trying, and is the committer once the first has gone.
func TestASecondCommitterIsRefusedAndNamesComposer(t *testing.T) {
	s := newSite(t)
	first := bootInstalled(t, harness.Options{Env: s.env}, s.patch)
	s.one()
	live := filepath.Join(t.TempDir(), "live.yml")
	if err := os.WriteFile(live, []byte(liveBase), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := harness.Start(t, harness.Binary(t), harness.Options{Env: s.env, Patches: []string{s.patch, live}, Context: t.Context()})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	second := &world{t: t, p: p, live: live}
	if got, ok := p.Until(budget, func(s harness.Snapshot) bool { return s.Running() && strings.Contains(s.Output, "composer") }); !ok || got.Status.Ready || got.State.Ready {
		t.Fatalf("the second process: running and naming composer = %t, status %+v; output:\n%s", ok, got.Status, got.Output)
	}
	second.refused("refused")
	first.passes("- {id: extra, enabled: true}\n")
	if got := p.Snap(); got.Status.Ready || got.State.Ready {
		t.Errorf("the second process is ready beside the committer: %+v", got.Status)
	}
	first.stop()
	second.ready("after the first process has gone")
	second.passes("- {id: extra, enabled: true}\n")
	second.stop()
}

// A profile with no provider of platformSql, as cli is, needs no lock: with no database at
// all the process is ready and commits.
func TestCliProfileNeedsNoLock(t *testing.T) {
	w := boot(t)
	w.passes("- {id: extra, enabled: true}\n")
	w.ready("after the generation")
	if out := w.p.Output(); strings.Contains(out, "composer") {
		t.Errorf("a process with no platformSql speaks of composer:\n%s", out)
	}
	w.stop()
}

// rob ends the session that holds the lock and has another one take it, until end.
func (s *site) rob() (end func()) {
	s.t.Helper()
	first := s.one()
	rival, cancel := context.WithCancel(s.t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = smokeboot.Exec(rival, s.db, "SELECT pg_advisory_lock(x'61696f7073'::bigint); SELECT pg_sleep(600)")
	}()
	end = func() { cancel(); <-ended }
	s.t.Cleanup(end)
	poll := func(what string, ok func() bool) {
		s.t.Helper()
		for limit := time.Now().Add(budget); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(limit) {
				s.t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	poll("a rival behind the lock", func() bool { return len(s.holders(false)) == 1 })
	if err := smokeboot.Exec(s.t.Context(), s.db, "SELECT pg_terminate_backend("+first+")"); err != nil {
		s.t.Fatal(err)
	}
	poll("the rival with the lock", func() bool { return len(s.holders(false)) == 0 && s.one() != first })
	return end
}

// A process whose session of the lock has ended commits nothing once another one holds it, and
// not only once its lease has found that out, which takes seconds.
func TestAHolderWithoutItsSessionCommitsNothing(t *testing.T) {
	s := newSite(t)
	w := bootInstalled(t, harness.Options{Env: s.env}, s.patch)
	end := s.rob()
	id := w.submitBody("- {id: extra, enabled: true}\n", "")
	got, ok := w.p.Until(budget, func(s harness.Snapshot) bool { return s.OpDone(id) || strings.Contains(s.SubmitError, "composer") })
	if !ok || got.OpDone(id) && got.State.Reload.Status != "rejected" {
		t.Fatalf("a generation of the process that lost the lock: final %t, %+v, %q", ok, got.State.Reload, got.SubmitError)
	}
	end()
	w.ready("after the lock was free again")
	w.stop()
}

// The session that holds the lock ends, and another one takes it. The process is not ready
// and accepts nothing until the lock is free again, and then holds it.
func TestALostLeaseDropsReadiness(t *testing.T) {
	s := newSite(t)
	w := bootInstalled(t, harness.Options{Env: s.env}, s.patch)
	end := s.rob()
	if snap, ok := w.p.Until(budget, func(s harness.Snapshot) bool {
		return !s.Status.Ready && !s.State.Ready && strings.Contains(s.Output, "composer")
	}); !ok {
		t.Fatalf("the process is ready without the lock: %+v", snap.Status)
	}
	w.refused("lost")
	end()
	w.ready("after the lock was free again")
	s.one()
	w.passes("- {id: extra, enabled: true}\n")
	w.stop()
}

// A generation that restarts sql-platform ends the session of the lock. The process holds
// the lock again before the operation is final, so the next submission is accepted at once.
// One after which the lock cannot be taken fails its verdict and is rolled back.
func TestAGenerationThatRestartsSqlPlatformKeepsTheLock(t *testing.T) {
	s := newSite(t)
	w := bootInstalled(t, harness.Options{Env: s.env}, s.patch)
	before := s.one()
	w.passes("- " + s.row("PLATFORM", "PLATFORM", "") + "\n") // another role admin, a login that this case never uses
	if after := s.one(); after == before {
		t.Fatal("the lock has the session of the provider that the generation restarted")
	}
	held := s.one()
	op := w.verdictOf(w.submitBody("- "+s.row("NOWHERE", "PLATFORM", "")+"\n", ""))
	if v, ok := verdict(op.State.Reload, "commit lock"); op.State.Reload.Status != "rolled back" || !ok || v.Outcome != "fail" {
		t.Fatalf("a generation that loses the lock: %+v", op.State.Reload)
	}
	if after := s.one(); after == held {
		t.Error("the restored provider has the session of the one before it")
	}
	w.passes("- " + s.row("PLATFORM", "PLATFORM", "") + "\n")
	w.ready("after the restore")
	w.stop()
}

// inner is a kernel of this process with the rows reload and readiness over the fakes of
// what they need. platformSql is a database of its own.
type inner struct {
	t     *testing.T
	root  *kernel.Root
	l     *launchfake.Launcher
	ld    *loaderfake.Loader
	audit audit.Audit
	svc   def.Reload
	row   *kernel.Context // of the row that needs reload
	last  byte            // the digest of the last composition
	bad   string          // the row that fails
}

// consume mounts a row that needs k, and returns its context and what k gives it.
func consume[T any](t *testing.T, root *kernel.Root, id string, k kernel.Key[T]) (at *kernel.Context, got T) {
	t.Helper()
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(k)},
		Apply: func(c *kernel.Context, _ any) error { at, got = c, k.Of(c); return nil }}))
	return at, got
}

func newInner(t *testing.T) *inner {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	store := kerneltest.New(t)
	kerneltest.Mount(store, sqlfake.For(t, reload.New()).Plugin)
	_, platform := consume(t, store, "aiops/store", sql.PlatformKey)

	w := &inner{t: t, root: kerneltest.New(t)}
	var lp, ldp kernel.Plugin
	w.l, lp = launchfake.New()
	w.ld, ldp = loaderfake.New()
	_, cp := compositionfake.New()
	_, ap := auditfake.New()
	w.l.Dist, w.l.Signers = "sha256:d1", map[string]string{"acme/pack": "sha256:k1"}
	w.l.Modules = []launch.CatalogEntry{{ID: "aiops/sql-platform", Provides: []string{"platformSql"}}, {ID: "aiops/audit-chain", Provides: []string{"audit"}},
		{ID: "aiops/reload", Provides: []string{"reload"}}}
	w.l.PlanFn = func(_ context.Context, from, to launch.Composition) (launch.Plan, error) {
		p := launch.Plan{From: from.Digest, To: to.Digest}
		have := map[string]bool{}
		for _, r := range from.Rows {
			have[r.ID] = true
		}
		for _, r := range to.Rows {
			if !have[r.ID] {
				p.Entries = append(p.Entries, launch.PlanEntry{ID: r.ID, Action: launch.ActionCreate})
			}
			delete(have, r.ID)
		}
		for id := range have {
			p.Entries = append(p.Entries, launch.PlanEntry{ID: id, Action: launch.ActionRemove})
		}
		return p, nil
	}
	kerneltest.Mount(w.root, lp, ldp, cp, tenanthandle.Plugin, ap,
		kernel.Define(kernel.Plugin{ID: "aiops/sql-platform", Provides: []kernel.AnyKey{sql.PlatformKey},
			Apply: func(c *kernel.Context, _ any) error { return sql.PlatformKey.Provide(c, platform) }}),
		kernel.Define(kernel.Plugin{ID: "aiops/breaker", Hooks: []kernel.HookUse{loader.EntryInit.Use(kernel.DefaultStage)},
			Apply: func(c *kernel.Context, _ any) error {
				loader.EntryInit.On(c, kernel.DefaultStage, func(_ context.Context, a loader.EntryInitArgs) (any, error) {
					if a.Entry.ID == w.bad {
						w.ld.SetState(a.Entry.ID, kernel.Failed)
					}
					return nil, nil
				})
				return nil
			}}))
	w.last = 1
	for _, r := range w.rows() {
		if err := w.ld.Create(t.Context(), loader.EntrySpec{ID: r.ID, Plugin: r.Plugin, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	w.l.Current = launch.Composition{Rows: w.rows(), Digest: launch.Digest{w.last}}
	kerneltest.Mount(w.root, readiness.New())
	f := w.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "reload"}).Plugin(reload.New(), map[string]any{"queue": int64(4), "history": int64(8)})
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, w.audit = consume(t, w.root, "aiops/reader", audit.Key)
	w.row, w.svc = consume(t, w.root, "aiops/trees", def.Key)
	w.ready()
	return w
}

// rows is the composition of the site with the rows of the ids more.
func (w *inner) rows(more ...string) []launch.Row {
	out := []launch.Row{{ID: "sql-platform", Plugin: "aiops/sql-platform", Enabled: true}, {ID: "audit-chain", Plugin: "aiops/audit-chain", Enabled: true},
		{ID: "reload", Plugin: "aiops/reload", Enabled: true}}
	for _, id := range more {
		out = append(out, launch.Row{ID: id, Plugin: "acme/p", Enabled: true})
	}
	return out
}

func (w *inner) ready() {
	w.t.Helper()
	for end := time.Now().Add(budget); !w.l.IsReady(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatal("the process is not ready")
		}
	}
}

// apply submits the composition with the rows more and returns the result.
func (w *inner) apply(more ...string) def.Result {
	w.t.Helper()
	w.last++
	next := launch.Composition{Rows: w.rows(more...), Digest: launch.Digest{w.last}}
	w.l.ComposeFn = func(context.Context) (launch.Composition, error) { return next, nil }
	id, err := w.svc.Submit(w.t.Context(), def.Op{Source: "test"})
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := w.svc.Await(w.t.Context(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// events are those of the platform chain.
func (w *inner) events() []audit.Event {
	w.t.Helper()
	var page audit.Page
	kerneltest.Mount(w.root, kernel.Define(kernel.Plugin{ID: fmt.Sprintf("aiops/export-%d", time.Now().UnixNano()), Inject: []kernel.Dep{kernel.Need(tenants.MintKey)},
		Apply: func(c *kernel.Context, _ any) error {
			h, err := tenants.MintKey.Of(c).Mint(audit.Platform)
			if err == nil {
				page, err = w.audit.Export(tenants.With(c.Std(), h), 0, audit.MaxPage)
			}
			return err
		}}))
	return page.Events
}

// A generation that fails is restored, and the platform chain holds the verdict on every
// generation and on every restore by the time the operation is final, each with the
// digests, the signers and the rows that failed. That of the restore says what it left.
func TestRestoreIsAudited(t *testing.T) {
	w := newInner(t)
	if r := w.apply("good"); r.Status != def.Passed || r.Err != nil {
		t.Fatalf("result = %+v", r)
	}
	w.bad = "bad"
	if r := w.apply("good", "bad"); r.Status != def.RolledBack {
		t.Fatalf("result = %+v", r)
	}
	digest := func(n byte) string { return fmt.Sprintf("sha256:%02x", n) + strings.Repeat("00", 31) }
	common := func(n byte, more map[string]string) map[string]string {
		d := map[string]string{"digest": digest(n), "distribution": "sha256:d1", "signers": "acme/pack=sha256:k1"}
		maps.Copy(d, more)
		return d
	}
	want := []audit.Record{
		{Action: "composition.applied", Object: "1", Detail: common(2, map[string]string{"verdict": "pass"})},
		{Action: "composition.applied", Object: "2", Detail: common(3, map[string]string{"verdict": "fail", "failed": "bad"})},
		{Action: "composition.restored", Object: "3", Detail: common(2, map[string]string{"verdict": "pass", "restores": "2",
			"kept": "durable writes and expand-only migrations of the failed generation"})},
	}
	got := w.events()
	if len(got) != len(want) {
		t.Fatalf("the platform chain holds %+v", got)
	}
	for i, e := range got {
		if !reflect.DeepEqual(e.Record, want[i]) || e.Row != "reload" {
			t.Errorf("event %d of row %q = %+v\nwant %+v", i, e.Row, e.Record, want[i])
		}
	}
	w.ready()
}

// judge registers the judge of the row that needs reload, which answers call n with say(n),
// and returns the plans that it was given.
func (w *inner) judge(say func(n int) []composition.RowReport) (plans func() [][2]byte) {
	w.t.Helper()
	var mu sync.Mutex
	var got [][2]byte
	if err := w.svc.Judge(w.row, "trees", func(ctx context.Context, p launch.Plan) ([]composition.RowReport, error) {
		if _, err := w.svc.Submit(ctx, def.Op{}); err == nil {
			w.t.Error("a submission from a judge was accepted")
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, [2]byte{p.From[0], p.To[0]})
		return say(len(got)), nil
	}); err != nil {
		w.t.Fatal(err)
	}
	return func() [][2]byte { mu.Lock(); defer mu.Unlock(); return got }
}

// A row that the judge of a mounted row reports as failed fails the generation, whose own
// rows are all ACTIVE. It is restored, and the chain names the row.
func TestJudgeFailureRollsBack(t *testing.T) {
	w := newInner(t)
	w.judge(func(n int) []composition.RowReport {
		out := "pass"
		if n == 1 {
			out = "fail"
		}
		return []composition.RowReport{{ID: "@acme/notes", Outcome: out, State: kernel.Failed}}
	})
	r := w.apply("good")
	if v := r.Report.Rows; r.Status != def.RolledBack || r.Report.Pass || v[0].ID != "@acme/notes" || v[0].Outcome != "fail" {
		t.Fatalf("result = %+v", r)
	}
	if _, there := w.ld.Locate("good"); there || w.l.Committed().Digest != (launch.Digest{1}) {
		t.Error("the generation of a failed judge still runs")
	}
	if got := w.events(); len(got) != 2 || got[0].Detail["failed"] != "@acme/notes" || got[1].Action != "composition.restored" || got[1].Detail["verdict"] != "pass" {
		t.Errorf("the platform chain holds %+v", got)
	}
}

// The judge is asked again once the previous composition runs, with the plan that goes back
// to it, so it takes its own rows back too. What it says then is part of the verdict on the
// restore: a row that fails there leaves the state of the tree unknown.
func TestJudgeRunsAgainAfterTheRollback(t *testing.T) {
	w := newInner(t)
	w.bad = "bad"
	stay := false
	plans := w.judge(func(n int) []composition.RowReport {
		if stay && n == 4 {
			return []composition.RowReport{{ID: "@acme/notes", Outcome: "fail"}}
		}
		return nil
	})
	if r := w.apply("bad"); r.Status != def.RolledBack || r.Err == nil {
		t.Fatalf("result = %+v", r)
	}
	if got, want := plans(), [][2]byte{{1, 2}, {2, 1}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the judge was given the plans %v, want %v", got, want)
	}
	stay = true
	if r := w.apply("bad"); r.Status != def.RollbackFailed || r.Rollback.Report.Pass {
		t.Fatalf("result = %+v", r)
	}
	if got := w.events(); len(got) != 4 || got[3].Action != "composition.restored" || got[3].Object != "" || got[3].Detail["verdict"] != "fail" || got[3].Detail["failed"] != "@acme/notes" {
		t.Errorf("the platform chain holds %+v", got)
	}
}
