// SPDX-License-Identifier: Apache-2.0

package composition

import "github.com/mutex-solutions/aiops-platform/sdk/kernel"

// Key is the composition key, class `-` (open) at major 0
// (03-c3-kernel.md:64; plugin-system-2026-11.md §5).
var Key = kernel.NewKey[Reader]("composition", 0)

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
	Hooks         []string     // hook names the row declares in Plugin.Hooks
	Registrations []string     // what the row registered, by label, as effects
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
	// process mounts no fiber for: disabled, of another role, or under such a row. Their
	// Fiber is 0 and their State PENDING, whatever a candidate mounts under their id. A
	// row in neither list is not in the composition, which is how a reader tells a
	// disabled row from a removed one (added at 0.2; ADR-042 decision 3).
	Unmounted []Row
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
