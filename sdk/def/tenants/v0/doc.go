// SPDX-License-Identifier: Apache-2.0

// Package tenants is the tenants definition: who a call is for, and what a tenant may have
// (00-decisions.md section 5.1; 03-c3-kernel.md section 3; ADR-064 decision 7; ADR-065).
//
//   - Handle is the opaque tenant handle, which With and FromContext carry in the context of
//     a call. It is minted only through MintKey, the consumer- and provider-bound key
//     tenantMint, whose provider is the stateless row aiops/tenant-handle. The package
//     exports ProvideMint for that row; the kernel's provider binding is the fence that
//     refuses every other entry, and the fake reaches the constructor through internal/,
//     which the Go toolchain closes to packages outside this tree.
//   - Key serves the directory: the records, limits and bindings of the tenants, Enabled, the
//     overlay and Audience. AuthzKey serves the check of a permission, by the fixed roles of
//     this package, and RootsKey, to aiops/tenant-trees alone, the context of each tenant's
//     tree, which holds Scope. Bound is the view of one tenant inside its tree.
//   - ConfigFor reads the config of a row for the tenant of a call, and Table is the lookup
//     of contributions that every registry shares.
//
// The package imports the standard library, sdk/kernel and the composition definition.
package tenants
