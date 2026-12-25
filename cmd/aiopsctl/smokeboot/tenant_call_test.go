// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// TestACallOfATenantOnTheBinary: on the built binary the create saga makes acme in the
// directory, and example-dispatch then serves a call for acme. It refuses one for a tenant that
// the directory does not hold, and one of a row that is not enabled for the tenant, at the next
// call. A call with no tenant is served throughout.
func TestACallOfATenantOnTheBinary(t *testing.T) {
	s := newLifecycleSite(t)
	dirs, rows := map[string]string{}, []string{
		"    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api, worker]}\n",
		"    - {id: echoer, plugin: aiops/example-echoer, roles: [api, worker]}\n",
	}
	for id, tenant := range map[string]string{"acme": "acme", "nobody": "globex", "none": ""} {
		dirs[id] = t.TempDir()
		rows = append(rows, fmt.Sprintf("    - {id: caller-%s, plugin: aiops/example-caller, roles: [api, worker], config: {dir: %q, tenant: %q}}\n", id, dirs[id], tenant))
	}
	p := s.boot("[default, acme]", "{}", "{}", rows...)
	s.until("the sagas", time.Minute, s.saga, "acme"+made+"1 ", "default"+made+"1 ")
	s.is("the tenants of the directory", "SELECT id || ' ' || status FROM tenant_directory.tenant_index ORDER BY 1", "acme active", "default active")
	s.is("the records of the platform", "SELECT action || ' ' || object || ' ' || plugin || ' ' || row_id FROM audit_chain.audit_event WHERE tenant_id = 'platform' AND action LIKE 'tenant%' ORDER BY 1",
		"tenant.listed acme aiops/tenant-directory tenant-directory", "tenant.listed default aiops/tenant-directory tenant-directory")
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool { return got.RowState("caller-acme") == "ACTIVE" }); !ok {
		t.Fatalf("the callers are not ACTIVE: %+v", got.State.Rows)
	}
	call := func(id, msg string) caller.Reply {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dirs[id], caller.Control+".tmp"), []byte(msg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dirs[id], caller.Control+".tmp"), filepath.Join(dirs[id], caller.Control)); err != nil {
			t.Fatal(err)
		}
		return answer(t, dirs[id], msg)
	}
	served := func(id, msg string) {
		t.Helper()
		if got := call(id, msg); got.Reply != "example: "+msg {
			t.Errorf("the call of %s is answered %+v", id, got)
		}
	}
	refused := func(id, msg, why string) {
		t.Helper()
		if got := call(id, msg); got.Reply != "" || !strings.Contains(got.Error, why) {
			t.Errorf("the call of %s is answered %+v, want a refusal of %q", id, got, why)
		}
	}
	served("acme", "one")
	served("none", "one")
	refused("nobody", "one", "echoers:")
	conn, err := pgx.Connect(t.Context(), s.db.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	overlay := func(enabled bool) {
		t.Helper()
		if _, err := conn.Exec(t.Context(), `INSERT INTO tenant_directory.profile_overlay (tenant_id, row_id, enabled) VALUES ('acme', 'echoer', $1)
			ON CONFLICT (tenant_id, row_id) DO UPDATE SET enabled = excluded.enabled`, enabled); err != nil {
			t.Fatal(err)
		}
	}
	overlay(false)
	refused("acme", "two", "disabled for the tenant")
	served("none", "two")
	overlay(true)
	served("acme", "three")
	s.stop(p)
}

// answer waits for the outcome of the round of msg and returns that of example-echoer.
func answer(t *testing.T, dir, msg string) caller.Reply {
	t.Helper()
	return answerOf(t, dir, msg, "example")
}

func answerOf(t *testing.T, dir, msg, echoer string) caller.Reply {
	t.Helper()
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(dir, caller.Result))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var got caller.Outcome
		if err := errors.Join(err, json.Unmarshal(b, &got)); err != nil {
			t.Fatal(err)
		}
		if got.Request == want {
			return got.Echoers[echoer]
		}
	}
	t.Fatalf("no answer to %q in 30 s", msg)
	return caller.Reply{}
}
