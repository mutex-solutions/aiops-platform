// SPDX-License-Identifier: Apache-2.0

package sqlplatform_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

func readBootstrapSQL(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("bootstrap.sql")
	if err != nil {
		t.Fatalf("read bootstrap.sql: %v", err)
	}
	return string(b)
}

// codeOnly strips SQL line comments and quotes, leaving the executable clauses
// for the structural assertions below.
func codeOnly(src string) string {
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestBootstrapSQLAssetClauses(t *testing.T) {
	src := readBootstrapSQL(t)
	norm := strings.Join(strings.Fields(codeOnly(src)), " ")
	// The deployment's database init sets the site database's role prefix as a
	// psql variable; the file validates its grammar and 15-byte bound.
	for _, want := range []string{
		`:'role_prefix'`,
		`octet_length(p) > 15`,
		`^[a-z][a-z0-9]*_$`,
		`octet_length(migration_owner) > 61`,
		`octet_length(migration_login) > 61`,
		`octet_length(role_admin) > 61`,
		`octet_length(platform_role) > 61`,
		`octet_length(platform_login) > 61`,
		`octet_length(runtime_login) > 61`,
	} {
		if !strings.Contains(norm, want) {
			t.Errorf("bootstrap.sql lacks %q", want)
		}
	}

	// Six principals are created with the s kind after the prefix: two NOLOGIN
	// (migration owner, platform role) and four LOGIN.
	if got := strings.Count(norm, "CREATE ROLE %I"); got != 6 {
		t.Errorf("CREATE ROLE count = %d, want 6", got)
	}
	if !strings.Contains(norm, "p || 's_migration_owner'") {
		t.Error("bootstrap.sql does not build the migration owner as prefix + s_migration_owner")
	}
	for _, s := range []string{
		"s_migration_login", "s_role_admin", "s_platform_role",
		"s_platform_login", "s_runtime_login",
	} {
		if !strings.Contains(norm, s) {
			t.Errorf("bootstrap.sql lacks principal suffix %q", s)
		}
	}
	if got := strings.Count(norm, "NOLOGIN"); got != 2 {
		t.Errorf("NOLOGIN count = %d, want 2 (migration owner and platform role)", got)
	}
	if got := strings.Count(norm, " LOGIN "); got != 4 {
		t.Errorf("LOGIN count = %d, want 4", got)
	}

	// Role attributes: only the role-admin login holds CREATEROLE; every role
	// refuses superuser and BYPASSRLS.
	if got := len(regexp.MustCompile(`\bCREATEROLE\b`).FindAllStringIndex(norm, -1)); got != 1 {
		t.Errorf("CREATEROLE occurrences = %d, want exactly 1 (role-admin login)", got)
	}
	if !strings.Contains(norm, "s_role_admin") || !strings.Contains(norm, "CREATEROLE NOREPLICATION NOBYPASSRLS") {
		t.Error("role-admin login does not hold CREATEROLE with no BYPASSRLS")
	}
	if got := strings.Count(norm, "NOSUPERUSER"); got != 6 {
		t.Errorf("NOSUPERUSER count = %d, want 6", got)
	}
	if got := strings.Count(norm, "NOBYPASSRLS"); got != 6 {
		t.Errorf("NOBYPASSRLS count = %d, want 6", got)
	}
	if regexp.MustCompile(`\bBYPASSRLS\b`).MatchString(strings.ReplaceAll(norm, "NOBYPASSRLS", "")) {
		t.Error("bootstrap.sql grants BYPASSRLS")
	}

	// The role-admin login sets createrole_self_grant empty so PostgreSQL 16
	// grants it no INHERIT or SET membership in roles it creates.
	if !strings.Contains(norm, `ALTER ROLE %I SET createrole_self_grant = ''`) {
		t.Error("bootstrap.sql does not set createrole_self_grant empty on the role-admin login")
	}

	// Memberships are SET-only and NOINHERIT: exactly the migration login in the
	// migration owner and the platform login in the platform role.  No other
	// bootstrap membership exists (the leader grants consumer, runtime and
	// outbox memberships later).
	if got := strings.Count(norm, "WITH INHERIT FALSE, SET TRUE, ADMIN FALSE"); got != 2 {
		t.Errorf("SET-only NOINHERIT GRANT count = %d, want 2", got)
	}
	if !strings.Contains(norm, "GRANT %I TO %I WITH INHERIT FALSE, SET TRUE, ADMIN FALSE") {
		t.Error("bootstrap.sql lacks SET-only NOINHERIT GRANT role form")
	}
	if strings.Contains(norm, "WITH ADMIN OPTION") || strings.Contains(norm, "INHERIT TRUE") || strings.Contains(norm, "SET FALSE") {
		t.Error("bootstrap.sql grants a membership with unwanted options")
	}

	// Database grants: CREATE to the migration owner; PUBLIC loses CONNECT and
	// TEMPORARY; CONNECT goes to the four logins alone.
	if !strings.Contains(norm, "GRANT CREATE ON DATABASE %I TO %I") {
		t.Error("bootstrap.sql does not grant CREATE on the database to the migration owner")
	}
	if !strings.Contains(norm, "REVOKE CONNECT, TEMPORARY ON DATABASE %I FROM PUBLIC") {
		t.Error("bootstrap.sql does not revoke CONNECT and TEMPORARY on the database from PUBLIC")
	}
	if !strings.Contains(norm, "GRANT CONNECT ON DATABASE %I TO %I, %I, %I, %I") {
		t.Error("bootstrap.sql does not grant CONNECT to the four logins")
	}
	// CONNECT arguments are migration_login, role_admin, platform_login, runtime_login.
	if !regexp.MustCompile(`GRANT CONNECT ON DATABASE %I TO %I, %I, %I, %I', db, migration_login, role_admin, platform_login, runtime_login\)`).MatchString(norm) {
		t.Error("CONNECT grant does not name the four logins alone")
	}

	// No S4a platform grants or policies, no schema/table/function grants, and no
	// extra database grants beyond CREATE and CONNECT.
	for _, forbidden := range []string{
		"GRANT SELECT", "GRANT INSERT", "GRANT UPDATE", "GRANT DELETE",
		"GRANT USAGE", "GRANT EXECUTE", "GRANT ALL", "GRANT TEMPORARY",
		"CREATE POLICY", "ALTER POLICY", "ENABLE ROW LEVEL SECURITY",
		"CREATE SCHEMA", "CREATE TABLE", "CREATE FUNCTION",
	} {
		if strings.Contains(strings.ToUpper(norm), forbidden) {
			t.Errorf("bootstrap.sql contains forbidden clause %q", forbidden)
		}
	}
	if got := strings.Count(norm, "ON DATABASE"); got != 3 {
		t.Errorf("ON DATABASE clauses = %d, want 3 (CREATE grant, PUBLIC revoke, CONNECT grant)", got)
	}
}

func TestBootstrapPrincipalsMatchDriver(t *testing.T) {
	src := codeOnly(readBootstrapSQL(t))
	for _, p := range driver.BootstrapPrincipals {
		role, err := driver.RoleNameOfBootstrap("sitea_", p)
		if err != nil {
			t.Fatalf("RoleNameOfBootstrap(%q) = %v", p.Name, err)
		}
		if !strings.HasPrefix(role, "sitea_s_") || !strings.HasSuffix(role, p.Name) {
			t.Errorf("role %q does not carry the s kind and principal suffix %q", role, p.Name)
		}
		if !strings.Contains(src, "'"+p.Name+"'") && !strings.Contains(src, p.Name) {
			t.Errorf("bootstrap.sql does not create principal %q", p.Name)
		}
	}
}
