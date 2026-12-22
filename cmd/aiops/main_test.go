// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The server binary embeds the release's shipped bundles and profiles as
// serve.Distribution.Shipped (ADR-060 decision 27). On a home that trusts its signed
// manifest and holds no profile, --profile dev boots the shipped dev: each row of
// aiops-core is ACTIVE, reload-socket included, which listens on the socket of the home
// (ADR-062 decision 2), and so is sidecars-static of aiops-selfhost, on a home with no
// endpoint table (ADR-063 decision 39; ADR-047 decision 29). A file of the home wins over the shipped one: a dev of the home
// that lists a bundle nothing ships is refused, naming it.
func TestBootsTheShippedDevProfile(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "aiops")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build of cmd/aiops: %v\n%s", err, out)
	}
	_, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	home := func(files map[string][]byte) string {
		h := t.TempDir()
		for name, data := range trusted.Files(t, signed) {
			files[name] = data
		}
		for name, data := range files {
			p := filepath.Join(h, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}

	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if strings.TrimSpace(dsn) == "" || strings.TrimSpace(s3) == "" {
		t.Skip("TestBootsTheShippedDevProfile needs AIOPS_TEST_DSN and AIOPS_TEST_S3, the PostgreSQL and the object test store, because the shipped dev includes aiops-base (an embedded engine of PostgreSQL arrives in group 5)")
	}
	ctx := t.Context()
	db, err := sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return dsn }))
	if err != nil {
		t.Fatalf("open the throwaway PostgreSQL database: %v", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := db.Close(cctx); err != nil {
			t.Errorf("drop the throwaway PostgreSQL database: %v", err)
		}
	}()
	if err := smokeboot.ApplyBootstrap(ctx, db.DSN, db.RolePrefix); err != nil {
		t.Fatalf("bootstrap the throwaway database roles: %v", err)
	}
	patch := fmt.Sprintf("- {id: sql-postgres, config: {dsn: \"${file:sql-runtime-dsn}\", rolePrefix: %q}}\n"+
		"- {id: sql-platform, config: {platformDsn: \"${file:sql-platform-dsn}\", migrationDsn: \"${file:sql-migration-dsn}\", roleAdminDsn: \"${file:sql-role-admin-dsn}\", rolePrefix: %q}}\n"+
		"- {id: durable, config: {rolePrefix: %q}}\n", db.RolePrefix, db.RolePrefix, db.RolePrefix) + smokeboot.AnyPorts
	refs, err := smokeboot.Refs(db.DSN, db.RolePrefix, s3)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"test.patch.yml": []byte(patch)}
	for name, data := range refs {
		files["refs/"+name] = data
	}
	h := home(files)
	log, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(bin, "--profile", "dev", "--home", h, "--patch", filepath.Join(h, "test.patch.yml"), "--refs-dir", filepath.Join(h, "refs"))
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{"HOME=" + h}, log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	output := func() string { b, _ := os.ReadFile(log.Name()); return string(b) }
	var st serve.Status
	active := func() bool {
		return len(st.Rows) > 0 && !slices.ContainsFunc(st.Rows, func(r serve.StatusRow) bool { return r.State != "ACTIVE" })
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for deadline := time.After(time.Minute); st.Phase != "stopped" && !(st.Phase == "running" && active()); {
		select {
		case <-deadline:
			t.Fatalf("dev did not settle within a minute: %+v\n%s", st, output())
		case <-tick.C:
		}
		if b, err := os.ReadFile(filepath.Join(runfile.Dir(h), serve.StatusFile)); err == nil {
			_ = json.Unmarshal(b, &st)
		}
	}
	_, serr := os.Stat(filepath.Join(runfile.Dir(h), "reload.sock"))
	_ = cmd.Process.Signal(syscall.SIGTERM)
	werr := cmd.Wait()
	var ids []string
	for _, r := range st.Rows {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	if want := []string{"blob-s3", "clock", "config-refs", "durable", "events-outbox", "http-server", "jobs-queue", "kek-local-file", "kv-postgres", "limiter", "loader", "readiness", "reload", "reload-socket", "restart-policy", "secrets", "sidecars-static", "sql-platform", "sql-postgres", "telemetry", "tenant-handle"}; st.Phase != "running" || !active() || !slices.Equal(ids, want) {
		t.Fatalf("dev on a home with no profile: %+v; want each of %v ACTIVE\n%s", st, want, output())
	}
	if serr != nil || werr != nil {
		t.Errorf("the socket of reload-socket: %v; the stop: %v\n%s", serr, werr, output())
	}

	h = home(map[string][]byte{"profiles/dev/profile.yaml": []byte("bundles: [aiops-core, unshipped]\n")})
	out, err := exec.Command(bin, "--profile", "dev", "--home", h).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != boot.ExitRefused || !strings.Contains(string(out), "unshipped") {
		t.Errorf("dev of the home that lists a bundle nothing ships: %v; want exit %d naming it\n%s", err, boot.ExitRefused, out)
	}
}
