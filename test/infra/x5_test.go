// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	loaddriver "github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// logsVar names the directory that keeps the logs and, of X5, the reports of a run.
const logsVar = "AIOPS_EXIT_LOGS"

// databaseVar says where X5 keeps the data of the database of its site: "memory" in the job of
// the matrix, whose runner has a disk that the bounds would measure in place of the platform,
// and on the disk of the container runtime where it is not set. The report names the file system.
const (
	databaseVar = "AIOPS_EXIT_DATABASE"
	inMemory    = "memory"
)

// TestS3ExitRestart is step X5 of the exit, which make s3-exit-restart runs (ADR-064 decisions
// 40, 42 and 55): each provider of S3 restarts in place for ten cycles of a minute under the
// load, within every bound of decision 40, in the kernel container of the test release and on
// stores of its own. AIOPS_RESTART_PROVIDER names the two providers of a job of the matrix, which
// take turns, each on a fresh site, on one build of the test release; with none all of them do. No variable makes the run smaller. In the matrix
// the database keeps its data in memory (databaseVar): a flush of its log is made and costs
// nothing. The run with it on a disk is that of a dedicated host.
//
// It has the pipeline and the site of TestS3Exit and not its author. The report of each
// provider stays in the directory of the logs, of a run that passes too.
func TestS3ExitRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("make s3-exit-restart builds the test release and restarts each provider of a site for ten minutes")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Fatal("the S3 exit requires linux/amd64")
	}
	rt := os.Getenv("AIOPS_RUNTIME_DIR")
	if !filepath.IsAbs(rt) {
		t.Fatal("AIOPS_RUNTIME_DIR must be an absolute path; run make s3-exit-restart")
	}
	if !hasToolchain(t) {
		t.Fatalf("the module cache holds no %s@%s; run make s3-exit-restart", builder.Toolchain, builder.ToolchainVersion)
	}
	cfg, providers, err := restartsOf(func(name string) string {
		if name == "AIOPS_RESTART_PROVIDER" {
			return os.Getenv(name)
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	where := os.Getenv(databaseVar)
	if where != "" && where != inMemory {
		t.Fatalf("%s is %s or not set, got %q", databaseVar, inMemory, where)
	}
	// The harness starts every store of the exit itself (decisions 42 and 55).
	t.Setenv("AIOPS_TEST_DSN", "")
	t.Setenv(builder.S3Var, "")

	e := newExit(t)
	e.DatabaseInMemory = where == inMemory
	defer e.keep()()
	e.stage("pipeline: the registry")
	registry := e.StartRegistry()
	e.testRelease(t)

	e.stage("the clean machine")
	netd := e.Image(map[string]string{"exitnet": e.Exitnet()})
	nets := e.Networks(registry, netd, exitenv.Access{Name: "clean", Registry: true})
	e.clean = e.NewMachine("clean", e.Image(map[string]string{"bin/aiopsctl": e.AIOPSctl}), nets["clean"], "/bin",
		[]string{"--mount", "type=bind,readonly,src=" + filepath.Join(rt, "bin", "docker") + ",dst=/bin/docker"})
	e.clean.StartRuntime(e.PinnedEngine(rt, netd))
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			v := e.restarts(t, provider, cfg, func(t *testing.T) (*host, func(*testing.T)) {
				k := e.restartSite(t, provider)
				ask := func(ctx context.Context, query string) (string, error) {
					rows, err := k.Stores.Query(ctx, query)
					if err != nil || len(rows) != 1 {
						return "", errors.Join(err, fmt.Errorf("%d rows", len(rows)))
					}
					return rows[0][0], nil
				}
				h := &host{dir: runfile.Dir(k.Home), peers: port(t, k.Stores.ObjectStore.NetworkDSN), database: serverOf(t, ask)}
				files, err := k.Stores.DatabaseFiles(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if (files == tmpfs) != e.DatabaseInMemory {
					t.Fatalf("the database of the site is on %s, with %s=%q", files, databaseVar, where)
				}
				h.database[fileSystem] = files
				watchQueues(t, ask)
				// Bound 1 in a container: its process id says nothing, and the container, its start
				// and its count of restarts do.
				return h, k.Unchanged
			})
			if !v.Acceptance {
				t.Errorf("%s ran at another scale than that of decision 40: %+v", provider, v.Config)
			}
		})
	}
	e.stage("the end")
}

