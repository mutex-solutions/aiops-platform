// SPDX-License-Identifier: Apache-2.0

// Package audit is the definition of the audit chains: one append-only chain per tenant and
// one of the platform. AppendTx writes in the caller's sql transaction, so a change and its
// record commit together; a provider seals the events of a chain afterwards, in seq order,
// and Export returns what a third party needs to compute the chain again with Verify
// (00-decisions.md:226; 03-c3-kernel.md section 8.5). The append has no hook, so nothing
// that a plugin registers can withhold it. The form of the hashes is in chain.go and is one
// for every provider.
package audit

import (
	"context"
	"errors"
	"time"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the audit key, class P: provider-bound, with an open consumer side.
var Key = kernel.NewKey[Audit]("audit", 0, kernel.ProviderBound())

// Bound is the form of the key inside a tenant tree, class P. Only tenant-trees provides it,
// with Bind, so no group mounts a permissive one (00-decisions.md:257).
var Bound = kernel.NewKey[Audit]("audit.Bound", 0, kernel.ProviderBound())

// Platform is the reserved tenant id under which the chain of the platform is kept.
const Platform = "platform"

// Sealed is the action of the event that a provider appends when it has sealed a chain. An
// append of a caller that names it is refused.
const Sealed = "chain.sealed"

// MaxPage is the highest limit of one Export.
const MaxPage = 1000

// Errors of the audit definition.
var (
	// ErrTenantRequired refuses a call whose context, or whose sql transaction, carries no
	// tenant handle.
	ErrTenantRequired = errors.New("audit: a tenant handle is required")
	// ErrInvalid refuses a record, a transaction or a page that no provider takes.
	ErrInvalid = errors.New("audit: invalid call")
	// ErrOtherTenant is the answer of a bound view to a transaction that is not of its
	// tenant.
	ErrOtherTenant = errors.New("audit: the transaction is of another tenant")
	// ErrBroken reports pages that are not what the chain sealed.
	ErrBroken = errors.New("audit: the chain does not verify")
	// ErrPartial reports pages that hold no error and end before the last seal that they
	// name, so that nothing proves their last events: Verify needs the pages after them.
	ErrPartial = errors.New("audit: the pages end before the last seal")
)

// Record is what a caller says of one action. It holds no free text from a payload: the
// values of Detail are ids and digests. No string holds a control character.
type Record struct {
	// Actor is the subject that asked for the action, empty when the plugin acted on its
	// own. The provider adds the plugin and the row, which a caller cannot name.
	Actor string
	// Action is the name of what was done, such as "composition.applied". It is required.
	Action string
	// Object is the id of what it was done to, empty for none.
	Object string
	Detail map[string]string
}

// Event is a record as its chain keeps it.
type Event struct {
	Seq    int64 // counts from 1 in its chain, in commit order and with no gap
	At     time.Time
	Plugin string // the plugin of the caller, the artifact's id for a remote one
	Row    string // the row of the caller, as composition names it
	Record
	Digest [32]byte // Digest of Detail
}

// Checkpoint says that the chain has the hash Hash after the event Seq.
type Checkpoint struct {
	Seq  int64
	Hash [32]byte
}

// Page is a part of one chain, in seq order, with every field read in one state of it.
type Page struct {
	Tenant string   // the id of the chain: a tenant, or Platform
	After  int64    // the page begins behind this event
	Prev   [32]byte // the hash of the chain after it; zero for After 0
	Events []Event
	// Checkpoints are the seals of the events of the page: those with a Seq above After and
	// not above the last event.
	Checkpoints []Checkpoint
	// Head is the last seal of the chain, zero before the first. The events above it are not
	// sealed yet, so nothing shows a change of them.
	Head Checkpoint
}

// Audit is the audit view of one row. Every method returns kernel.ErrInactive once the
// provider is released.
type Audit interface {
	// AppendTx writes r in the caller's transaction, so both commit or neither does. The
	// chain is that of the transaction (ChainOf): the tenant of its handle, or the platform
	// for one of platformSql. A sql transaction with no handle is ErrTenantRequired. The
	// records of one transaction follow each other in the order of the calls, whichever
	// plugins append them. The next transaction that appends to the same chain waits for the
	// end of this one, unless the provider numbers a record at its commit. A transaction that
	// has ended (sql.Ended) takes no record and is ErrInvalid.
	AppendTx(tx sql.Tx, r Record) error
	// Append writes r to the chain of the handle in ctx, in a commit of its own. It is what
	// a remote plugin reaches. A caller that has a transaction uses AppendTx: an Append
	// beside an AppendTx to the same chain waits for the transaction, which waits for it.
	Append(ctx context.Context, r Record) error
	// Export returns up to limit events of the chain of the handle in ctx, those behind the
	// event after. A page with fewer than limit events is the last. A limit outside 1 to
	// MaxPage and an after that names no event of the chain, 0 aside, are ErrInvalid.
	Export(ctx context.Context, after int64, limit int) (Page, error)
}
