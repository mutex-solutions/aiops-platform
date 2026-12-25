// SPDX-License-Identifier: Apache-2.0

// Package load is the test definition of testLoad, the key between the two load rows of the
// restart suite (ADR-064 decision 40): aiops-test/load, which consumes the infrastructure
// keys and unloads with their providers, provides it, and aiops-test/load-driver, which
// keeps the schedule and the ledger while they are away, calls it. It is a fixture: no
// shipped distribution links it (ADR-059 decision 9), and its definition.yaml declares suite
// revision 0, no suite (ADR-060 decisions 28 and 55).
package load

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

// Key is testLoad, class "-" (open).
var Key = kernel.NewKey[Work]("testLoad", 0)

// The two ways by which a result of an operation comes back.
const (
	Job   = "job"
	Event = "event"
)

// Path is the path of the route of the load row, which takes a POST on the public listener.
const Path = "/load"

// Work is the load view. Every method but Activity returns kernel.ErrInactive once the row
// unloads.
type Work interface {
	// Prepare writes what every operation reads and none writes: the secret of the load. It
	// comes once, before the first operation of a run, so that one that is lost stays lost.
	Prepare(ctx context.Context) error
	// Do is one operation. nil acknowledges it: its transaction has committed, and every
	// part after that has been done. A second call with one id writes nothing twice, so a
	// caller that got no answer tries again under the same id.
	Do(ctx context.Context, id string) error
	// Hold opens a transaction, a job handler and a lease of the kernel on each fiber of
	// the row, and returns when all are open. They stay open until Held.End, whatever
	// unloads. When one does not open before ctx ends, it closes the others and fails.
	Hold(ctx context.Context) (*Held, error)
	// Done returns the results that committed since the cursor after, 0 for all, and the
	// next cursor. It leaves none out, in whatever order their transactions end.
	Done(ctx context.Context, after int64) (results []Result, next int64, err error)
	// Rows returns what the stores hold of each id that has a row.
	Rows(ctx context.Context, ids []string) (map[string]restartgate.Row, error)
	// Sessions lists the sessions of the logins of the site on the database, and the port of
	// the server, 0 for a Unix socket.
	Sessions(ctx context.Context) (sessions []Session, port int, err error)
	// Activity counts the work of this activation of the row. It answers after it too.
	Activity() *Activity
}

// Result is one result of an operation.
type Result struct{ ID, Via string }

// Session is one session of PostgreSQL. Provider is the plugin id of the row that opened it,
// "" when its login tells none. Transaction names the transaction that is open in it, "" when
// there is none.
type Session struct {
	PID                         int
	Role, Provider, Transaction string
}

// Activity is the work of one activation of the load row that goes on now.
type Activity struct{ Transactions, Handlers atomic.Int64 }

// Held is the work that Hold opened.
type Held struct {
	Open     func() (tx, job bool)     // whether the transaction and the job handler are open now
	End      func(after time.Duration) // closes everything so long from now; the first call counts, and each hold needs one
	Released func() []Lease            // the leases with what is known of them now
}

// Lease is one lease of the kernel.
type Lease struct {
	Fiber    uint64    // 0 for that of the load row, which has no way to read its id
	Released time.Time // zero while it is open
	Disposed time.Time // when the fiber disposed its effects, which waits for the lease; zero before
}