// restartsOf is the run that get describes and its providers, each of them where it names none.
func restartsOf(get func(string) string) (restartgate.Config, []string, error) {
	cfg, err := restartgate.FromEnv(get)
	names := strings.Fields(cfg.Provider)
	for _, name := range names {
		if !slices.Contains(Providers(), name) {
			err = errors.Join(err, fmt.Errorf("AIOPS_RESTART_PROVIDER names %q, which is none of %q", name, Providers()))
		}
	}
	if len(names) == 0 {
		names = Providers()
	}
	return cfg, names, err
}

// testRelease is the part of the pipeline that X5 needs: it installs no artifact.
func (e *exit) testRelease(t *testing.T) {
	t.Helper()
	e.stage("pipeline: the test release")
	e.BuildRelease(nil)
}

// restarts is the restart case for one provider on the site that start gives, held to every
// bound and to being the process that start left. Its report and, of one that fails, what every
// container wrote are in a directory of the provider; they are kept here, before the cleanups
// of t remove the site.
func (e *exit) restarts(t *testing.T, provider string, cfg restartgate.Config, start func(*testing.T) (*host, func(*testing.T))) verdict {
	t.Helper()
	report := ""
	if dir := os.Getenv(logsVar); dir != "" {
		dir = filepath.Join(dir, provider)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(logsVar, dir)
		report = filepath.Join(dir, provider+".jsonl")
	}
	defer func() {
		if t.Failed() {
			e.show()
			e.collect()
		}
	}()
	e.stage(provider + ": the site")
	cfg.Provider = provider
	var same func(*testing.T)
	v := restart(t, func(t *testing.T) (h *host) {
		h, same = start(t)
		e.stage(fmt.Sprintf("%s: %d restarts", provider, cfg.Cycles))
		return h
	}, loaddriver.Command{Config: cfg}, report)
	v.hold(t)
	same(t)
	return v
}

// restartHome writes the profile of the site and its bundle into the home of a provider's site.
// The two ledgers are the rows of the bundle here, which nothing asks to fill a store.
func (e *exit) restartHome(t *testing.T, home string) {
	t.Helper()
	for _, name := range []string{"bundles/infra-load/bundle.yaml", "profiles/" + siteProfile + "/profile.yaml"} {
		exitenv.Write(t, filepath.Join(home, filepath.FromSlash(name)), exitenv.Read(t, filepath.Join(e.Repo, "test", "dist", filepath.FromSlash(name))))
	}
	e.home = home
	e.show()
}

// restartSite starts a fresh site for one provider on the clean machine. Its load runs on pools
// of a fixed size (poolSize), which are in the DSN files the harness writes as it starts the
// stores, so the kernel starts once more with them.
func (e *exit) restartSite(t *testing.T, provider string) *exitenv.Site {
	t.Helper()
	home := filepath.Join(e.Root, "clean", "site-"+provider, "home")
	e.restartHome(t, home)
	m := e.clean.With("AIOPS_HOME=" + home)
	m.T = t
	k := e.StartSite(t, m, home, siteProfile, "")
	poolFiles(t, k.Stores.RefsDir)
	k.Start(t, k.Image)
	runs(t, home)
	return k
}

// pooled fixes the size of a pool so bound 6 does not mistake on-demand growth for a leak.
func pooled(t *testing.T, dsn []byte) []byte {
	t.Helper()
	u, err := url.Parse(string(dsn))
	if err != nil || u.Host == "" && u.RawQuery == "" {
		t.Fatal("the DSN of a login is no URL") // its text holds a password
	}
	q := u.Query()
	for name, v := range map[string]string{"pool_min_conns": strconv.Itoa(poolSize), "pool_max_conns": strconv.Itoa(poolSize), "pool_health_check_period": "1s"} {
		q.Set(name, v)
	}
	u.RawQuery = q.Encode()
	return []byte(u.String())
}

// Only the runtime and platform logins serve the load, not migration or role administration.
var loadLogins = []string{"sql-runtime-dsn", "sql-platform-dsn"}

