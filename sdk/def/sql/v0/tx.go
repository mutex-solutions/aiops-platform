// SPDX-License-Identifier: Apache-2.0

package sql

import tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"

// Tx is the one transaction type behind sql and platformSql. It carries no
// SQL-string method: a plugin reads and writes through the typed operations of its
// reviewed catalog (00-decisions.md:265; 07-c4-plugin-sdk.md:836-847; ADR-064
// decision 8).
//
// AfterCommit registers fn to run after the transaction commits, in registration
// order. OnRollback registers fn to run after the transaction rolls back, in
// reverse registration order. A callback registered after the transaction ended (Ended) is
// ignored. Tenant reports the handle the transaction was opened with; a transaction
// of platformSql is tenant-less and reports the zero handle (ADR-064 decisions 7
// and 8).
type Tx interface {
	AfterCommit(fn func())
	OnRollback(fn func())
	Tenant() tenants.Handle
}

// OfPlatform reports whether tx is a transaction of platformSql, which says so with a method
// Platform beside those of Tx. A participant takes work with no tenant in such a transaction
// alone (rule 4 of the transaction contract; ADR-065 decision 10): one of sql with no handle
// is a handle that somebody forgot.
func OfPlatform(tx Tx) bool {
	p, ok := tx.(interface{ Platform() bool })
	return ok && p.Platform()
}

// Ended reports whether tx has ended: the function that it was opened for has returned, so
// it takes no more work and no more callbacks. A transaction says so with a method Ended beside
// those of Tx, which every provider's has (ADR-045, addition of 2026-12-23 on audit, point 5);
// one that has no such method is taken for open.
func Ended(tx Tx) bool {
	e, ok := tx.(interface{ Ended() bool })
	return ok && e.Ended()
}
