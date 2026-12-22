// SPDX-License-Identifier: Apache-2.0

// Package sql is the definition of the SQL dialect contract: the keys sql and
// platformSql, the transaction type Tx and the typed operation catalog
// (00-decisions.md:214; ADR-064 decisions 8, 20 and 22). A plugin opens a
// transaction with sql.Key and reads and writes through operations declared in its
// own catalog; the provider generates and binds the statements. A transaction
// carries no SQL-string method.
//
// The package imports the standard library, sdk/kernel and definitions only. It
// imports no database driver: the driver-facing keys, the statement generator and
// the migration applier live in the driver package (ADR-064 decision 22).
package sql
