// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestRolePrefixAndKindValidation(t *testing.T) {
	for _, good := range []string{"a_", "sitea_", "abc123_", "abcdefghijklmn_"} {
		if err := ValidateRolePrefix(good); err != nil {
			t.Errorf("ValidateRolePrefix(%q) = %v", good, err)
		}
	}
	for _, bad := range []string{"", "_", "a", "A_", "1a_", "site_a_", "site-a_", "a_b_", "abcdefghijklmnop_", "a__"} {
		if err := ValidateRolePrefix(bad); !errors.Is(err, ErrRolePrefix) {
			t.Errorf("ValidateRolePrefix(%q) = %v, want ErrRolePrefix", bad, err)
		}
	}
	for _, k := range []RoleKind{RoleKindPlugin, RoleKindMaintenance, RoleKindWriter, RoleKindSystem} {
		if err := ValidateRoleKind(k); err != nil {
			t.Errorf("ValidateRoleKind(%q) = %v", k, err)
		}
	}
	for _, k := range []RoleKind{"", "P", "x", "sp", "a"} {
		if err := ValidateRoleKind(k); !errors.Is(err, ErrRoleName) {
			t.Errorf("ValidateRoleKind(%q) = %v, want ErrRoleName", k, err)
		}
	}
}

func TestRoleNameBoundsAndKinds(t *testing.T) {
	maxPrefix := strings.Repeat("a", 14) + "_"
	cases := []struct {
		prefix string
		kind   RoleKind
		name   string
		want   string
	}{
		{"sitea_", RoleKindPlugin, "kv_postgres", "sitea_p_kv_postgres"},
		{"sitea_", RoleKindMaintenance, "kv_postgres", "sitea_m_kv_postgres"},
		{"sitea_", RoleKindWriter, "events_outbox", "sitea_w_events_outbox"},
		{"sitea_", RoleKindSystem, PrincipalMigrationOwner, "sitea_s_migration_owner"},
		{maxPrefix, RoleKindPlugin, strings.Repeat("x", 44), maxPrefix + "p_" + strings.Repeat("x", 44)},
	}
	for _, tc := range cases {
		got, err := RoleName(tc.prefix, tc.kind, tc.name)
		if err != nil || got != tc.want {
			t.Errorf("RoleName(%q, %q, %q) = %q, %v; want %q", tc.prefix, tc.kind, tc.name, got, err, tc.want)
		}
		if len(got) > MaxRoleNameBytes {
			t.Errorf("RoleName(%q, %q, %q) length %d > %d", tc.prefix, tc.kind, tc.name, len(got), MaxRoleNameBytes)
		}
	}
	// The whole role name is capped at 61 bytes: a 15-byte prefix and a 45-byte
	// name are two bytes over 61 and are refused.
	if _, err := RoleName(maxPrefix, RoleKindPlugin, strings.Repeat("x", 45)); !errors.Is(err, ErrRoleName) {
		t.Errorf("RoleName over 61 bytes = %v, want ErrRoleName", err)
	}
	if _, err := RoleName("sitea_", "x", "name"); !errors.Is(err, ErrRoleName) {
		t.Errorf("RoleName unknown kind = %v, want ErrRoleName", err)
	}
	for _, bad := range []string{"", "Bad", "a-b", "a b", "1abc", "_abc"} {
		if _, err := RoleName("sitea_", RoleKindPlugin, bad); !errors.Is(err, ErrRoleName) {
			t.Errorf("RoleName name %q = %v, want ErrRoleName", bad, err)
		}
	}
	if _, err := RoleName("bad", RoleKindPlugin, "x"); !errors.Is(err, ErrRolePrefix) {
		t.Errorf("RoleName bad prefix = %v, want ErrRolePrefix", err)
	}
}

