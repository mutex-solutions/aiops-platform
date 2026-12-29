// SPDX-License-Identifier: Apache-2.0

package composition

import "github.com/mutex-solutions/aiops-platform/sdk/kernel"

// Key is the composition key, class `-` (open) at major 0
// (03-c3-kernel.md:64; plugin-system-2026-11.md §5). Its intercept config is RowInfo,
// which the provider alone writes (RowOf).
var Key = kernel.NewKey[Reader]("composition", 0, kernel.InterceptConfig[RowInfo]())

// RowInfo names the row that a context belongs to. The loader attaches it to the context
// of each row it mounts, as an intercept of Key and not as a scope value, which would hide
// the row from every kernel.Unscoped dispatch (added at 0.3; ADR-065 decision 8). Gate
// check 8 refuses a row whose own intercept, or that of a group, names Key.
type RowInfo struct{ ID string }

// RowOf returns the id of the row that c belongs to: the nearest value, so a child of a
// group reads its own id and a fiber that a row mounts reads the row's. The copy of a row
// of tenant scope reads the id of its entry, "@<tenant>/<row id>". ok is false for a
// context that no row holds (added at 0.3; ADR-065 decision 8).
func RowOf(c *kernel.Context) (id string, ok bool) {
	rows := kernel.Intercepts[RowInfo](c, Key)
	if len(rows) == 0 {
		return "", false
	}
	return rows[len(rows)-1].ID, true
}

// Scope is the scope of a generation. Layer 5 and the tenant scope arrive at S4b
// (03-c3-kernel.md:386), so at S1 only ScopeProcess has a generation.
type Scope string

// The two scopes of a generation (03-c3-kernel.md:384, :386).
const (
	ScopeProcess Scope = "process"
	ScopeTenant  Scope = "tenant"
)

// Digest is the digest over a composed tree (08-profiles-roadmap-adrs.md:184),
// the same 32 bytes as boot.Digest.
type Digest [32]byte

// Row is one row of a committed generation, read-only. Docs list what it holds
// (03-c3-kernel.md:64): the row, the hooks it declares, its registrations and its
// state. ID, Fiber, Plugin, Parent and State are the names that launch.Row,
// launch.RowState and kernel.LedgerEvent give the same values; Hooks and
// Registrations are the docs' own words (ADR-059 decision 46).
type Row struct {
	ID            string
	Fiber         uint64       // the id of the row's fiber, as kernel.Fiber.ID gives it; 0 when it has none
	Plugin        string       // "<owner>/<name>", "core:group" or "core:include"
	Parent        string       // composed id of the enclosing group, or ""
	Origin        string       // top-level artifact inherited by this row, even while PENDING; empty for none (0.2)
	State         kernel.State // the row's fiber state now; PENDING when Fiber is 0
	Hooks         []string     // hook names the row declares in Plugin.Hooks; nil on a Denied row where nothing says them
	Registrations []string     // what the row registered, by label, as effects
	// Scoped is set in Generation.Unmounted on a row of tenant scope that nothing else
	// keeps from running: it is enabled, of the role of the process and under mounted
	// groups, and tenant-trees mounts it once per tenant. A gate therefore tells a
	// listener that every tenant must have from one that is disabled (added at 0.3;
	// ADR-065 decision 5). It is set beside Denied too, and then nothing mounts the row.
	Scoped bool
	// Denied is set in Generation.Unmounted on a row that admission alone keeps
	// from running: it is enabled, of the role of the process and under such groups, and the gate
	// of admission detached it or a group above it. A gate expects its listener as that of
	// a row that is not ACTIVE, until an operator disables the row. An enabled row of an
	// installed artifact whose bundle did not compose is listed so too, with its ID alone
	// (added at 0.3; ADR-066 decision 6).
	Denied bool
	// Elsewhere is set in Generation.Unmounted on a row that is enabled, under groups that are, and not of the role
	// of the process: one of another role mounts it, where the site has such a process (0.4; ADR-072).
	Elsewhere bool
	// Registers lists, in a Generation, the registries that the plugin of the row
	// contributes to (Spec.Registers), by key name. So a registry knows of a contribution
	// of a tenant's tree that has not come yet (added at 0.3; ADR-065 decision 5). On a Denied
	// row it and Scoped are what the kept manifest says, as Hooks is.
	Registers []string
	// Revision changes when the config of the row does, and says nothing of it. What a copy
	// registered under one revision is no answer for the next, so a row of Mounted has the
	// one that it was mounted with, which is that of loader.EntrySpec (added at 0.3).
	Revision string
	// Config is, in a Generation, the data that a core:group row holds beside its children,
	// such as what a pillar says of its runs, and nil on every other row: the config of a
	// plugin is its own. It holds no reference, and who gets it changes nothing in it (added
	// at 0.3; ADR-051, the addition on this definition).
	Config map[string]any
}