// poolRefs pins both pools before the host or test binary starts.
func poolRefs(t *testing.T, refs map[string][]byte) {
	t.Helper()
	for _, name := range loadLogins {
		refs[name] = pooled(t, refs[name])
	}
}

// poolFiles pins the same pools on disk before X5 starts the kernel again.
func poolFiles(t *testing.T, dir string) {
	t.Helper()
	for _, name := range loadLogins {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, pooled(t, []byte(exitenv.Read(t, file))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// runs waits until every row of the case is ACTIVE and the queue library is at rest, which
// starts its maintenance some seconds after it leads.
func runs(t *testing.T, home string) {
	t.Helper()
	rows := append(Providers(), "load", "load-driver")
	exitenv.WaitState(t, home, func(s teststate.State) bool {
		return s.Ready && !slices.ContainsFunc(rows, func(id string) bool { return !exitenv.Active(s, id) })
	})
	time.Sleep(5 * time.Second)
}

// port is objectStore for the store of the URL s3.
func port(t *testing.T, s3 string) map[int]string {
	t.Helper()
	u, err := url.Parse(s3)
	if err != nil {
		t.Fatal("the object store has no URL") // its text holds a key
	}
	n, err := strconv.Atoi(cmp.Or(u.Port(), "80"))
	if err != nil {
		t.Fatal("the object store has no port")
	}
	return map[int]string{n: "s3"}
}

// serverOf is what the invocation of a report says of the database that ask asks.
func serverOf(t *testing.T, ask func(ctx context.Context, query string) (string, error)) map[string]string {
	t.Helper()
	out := map[string]string{"connections of each pool": strconv.Itoa(poolSize)}
	for _, name := range []string{"server_version", "fsync", "synchronous_commit", "full_page_writes", "max_connections", "shared_buffers"} {
		v, err := ask(t.Context(), "SELECT setting FROM pg_settings WHERE name = '"+name+"'")
		if err != nil {
			t.Fatalf("the setting %s of the database: %v", name, err)
		}
		out[name] = v
	}
	return out
}

// waiting is what waits in the queues of the load: the jobs that a class has not started and
// those that run, with the age of the oldest, and how far each subscription is behind. Behind
// them is what the flushes of the log of the database took so far, where it keeps that.
const waiting = `SELECT 'jobs: ' || coalesce((SELECT string_agg(format('%s %s %s, oldest %s ms', n, queue, state, ms), '; ' ORDER BY queue, state)
		FROM (SELECT queue, state, count(*) n, round(1000 * extract(epoch FROM max(clock_timestamp() - scheduled_at))) ms
			FROM jobs_queue.river_job WHERE state IN ('available', 'running') GROUP BY queue, state) j), 'none')
	|| '. events: ' || coalesce((SELECT string_agg(format('%s of %s', q.last - s.acked_through, s.topic), '; ' ORDER BY s.topic)
		FROM events_outbox.subscription s JOIN events_outbox.tenant_seq q USING (tenant_id)), 'none')
	|| (SELECT format('. flushes: %s, %s ms each', wal_sync, round((wal_sync_time / greatest(wal_sync, 1))::numeric, 2))
		FROM pg_stat_wal WHERE current_setting('track_wal_io_timing') = 'on' UNION ALL SELECT '' LIMIT 1)`

// watchQueues writes what waits, every 15 s until t ends, into the file queues.log beside the
// report. A last result that comes late or not at all says nothing of where its operation
// stood: a class that starts too few jobs and a subscription whose events wait for a slow disk
// look the same to bound 3.
func watchQueues(t *testing.T, ask func(ctx context.Context, query string) (string, error)) {
	t.Helper()
	dir := os.Getenv(logsVar)
	if dir == "" {
		return
	}
	file, err := os.Create(filepath.Join(dir, "queues.log"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	var watch sync.WaitGroup
	watch.Go(func() {
		begun := time.Now()
		for tick := time.Tick(15 * time.Second); ; {
			select {
			case <-ctx.Done():
				return
			case <-tick:
			}
			now, err := ask(ctx, waiting)
			if err != nil {
				now = err.Error()
			}
			_, _ = fmt.Fprintf(file, "%s: %s\n", time.Since(begun).Round(time.Second), now)
		}
	})
	t.Cleanup(func() {
		stop()
		watch.Wait()
		_ = file.Close()
		if t.Failed() {
			t.Logf("what waited in the queues:\n%s", tail(exitenv.Read(t, file.Name()), lastLines))
		}
	})
}

// TestExitRestartOnTheHost runs X5 where there is no container runtime: the server of the same
// test release, with the same profile and the same judgement, as a process of this host on the
// stores of AIOPS_TEST_DSN and AIOPS_TEST_S3. The variables of TestRestart choose the provider
// and make a run smaller. What it cannot show is the container and its networks.
func TestExitRestartOnTheHost(t *testing.T) {
	needStores(t)
	if !hasToolchain(t) {
		t.Skipf("the module cache holds no %s@%s: go mod download it to run this case", builder.Toolchain, builder.ToolchainVersion)
	}
	cfg, providers, err := restartsOf(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	e := newExit(t)
	defer e.keep()()
	e.Reg = ocitest.New(t, ocitest.Options{NoReferrers: true}).Host // as the pinned image of the exit
	e.testRelease(t)
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			e.restarts(t, provider, cfg, e.restartHost)
		})
	}
	e.stage("the end")
}

// restartHost is restartSite with the kernel as a process of this host.
func (e *exit) restartHost(t *testing.T) (*host, func(*testing.T)) {
	t.Helper()
	dir := t.TempDir()
	home, refs := filepath.Join(dir, "home"), filepath.Join(dir, "refs")
	if err := os.Mkdir(refs, 0o700); err != nil {
		t.Fatal(err)
	}
	e.restartHome(t, home)
	db := sqlfake.New(t)
	store, err := residue.OpenBucket(os.Getenv("AIOPS_TEST_S3"))
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := store.Make(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := bucket.Remove(ctx); err != nil {
			t.Errorf("remove the bucket of the case: %v", err)
		}
	})
	files, err := smokeboot.Refs(db.DSN, db.RolePrefix, bucket.URL())
	if err := errors.Join(err, smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix)); err != nil {
		t.Fatal(err)
	}
	poolRefs(t, files)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if r := e.hostctl(t, dir, home, "dist", "use", e.ServerImage); r.Code != 0 {
		t.Fatalf("dist use: exit %d\n%s", r.Code, r.ErrOut)
	}
	site := []any{db.RolePrefix}
	for range 3 { // the listeners, which keep their addresses over a restart
		site = append(site, proc.Address(t))
	}
	exitenv.Write(t, filepath.Join(home, "profiles", siteProfile, "aiops.patch.yml"), fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]q}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]q}}
