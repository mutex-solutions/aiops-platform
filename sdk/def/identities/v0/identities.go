// SPDX-License-Identifier: Apache-2.0

// Package identities is the definition of the registry of verifiers: who a request is from
// (00-decisions.md sections 4.1 and 5.1; 03-c3-kernel.md section 3; ADR-066 decisions 2 and
// 3). It says nothing of what a subject may do, which is authz.
//
//   - Key is the registry, provider-bound to aiops/identity, whose answer feeds the approval
//     quorum, and of the signed class for its consumers.
//   - Verifier is the contribution: it reads one kind of credential and answers with a Claim.
//     Its dispatcher alone calls it.
//   - Caller is the answer of Registry.Verify. It has no exported constructor: Provide makes
//     it from the claims, the kernel's provider binding refuses every other entry of the
//     process, and plugin vet refuses a kernel root of a plugin's own, which would have
//     bindings of its own. So a surface that hands a Caller on cannot assert "verified" itself.
//   - Table files the verifiers of one activation and asks them by the rules of this package,
//     which are thereby the same for every provider. A provider brings the guard.
//
// The package imports the standard library, sdk/kernel and the definitions of composition
// and tenants.
package identities

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/internal"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the identities key, class Ps (00-decisions.md section 4.1).
var Key = kernel.NewKey[Registry]("identities", 0, kernel.ProviderBound(), kernel.Signed())

// Caller is who a request is from: Tenant, Subject, Verified, Permission, Verifier and Groups. The zero Caller is nobody.
type Caller = internal.Caller

// Claim is what a verifier reads from a valid credential: the tenant and the subject that
// the credential itself is bound to, who gave the subject its name, and whether the subject
// is verified. The tenant is never one that the request names (00-decisions.md section 5.1).
// Issuer is that of the token, or a name of its own for another kind of credential, with no
// "#": two people whom two issuers call by one name are two subjects.
//
// Permission is what whoever holds the credential may do by it alone, "" for nothing, as with the
// secret of an agent, whose subject has no role. It is one that no role holds
// (tenants.Permission.ByCredential), so no verifier gives what a binding gives.
//
// Verifier is written by the dispatcher over whatever a verifier says there: the composed id of the
// row of the site that vouched, "" where several did.
//
// Groups are those that the credential itself says the subject is in, by the names of its issuer.
// They are text of a stranger, and authz says what one of them gives (added at 0.2; ADR-071).
type Claim struct {
	Tenant, Issuer, Subject string
	Verified                bool
	Permission              tenants.Permission
	Verifier                string
	Groups                  []string
}

// SiteOperator is the row of aiops-selfhost whose verifier knows the site operator, aiopsctl as the
// user who owns the home (ADR-067 decision 9). No row of an installed artifact has the id, since
// each of those has the group of its artifact before it.
const SiteOperator = "identity-site-operator"

// IsSiteOperator reports whether c is the site operator. authz gives that caller one permission,
// tenants.ManagePlugins, and reads no binding for it. A subject of the same name whom another
// verifier vouches for is somebody else.
func IsSiteOperator(c Caller) bool { return c.Verifier() == SiteOperator }

// PlatformSubject is Caller.Subject of the claim, "<issuer>#<subject>", which a binding, an
// approval and an audit row name.
func (c Claim) PlatformSubject() string { return c.Issuer + "#" + c.Subject }

// The errors of the registry.
var (
	// ErrName refuses a registration with no verifier, with no name, or under a name that
	// the same tree, or the process, holds.
	ErrName = errors.New("identities: the registration has no verifier, or its name is empty or taken")
	// ErrNotMine is the answer of Verifier.Verify to a request that carries no credential of
	// its kind, which leaves the request to the others.
	ErrNotMine = errors.New("identities: no credential of this verifier")
	// ErrRejected reports a request that nothing vouches for: no verifier knows its
	// credential, one refuses it, or the tenant is missing or ambiguous.
	ErrRejected = errors.New("identities: the request is rejected")
	// ErrUnavailable reports a request with a credential that its verifier could not judge
	// now: it cannot reach what it checks with, or the guard of its row did not let it
	// answer. The request is no more let in than a rejected one, and the same credential may
	// pass later.
	ErrUnavailable = errors.New("identities: a verifier cannot judge the request now")
	// ErrUnsure is the answer of Verifier.Verify where it cannot judge this one credential now
	// and could judge others, as one of a key that it does not know while the issuer is away.
	// Whoever asks gets ErrUnavailable. The guard of the row takes it for no failure, or anybody
	// who can make up such a credential could shut out everybody else's.
	ErrUnsure = errors.New("identities: the verifier cannot judge this credential now")
)

