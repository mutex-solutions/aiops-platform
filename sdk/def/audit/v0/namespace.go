// SPDX-License-Identifier: Apache-2.0

package audit

import (
	_ "embed" // the SQL of the chains

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
)

// ChainsName is the schema of the chains (00-decisions.md section 5.2).
const ChainsName = "audit_chain"

var (
	//go:embed sql/0001_tables.sql
	tables1 string
	//go:embed sql/0001_functions.sql
	functions1 string
)

// Chains is the namespace that a provider of audit with a database writes, and that the durable
// leader makes from this data with a writer role, as it makes the outbox of events (ADR-066
// decision 18; ADR-064 decision 12). A provider declares it as
// durable.DefinitionOwned{Key: Key, Namespace: Chains}. Its role reads the tables and executes
// the functions; no role of a provider writes a row. A change adds a step and never edits one.
var Chains = durable.Namespace{
	Key:     Key,
	Name:    ChainsName,
	Version: 1,
	Steps:   []durable.NamespaceStep{{Tables: tables1, Functions: functions1}},
	WriterRights: map[string]string{
		"audit_event":      "SELECT, INSERT, DELETE",
		"audit_chain_head": "SELECT, INSERT, UPDATE, DELETE",
	},
	Caller: durable.ProviderRights{
		Execute: []string{"append(text,text,text,text,text,text,bytea,timestamp with time zone)", "hold()",
			"seal(bigint,bytea,text,text,text,bytea,timestamp with time zone)", "tenant_purge(text)"},
		Tables: map[string]string{
			"audit_event":      "SELECT",
			"audit_chain_head": "SELECT",
			// The version table of sdk/def/sql/v0/driver, which sql-postgres reads.
			"_aiops_schema_version": "SELECT",
		},
	},
}
