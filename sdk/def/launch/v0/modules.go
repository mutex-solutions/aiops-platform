// SPDX-License-Identifier: Apache-2.0

package launch

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The four consumer-bound keys added at 0.7 (ADR-064 decisions 3, 26 and 30). Each
// is provided by boot and listed for its consumers in dist/dist.yaml by need.
var (
	// ModuleTableKey maps a module entry and an origin to the module-table id, scope,
	// Provides, Inject and the declarations of Spec.Durable.
	ModuleTableKey = kernel.NewKey[ModuleTable]("moduleTable", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// ModuleSchemasKey serves the embedded migrations and migrator of a module. Its
	// one consumer at S3 is aiops/durable.
	ModuleSchemasKey = kernel.NewKey[ModuleSchemas]("moduleSchemas", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// DrainedKey carries the registration of Drained() for a durable-class key. It
	// leaves with the provider's fiber (ADR-064 decision 30).
	DrainedKey = kernel.NewKey[Drained]("drained", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// AvailabilityRecheckKey carries one call by which a provider asks the kernel to
	// run the availability check of a key that it provides again (ADR-064 decision 3).
	AvailabilityRecheckKey = kernel.NewKey[AvailabilityRecheck]("availabilityRecheck", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// LogTapKey carries the registration of a second handler of the built-in logger (added
	// at 0.9). A record holds the text of any plugin, so its one consumer is aiops/log-export.
	LogTapKey = kernel.NewKey[LogTap]("logTap", 0, kernel.ProviderBound(), kernel.ConsumerBound())
)

// Durable is the per-module value of Spec.Durable that the generated dist.Module
// carries: the declarations as manifest data, the migrations as an fs.FS, and the
// catalog and the migrator as opaque values that only their consumers assert
// (ADR-064 decisions 3 and 26). Entries is the same []any that plugingen writes into
// the manifest's durable entry.
type Durable struct {
	Entries    []any
	Migrations fs.FS
	Catalog    any
	Migrator   any
}

// Module is what moduleTable answers for one entry and origin: the module-table id,
// the row's scope (the artifact id when origin is set, the plugin id otherwise), the
// key names the module provides and injects, and its durable declarations.
type ModuleInfo struct {
	ID       string
	Scope    string
	Provides []string
	Inject   []string
	Durable  Durable
}

// ModuleTable is the moduleTable service (ADR-064 decision 3). An entry and the
// origin of its row name the module; a remote proxy row is answered from the artifact
// that origin names.
type ModuleTable interface {
	Lookup(entry kernel.Entry, origin string) (ModuleInfo, bool)
	// Modules lists the modules linked in the process, sorted by id, each a copy with no
	// Scope, which only a row has, and with the same fields left out as in Lookup.
	Modules() []ModuleInfo
}

// Schema is what moduleSchemas serves for one module: its embedded migrations and its
// static migrator, if any (ADR-064 decision 27).
type Schema struct {
	Migrations fs.FS
	Migrator   any
}

// MountedModule identifies one process row before its first Apply. The entry
// comes from the launcher and the origin from the loader, never from the caller.
type MountedModule struct {
	Entry  kernel.Entry
	Origin string
	// Required says that boot fails without the row: it is in the required set of the
	// committed composition, or its plugin provides a key of that set.
	Required bool
}

// ModuleSchemas is the moduleSchemas service (ADR-064 decisions 3 and 28).
type ModuleSchemas interface {
	Lookup(entry kernel.Entry, origin string) (Schema, bool)
	// Mounted returns a fresh map by composed row ID for the leader to join
	// with composition.Mounted. Groups and unregistered modules have no entry.
	// A missing loader or a released provider returns nil, not an empty generation.
	Mounted() map[string]MountedModule
	// Waits says, by row ID, why each row waits that the leader did not serve, whole at each
	// call: a row that has left the map waits for the leader no longer. The launcher names
	// the reason among what the row waits for, and gives it to ProfileContext.Waits. The
	// row of the leader itself is in why while it is ACTIVE and cannot lead, though not
	// while another process leads. It returns an error that matches kernel.ErrInactive once the launcher is released.
	Waits(why map[string]string) error
}

// DrainedFunc is a provider's Drained() answer: true only when its store holds
// nothing that a swap would leave behind (ADR-064 decision 29). The launcher gives each ask
// a deadline, which fn has to honour, and takes one that reached it for not true.
type DrainedFunc func(ctx context.Context) (bool, error)

// ErrNotDrained reports a durable-class key whose provider did not answer that it is
// drained: a swap would leave its rows behind (ADR-064 decisions 29 and 30).
var ErrNotDrained = errors.New("launch: Drained() of the definition is not true")

// DrainedAnswer is what the running provider of one durable-class key said. Registered is
// false where the provider registered no Drained(), which counts as not drained; Err is
// the text of the error that its Drained() returned, "" for none.
type DrainedAnswer struct {
	Key, Row, Plugin    string
	Definition          string // that serves the key, as --accept-loss names it (added at 0.9)
	Registered, Drained bool
	Err                 string
}

// Drained is the drained service: a provider of a durable-class key registers its
// Drained() as an effect of its fiber (ADR-064 decision 30). boot accepts a
// registration only for a durable-class key that the registrant's Provides holds,
// read from its module-table entry, and one per key and provider row. Inventory lists
// the keys registered with the launcher now, sorted.
type Drained interface {
	Register(c *kernel.Context, key kernel.AnyKey, drained DrainedFunc) error
	Inventory() []string
}

// AvailabilityRecheck is the availabilityRecheck service (ADR-064 decision 3). Recheck
// asks the kernel to run the availability check of key again; boot accepts it only for
// a key that the caller's Provides holds, read from its module-table entry, and refuses
// any other, naming it.
type AvailabilityRecheck interface {
	Recheck(key kernel.AnyKey) error
	// Withheld says why the caller withholds its keys, by the id of the plugin that does not
	// get them, whole at each call. The launcher names the reason among what a PENDING row of
	// that plugin waits for, where the durable leader gives none (added at 0.8). It returns an
	// error that matches kernel.ErrInactive once the launcher is released.
	Withheld(why map[string]string) error
}

// LogTap is the logTap service (added at 0.9; ADR-064 decision 18, its note on the exporter).
// Attach passes each record that the handler of the launcher takes to h as well, with the
// attributes and the groups of its logger, as an effect of the fiber of c. h runs on the
// goroutine that logs, so it returns at once and logs nothing. There is one h at a time: a
// second Attach fails. A record from before the effect goes to the launcher's handler alone.
type LogTap interface {
	Attach(c *kernel.Context, h slog.Handler) error
}

// RemoteLimits is what the limits of the process give each remote plugin, which the
// launcher hands the function that builds the plugin's value: the deadline of a load, and
// the bounds of what one instance sends as telemetry (ADR-064 decision 39; the addition of
// 2026-12-23 under ADR-041 decision 35). It is data beside no key, and each number is
// positive.
type RemoteLimits struct {
	Load             time.Duration // Apply of the row
	Series           int           // the series of all metrics of an activation
	AttributeKeys    int           // the attributes of a point, a span or a log record
	ValueBytes       int           // the value of an attribute, and the name of a span
	ExportsPerSecond int           // metrics, spans and logs together, with a burst of twice this
	RecordsPerExport int           // the points, spans or log records of one export
}
