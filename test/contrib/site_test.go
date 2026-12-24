// SPDX-License-Identifier: Apache-2.0

// Package contrib is the S6a exit: aiops-contrib beside aiops, from the repository and as the
// release pipeline builds the two, on the profile self-host-full, with the first module under
// contrib/, the plugin operations of aiopsctl on a site with no identity issuer, and an index
// (08-profiles-roadmap-adrs.md section 2.2; ADR-067). The servers run as processes of this host, and
// in containers where the test has a runtime.
package contrib

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// profile is the profile of the exit.
const profile = "self-host-full"

// site is a home with stores of its own, for a server that runs as a process of this host, or in a
// container of on.
type site struct {
	home, refs string
	work       string // where the operator works
	blobs      string // the directory that contrib/blob-dir is given
	db         *sqlfake.Bundle
	bucket     *residue.Bucket
	kernel     *proc.Child
	log        string // the file of what the server prints
	on         *engine
	box        box
}

// newSite makes a site with an empty database, an empty bucket and no more than the patch that
// names them. Each server that starts on it runs every role.
func newSite(t *testing.T) *site { return newSiteOn(t, nil) }

func newSiteOn(t *testing.T, on *engine) *site {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" || os.Getenv("AIOPS_TEST_S3") == "" {
		t.Skip("requires the PostgreSQL and the object test store")
	}
	db := sqlfake.New(t)
	store, err := residue.OpenBucket(os.Getenv("AIOPS_TEST_S3"))
	if err != nil {
		t.Fatal(err)
	}
	s := &site{home: filepath.Join(t.TempDir(), "home"), refs: t.TempDir(), work: t.TempDir(), blobs: t.TempDir(), db: db, on: on}
	if s.bucket, err = store.Make(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := s.bucket.Remove(ctx); err != nil {
			t.Errorf("remove the bucket of the case: %v", err)
		}
	})
	dsn, bucket, listen := db.DSN, s.bucket.URL(), smokeboot.AnyPorts
	if on != nil {
		dsn, bucket, listen = on.inside.Replace(dsn), on.inside.Replace(bucket), s.boxed(t)
	}
	files, err := smokeboot.Refs(dsn, db.RolePrefix, bucket)
	if err := errors.Join(err, smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix)); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		write(t, filepath.Join(s.refs, name), data)
	}
	write(t, s.layer(), fmt.Appendf(nil, `- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]q}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]q}}
- {id: durable, config: {rolePrefix: %[1]q}}
%[2]s`, db.RolePrefix, listen))
	return s
}

// layer is the profile layer of the site, which the operator edits.
func (s *site) layer() string {
	return filepath.Join(s.home, "profiles", profile, "aiops.patch.yml")
}

// append puts rows at the end of the profile layer.
func (s *site) append(t *testing.T, rows string) {
	t.Helper()
	b, err := os.ReadFile(s.layer())
	if err != nil {
		t.Fatal(err)
	}
	write(t, s.layer(), append(b, rows...))
}

func write(t *testing.T, file string, data []byte) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, data, 0o600)); err != nil {
		t.Fatal(err)
	}
}

// start runs the server aiops, a program or on a runtime the reference of an image, on the site
// until the test ends, and returns its rows once each of them is ACTIVE and the required set has let
// the process be ready.
func (s *site) start(t *testing.T, aiops string) []string {
	t.Helper()
	log, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--home", s.home, "--profile", profile, "--role", "all", "--refs-dir", s.refs}
	cmd := proc.Command(context.Background(), aiops, args...)
	cmd.Env = []string{"HOME=" + s.home, asServer + "=" + os.Getenv(asServer)}
	if s.on != nil {
		_, _ = s.on.try("rm", "-f", s.box.name) // the container of the server before, where it is not yet gone
		cmd = proc.Command(context.Background(), s.on.prog, append(append(s.runs(), aiops), args...)...)
	}
	cmd.Stdout, cmd.Stderr, s.log = log, log, log.Name()
	if s.kernel, err = proc.Start(cmd); err != nil {
		t.Fatal(err)
	}
	child := s.kernel
	t.Cleanup(func() {
		s.kernel = child
		s.stop(t)
		if s.on != nil {
			_, _ = s.on.try("rm", "-f", s.box.name)
		}
		_ = log.Close()
		if out, _ := os.ReadFile(log.Name()); t.Failed() {
			t.Logf("the output of the server:\n%s", out)
		}
	})
	return s.rows(t)
}

// stop ends the server as an operator does, and waits for it.
func (s *site) stop(t *testing.T) {
	t.Helper()
	_ = s.kernel.Cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.kernel.Done():
	case <-time.After(time.Minute):
		t.Errorf("the server did not end within a minute")
	}
	s.kernel.Kill()
	if err := s.kernel.Err(); err != nil {
		t.Errorf("the server ended with %v", err)
	}
	// The status of this server says nothing of the next one.
	if err := os.Remove(filepath.Join(runfile.Dir(s.home), serve.StatusFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
}

// rows waits until the server is ready with every row that it mounts ACTIVE, and returns them.
func (s *site) rows(t *testing.T) []string {
	t.Helper()
	return s.until(t, func([]string) bool { return true })
}

// until is rows once ok holds for them.
func (s *site) until(t *testing.T, ok func(rows []string) bool) []string {
	t.Helper()
	var st serve.Status
	ids := func() (ids []string) {
		for _, r := range st.Rows {
			ids = append(ids, r.ID)
		}
		slices.Sort(ids)
		return ids
	}
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(runfile.Dir(s.home), serve.StatusFile))
		if err == nil && json.Unmarshal(b, &st) == nil && st.Phase == "running" && st.Ready &&
			!slices.ContainsFunc(st.Rows, func(r serve.StatusRow) bool { return r.State != "ACTIVE" }) && ok(ids()) {
			return ids()
		}
		select {
		case <-s.kernel.Done():
			t.Fatalf("the server ended: %v", s.kernel.Err())
		default:
		}
		if time.Now().After(end) {
			t.Fatalf("%s did not settle: %+v", profile, st)
		}
	}
}

// built is the program of the repository at pkg.
func built(t *testing.T, pkg string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg))
	cmd := exec.Command("go", "build", "-o", bin, "./"+pkg)
	cmd.Dir = filepath.Join("..", "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./%s: %v\n%s", pkg, err, out)
	}
	return bin
}
