// SPDX-License-Identifier: Apache-2.0

// Package pluginmanager is the definition of the manager of the plugins of a site in its
// single-site form (00-decisions.md:222; 08-profiles-roadmap-adrs.md §1.5; ADR-067 decisions 2 to 8): it
// works on the files of the home of its own process, submits to the reload queue of that process,
// writes who did what to the audit chain, and says so with plugin-manager/changed. It is the one
// way of a request to a plugin operation (02-c2-containers.md section 2.3). It is not a tool of an
// agent, and since its consumer side is bound no contributed tool can wrap it.
package pluginmanager

import (
	"context"
	"errors"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the pluginManager key, class C: an open provider side and a bound consumer side.
var Key = kernel.NewKey[Manager]("pluginManager", 0, kernel.ConsumerBound())

// Changed is the event plugin-manager/changed, owned by Key, access open. A manager emits it once
// for each operation that completed, after the row of the operation is on the audit chain. An
// operation that was refused, or whose files were restored, changed nothing and has no event.
var Changed = kernel.NewEvent[Change]("plugin-manager/changed", kernel.OwnedBy(Key))

// Change is what an operation did. It names nobody: the audit chain says who.
type Change struct {
	Operation string    // an Operation
	Target    string    // the row, the id of the artifact, or the scope of a purge
	Outcome   string    // as the audit row has it
	Digest    string    // of the artifact of install and remove, "" else
	ID        reload.ID // the operation of the reload queue, 0 for a purge
}

// The operations that change something, by the action of their audit row.
const (
	Install = "plugin.install"
	Enable  = "plugin.enable"
	Disable = "plugin.disable"
	Remove  = "plugin.remove"
	Purge   = "plugin.purge"
)

// The errors beside those of operations, which a manager returns as the library does.
var (
	// ErrCaller refuses an operation whose context names no caller, whom its audit row would name.
	ErrCaller = errors.New("pluginmanager: the request names no caller")
	// ErrApproval is a purge that waits for its approval, or that nobody can approve. Nothing was
	// purged, and the text says which it is (ADR-042 decision 9; ADR-067 decision 12).
	ErrApproval = errors.New("pluginmanager: the purge is not approved")
)

// InstallRequest is an install: Spec is oci:// with a reference, or the id of an index with or
// without a version, and Index names that index. Incoming, where it is not "", is the digest of an
// artifact that aiopsctl left under incoming/ of the home, with Spec "" or the one that it is of.
// AcceptLoss is that of the other operations.
type InstallRequest struct {
	Spec, Index, Incoming string
	AcceptLoss            []string
}

// PurgeRequest is a purge of what a plugin or an installed artifact stored for the tenant default:
// Scope, and the external namespaces that the operator cleared by hand (ADR-042 decision 11).
type PurgeRequest struct {
	Scope           string
	ExternalCleared []string
}

// Site is what the files of the home say, and of the rows of its Added those that are mounted, as List has
// them: a row that is switched off or denied is in Added alone.
type Site struct {
	operations.Site
	Mounted []plugininventory.Row `json:"mounted"`
}

// Told is what a caller of an operation gets its results with: each one with an id that is not
// final, before the method returns. nil drops them.
type Told func(Result)

// Manager is what Key serves. Each method is of the profile of its own process alone. Each checks
// the caller in ctx with authz for platform.plugins before doing any work (ADR-073 decision 3).
// With no caller every method returns ErrCaller, a read too.
// Until a change has an id, which told hears, it ends with ctx, with
// nothing submitted and the files restored: nobody could ask how it ended. From then on it goes on when
// ctx ends: Operation tells its result, and the files are restored where the table of ADR-062 decision
// 11 restores them. A purge, which never has an id, goes on, and the audit chain has its end. Once the
// provider is released every method returns an error that matches kernel.ErrInactive.
type Manager interface {
	// List and Search answer what pluginInventory and pluginIndex say.
	List(ctx context.Context) ([]plugininventory.Row, error)
	// Site says what this site has beside its release, with the mounted rows of that (added at 0.2; ADR-073
	// decision 23). It connects to nobody.
	Site(ctx context.Context) (Site, error)
	Search(ctx context.Context, query string) ([]operations.Found, error)
	// Inspect reads the manifest and the bundle of the artifact of a spec, and runs nothing. No spec
	// here or in Install is a path.
	Inspect(ctx context.Context, spec, index string) (operations.Inspected, error)
	Install(ctx context.Context, r InstallRequest, told Told) (operations.Change, error)
	// Enable, Disable and Remove refuse the manager itself, a required row, the last provider of a
	// bound key and the rows that the requests of the site need (ADR-067 decision 6). A unit of
	// remote code is left running: ErrNotStopped, and Change.Unit has the command (decision 5).
	// acceptLoss names the definitions whose rows the caller accepts to lose where the generation takes
	// their provider away (ADR-066 decision 17).
	Enable(ctx context.Context, row string, told Told, acceptLoss ...string) (operations.Change, error)
	Disable(ctx context.Context, row string, told Told, acceptLoss ...string) (operations.Change, error)
	Remove(ctx context.Context, id string, told Told, acceptLoss ...string) (operations.Change, error)
	// Purge drops the namespaces of a scope once a person other than the caller approved it, for the
	// first call that asks and is ErrApproval opens the ticket.
	Purge(ctx context.Context, r PurgeRequest) (operations.Purged, error)
	// Operation waits for the final result of the operation id, or returns reload.ErrUnknown.
	Operation(ctx context.Context, id reload.ID) (Result, error)
	// Drained is what the running provider of each durable-class key says (ADR-062 decision 28).
	Drained(ctx context.Context) ([]wire.Drained, error)
}
