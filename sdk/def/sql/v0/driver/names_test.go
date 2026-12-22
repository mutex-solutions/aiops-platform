// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// ADR-064 decision 26: the derivation of a schema name and of the name part of a role.
func TestDerivedName(t *testing.T) {
	for id, want := range map[string]string{
		"aiops/kv-postgres":                "kv_postgres",
		"aiops/durable":                    "durable",
		"acme/events-poll":                 "acme__events_poll",
		"aiops-test/events-poll":           "aiops_test__events_poll",
		"aiops/" + strings.Repeat("a", 44): strings.Repeat("a", 44),
	} {
		if got, err := driver.DerivedName(id); err != nil || got != want {
			t.Errorf("DerivedName(%q) = %q, %v; want %q", id, got, err, want)
		}
	}
	long := "acme/" + strings.Repeat("a", 60)
	got, err := driver.DerivedName(long)
	if err != nil || len(got) != 44 || !strings.HasPrefix(got, "acme__"+strings.Repeat("a", 27)+"_") {
		t.Errorf("DerivedName of a long id = %q, %v; want 33 bytes, _ and ten digits", got, err)
	}
	if other, _ := driver.DerivedName(long + "a"); other == got {
		t.Errorf("two long ids derive one name %q", got)
	}
	for _, bad := range []string{"", "aiops", "aiops/", "/x", "aiops/Bad", "aiops/a--b", "aiops/a/b", "aiops/a_b", "aiops/" + strings.Repeat("a", 129)} {
		if _, err := driver.DerivedName(bad); !errors.Is(err, driver.ErrPluginID) {
			t.Errorf("DerivedName(%q) = %v, want ErrPluginID", bad, err)
		}
	}
}

// A participant aiops-test/ev beside a plugin aiops-test/ev-m: no role of one is named as
// a role of the other (ADR-064 decisions 23 and 26).
func TestDerivedRolesDoNotCollide(t *testing.T) {
	seen := map[string]bool{}
	for _, id := range []string{"aiops-test/ev", "aiops-test/ev-m"} {
		for _, role := range []func(string, string) (string, error){driver.PluginRole, driver.MaintenanceRole} {
			got, err := role("site_", id)
			if err != nil || seen[got] {
				t.Errorf("role %q of %s repeats or fails: %v", got, id, err)
			}
			seen[got] = true
		}
	}
	if !seen["site_p_aiops_test__ev_m"] || !seen["site_m_aiops_test__ev"] {
		t.Errorf("roles = %v", seen)
	}
	if _, err := driver.PluginRole("BadPrefix", "aiops/x"); !errors.Is(err, driver.ErrRolePrefix) {
		t.Errorf("bad prefix = %v", err)
	}
	if _, err := driver.MaintenanceRole("site_", "x"); !errors.Is(err, driver.ErrPluginID) {
		t.Errorf("bad id = %v", err)
	}
}