// Verifier is the contribution.
type Verifier interface {
	// Mine reports whether r carries a credential of the verifier's kind, valid or not, by
	// its form alone: a verifier of one issuer reads which issuer a token names. The
	// dispatcher asks it of every verifier at every request, outside the guard, and then
	// Verify where it is true: so the guard of a row withholds the requests that carry a
	// credential of that row, and no others. It calls nothing, waits for nothing and does
	// not panic. ctx and r are as in Verify.
	Mine(ctx context.Context, r *http.Request) bool
	// Verify reads the credential of r. It returns the claim of a valid one, ErrNotMine where
	// r carries none of its kind, an error that matches ErrUnavailable where it cannot tell
	// now, or ErrUnsure where that is so of this credential alone, and any other error for a credential of its kind that is not valid, which rejects
	// the request whatever another verifier says. r is a copy with no body: a credential is
	// in a header, in the URL or of the connection, or a value that a surface which checked
	// the body itself put into the context of the call, under a key that it alone has. No
	// error holds the credential. It returns
	// an error that matches kernel.ErrInactive once the fiber that registered it is released.
	Verify(ctx context.Context, r *http.Request) (Claim, error)
}

// Registration says where a verifier is filed: Tenant is the one of the tree that its row is
// in, "" for a row of process scope, and Row is the composed id of the row, "" where no
// loader mounted it.
type Registration = tenants.Registration

// Registry is what Key serves: the dispatcher, the only caller of a verifier. Once it is
// released its methods return kernel.ErrInactive, or nothing.
type Registry interface {
	// Register adds v under name as an effect of c's fiber, labelled Label(name). A verifier
	// from a tenant's tree can vouch for that tenant alone. It returns ErrName as that says,
	// and an error that matches kernel.ErrInactiveEffect when c's fiber is unloading.
	Register(c *kernel.Context, name string, v Verifier) error
	// Verify asks every verifier that knows a credential of r who r is from. They must agree
	// on the tenant, the issuer and the subject, and the caller is verified when each of them
	// says so; it has the permission of the credential, and its groups, on the same terms. Every error is a refusal: ErrUnavailable, that of a ctx that is done, or
	// ErrRejected. It leaves r as it is, its body unread.
	Verify(ctx context.Context, r *http.Request) (Caller, error)
	// Inventory returns every registration, sorted by name, then tenant.
	Inventory() []Registration
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "identities:" + name }

// Dispatch is what a provider hands to Provide: a Table, or a value around one. Ask is
// Registry.Verify before there is a Caller.
type Dispatch interface {
	Register(c *kernel.Context, name string, v Verifier) error
	Ask(ctx context.Context, r *http.Request) (Claim, error)
	Inventory() []Registration
}

// Provide provides Key on c with d. The kernel admits it only for a fiber that declares Key
// in Provides and, when bindings are on, for the entry aiops/identity.
func Provide(c *kernel.Context, d Dispatch) error { return Key.Provide(c, registry{d}) }

type registry struct{ d Dispatch }

func (r registry) Register(c *kernel.Context, name string, v Verifier) error {
	return r.d.Register(c, name, v)
}

func (r registry) Inventory() []Registration { return r.d.Inventory() }

func (r registry) Verify(ctx context.Context, req *http.Request) (Caller, error) {
	claim, err := r.d.Ask(ctx, req)
	if err == nil {
		err = claim.valid()
	}
	if err != nil {
		return Caller{}, err
	}
	return internal.New(claim.Tenant, claim.PlatformSubject(), claim.Verified, claim.Permission, claim.Verifier, claim.Groups), nil
}

// tenantID is the format of a tenant id (00-decisions.md section 5.1). It admits none of what
// a store reads as more than one tenant.
var tenantID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,59}[a-z0-9])?$`)

// valid refuses a claim with no subject or no issuer, one with a permission of a role, and one whose tenant is missing, is no tenant id or
// is platform, the id under which the site keeps its own rows and which no tenant has
// (ADR-065 decision 3).
func (c Claim) valid() error {
	switch {
	case !tenantID.MatchString(c.Tenant) || c.Tenant == "platform":
		return fmt.Errorf("%w: %q is no tenant", ErrRejected, c.Tenant)
	case c.Subject == "":
		return fmt.Errorf("%w: the credential names no subject", ErrRejected)
	case c.Issuer == "" || strings.Contains(c.Issuer, "#"):
		return fmt.Errorf("%w: the verifier names no issuer of the subject", ErrRejected)
	case c.Permission != "" && !c.Permission.ByCredential():
		return fmt.Errorf("%w: the permission %q comes with a role and with no credential", ErrRejected, c.Permission)
	}
	return nil
}

type contextKey struct{}

// With returns ctx carrying c, for the handler of a request that Verify let in.
func With(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, contextKey{}, c)
}

// FromContext returns the caller carried by ctx; ok is false for none and for the zero one.
func FromContext(ctx context.Context) (c Caller, ok bool) {
	c, _ = ctx.Value(contextKey{}).(Caller)
	return c, c != (Caller{})
}
