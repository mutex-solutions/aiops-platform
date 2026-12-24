// SPDX-License-Identifier: Apache-2.0

package configrefs

import (
	"context"
	"errors"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the dry run, class P: provider-bound to config-refs, the row that resolves
// references (ADR-059 decision 16). A consumer is open.
var Key = kernel.NewKey[DryRun]("configRefsDryRun", 0, kernel.ProviderBound())

// ErrUnresolved matches the error of a reference that does not resolve, the failure
// "a reference does not resolve" of the failure matrix (08-profiles-roadmap-adrs.md
// §1.6), whose diagnostic is "invalid config".
var ErrUnresolved = errors.New("reference does not resolve")

// DryRun checks the references of a config tree.
type DryRun interface {
	// Check reports whether every reference of config resolves now, as the provider
	// would resolve it for an activation. config is a parsed tree as launch.Row.Config
	// holds it, each reference a launch.Ref; one of the scheme secret carries the row whose
	// scope it resolves in, and without a resolver registered it does not resolve (from
	// 0.2). When one does not resolve, Check returns an
	// error that matches ErrUnresolved and says which reference failed and why. When
	// each one resolves and decode is not nil, Check calls decode with the resolved
	// tree, as the row's plugin would receive it, and returns its error: the row's own
	// Decode, which the mount of the row runs on the same tree, so the error is the one
	// that mount would report ("Config fails schema or Validate",
	// 08-profiles-roadmap-adrs.md §1.6). The resolved tree never leaves the call. Check
	// itself never returns or names a value it read.
	Check(ctx context.Context, config any, decode func(resolved any) error) error
}

// ResolversKey is the registry of config-refs through which a resolver of the scheme
// "secret" registers, class PC: provider-bound to config-refs, and consumer-bound to the
// plugins that the bindings of the distribution list, whose resolvers answer for the
// secrets of every row (ADR-064 decision 38). Added at 0.2.
var ResolversKey = kernel.NewKey[Resolvers]("configRefsResolvers", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// ErrScheme and ErrSchemeTaken are the refusals of Resolvers.Register.
var (
	ErrScheme      = errors.New("configrefs: only the scheme `secret` takes a resolver")
	ErrSchemeTaken = errors.New("configrefs: the scheme has a resolver")
)

// Resolve returns the value of the reference name in the scope of the row that entry and
// origin name: its module-table entry and the plugin id of its installed artifact, ""
// for none. Both are the launcher's own (launch.Ref). A name that the scope does not hold
// is an error that matches ErrUnresolved, and any other error says that the store of the
// values failed. No error holds a value. ctx is that of the caller: a load of the row, or
// the dry run. The handle that it carries is that of the reference (launch.Ref.Tenant): the
// tenant of the tree that the row is in, and the zero handle for a row of process scope.
type Resolve func(ctx context.Context, entry kernel.Entry, origin, name string) (string, error)

// Resolvers takes the resolvers of the schemes that config-refs does not resolve itself.
type Resolvers interface {
	// Register makes r the resolver of scheme as an effect of the fiber of c, and lets
	// the rows that wait for one load. r must answer from this call on, so a plugin
	// registers once the rest of its Apply is done. r is called from any goroutine.
	// The scheme must be "secret" (ErrScheme) and have no resolver (ErrSchemeTaken).
	Register(c *kernel.Context, scheme string, r Resolve) error
	// Inventory names the schemes that have a resolver now.
	Inventory() []string
}