- {id: durable, config: {rolePrefix: %[1]q}}
- {id: http-server, config: {listen: {public: "%[2]s", internal: "%[3]s", edge: "%[4]s"}}}
`, site...))
	log, err := os.Create(filepath.Join(cmp.Or(os.Getenv(logsVar), dir), "kernel.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := proc.Command(context.Background(), filepath.Join(e.Root, "release", "aiops", "aiops"),
		"--home", home, "--profile", siteProfile, "--role", "all", "--refs-dir", refs)
	cmd.Stdout, cmd.Stderr = log, log
	kernel, err := proc.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-kernel.Done():
		case <-time.After(time.Minute):
			t.Error("the kernel did not end within a minute of SIGTERM")
		}
		kernel.Kill()
		if t.Failed() {
			t.Logf("the output of the kernel:\n%s", tail(exitenv.Read(t, log.Name()), 200))
		}
	})
	runs(t, home)
	ask := func(ctx context.Context, query string) (string, error) {
		rows, err := smokeboot.Column(ctx, db, query)
		if err != nil || len(rows) != 1 {
			return "", errors.Join(err, fmt.Errorf("%d rows", len(rows)))
		}
		return rows[0], nil
	}
	watchQueues(t, ask)
	return &host{dir: runfile.Dir(home), peers: objectStore(t), database: serverOf(t, ask)}, func(t *testing.T) {
		t.Helper()
		if closed(kernel.Done()) {
			t.Errorf("the kernel ended: %v", kernel.Err())
		}
	}
}
