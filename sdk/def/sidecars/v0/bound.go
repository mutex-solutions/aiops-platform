// SPDX-License-Identifier: Apache-2.0

package sidecars

import "github.com/mutex-solutions/aiops-platform/sdk/kernel"

// Bound is the form of Key inside a tenant's tree, class P: aiops/tenant-trees alone provides
// it (ADR-065 decision 4). A row there declares kernel.NeedWith(Bound, Instances{name}).
var Bound = kernel.NewKey[Sidecars]("sidecars.Bound", 0, kernel.ProviderBound(), kernel.InterceptConfig[Instances]())

// Bind returns the view of caller, for the names that it declares with Bound. No call names a
// tenant, so the provider reads it as tenants.Scope of owner, the activation on the tree's
// context that needs Key and provides Bound; once it is released, Endpoint returns kernel.ErrInactive.
func Bind(owner, caller *kernel.Context) Sidecars {
	named := owner
	for _, names := range kernel.Intercepts[Instances](caller, Bound) {
		named = named.Intercept(Key, names)
	}
	return bound{owner, Key.Of(named)}
}

type bound struct {
	owner *kernel.Context
	inner Sidecars
}

func (b bound) Endpoint(name string) (Endpoint, error) {
	leave, ok := b.owner.Enter()
	if !ok {
		return Endpoint{}, kernel.ErrInactive
	}
	defer leave()
	return b.inner.Endpoint(name)
}

func (b bound) Report(name, attempt string) {
	if leave, ok := b.owner.Enter(); ok {
		defer leave()
		b.inner.Report(name, attempt)
	}
}
