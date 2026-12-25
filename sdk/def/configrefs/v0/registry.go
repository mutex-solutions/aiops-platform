// SPDX-License-Identifier: Apache-2.0

package configrefs

import (
	"context"
	"errors"
	"fmt"
	"sync"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Registry is the registry of one activation of a provider: what config-refs and the fake
// serve under ResolversKey, as a value with the methods of Resolvers alone, and what they
// resolve the references of the scheme secret with. Added at 0.2.
type Registry struct {
	act     *kernel.Context
	recheck func() error

	mu  sync.Mutex
	cur *registration // nil while the scheme is free
}

type registration struct {
	c       *kernel.Context
	resolve Resolve
}

var _ Resolvers = (*Registry)(nil)

// NewRegistry returns the registry of the activation of act. recheck runs after each
// registration, for the rows that wait for one.
func NewRegistry(act *kernel.Context, recheck func() error) *Registry {
	return &Registry{act: act, recheck: recheck}
}

// Register is Resolvers.Register. It matches kernel.ErrInactive once the activation of the
// provider or that of c has ended.
func (r *Registry) Register(c *kernel.Context, scheme string, resolve Resolve) error {
	leave, ok := r.act.Enter()
	if !ok {
		return fmt.Errorf("configrefs: Register after release: %w", kernel.ErrInactive)
	}
	defer leave()
	switch {
	case scheme != "secret":
		return fmt.Errorf("%w, and not %q", ErrScheme, scheme)
	case resolve == nil:
		return errors.New("configrefs: a nil resolver")
	}
	err := c.Effect("resolver of secret", func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.cur != nil {
			return nil, ErrSchemeTaken
		}
		r.cur = &registration{c, resolve}
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.cur = nil
			return nil
		}, nil
	})
	if err != nil {
		return err
	}
	return r.recheck() // r.mu is free: the check reads Ready
}

// current is the registration, nil for none.
func (r *Registry) current() *registration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// Ready reports whether a resolver is registered whose fiber is not unloading.
func (r *Registry) Ready() bool {
	cur := r.current()
	return cur != nil && cur.c.Std().Err() == nil
}

// Inventory is Resolvers.Inventory.
func (r *Registry) Inventory() []string {
	if r.current() == nil {
		return nil
	}
	return []string{"secret"}
}

// Resolve resolves ref, a reference of the scheme secret, with the registered resolver,
// under a lease of its fiber. Its error says why ref does not resolve and holds no value;
// the caller names the reference beside it. A reference that the launcher refused, and one
// that names no row, reach no resolver.
func (r *Registry) Resolve(ctx context.Context, ref launch.Ref) (v string, err error) {
	if ref.Refused != "" {
		return "", errors.New(ref.Refused)
	}
	if ref.Entry == (kernel.Entry{}) {
		return "", errors.New("the reference names no row")
	}
	errNone := errors.New("no resolver of `secret` is ACTIVE")
	cur := r.current()
	if cur == nil {
		return "", errNone
	}
	leave, ok := cur.c.Enter()
	if !ok {
		return "", errNone
	}
	defer leave()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(cur.c.Std(), cancel)() // the unload of the resolver waits for no store
	defer func() {
		if recover() != nil { // the value of the panic may hold the secret
			v, err = "", errors.New("the secret store failed: the resolver panicked")
		}
	}()
	ctx = tenants.With(ctx, ref.Tenant) // and never what the ctx of a caller carries
	switch v, err = cur.resolve(ctx, ref.Entry, ref.Origin, ref.Name); {
	case err != nil && cur.c.Std().Err() != nil: // the store is not at fault
		return "", errNone
	case errors.Is(err, ErrUnresolved):
		return "", errors.New("the row's scope holds no secret of that name")
	case err != nil:
		return "", fmt.Errorf("the secret store failed: %w", err)
	}
	return v, nil
}
