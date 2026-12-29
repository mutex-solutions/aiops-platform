// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// The cases that need seconds and more spend them on a wait: for a timeout of the product, a
// pause of the relay, a lease that runs out. They call t.Parallel, and what bounds how many
// run at once is not the number of processors but the connections of the one server: a case
// with a jobsSite holds one of jobsSites, and any other one of slots.
func TestMain(m *testing.M) {
	flag.Parse()
	_ = flag.Set("test.parallel", "64")
	code := m.Run()
	harness.Cleanup() // of the binary that cases of smokeboot_test build once for all
	os.Exit(code)
}

var slots = make(chan struct{}, 6)

func TestPostgresServerHasTheRequestedMajor(t *testing.T) {
	want := os.Getenv("AIOPS_TEST_POSTGRES")
	switch want {
	case "":
		t.Skip("AIOPS_TEST_POSTGRES is unset")
	case "16", "18":
	default:
		t.Fatal("AIOPS_TEST_POSTGRES must be 16 or 18")
	}
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if dsn == "" {
		t.Fatal("AIOPS_TEST_DSN is unset; make test-stores sets it")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("could not connect to AIOPS_TEST_DSN") // the error may hold credentials
	}
	defer conn.Close(ctx)
	var version string
	if err := conn.QueryRow(ctx, "SHOW server_version_num").Scan(&version); err != nil {
		t.Fatal("could not read server_version_num")
	}
	n, err := strconv.Atoi(version)
	if err != nil || strconv.Itoa(n/10000) != want {
		t.Fatalf("server_version_num is %q, want PostgreSQL %s", version, want)
	}
}

// BesideOthers lets t run at once with other cases, each on a database and roles of its own.
// The cases of smokeboot_test call it too.
func BesideOthers(t *testing.T) {
	t.Helper()
	t.Parallel()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

// inOwnProcess runs t beside other cases in a process of its own, and is false in there, where the
// case goes on (harness.OwnProcess).
func inOwnProcess(t *testing.T) bool {
	t.Helper()
	if !harness.OwnProcess() {
		needDSN(t)
		BesideOthers(t)
		harness.RunAlone(t)
		return true
	}
	return false
}

// The DSN of a login keeps the socket directory of the server: a URL may name its host in
// the query alone. One that names no host at all is refused, since pgx would take a server
// of the machine for the one of the test.
func TestBootstrapDSNOnASocket(t *testing.T) {
	for dsn, host := range map[string]string{
		"postgres://postgres@/postgres?host=/run/a%20b/s":                         "/run/a b/s",
		"postgres://postgres@localhost:5432/postgres?host=/run/s&sslmode=disable": "/run/s",
		"postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable":             "127.0.0.1",
	} {
		login, err := BootstrapDSN(dsn, "site_", driver.PrincipalRuntimeLogin)
		if err != nil {
			t.Errorf("BootstrapDSN(%s) = %v", dsn, err)
			continue
		}
		cfg, err := pgx.ParseConfig(login)
		if err != nil || cfg.Host != host || cfg.Database != "postgres" || cfg.User != "site_s_runtime_login" {
			t.Errorf("BootstrapDSN(%s) = %s: %+v, %v", dsn, login, cfg, err)
		}
	}
	for _, dsn := range []string{"postgres://postgres@/postgres", "postgres://postgres@/postgres?sslmode=disable", "postgres://postgres@localhost"} {
		if login, err := BootstrapDSN(dsn, "site_", driver.PrincipalRuntimeLogin); err == nil {
			t.Errorf("BootstrapDSN(%s) = %s, want it refused", dsn, login)
		}
	}
}

// plugin smoke with no DSN boots aiops-base on the embedded engine of sqlfake, and leaves
// nothing of it (ADR-064 decisions 37 and 55). Where a DSN is set the case fetches nothing
// but with AIOPS_TEST_EMBEDDED=1. The object store is not dialled by a boot, so its URL
// names none.
func TestSmokeWithNoDSNUsesTheEngine(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") != "" && os.Getenv("AIOPS_TEST_EMBEDDED") != "1" {
		t.Skip("set AIOPS_TEST_EMBEDDED=1, or no AIOPS_TEST_DSN, to boot on the embedded engine")
	}
	dir := t.TempDir()
	aiops := filepath.Join(dir, "aiops")
	if out, err := exec.Command("go", "build", "-o", aiops, "../../aiops").CombinedOutput(); err != nil {
		t.Fatalf("go build of cmd/aiops: %v\n%s", err, out)
	}
	manifest, err := os.ReadFile("../../../dist/distribution.yaml") // which cmd/aiops embeds
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp, err := os.MkdirTemp("", "engine") // short, for the path of the socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	t.Setenv("TMPDIR", tmp)
	var progress bytes.Buffer
	rows, err := BootWithDSN(t.Context(), aiops, manifest, dir, filepath.Join(dir, "home"), "", "http://id:secret@127.0.0.1:9/none", &progress)
	active := map[string]bool{}
	for _, r := range rows {
		active[r.ID] = r.State == kernel.Active
	}
	if err != nil || !active["sql-postgres"] || !active["durable"] || !active["events-outbox"] {
		t.Fatalf("the boot with no DSN = %+v, %v\n%s", rows, err, &progress)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 || strings.Contains(progress.String(), "drop the throwaway database") {
		t.Errorf("the engine left %v, %v\n%s", left, err, &progress)
	}
}

// plugin smoke of a plugin of tenant scope mounts it in the trees of two tenants and answers for
// its copies: ACTIVE, or what they wait for (ADR-065 decision 5; 07-c4-plugin-sdk.md section 8.1).
func TestSmokeOfAPluginOfTenantScopeOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if dsn == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run this case on PostgreSQL")
	}
	aiops := harness.Binary(t)
	BesideOthers(t)
	for name, c := range map[string]struct {
		more  string // of the bundle
		state kernel.State
		waits []string
	}{
		"with all that it needs": {"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [worker], enabled: false}\n", kernel.Active, nil},
		"without its registry":   {"", kernel.Pending, []string{"echoers"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			manifest, err := os.ReadFile("../../../test/dist/plugins/tenant-toy/plugin.yaml")
			if err != nil {
				t.Fatal(err)
			}
			bundle := "- insert:\n    - {id: toy, plugin: aiops-test/tenant-toy, roles: [worker], enabled: false}\n" +
				"    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}, roles: [worker], enabled: false}\n" + // what the test distribution requires
				"    - {id: store, plugin: aiops-test/toy-provider, roles: [worker], enabled: false}\n" + c.more
			if err := errors.Join(os.WriteFile(filepath.Join(dir, "plugin.yaml"), manifest, 0o644), os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte(bundle), 0o644)); err != nil {
				t.Fatal(err)
			}
			var progress bytes.Buffer
			rows, err := BootWithDSN(t.Context(), aiops, harness.Signed, dir, filepath.Join(dir, "home"), dsn, "http://id:secret@127.0.0.1:9/none", &progress)
			if err != nil {
				t.Fatalf("smoke: %v\n%+v\n%s", err, rows, &progress)
			}
			for _, id := range []string{"@default/toy", "@acme/toy"} {
				i := slices.IndexFunc(rows, func(r launch.RowWait) bool { return r.ID == id })
				if i < 0 || rows[i].State != c.state || !slices.Equal(rows[i].WaitsFor, c.waits) {
					t.Errorf("%s is not %s waiting for %q: %+v\n%s", id, c.state, c.waits, rows, &progress)
				}
			}
		})
	}
}

