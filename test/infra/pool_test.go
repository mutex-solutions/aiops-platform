// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// Synthetic logins with distinct ports and an existing pool override on the platform login.
const (
	runtimeDSN   = "postgres://runtime@db.test:5432/ops?sslmode=disable"
	platformDSN  = "postgres://platform@db.test:5433/ops?pool_max_conns=3&sslmode=disable"
	migrationDSN = "postgres://migration@db.test:5434/ops?sslmode=disable"
	adminDSN     = "postgres://admin@db.test:5435/ops?sslmode=disable"
)

var wantDSNs = map[string]string{
	"sql-runtime-dsn":    "postgres://runtime@db.test:5432/ops?pool_health_check_period=1s&pool_max_conns=8&pool_min_conns=8&sslmode=disable",
	"sql-platform-dsn":   "postgres://platform@db.test:5433/ops?pool_health_check_period=1s&pool_max_conns=8&pool_min_conns=8&sslmode=disable",
	"sql-migration-dsn":  migrationDSN,
	"sql-role-admin-dsn": adminDSN,
}

// Check the map used by the host and binary and the files used by the X5 container.
func TestRestartPoolRefs(t *testing.T) {
	refs := map[string][]byte{
		"sql-runtime-dsn":    []byte(runtimeDSN),
		"sql-platform-dsn":   []byte(platformDSN),
		"sql-migration-dsn":  []byte(migrationDSN),
		"sql-role-admin-dsn": []byte(adminDSN),
	}
	dir := t.TempDir()
	for name, data := range refs {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	poolRefs(t, refs)
	poolFiles(t, dir)
	for name, want := range wantDSNs {
		pinned(t, name+" in the map", want, refs[name])
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("%s is gone from the refs directory", name)
			continue
		}
		pinned(t, name+" in the file", want, data)
	}
}

// Compare canonical queries to catch duplicate settings without printing either DSN.
func pinned(t *testing.T, name, want string, got []byte) {
	t.Helper()
	w, err := url.Parse(want)
	if err != nil {
		t.Fatalf("%s: the DSN expected is no URL", name)
	}
	g, err := url.Parse(string(got))
	if err != nil {
		t.Errorf("%s: the DSN after the wiring is no URL", name)
		return
	}
	if g.User.Username() != w.User.Username() || g.Host != w.Host || g.Path != w.Path {
		t.Errorf("%s: the login, the host or the path moved", name)
	}
	if g.Query().Encode() != w.Query().Encode() {
		t.Errorf("%s: the query is not the one expected", name)
	}
}
