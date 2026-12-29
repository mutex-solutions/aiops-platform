// SPDX-License-Identifier: Apache-2.0

// Package internal holds the constructor of identities.Caller. The Go toolchain closes it
// to every package outside sdk/def/identities/v0, so only the definition package, for the
// provider of the key, and its fake make a caller (ADR-066 decision 2).
package internal

import (
	"encoding/json"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Caller is who a request is from, as the provider of identities verified it.
type Caller struct {
	tenant, subject string
	verified        bool
	permission      tenants.Permission
	verifier        string
	groups          string // a JSON list, "" for none: callers are compared, and no name in it can end another
}

// New returns a caller. It is internal to the definition's package tree.
func New(tenant, subject string, verified bool, p tenants.Permission, verifier string, groups []string) Caller {
	c := Caller{tenant: tenant, subject: subject, verified: verified, permission: p, verifier: verifier}
	if len(groups) > 0 {
		b, _ := json.Marshal(groups) // texts always have a form
		c.groups = string(b)
	}
	return c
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

// Groups returns the groups of the subject, as its issuer names them in the credential, none where
// several verifiers name others.
func (c Caller) Groups() (out []string) {
	_ = json.Unmarshal([]byte(c.groups), &out) // nil for ""
	return out
}
