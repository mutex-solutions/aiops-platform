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
// reverse registration order. A callback registered after the transaction ended is
// ignored. Tenant reports the handle the transaction was opened with; a transaction
// of platformSql is tenant-less and reports the zero handle (ADR-064 decisions 7
// and 8).
type Tx interface {
	AfterCommit(fn func())
	OnRollback(fn func())
	Tenant() tenants.Handle
}