func TestBootstrapPrincipalsAndNames(t *testing.T) {
	if len(BootstrapPrincipals) != 7 {
		t.Fatalf("len(BootstrapPrincipals) = %d, want 7", len(BootstrapPrincipals))
	}
	logins := 0
	seen := map[string]bool{}
	for _, p := range BootstrapPrincipals {
		if seen[p.Name] {
			t.Errorf("principal %q repeated", p.Name)
		}
		seen[p.Name] = true
		if p.Login {
			logins++
		}
		role, err := BootstrapRole("sitea_", p.Name)
		if err != nil {
			t.Fatalf("BootstrapRole(%q) = %v", p.Name, err)
		}
		want := "sitea_s_" + p.Name
		if role != want {
			t.Errorf("BootstrapRole(%q) = %q, want %q", p.Name, role, want)
		}
		if len(role) > MaxRoleNameBytes {
			t.Errorf("role %q exceeds %d bytes", role, MaxRoleNameBytes)
		}
	}
	if logins != 5 {
		t.Errorf("bootstrap logins = %d, want 5", logins)
	}
	if _, err := BootstrapRole("sitea_", "unknown"); !errors.Is(err, ErrRoleName) {
		t.Errorf("BootstrapRole(unknown) = %v, want ErrRoleName", err)
	}
	// Two site prefixes never share a role name.
	for _, p := range BootstrapPrincipals {
		a, _ := BootstrapRole("sitea_", p.Name)
		b, _ := BootstrapRole("siteb_", p.Name)
		if a == b {
			t.Errorf("sites share role %q", a)
		}
	}
}

// The release ships one bootstrap file (ADR-064 decision 23), and every suite, smoke boot
// and exit runs that same text. So it holds SQL alone, and no command or variable of psql,
// which another client would not read. The counts are those of the decision and of the reader login: seven
// principals, five of them logins, one with CREATEROLE, none a superuser or past row-level
// security; two memberships, SET-only; CREATE, CONNECT and TEMPORARY on the database; and the functions that take
// an advisory lock or write a large object.
func TestBootstrapFile(t *testing.T) {
	code := regexp.MustCompile(`--[^\n]*`).ReplaceAllString(BootstrapSQL, "")
	if m := regexp.MustCompile(`(?m)^\s*\\.*|[^:]:'\w+'`).FindString(code); m != "" {
		t.Errorf("bootstrap.sql holds %q, which psql alone reads", m)
	}
	norm := strings.Join(strings.Fields(code), " ")
	for clause, want := range map[string]int{
		`current_setting('aiops.bootstrap_role_prefix', true)`: 1,
		`octet_length(p) > 15`:                                 1,
		`'^[a-z][a-z0-9]*_$'`:                                  1,

		`CREATE ROLE %I NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS'`: 2,
		`CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS'`:   4,
		`CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB CREATEROLE NOREPLICATION NOBYPASSRLS'`:     1,
		`ALTER ROLE %I SET createrole_self_grant = '`:                                           1,

		`GRANT %I TO %I WITH INHERIT FALSE, SET TRUE, ADMIN FALSE'`:                                                                            2,
		`GRANT CREATE ON DATABASE %I TO %I', db, migration_owner)`:                                                                             1,
		`REVOKE CONNECT, TEMPORARY ON DATABASE %I FROM PUBLIC', db)`:                                                                           1,
		`GRANT CONNECT ON DATABASE %I TO %I, %I, %I, %I, %I', db, migration_login, role_admin, platform_login, runtime_login, reader_login)`:   1,
		`ALTER ROLE %I SET aiops.tenant = ''default''', reader_login)`:                                                                         1,
		`ALTER ROLE %I SET default_transaction_read_only = on', reader_login)`:                                                                 1,
		`ALTER ROLE %I SET statement_timeout = ''30s''', reader_login)`:                                                                        1,
		`GRANT EXECUTE ON FUNCTION %s TO %I, %I, %I, %I, %I', f, migration_owner, migration_login, role_admin, platform_login, runtime_login)`: 1,
		`REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', f)`:                                                                                       2,

		// Nothing else is made, changed, granted or revoked.
		`EXECUTE `: 22, `CREATE `: 8, `ALTER `: 4, `GRANT `: 5, `REVOKE `: 3, `DROP `: 0,
	} {
		if got := strings.Count(norm, clause); got != want {
			t.Errorf("bootstrap.sql holds %q %d times, want %d", clause, got, want)
		}
	}
	for _, p := range BootstrapPrincipals {
		if got := strings.Count(norm, p.Name+" := p || 's_"+p.Name+"';"); got != 1 {
			t.Errorf("bootstrap.sql names %s %d times as the prefix, the kind s and its fixed name", p.Name, got)
		}
	}
}
