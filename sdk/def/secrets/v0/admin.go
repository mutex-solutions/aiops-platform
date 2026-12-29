// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"context"
	"errors"
	"regexp"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// AdminKey is the secretsAdmin key, class PC: the row that provides Key provides it, and the
// distribution lists aiops/admin-api alone as its consumer (ADR-065 decision 14).
var AdminKey = kernel.NewKey[Admin]("secretsAdmin", 0, kernel.ProviderBound(), kernel.ConsumerBound())

// ErrScopeRequired refuses a scope that CheckScope refuses.
var ErrScopeRequired = errors.New("secrets: a scope is the id of a plugin or of an installed artifact, <publisher>/<name>")

// Admin is the operator's write of a secret. It alone names a scope, in which the rows of
// that scope read the secret with Get. The scope need not have a row yet: a row whose config
// refers to a secret loads once the secret is there. The tenant is that of the handle in ctx.
// Put and Delete check the caller in ctx for secrets.write in that tenant. A write without a
// caller is site config (ADR-073 decision 3). Neither rule changes a row's own Secrets view.
// No method returns a value, and no error holds one. Every method returns kernel.ErrInactive
// once the provider is released.
type Admin interface {
	// Put stores a copy of value under name in the scope, as Secrets.Put does in the own one. A
	// provider that knows the tenants of the site refuses any other with tenants.ErrNotFound.
	Put(ctx context.Context, scope, name string, value []byte) error
	// Delete removes the secret. One that is not there is no error.
	Delete(ctx context.Context, scope, name string) error
	// Names returns the names that the scope holds for the tenant, sorted, and none for a scope
	// that holds nothing.
	Names(ctx context.Context, scope string) ([]string, error)
}

var scopeForm = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*/[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// CheckScope is the rule of a scope, which every provider applies: ErrScopeRequired or nil.
func CheckScope(scope string) error {
	if len(scope) > maxName || !scopeForm.MatchString(scope) {
		return ErrScopeRequired
	}
	return nil
}
