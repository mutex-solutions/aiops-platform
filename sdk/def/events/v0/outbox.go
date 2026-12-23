// SPDX-License-Identifier: Apache-2.0

package events

import (
	_ "embed" // the SQL of the outbox

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
)

const (
	// OutboxName is the schema of the outbox (00-decisions.md:358).
	OutboxName = "events_outbox"
	// Doorbell is the channel on which emit notifies at commit. The payload is
	// {"tenant_id": ..., "event_id": ...} alone (03-c3-kernel.md:409).
	Doorbell = "aiops_events_outbox"
)

var (
	//go:embed sql/0001_tables.sql
	tables1 string
	//go:embed sql/0001_functions.sql
	functions1 string
)

// Outbox is the definition-owned namespace that every provider of events writes, and the
// durable leader creates from this data (ADR-064 decision 12). A provider declares it as
// durable.DefinitionOwned{Key: Key, Namespace: Outbox}, holds the rights of Caller under
// its plugin role and those of Maintain under its maintenance role, and differs from
// another provider in its relay alone. A change adds a step and never edits one.
var Outbox = durable.Namespace{
	Key:     Key,
	Name:    OutboxName,
	Version: 1,
	Steps:   []durable.NamespaceStep{{Tables: tables1, Functions: functions1}},
	WriterRights: map[string]string{
		"outbox":       "SELECT, INSERT",
		"tenant_seq":   "SELECT, INSERT, UPDATE",
		"subscription": "SELECT, INSERT, UPDATE, DELETE",
		"ack":          "SELECT, INSERT, DELETE",
		"subscriber":   "SELECT, INSERT, UPDATE, DELETE", // UPDATE is for a row lock
	},
	PlatformTables: []string{"subscriber"},
	Caller: durable.ProviderRights{
		Execute: []string{"emit(text,text,bytea)", "register(text,text)", "subscribe(text,text)", "ack(uuid,bigint)", "purge(text,text[])"},
		Tables: map[string]string{
			"outbox":       "SELECT",
			"subscription": "SELECT",
			"ack":          "SELECT",
			// The version table of sdk/def/sql/v0/driver, which sql-postgres reads under
			// the plugin role to answer availability (ADR-064 decision 8).
			"_aiops_schema_version": "SELECT",
		},
	},
	Maintain: durable.ProviderRights{
		Execute: []string{"missing()", "due(text[],text[])", "drained()", "sweep(interval)"},
		Tables: map[string]string{
			"outbox":       "SELECT, DELETE",
			"subscription": "SELECT",
			"ack":          "SELECT",
			"subscriber":   "SELECT",
			"tenant_seq":   "SELECT",
		},
	},
}
