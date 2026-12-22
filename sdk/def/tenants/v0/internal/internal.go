// SPDX-License-Identifier: Apache-2.0

// Package internal holds the constructor of tenants.Handle. The Go toolchain closes
// it to every package outside sdk/def/tenants/v0, so only the definition package and
// its fake can forge a handle (ADR-064 decision 7).
package internal

// Handle is the opaque tenant handle: its field is unexported and only New sets it.
type Handle struct{ tenant string }

// New returns the handle of tenant. It is internal to the definition's package tree.
func New(tenant string) Handle { return Handle{tenant: tenant} }

// Tenant returns the tenant id the handle carries.
func (h Handle) Tenant() string { return h.tenant }
