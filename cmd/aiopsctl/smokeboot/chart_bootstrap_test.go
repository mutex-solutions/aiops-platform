// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestTwoSitesShareOneServerOnDSN(t *testing.T) {
	needDSN(t)
	ctx := t.Context()
	a, b := sqlfake.New(t), sqlfake.New(t)
	admin, err := pgx.Connect(ctx, a.ServerDSN)
	if err != nil {
		t.Fatal("connect to the PostgreSQL server as administrator")
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	quote := func(name string) string { return pgx.Identifier{name}.Sanitize() }
	dashboardsDB := func(db *sqlfake.Bundle) string { return db.Database + "_dashboards" }
	create := func(statement, drop string) {
		t.Helper()
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
		if drop != "" {
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if _, err := admin.Exec(ctx, drop); err != nil {
					t.Errorf("%s: %v", drop, err)
				}
			})
		}
	}
	var firstSiteLogins []*pgx.ConnConfig
	for _, db := range []*sqlfake.Bundle{a, b} {
		dashboards := dashboardsDB(db)
		dashboardsLogin := dashboards + "_login"
		create("CREATE ROLE "+quote(dashboardsLogin)+" LOGIN", "DROP ROLE "+quote(dashboardsLogin))
		create("CREATE DATABASE "+quote(dashboards)+" OWNER "+quote(dashboardsLogin), "DROP DATABASE "+quote(dashboards)+" WITH (FORCE)")
		create("REVOKE CONNECT ON DATABASE "+quote(dashboards)+" FROM PUBLIC", "")

		passwordsFile := filepath.Join(t.TempDir(), "passwords.sql")
		// The manifest names the site's address; the connections below use the test server's transport.
		out, err := exec.CommandContext(ctx, "sh", "../../../deploy/helm/aiops/secrets.sh", "--database", "db.example.com:5432",
			"--database-name", db.Database, "--role-prefix", db.RolePrefix, "--dashboards-database", dashboards,
			"--dashboards-login", dashboardsLogin, "--namespace", strings.ReplaceAll(db.Database, "_", "-"),
			"--passwords", passwordsFile).Output()
		if err != nil {
			t.Fatalf("secrets.sh for %s: %v", db.Database, err)
		}
		passwords, err := os.ReadFile(passwordsFile)
		if err != nil {
			t.Fatal(err)
		}
		cfg := admin.Config()
		cfg.Database = db.Database
		cfg.RuntimeParams["options"] = "-c aiops.bootstrap_role_prefix=" + db.RolePrefix
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("connect to %s as administrator", db.Database)
		}
		if _, err := conn.Exec(ctx, driver.BootstrapSQL); err != nil {
			_ = conn.Close(ctx)
			t.Fatalf("bootstrap %s: %v", db.Database, err)
		}
		_, err = conn.Exec(ctx, string(passwords))
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatalf("apply passwords to %s (SQLSTATE %s)", db.Database, pgErrorCode(err))
		}

		secrets := map[string]map[string]string{}
		dec := yaml.NewDecoder(bytes.NewReader(out))
		for {
			var doc struct {
				Kind     string
				Metadata struct{ Name string }
				Data     map[string]string
			}
			if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatalf("read manifests of %s", db.Database)
			}
			if doc.Kind == "Secret" {
				secrets[doc.Metadata.Name] = doc.Data
			}
		}
		for _, login := range []struct{ secret, key, user, database string }{
			{"aiops-kernel", "sql-runtime-dsn", db.RolePrefix + "s_runtime_login", db.Database},
			{"aiops-kernel", "sql-platform-dsn", db.RolePrefix + "s_platform_login", db.Database},
			{"aiops-kernel", "sql-migration-dsn", db.RolePrefix + "s_migration_login", db.Database},
			{"aiops-kernel", "sql-role-admin-dsn", db.RolePrefix + "s_role_admin", db.Database},
			{"aiops-dashboard-ui", "kernel-db-password", db.RolePrefix + "s_reader_login", db.Database},
			{"aiops-dashboard-ui", "GF_DATABASE_URL", dashboardsLogin, dashboards},
		} {
			value, err := base64.StdEncoding.DecodeString(secrets[login.secret][login.key])
			if err != nil || len(value) == 0 {
				t.Fatalf("%s has no %s", login.secret, login.key)
			}
			password := string(value)
			if login.key != "kernel-db-password" {
				u, err := url.Parse(password)
				if err != nil || u.User == nil || u.User.Username() != login.user || u.Path != "/"+login.database {
					t.Fatalf("%s does not name %s on %s", login.key, login.user, login.database)
				}
				password, _ = u.User.Password()
				if password == "" {
					t.Fatalf("%s has no password for %s", login.key, login.user)
				}
			}
			cfg := admin.Config()
			cfg.User, cfg.Password, cfg.Database = login.user, password, login.database
			conn, err := pgx.ConnectConfig(ctx, cfg)
			if err != nil {
				t.Fatalf("%s cannot connect to %s (SQLSTATE %s)", login.user, login.database, pgErrorCode(err))
			}
			if login.user == dashboardsLogin {
				var owner string
				if err := conn.QueryRow(ctx, "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()").Scan(&owner); err != nil || owner != login.user {
					t.Errorf("owner of %s = %q (%v), want %s", login.database, owner, err, login.user)
				}
			}
			_ = conn.Close(ctx)
			if db == a {
				firstSiteLogins = append(firstSiteLogins, cfg)
			}
		}
	}
	for _, cfg := range firstSiteLogins {
		for _, target := range []string{b.Database, dashboardsDB(b)} {
			cfg := cfg.Copy()
			cfg.Database = target
			if conn, err := pgx.ConnectConfig(ctx, cfg); err == nil {
				_ = conn.Close(ctx)
				t.Errorf("%s can connect to %s", cfg.User, target)
			} else if code := pgErrorCode(err); code != "42501" {
				t.Errorf("%s connecting to %s got SQLSTATE %s, want insufficient privilege", cfg.User, target, code)
			}
		}
	}
}

func pgErrorCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return "none"
}
