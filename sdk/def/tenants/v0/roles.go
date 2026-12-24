// SPDX-License-Identifier: Apache-2.0

package tenants

import "slices"

// Permission is what Authz.Check answers for.
type Permission string

// The permissions (ADR-065 decision 13; those of the fleet, ADR-068 decision 35;
// audit.read, ADR-066, the addition on P09; that of the plugin operations, ADR-067 decision 9;
// platform.audit, ADR-066, the addition on P19).
const (
	IncidentsView     Permission = "incidents.view"
	ReportView        Permission = "report.view"
	ChatAsk           Permission = "chat.ask"
	IncidentsAct      Permission = "incidents.act"
	RemediationApply  Permission = "remediation.apply"
	ApprovalsDecide   Permission = "approvals.decide"
	ApprovalsRead     Permission = "approvals.read"
	AuditRead         Permission = "audit.read"
	BindingsWrite     Permission = "bindings.write"
	SecretsWrite      Permission = "secrets.write"
	ModelsUse         Permission = "models.use"
	FleetView         Permission = "fleet.view"
	FleetWrite        Permission = "fleet.write"
	AgentConnect      Permission = "agent.connect"
	ManagePlatform    Permission = "platform.users"
	ManagePlugins     Permission = "platform.plugins"
	ReadPlatformAudit Permission = "platform.audit"
)

// Platform reports whether p is held over the platform, by a platform user, and not in a
// tenant, by a binding.
func (p Permission) Platform() bool {
	return p == ManagePlatform || p == ManagePlugins || p == ReadPlatformAudit
}

// ByCredential reports whether p comes with a credential (identities.Claim) and with no role: to enrol
// and to ask for tokens, by whoever holds a bootstrap token or the secret of an agent.
func (p Permission) ByCredential() bool { return p == AgentConnect }

// Role is a fixed set of permissions.
type Role string

// The roles: all but the last are of a tenant, given by a Binding, and the last is of the
// platform, given by a PlatformUser. Harness is that of the process of an external harness, which is
// no person: it holds nothing but the way to the models (ADR-012 decision 14).
const (
	Viewer        Role = "viewer"
	Operator      Role = "operator"
	Approver      Role = "approver"
	TenantAdmin   Role = "tenant-admin"
	Harness       Role = "harness"
	PlatformAdmin Role = "platform-admin"
)

// permissions is the table of roles, nil for a role that is not in it. Approver and
// TenantAdmin do not imply each other.
func (r Role) permissions() []Permission {
	switch r {
	case Viewer:
		return []Permission{IncidentsView, ReportView, FleetView}
	case Operator:
		return append(Viewer.permissions(), ChatAsk, IncidentsAct, RemediationApply)
	case Approver:
		return append(Viewer.permissions(), ApprovalsDecide, ApprovalsRead)
	case TenantAdmin:
		return []Permission{BindingsWrite, SecretsWrite, ApprovalsRead, AuditRead, FleetView, FleetWrite}
	case Harness:
		return []Permission{ModelsUse}
	case PlatformAdmin:
		return []Permission{ManagePlatform, ManagePlugins, ReadPlatformAudit}
	}
	return nil
}

// Allows reports whether r holds p. An unknown role holds nothing, and nothing holds an
// unknown permission.
func (r Role) Allows(p Permission) bool { return slices.Contains(r.permissions(), p) }

// Binding is a role of a subject in the tenant of a call. The subject is what the caller of a
// request has (identities.Caller.Subject), "<issuer>#<name>".
type Binding struct {
	Subject string
	Role    Role
}

// Validate returns an error that matches ErrBinding for a binding that no provider stores:
// one with no subject, an unknown role or a role of the platform.
func (b Binding) Validate() error {
	if b.Subject == "" || b.Role.permissions() == nil || b.Role == PlatformAdmin {
		return invalid(b.Subject, b.Role)
	}
	return nil
}

// PlatformUser is a role of a subject over the platform.
type PlatformUser struct {
	Subject string
	Role    Role
}

// Validate is that of Binding, for a role of the platform.
func (u PlatformUser) Validate() error {
	if u.Subject == "" || u.Role != PlatformAdmin {
		return invalid(u.Subject, u.Role)
	}
	return nil
}
