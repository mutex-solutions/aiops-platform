// SPDX-License-Identifier: Apache-2.0

package tenants

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The keys of the directory, each class P but RootsKey, which is PC (00-decisions.md section
// 4.1; added at 0.2; ADR-065 decision 2).
var (
	// Key serves the tenants of a site, provider-bound to aiops/tenant-directory. Its
	// intercept config is RowConfig, which plugin.Define alone writes.
	Key = kernel.NewKey[Tenants]("tenants", 0, kernel.ProviderBound(), kernel.InterceptConfig[RowConfig]())
	// AuthzKey serves the check of a permission, from the same row.
	AuthzKey = kernel.NewKey[Authz]("authz", 0, kernel.ProviderBound())
	// RootsKey serves the context of each tenant's tree, from the same row, to
	// aiops/tenant-trees alone (ADR-065 decision 4).
	RootsKey = kernel.NewKey[Roots]("tenantRoots", 0, kernel.ProviderBound(), kernel.ConsumerBound())
	// Bound is the form of Key inside a tenant's tree, where aiops/tenant-trees provides it.
	Bound = kernel.NewKey[BoundTenant]("tenants.Bound", 0, kernel.ProviderBound())
)

// Scope is the scope of a tenant's tree. The provider of Key is the only fiber that writes
// it, on the context that Roots returns, and every context below reads it.
var Scope = kernel.NewScope[Handle](Key)

// The refusals of the directory.
var (
	// ErrNotFound reports a handle of a tenant that the directory does not hold.
	ErrNotFound = errors.New("tenants: no such tenant")
	// ErrDenied is every refusal of Authz.Check.
	ErrDenied = errors.New("tenants: permission denied")
	// ErrBinding reports a binding or a platform user with no subject, or with a role that
	// is unknown or of the other kind.
	ErrBinding = errors.New("tenants: invalid binding")
	// ErrLast refuses to take the role of the last platform user back.
	ErrLast = errors.New("tenants: the last platform user stays: name another first")
)

// StatusActive is the status of a tenant that List returns.
const StatusActive = "active"

// Record is the record of a tenant (00-decisions.md section 5.1).
type Record struct{ ID, Plan, Status, Cohort, Pool, Cell string }

// Rate is the rate of a job class: PerMinute starts in each minute, and at most Burst at
// once. A PerMinute of 0 starts none.
type Rate struct{ PerMinute, Burst int }

// Limits is one version of the limits of a tenant. It gains a field with its reader.
type Limits struct {
	Version  int
	JobRates map[string]Rate // by job class; a class that is absent has the rate of the row config of the provider of jobs
	// ModelBudget is what the tenant may spend on models in a day, by the unit of the budget (llm.Unit):
	// runs, or millionths of a dollar. A unit that is absent has the amount of the row config of the
	// provider of llm, and 0 allows nothing.
	ModelBudget map[string]int64
	// Ingest is what the tenant may send of signals, by the name of the limit in the row config of
	// the provider of signals. A name that is absent has the amount of that config.
	Ingest map[string]int64
	// RunBudgets are the caps of the runs of agents, by "<pillar>/<kind>", and by "" those of the rest.
	RunBudgets map[string]RunBudget
}

// RunBudget is the caps of one run; harnesses.BudgetOf reads a 0 as its initial value.
type RunBudget struct {
	Steps, ToolCalls          int
	InputTokens, OutputTokens int64
	Deadline, WrapUp          time.Duration
}

// Tenants is what Key serves. The tenant of a call is the one of the handle in ctx and never
// an argument; a call that reads it returns ErrNoTenant for a ctx with none and ErrNotFound
// for a tenant that the directory does not hold. Once the provider's activation is released,
// every method returns kernel.ErrInactive and Enabled returns false. A value that a method
// returns is the caller's own copy.
//
// Both puts and deletes check the caller in ctx: BindingsWrite in the tenant for a binding,
// ManagePlatform for a platform user. A write without a caller is site config (ADR-073 decision 3).
type Tenants interface {
	// Record returns the record of the tenant.
	Record(ctx context.Context) (Record, error)
	// Limits returns the current limits of the tenant.
	Limits(ctx context.Context) (Limits, error)
	// List returns the ids of the active tenants, sorted. It needs no handle.
	List(ctx context.Context) ([]string, error)
	// Enabled reports whether row runs for the tenant. row is a composed id, or the entry of
	// a copy in a tree, which stands for its row (RowID). It is false with no handle and for
	// a tenant that the directory does not hold. A suspension changes no answer: what a
	// suspended tenant may not do is for who starts it to refuse. Where the provider cannot
	// read, and once it is released, it says what it read last, and true for a row that it
	// never read: a gate takes false for a listener that is turned off, and would answer more
	// loosely. The kernel releases a provider before the owner of the gate that needs it.
	Enabled(ctx context.Context, row string) bool
	// Switch is Enabled for a caller that true lets go on, as a Table: where the provider cannot
	// read, and once it is released, it returns the error and says nothing of the row.
	Switch(ctx context.Context, row string) (bool, error)
	// Overlay returns the tenant-writable fields that the tenant sets on row, as a parsed
	// config tree with no other field, each reference resolved in the tenant's scope; nil
	// for none, which is every row until S4b. row is as in Enabled. A plugin reads its
	// config with ConfigFor.
	Overlay(ctx context.Context, row string) (map[string]any, error)
	// Audience returns the audiences of a dispatch for the tenant, each to be dispatched
	// once: the rows of process scope, the rows under an installed artifact and the tenant's
	// tree (AudienceFor). A row that is not enabled for the tenant and the copy of an
	// artifact's row in another tenant's tree are in them, and the listener's side of a gate
	// drops both (ADR-065 decision 7).
	Audience(ctx context.Context) ([]kernel.Audience, error)
	// PutBinding gives b.Subject the role in the tenant; a binding that exists is no error.
	// The write, its audit row and its event commit together, here and in the other three.
	PutBinding(ctx context.Context, b Binding) error
	// DeleteBinding takes the role back; a binding that does not exist is no error.
	DeleteBinding(ctx context.Context, b Binding) error
	// Bindings returns the bindings of the tenant, sorted by subject, then role.
	Bindings(ctx context.Context) ([]Binding, error)
	// PutPlatformUser gives u.Subject a role over the platform. It needs no handle.
	PutPlatformUser(ctx context.Context, u PlatformUser) error
	// DeletePlatformUser takes the role back; one that does not exist is no error. The last
	// platform user stays, with ErrLast, since only a platform user names another: of two that
	// are removed at once, whoever asks, one stays. It needs no handle.
	DeletePlatformUser(ctx context.Context, u PlatformUser) error
	// PlatformUsers returns the platform users, sorted as Bindings. It needs no handle.
	PlatformUsers(ctx context.Context) ([]PlatformUser, error)
}

// Roots is what RootsKey serves. It is no method of Tenants, which every stateful plugin
// injects: the context is one of the directory's own activation, so its holder writes the
// scope of any tenant and reads each key that the directory injects, tenantMint among them.
type Roots interface {
	// Tree returns the context of the tenant of h that holds Scope: what its caller mounts
	// from it is in the tree of that tenant. It refuses as a method of Tenants does.
	Tree(h Handle) (*kernel.Context, error)
}

// Authz is what AuthzKey serves.
type Authz interface {
	// Check returns nil when a role of subject allows p, and an error that matches ErrDenied
	// otherwise: a role that the subject holds in the tenant of the handle in ctx or, for a
	// permission of the platform (Permission.Platform), its role as a platform user. It reads
	// the bindings at each call, and a role or a permission that it does not know denies, as
	// does a ctx with no handle for a permission in a tenant. An error that does not match
	// ErrDenied, kernel.ErrInactive after release among them, is no permission either.
	//
	// The site operator (identities.IsSiteOperator), where the caller in ctx is that and has the
	// subject, holds ManagePlugins and nothing else, whatever is bound to the subject (ADR-067
	// decision 9).
	//
	// A provider may give a subject roles by the groups of its issuer too: by those of the caller in
	// ctx where that is the subject, and by those that it saw last where ctx is of LastSeen (ADR-071).
	Check(ctx context.Context, subject string, p Permission) error
	// Roles returns the roles of the tenant of ctx by which Check answers for subject, sorted and
	// each once: none for a ctx with no handle and for the site operator (added at 0.3).
	Roles(ctx context.Context, subject string) ([]Role, error)
}

type lastSeen struct{}

// LastSeen returns ctx for the one Check of somebody who acts behind his request: the actor of a run,
// or who voted before. The groups that a provider of authz saw last of him count there for a while.
// It is for no context that a tool or a handler gets (added at 0.3; ADR-071 decision 6).
func LastSeen(ctx context.Context) context.Context { return context.WithValue(ctx, lastSeen{}, true) }

// OfLastSeen reports to a provider of authz whether ctx is one of LastSeen.
func OfLastSeen(ctx context.Context) bool { return ctx.Value(lastSeen{}) != nil }

// BoundTenant is the view of one tenant inside its tree. It takes no tenant, and a handle in
// the ctx of a call changes nothing.
type BoundTenant interface {
	// Ctx returns the context for a call of a key that has no bound form: it carries the
	// handle of the tree and ends with the activation of the caller of Bound.Of.
	Ctx() context.Context
	Record(ctx context.Context) (Record, error)
	Limits(ctx context.Context) (Limits, error)
}

// Bind returns the view of the tenant of h that caller gets, on the directory t. Once owner,
// the activation that provides Bound, is released, its calls return kernel.ErrInactive.
func Bind(owner, caller *kernel.Context, t Tenants, h Handle) BoundTenant {
	return bound{owner: owner, ctx: With(caller.Std(), h), t: t, h: h}
}

type bound struct {
	owner *kernel.Context
	ctx   context.Context
	t     Tenants
	h     Handle
}

func (b bound) Ctx() context.Context { return b.ctx }

func (b bound) Record(ctx context.Context) (Record, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return Record{}, kernel.ErrInactive
	}
	defer leave()
	return b.t.Record(With(ctx, b.h))
}