// The external on-call provider is the first plugin of the release of tenant scope. Its copies run in the trees
// of two tenants beside paging: at once with the address of an engine, and with none too, where only their
// provider waits for the process of the site.
func TestSmokeOfTheExternalOncallProviderOnDSN(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if dsn == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run this case on PostgreSQL")
	}
	aiops := harness.Binary(t)
	BesideOthers(t)
	for name, config := range map[string]string{"with an endpoint": `{endpoint: "https://oncall.example.com"}`, "with none": "{}"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			manifest, err := os.ReadFile("../../../plugins/on-call-provider-external/plugin.yaml")
			if err != nil {
				t.Fatal(err)
			}
			bundle := "- insert:\n    - {id: on-call-provider-external, plugin: aiops/on-call-provider-external, roles: [worker], enabled: false, config: " + config + "}\n" +
				"    - {id: sidecars-static, plugin: aiops/sidecars-static, roles: [worker], enabled: false}\n" +
				"    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}, roles: [worker], enabled: false}\n" + // what the test distribution requires
				"    - {id: store, plugin: aiops-test/toy-provider, roles: [worker], enabled: false}\n"
			if err := errors.Join(os.WriteFile(filepath.Join(dir, "plugin.yaml"), manifest, 0o644), os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte(bundle), 0o644)); err != nil {
				t.Fatal(err)
			}
			var progress bytes.Buffer
			rows, err := BootWithDSN(t.Context(), aiops, harness.Signed, dir, filepath.Join(dir, "home"), dsn, "http://id:secret@127.0.0.1:9/none", &progress)
			if err != nil {
				t.Fatalf("smoke: %v\n%+v\n%s", err, rows, &progress)
			}
			for _, id := range []string{"@default/on-call-provider-external", "@acme/on-call-provider-external"} {
				if i := slices.IndexFunc(rows, func(r launch.RowWait) bool { return r.ID == id }); i < 0 || rows[i].State != kernel.Active {
					t.Errorf("%s is not ACTIVE: %+v\n%s", id, rows, &progress)
				}
			}
		})
	}
}
