// SPDX-License-Identifier: Apache-2.0

// Package logs is the definition of the log records that wait for an exporter
// (00-decisions.md:213; 03-c3-kernel.md:69; ADR-064 decision 18, its note on the exporter).
// A plugin logs through the built-in logger of the kernel and never through this key. The
// provider keeps the most recent records of that logger, and an exporter reads them, as it
// reads metrics.Gather and tracer.Finished.
package logs

import (
	"context"
	"log/slog"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the logs key, class C: an open provider, and the consumers that the distribution
// lists, since a record holds what any plugin wrote about any tenant.
var Key = kernel.NewKey[Logs]("logs", 0, kernel.ConsumerBound())

// Attr is one attribute of a record. The key of one in a group starts with the names of its
// groups, each with a dot.
type Attr struct{ Key, Value string }

// Record is one record of the logger. Its texts are valid UTF-8.
type Record struct {
	// Seq numbers the records from 1 with no gap, those that were dropped included. It goes on
	// when the provider restarts in place.
	Seq     uint64
	Time    time.Time
	Level   slog.Level
	Message string
	Attrs   []Attr // in the order of the logger; plugin holds the id of the plugin that logged
	Tenant  string // of the handle in the context of the call, "" with none
}

// Logs is the logs view.
type Logs interface {
	// Since returns a copy of the records after the one numbered seq that the provider still
	// holds, oldest first; Since(ctx, 0) returns all of them. A provider keeps a fixed number of
	// records and drops the oldest, so a first record beyond seq+1 says how many are lost. It
	// returns kernel.ErrInactive once the provider is released.
	Since(ctx context.Context, seq uint64) ([]Record, error)
}
