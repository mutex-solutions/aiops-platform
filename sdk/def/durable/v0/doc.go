// SPDX-License-Identifier: Apache-2.0

// Package durable is the definition of the durable namespace registry: the keys
// durable and durablePurge, and the declaration types that plugin.Spec.Durable
// carries (00-decisions.md:220 and :335; ADR-064 decisions 9, 26, 27 and 28).
//
// The package declares the namespaces a plugin owns: its schema (version,
// migrations, operation catalog and platform tables), the derived kv and blob key
// prefixes, its job kinds with their queue classes, its secret scope, sidecar and
// external steps, and a definition-owned namespace. Names derive from the plugin id
// (or the artifact scope for a row under an installed artifact) in boot and durable,
// not here. The catalog holds typed operations of sdk/def/sql/v0, and this package
// imports no database driver (ADR-064 decision 22).
//
// One process of a site leads and serves both keys: it makes what the mounted rows
// declare, records it, and purges a removed plugin on request (ADR-042). The fake
// keeps the registry for the rows that a test composes.
package durable