func (b bound) Limits(ctx context.Context) (Limits, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return Limits{}, kernel.ErrInactive
	}
	defer leave()
	return b.t.Limits(With(ctx, b.h))
}

// AudienceFor builds what Tenants.Audience returns for the tenant of h, on the context of
// the provider of Key: the kernel refuses any other with kernel.ErrScope.
func AudienceFor(owner *kernel.Context, r composition.Reader, h Handle) ([]kernel.Audience, error) {
	if h.Tenant() == "" {
		return nil, ErrNoTenant
	}
	tree, err := Scope.Audience(owner, func(of Handle) bool { return of == h })
	if err != nil {
		return nil, err
	}
	return []kernel.Audience{kernel.Unscoped, r.Artifacts(), tree}, nil
}

// RowID returns the composed id of the row that an entry of the loader stands for: the entry
// of a copy in a tree is "@<tenant>/<row id>", and that of any other row is its id (ADR-065
// decision 5).
func RowID(entry string) string {
	if strings.HasPrefix(entry, "@") {
		_, entry, _ = strings.Cut(entry, "/")
	}
	return entry
}

// invalid is the refusal of a binding or a platform user.
func invalid(subject string, r Role) error {
	return fmt.Errorf("%w: subject %q, role %q", ErrBinding, subject, r)
}
