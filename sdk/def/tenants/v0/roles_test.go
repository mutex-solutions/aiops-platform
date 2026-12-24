// SPDX-License-Identifier: Apache-2.0

package tenants_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// The fixed table of ADR-065 decision 13, ADR-012 decision 14, ADR-068 decision 35, ADR-066 (P09) and ADR-067 decision 9, every role by every permission.
func TestRoleTable(t *testing.T) {
	table := map[tenants.Role][]tenants.Permission{
		"viewer":         {"incidents.view", "report.view", "fleet.view"},
		"operator":       {"incidents.view", "report.view", "fleet.view", "chat.ask", "incidents.act", "remediation.apply"},
		"approver":       {"incidents.view", "report.view", "fleet.view", "approvals.decide", "approvals.read"},
		"tenant-admin":   {"bindings.write", "secrets.write", "approvals.read", "audit.read", "fleet.view", "fleet.write"},
		"harness":        {"models.use"},
		"platform-admin": {"platform.users", "platform.plugins", "platform.audit"},
		"owner":          nil, // unknown
		"":               nil,
	}
	all := []tenants.Permission{tenants.IncidentsView, tenants.ReportView, tenants.ChatAsk, tenants.IncidentsAct, tenants.RemediationApply,
		tenants.ApprovalsDecide, tenants.ApprovalsRead, tenants.AuditRead, tenants.BindingsWrite, tenants.SecretsWrite, tenants.ModelsUse, tenants.FleetView, tenants.FleetWrite, tenants.AgentConnect, tenants.ManagePlatform, tenants.ManagePlugins, tenants.ReadPlatformAudit, "incidents.delete", ""}
	for role, holds := range table {
		for _, p := range all {
			if got := role.Allows(p); got != slices.Contains(holds, p) {
				t.Errorf("%q allows %q: %v", role, p, got)
			}
		}
		binding := tenants.Binding{Subject: "ann", Role: role}.Validate()
		if ofTenant := holds != nil && role != "platform-admin"; (binding == nil) != ofTenant || !ofTenant && !errors.Is(binding, tenants.ErrBinding) {
			t.Errorf("a binding to %q: %v", role, binding)
		}
		user := tenants.PlatformUser{Subject: "ann", Role: role}.Validate()
		if platform := role == "platform-admin"; (user == nil) != platform || !platform && !errors.Is(user, tenants.ErrBinding) {
			t.Errorf("a platform user of %q: %v", role, user)
		}
	}
	for _, p := range all {
		if p.Platform() != strings.HasPrefix(string(p), "platform.") {
			t.Errorf("%q is of the platform: %v", p, p.Platform())
		}
		if p.ByCredential() != (p == "agent.connect") {
			t.Errorf("%q comes with a credential: %v", p, p.ByCredential())
		}
	}
}

func TestRowID(t *testing.T) {
	for entry, want := range map[string]string{"row": "row", "pack:row": "pack:row", "@acme/pack:row": "pack:row", "": "", "@acme": ""} {
		if got := tenants.RowID(entry); got != want {
			t.Errorf("RowID(%q) = %q, want %q", entry, got, want)
		}
	}
}
