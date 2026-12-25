// SPDX-License-Identifier: Apache-2.0

// Package internal holds the constructor of identities.Caller. The Go toolchain closes it
// to every package outside sdk/def/identities/v0, so only the definition package, for the
// provider of the key, and its fake make a caller (ADR-066 decision 2).
package internal

import tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"

// Caller is who a request is from, as the provider of identities verified it.
type Caller struct {
	tenant, subject string
	verified        bool
	permission      tenants.Permission
	verifier        string
}

// New returns a caller. It is internal to the definition's package tree.
func New(tenant, subject string, verified bool, p tenants.Permission, verifier string) Caller {
	return Caller{tenant: tenant, subject: subject, verified: verified, permission: p, verifier: verifier}
}

// Tenant returns the id of the tenant that the credential names.
func (c Caller) Tenant() string { return c.tenant }

// Subject returns the platform subject: the name that the issuer gives it, after the issuer
// and a "#". Two issuers never share one.
func (c Caller) Subject() string { return c.subject }

// Verified reports whether the subject itself is verified. Only then does it count for an
// approval; a caller that is not may still read and ask.
func (c Caller) Verified() bool { return c.verified }

// Permission returns what the credential itself permits in its tenant, "" for nothing, beside
// what authz says of the subject.
func (c Caller) Permission() tenants.Permission { return c.permission }

// Verifier returns the composed id of the row whose verifier vouched for the caller, "" where
// several did, where the row is of a tenant's tree and where no loader mounted it.
func (c Caller) Verifier() string { return c.verifier }
