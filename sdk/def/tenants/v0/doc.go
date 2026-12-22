// SPDX-License-Identifier: Apache-2.0

// Package tenants is the group-1 surface of the tenants definition: the opaque tenant
// handle tenants.Handle, the consumer- and provider-bound key tenantMint with Mint, and
// the context helpers that carry a handle in a call's context (03-c3-kernel.md:142 and
// :153; ADR-064 decision 7). The tenants key, Table, ConfigFor, authz and the bound
// views stay at S4a.
//
// The handle is minted only through tenantMint, whose provider is the stateless row
// aiops/tenant-handle. The definition package exports ProvideMint for that row; the
// kernel's provider binding is the fence that refuses every other entry, and the fake
// reaches the constructor through internal/, which the Go toolchain closes to packages
// outside this tree.
package tenants
