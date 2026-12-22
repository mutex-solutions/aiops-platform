// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// roleRows are the rows of a stateful plugin on the roles of 03-c3-kernel.md section 9:
// sql-postgres in every role, sql-platform and durable on the worker role alone.
const roleRows = `- insert:
    - {id: tenants, plugin: aiops/tenant-handle, roles: [edge, api, worker]}
    - {id: postgres, plugin: aiops/sql-postgres, roles: [edge, api, worker], config: {rolePrefix: %[1]s, dsn: "${env:AIOPS_REF_RUNTIME}"}}
    - {id: platform, plugin: aiops/sql-platform, roles: [worker], config: {rolePrefix: %[1]s, platformDsn: "${env:AIOPS_REF_PLATFORM}", migrationDsn: "${env:AIOPS_REF_MIGRATION}", roleAdminDsn: "${env:AIOPS_REF_ADMIN}"}}
    - {id: durable, plugin: aiops/durable, roles: [worker], config: {rolePrefix: %[1]s}}
    - {id: ledger, plugin: aiops-test/durable-toy, roles: [api, worker]}
`

// A process of the role api has no leader of its own. On a database that has no schema yet
// its stateful row waits; once a worker has applied the schemas, sql-postgres and that row
// are ACTIVE there, and the dump of the process, which has its digest, lists no
// sql-platform and no durable row (ADR-064 decisions 8 and 43; 03-c3-kernel.md:547).
func TestRoleAPIOnAppliedDatabaseOnDSN(t *testing.T) {
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	db, env := durableSite(t)
	patch := filepath.Join(t.TempDir(), "roles.yml")
	if err := os.WriteFile(patch, fmt.Appendf(nil, roleRows, db.RolePrefix), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(role string, during func(p *proc)) {
		t.Helper()
		p := &proc{t: t, home: t.TempDir(), out: &buf{ready: make(chan struct{})}, errb: &buf{}, sig: make(chan os.Signal, 1), done: make(chan int, 1)}
		trusted.Write(t, p.home, d.Signed)
		e := serve.Env{Args: []string{"--profile", "smoke", "--home", p.home, "--role", role, "--patch", patch},
			Getenv: func(n string) string { return env[n] }, Stdout: p.out, Stderr: p.errb, Signals: p.sig}
		go func() { p.done <- serve.Run(context.Background(), "aiops-test", e, d) }()
		p.ready()
		during(p)
		if code := p.stop(); code != boot.ExitOK {
			t.Errorf("--role %s: exit %d; stderr:\n%s", role, code, p.errb.String())
		}
	}
	active := func(p *proc, ids ...string) {
		t.Helper()
		for _, id := range ids {
			poll(t, "an ACTIVE "+id, func() bool { return p.rowStatus(id).State == "ACTIVE" })
		}
	}
	run("api", func(p *proc) {
		active(p, "postgres")
		if got := p.rowStatus("ledger"); got.State != "PENDING" {
			t.Errorf("on a database with no schema the ledger of the role api is %s", got.State)
		}
	})
	run("all", func(p *proc) { active(p, "postgres", "platform", "durable", "ledger") })
	run("api", func(p *proc) {
		active(p, "postgres", "ledger")
		dump := func(role string) string {
			t.Helper()
			var out, errb buf
			if code := aiopsctl.Run(t.Context(), []string{"profile", "render", "--profile", "smoke", "--home", p.home, "--patch", patch, "--role", role, "--server", "--dump"},
				aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errb, Environ: []string{"AIOPS_HOME=" + p.home}, Dir: "/", Files: os.DirFS("/")},
				aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Limits: d.Limits, Shipped: d.Shipped}); code != 0 {
				t.Fatalf("profile render --role %s: exit %d\n%s", role, code, errb.String())
			}
			return out.String()
		}
		api, worker := dump("api"), dump("worker")
		if want := "digest sha256:" + p.readStatus().Digest + "\n"; !strings.Contains(api, want) {
			t.Errorf("the dump is not that of the process, whose %s", want)
		}
		for plugin, listed := range map[string]bool{"aiops/sql-postgres": true, "aiops-test/durable-toy": true, "aiops/sql-platform": false, "aiops/durable": false} {
			row := " plugin=" + plugin + " enabled=true "
			if got := strings.Contains(api, row); got != listed || !strings.Contains(worker, row) {
				t.Errorf("the dump of the role api lists a row of %s: %t, want %t; that of the worker lists each\n%s", plugin, got, listed, api)
			}
		}
		for _, r := range p.readStatus().Rows {
			if r.ID == "platform" || r.ID == "durable" {
				t.Errorf("the process of the role api has the row %+v", r)
			}
		}
	})
}
