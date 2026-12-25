// SPDX-License-Identifier: Apache-2.0

package trees

import (
	"context"
	"errors"
	"fmt"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// bound returns the bound keys. Each has the name of its process key with ".Bound" behind it.
func bound() []kernel.AnyKey {
	return []kernel.AnyKey{audit.Bound, blob.Bound, kv.Bound, secrets.Bound, sidecars.Bound, sql.Bound, tenants.Bound}
}

// tree is the tree of one tenant. Its host fiber hangs on the context of the directory that
// holds the tenant's scope, so the copies end with the directory, and gives each bound key a
// realm. In that realm one fiber provides six of the keys, and another, which needs sidecars,
// the seventh: a site may have no provider of sidecars.
type tree struct {
	h    tenants.Handle
	host *kernel.Fiber

	// Guarded by row.mu.
	realm *kernel.Context // of the activation of host that runs, nil while there is none
	views []*kernel.Fiber // what provides the bound keys in realm
	ready bool            // the entries were brought once
}

// plant mounts the host of the tree of h, on a context that may have ended by now.
func (r *row) plant(h tenants.Handle) (t *tree, err error) {
	at, err := r.roots.Tree(h)
	if err != nil {
		return nil, err
	}
	t = &tree{h: h}
	defer func() {
		if p := recover(); p != nil {
			t, err = nil, fmt.Errorf("%v: %w", p, kernel.ErrInactive)
		}
	}()
	t.host = at.Plugin(r.as(func(c *kernel.Context) error { return r.hosts(c, t) }), nil)
	r.m.hold(t.host)
	return t, nil
}

// hosts is the Apply of the host fiber. The kernel may start it again before this row has left,
// which its needs restart too: the tree is then of no use.
func (r *row) hosts(c *kernel.Context, t *tree) error {
	leave, ok := r.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	realm := c
	for _, k := range bound() {
		realm = realm.Isolate(k)
	}
	views := []*kernel.Fiber{
		realm.Plugin(r.as(func(c *kernel.Context) error { return provide(c, t.h) }), nil),
		realm.Plugin(r.as(func(c *kernel.Context) error {
			return sidecars.Bound.ProvideFor(c, func(caller *kernel.Context) sidecars.Sidecars { return sidecars.Bind(c, caller) })
		}, kernel.Need(sidecars.Key)), nil),
	}
	return c.Effect("tenant realm", func() (kernel.Disposer, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		t.realm, t.views = realm, views
		return func(context.Context) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			t.realm, t.views = nil, nil
			return nil
		}, nil
	})
}

// provide provides the views of the tenant of h. Each is of the row that asks for it, so the
// schema, the prefix and the scope stay those of that row.
func provide(c *kernel.Context, h tenants.Handle) error {
	return errors.Join(
		tenants.Bound.ProvideFor(c, func(caller *kernel.Context) tenants.BoundTenant {
			return tenants.Bind(c, caller, tenants.Key.Of(caller), h)
		}),
		sql.Bound.ProvideFor(c, func(caller *kernel.Context) sql.DB { return sql.Bind(c, sql.Key.Of(caller), h) }),
		kv.Bound.ProvideFor(c, func(caller *kernel.Context) kv.KV { return kv.Bind(c, kv.Key.Of(caller), h) }),
		blob.Bound.ProvideFor(c, func(caller *kernel.Context) blob.Blob { return blob.Bind(c, blob.Key.Of(caller), h) }),
		secrets.Bound.ProvideFor(c, func(caller *kernel.Context) secrets.Secrets { return secrets.Bind(c, secrets.Key.Of(caller), h) }),
		audit.Bound.ProvideFor(c, func(caller *kernel.Context) audit.Audit { return audit.Bind(c, audit.Key.Of(caller), h) }),
	)
}

func (t *tree) gone(ctx context.Context) bool {
	st, err := t.host.State(ctx)
	return st == kernel.Disposed || errors.Is(err, kernel.ErrExpired)
}

// settled waits until the bound keys of the tree are there, that of sidecars where the site has
// a provider of them.
func (r *row) settled(ctx context.Context, t *tree) error {
	if err := active(ctx, t.host); err != nil {
		return err
	}
	r.mu.Lock()
	views := t.views
	r.mu.Unlock()
	if len(views) == 0 {
		return kernel.ErrInactive
	}
	_ = views[1].Await(ctx)
	return active(ctx, views[0])
}

func active(ctx context.Context, f *kernel.Fiber) error {
	err := f.Await(ctx)
	st, serr := f.State(ctx)
	if err = errors.Join(err, serr, ctx.Err()); err == nil && st != kernel.Active {
		err = fmt.Errorf("a fiber of the tree is %s", st)
	}
	return err
}
