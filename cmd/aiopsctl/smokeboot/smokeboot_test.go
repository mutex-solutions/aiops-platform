// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The cases that need seconds and more spend them on a wait: for a timeout of the product, a
// pause of the relay, a lease that runs out. They call t.Parallel, and what bounds how many
// run at once is not the number of processors but the connections of the one server: a case
// with a jobsSite holds one of jobsSites, and any other one of slots.
func TestMain(m *testing.M) {
	flag.Parse()
	_ = flag.Set("test.parallel", "64")
	os.Exit(m.Run())
}

var slots = make(chan struct{}, 2)

// BesideOthers lets t run at once with other cases, each on a database and roles of its own.
// The cases of smokeboot_test call it too.
func BesideOthers(t *testing.T) {
	t.Helper()
	t.Parallel()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

const ownProcess = "AIOPS_OWN_PROCESS"

// inOwnProcess runs t beside other cases in a process of its own, and is false in there,
// where the case goes on. A case that emits an event, as each does that has an operation of
// reload, needs one: a hook is a value of the process, so its event reaches the listeners
// of every kernel root there, and so the durable leader of any case that runs at the time.
func inOwnProcess(t *testing.T) bool {
	t.Helper()
	if os.Getenv(ownProcess) != "" {
		return false
	}
	needDSN(t)
	BesideOthers(t)
	name := strings.Split(t.Name(), "/")
	for i, n := range name {
		name[i] = "^" + regexp.QuoteMeta(n) + "$"
	}
	args := []string{"-test.v", "-test.count=1", "-test.run=" + strings.Join(name, "/")}
	if end, ok := t.Deadline(); ok {
		args = append(args, "-test.timeout="+time.Until(end).String())
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), ownProcess+"=1")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()+" (") {
		t.Errorf("in a process of its own: %v\n%s", err, out)
	}
	return true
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
