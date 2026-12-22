// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"errors"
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
	if len(BootstrapPrincipals) != 6 {
		t.Fatalf("len(BootstrapPrincipals) = %d, want 6", len(BootstrapPrincipals))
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
	if logins != 4 {
		t.Errorf("bootstrap logins = %d, want 4", logins)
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
