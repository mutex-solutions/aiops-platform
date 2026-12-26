// SPDX-License-Identifier: Apache-2.0

// Package credentials is the one way to a write credential (00-decisions.md section 2.2;
// 07-c4-plugin-sdk.md section 1.2, R4; ADR-066 decision 9). Leases gives one lease for one valid
// ChangeToken: a credential for the one action and target that the token names, minutes long. Its
// key is consumer-bound to the dispatcher of executors, so no executor can inject it: the lease
// comes to an executor in the request of a call.
//
// How the credential is made depends on the target. A Mechanism makes it for one kind of target
// and registers with MechanismKey, a registry of the same provider. No mechanism means no lease,
// and so no write.
package credentials

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the credentials key, class PC: provider-bound, and consumer-bound to the dispatcher of
// executors. MechanismKey is the registry of the mechanisms, provider-bound.
var (
	Key          = kernel.NewKey[Leases]("credentials", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	MechanismKey = kernel.NewKey[Registry]("leases", 0, kernel.ProviderBound())
)

// The refusals, beside those of tenants.Table for a name and changes.ErrToken for a token that the
// ledger refuses.
var (
	// ErrNoMechanism reports a target of a kind for which no mechanism makes a credential.
	ErrNoMechanism = errors.New("credentials: no mechanism for this kind of target")
	// ErrLeased refuses a second lease for one token: the first ended or not, or the mechanism
	// was asked for it and gave none.
	ErrLeased = errors.New("credentials: the token had its lease")
	// ErrMechanism refuses a registration of no mechanism, or for a kind that is none.
	ErrMechanism = errors.New("credentials: the registration has no mechanism or no kind of target")
)

// Leases is what Key serves, for the tenant of the handle in ctx. Once the provider's activation
// is released its methods return kernel.ErrInactive.
type Leases interface {
	// Write returns the write credential for the action that t names. It has the ledger check t,
	// and any token that this refuses fails. One token has one lease, which ends with the token at
	// the latest. No error holds a credential, but the mechanism may have made one that it could
	// not hand over in time: once it was asked, the token had its lease.
	// A change that is approved again has a second token for the same call. What the mechanism made
	// for the first and did not end is ended before it is asked for the second, or Write fails: the
	// mechanism tells the two apart by nothing.
	Write(ctx context.Context, t changes.ChangeToken) (Lease, error)
	// End ends the lease of t, as soon as the call of the executor has returned and before its
	// report spends the token (ADR-019 decision 4). It asks the mechanism also after a Write that
	// failed, if that one had asked it. A token with no lease is no error. What an End that fails
	// leaves is for the sweep of the provider, as the lease of a call that never came back.
	End(ctx context.Context, t changes.ChangeToken) error
}

// Mechanism is the contribution: it makes the credentials for one kind of target. Its methods may
// be called at once.
type Mechanism interface {
	// Write makes a credential for the one call that c names. ctx carries the tenant handle. It
	// returns ctx's error once ctx ends, and kernel.ErrInactive once its row is released, with no
	// credential left behind that End does not end. It refuses c when its Expires has passed, and
	// the credential ends no later than Expires where that is set.
	Write(ctx context.Context, c changes.Claims) (Lease, error)
	// End ends what Write made for c. The change, the action, the target and Rollback are all that
	// it needs of c: the provider also calls it for a call that never came back, with no more than
	// that. What has ended, or was never made, is no error.
	End(ctx context.Context, c changes.Claims) error
}

// Registration says where a mechanism is filed: its tenant, "" for one of process scope, its row
// and, as its name, the kind of target.
type Registration = tenants.Registration

// Registry is what MechanismKey serves.
type Registry interface {
	// Register adds m for the targets of kind as an effect of c's fiber, labelled Label(kind). The
	// tenant is that of the tree that c is in. A kind has one mechanism in a tree or in the
	// process: a second one is tenants.ErrName. It returns ErrMechanism for no mechanism or no
	// kind.
	Register(c *kernel.Context, kind changes.TargetKind, m Mechanism) error
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Registration
}

// Label is the ledger label of the registration for kind.
func Label(kind changes.TargetKind) string { return "leases:" + string(kind) }

// Lease is a write credential with its end. It is never stored, logged or echoed: whatever prints
// or encodes it writes the word lease. It has one of two forms, which the mechanism of the kind of
// target fixes: a client that sends the requests of the one action alone and refuses every other
// (ADR-019 decision 3), or, where a target has no such thing, the bare credential.
type Lease struct {
	Expires time.Time
	use     func() (http.RoundTripper, []byte) // a func, so that nothing that walks a value finds it
}

// Through returns a lease whose credential stays in client.
func Through(client http.RoundTripper, expires time.Time) Lease {
	return Lease{Expires: expires, use: func() (http.RoundTripper, []byte) { return client, nil }}
}

// Bare returns a lease that gives its credential away.
func Bare(value []byte, expires time.Time) Lease {
	value = append([]byte(nil), value...)
	return Lease{Expires: expires, use: func() (http.RoundTripper, []byte) { return nil, append([]byte(nil), value...) }}
}

// Client returns the client of a lease of Through, and nil for another.
func (l Lease) Client() http.RoundTripper {
	if l.use == nil {
		return nil
	}
	client, _ := l.use()
	return client
}

// Value returns a copy of the credential of a lease of Bare, and nil for another.
func (l Lease) Value() []byte {
	if l.use == nil {
		return nil
	}
	_, value := l.use()
	return value
}

// Valid reports whether l holds something that does not end before now.
func (l Lease) Valid(now time.Time) bool {
	return l.use != nil && (l.Client() != nil || len(l.Value()) > 0) && now.Before(l.Expires)
}

// Until returns l with its end no later than end.
func (l Lease) Until(end time.Time) Lease {
	if end.Before(l.Expires) {
		l.Expires = end
	}
	return l
}

// Format prints no credential, whatever the verb.
func (Lease) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "lease") }

// MarshalText writes no credential.
func (Lease) MarshalText() ([]byte, error) { return []byte("lease"), nil }

// Check returns an error that matches ErrMechanism where m is none or kind is no kind of target.
func Check(kind changes.TargetKind, m Mechanism) error {
	if m == nil || !kind.Valid() {
		return fmt.Errorf("%w: %q", ErrMechanism, kind)
	}
	return nil
}