// GroupConfig returns the Config of the row of plugin whose committed config is config.
func GroupConfig(plugin string, config any) map[string]any {
	if plugin != "core:group" {
		return nil
	}
	data, _ := config.(map[string]any)
	return data
}

// Generation is one committed generation of one scope: its rows. The documents
// list what the key serves as "rows, declared hooks and registrations, states, by
// scope" (03-c3-kernel.md:64) and name no number or digest; the number and the
// digest belong to reload, which commits, and to composition/applied, which carries
// them (03-c3-kernel.md:382). The loader holds neither, so the generation here is
// narrowed to the scope and the rows.
type Generation struct {
	Scope Scope
	Rows  []Row
	// Unmounted lists, in their order, the rows of the committed composition that this
	// process mounts no fiber for: disabled, of another role, under such a row, or of
	// tenant scope (Row.Scoped). Their
	// Fiber is 0 and their State PENDING, whatever a candidate mounts under their id. A
	// row in neither list is not in the composition, which is how a reader tells a
	// disabled row from a removed one (added at 0.2; ADR-042 decision 3).
	Unmounted []Row
	// Uncomposed lists, sorted, the plugin ids of the installed artifacts of the committed
	// composition whose bundle did not compose. Of their rows Unmounted has at most the enabled
	// ones, by their ids, and nobody can tell which plugins they are of: the artifact's own, or
	// instantiable ones of the distribution (ADR-047 decision 11). So while there is an artifact
	// here, none of these with no row is known to be out of the composition (added at 0.3;
	// ADR-042 decision 3).
	Uncomposed []string
}

// Reader is what the composition key serves. It has no mutating method and every
// value it returns is a copy that the caller may keep. It has no error result, so a
// call after the provider's release cannot return kernel.ErrInactive
// (07-c4-plugin-sdk.md:518) until the definition's next minor gives it one.
type Reader interface {
	// Committed returns the committed generation of scope, and false when the
	// scope has none.
	Committed(scope Scope) (Generation, bool)
	// Declaring returns the rows of the committed generation of scope that declare
	// hook, which is how the owner of a gate knows its expected listeners
	// (07-c4-plugin-sdk.md:440).
	Declaring(scope Scope, hook string) []Row
	// Mounted returns the rows that the loader holds mounted now in scope, a
	// candidate's included, beside the committed generation; nil when the scope has
	// none (added at 0.2; ADR-064 decision 28).
	Mounted(scope Scope) []Row
	// Artifacts returns the audience of the listeners under a row with an Origin. The
	// loader writes a scope on the context of such a row and kernel.Unscoped reaches no
	// listener with one, so the owner of an open hook that carries no tenant data
	// dispatches it twice: with Unscoped, then with this audience. Each row hears one of
	// the two (added at 0.2; ADR-064 decision 3).
	Artifacts() kernel.Audience
}

// RowReport is the judged result of one row in a Report.
type RowReport struct {
	ID      string
	Outcome string // "pass", "fail" or "warning" (08-profiles-roadmap-adrs.md:203)
	State   kernel.State
	Detail  string
}

// Report is the verdict of a settled generation (03-c3-kernel.md:380).
type Report struct {
	Pass bool
	Rows []RowReport
}

// Applied is the payload of composition/applied: "the digest, the generation and
// the report" (03-c3-kernel.md:382; 07-c4-plugin-sdk.md:1387).
type Applied struct {
	Digest     Digest
	Generation uint64
	Report     Report
}

// NewApplied declares the composition/applied event, kind event, access open
// (07-c4-plugin-sdk.md:461), owned by the key of the fiber that publishes it:
// the reload key (03-c3-kernel.md:65), whose definition is not one of the four
// of this S1 task. That definition calls NewApplied(its key) once, beside its key
// (07-c4-plugin-sdk.md:381). Until then a test or a fake passes a stand-in
// owner. The event is not Scoped and not sealed.
func NewApplied(owner kernel.AnyKey) *kernel.Event[Applied] {
	return kernel.NewEvent[Applied]("composition/applied", kernel.OwnedBy(owner))
}
