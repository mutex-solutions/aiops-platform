// SPDX-License-Identifier: Apache-2.0

// Package tenantstest is the test-distribution provider of tenants, authz and tenantRoots, for
// the compositions that run a dispatcher of contributions with no database, where
// tenant-directory cannot be. The tenants are those of its config, and it keeps what is written
// in memory for one activation. It is written apart from the fake of the definition, since the
// gate refuses every row of a binary that links a fake (ADR-060 decision 58).
package tenantstest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/tenants-test"

// Config is the row config.
type Config struct {
	Tenants   []string `json:"tenants"`   // the active tenants
	Suspended []string `json:"suspended"` // and those that are not
}

// Plugin is the test provider.
var Plugin = provider(func(*store) {})

// provider is the plugin, whose activation hands its store to opened.
func provider(opened func(*store)) kernel.Plugin {
	return plugin.Define(plugin.Spec[Config]{
		ID:       ID,
		Inject:   []kernel.Dep{kernel.Need(composition.Key)},
		Provides: []kernel.AnyKey{tenants.Key, tenants.AuthzKey, tenants.RootsKey},
		Apply: func(c *kernel.Context, cfg *Config) error {
			s := &store{act: c, rows: composition.Key.Of(c), status: map[string]string{}, bound: map[string][]tenants.Binding{}, off: map[string]bool{}}
			for _, id := range cfg.Tenants {
				s.status[id] = tenants.StatusActive
			}
			for _, id := range cfg.Suspended {
				s.status[id] = "suspended"
			}
			opened(s)
			return errors.Join(tenants.Key.Provide(c, directory{s}), tenants.AuthzKey.Provide(c, authz{s}), tenants.RootsKey.Provide(c, roots{s}))
		},
	})
}

type store struct {
	act  *kernel.Context
	rows composition.Reader

	mu     sync.Mutex
	status map[string]string // by tenant
	bound  map[string][]tenants.Binding
	users  []tenants.PlatformUser
	off    map[string]bool // "<tenant> <row>"
	broken bool
}

// of runs fn with the lock held, for the tenant of ctx.
func (s *store) of(ctx context.Context, fn func(tenant string) error) error {
	return s.locked(func() error {
		h, _ := tenants.FromContext(ctx)
		switch _, ok := s.status[h.Tenant()]; {
		case h.Tenant() == "":
			return tenants.ErrNoTenant
		case s.broken:
			return errors.New("tenants-test: broken")
		case !ok:
			return fmt.Errorf("%w: %q", tenants.ErrNotFound, h.Tenant())
		}
		return fn(h.Tenant())
	})
}

func (s *store) locked(fn func() error) error {
	leave, ok := s.act.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn()
}

func there(string) error { return nil }

type directory struct{ s *store }

func (d directory) Record(ctx context.Context) (r tenants.Record, err error) {
	return r, d.s.of(ctx, func(id string) error {
		r = tenants.Record{ID: id, Plan: "standard", Status: d.s.status[id], Cohort: "stable", Pool: "shared", Cell: "default"}
		return nil
	})
}

func (d directory) Limits(ctx context.Context) (tenants.Limits, error) {
	return tenants.Limits{Version: 1}, d.s.of(ctx, there)
}

func (d directory) List(context.Context) (ids []string, err error) {
	err = d.s.locked(func() error {
		for id, status := range d.s.status {
			if status == tenants.StatusActive {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return nil
	})
	return ids, err
}

func (d directory) Enabled(ctx context.Context, row string) bool {
	h, _ := tenants.FromContext(ctx)
	err := d.s.of(ctx, there)
	if h.Tenant() == "" || errors.Is(err, tenants.ErrNotFound) {
		return false
	}
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	return !d.s.off[h.Tenant()+" "+tenants.RowID(row)]
}

func (d directory) Switch(ctx context.Context, row string) (on bool, err error) {
	err = d.s.of(ctx, func(id string) error { on = !d.s.off[id+" "+tenants.RowID(row)]; return nil })
	return on, err
}

func (d directory) Overlay(ctx context.Context, _ string) (map[string]any, error) {
	return nil, d.s.of(ctx, there)
}

func (d directory) Audience(ctx context.Context) ([]kernel.Audience, error) {
	if err := d.s.of(ctx, there); err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	return tenants.AudienceFor(d.s.act, d.s.rows, h)
}

func (d directory) PutBinding(ctx context.Context, b tenants.Binding) error {
	return d.s.of(ctx, func(id string) error {
		if err := d.checkWrite(ctx, tenants.BindingsWrite); err != nil {
			return err
		}
		if err := b.Validate(); err != nil {
			return err
		}
		if !slices.Contains(d.s.bound[id], b) {
			d.s.bound[id] = append(d.s.bound[id], b)
		}
		return nil
	})
}

func (d directory) DeleteBinding(ctx context.Context, b tenants.Binding) error {
	return d.s.of(ctx, func(id string) error {
		if err := d.checkWrite(ctx, tenants.BindingsWrite); err != nil {
			return err
		}
		d.s.bound[id] = slices.DeleteFunc(d.s.bound[id], func(o tenants.Binding) bool { return o == b })
		return nil
	})
}

func (d directory) Bindings(ctx context.Context) (out []tenants.Binding, err error) {
	return out, d.s.of(ctx, func(id string) error {
		out = slices.SortedFunc(slices.Values(d.s.bound[id]), func(a, b tenants.Binding) int {
			return cmp.Or(cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Role, b.Role))
		})
		return nil
	})
}

func (d directory) PutPlatformUser(ctx context.Context, u tenants.PlatformUser) error {
	return d.s.locked(func() error {
		if err := d.checkWrite(ctx, tenants.ManagePlatform); err != nil {
			return err
		}
		if err := u.Validate(); err != nil {
			return err
		}
		if !slices.Contains(d.s.users, u) {
			d.s.users = append(d.s.users, u)
		}
		return nil
	})
}

func (d directory) DeletePlatformUser(ctx context.Context, u tenants.PlatformUser) error {
	return d.s.locked(func() error {
		if err := d.checkWrite(ctx, tenants.ManagePlatform); err != nil {
			return err
		}
		if slices.Contains(d.s.users, u) && len(d.s.users) == 1 {
			return tenants.ErrLast
		}
		d.s.users = slices.DeleteFunc(d.s.users, func(o tenants.PlatformUser) bool { return o == u })
		return nil
	})
}

func (d directory) PlatformUsers(context.Context) (out []tenants.PlatformUser, err error) {
	return out, d.s.locked(func() error {
		out = slices.SortedFunc(slices.Values(d.s.users), func(a, b tenants.PlatformUser) int { return cmp.Compare(a.Subject, b.Subject) })
		return nil
	})
}

type roots struct{ s *store }

func (r roots) Tree(h tenants.Handle) (*kernel.Context, error) {
	if err := r.s.of(tenants.With(r.s.act.Std(), h), there); err != nil {
		return nil, err
	}
	return tenants.Scope.With(r.s.act, h)
}

type authz struct{ s *store }

func (a authz) Roles(ctx context.Context, subject string) (out []tenants.Role, err error) {
	h, _ := tenants.FromContext(ctx)
	who, _ := identities.FromContext(ctx)
	err = a.s.locked(func() error {
		for _, b := range a.s.bound[h.Tenant()] {
			if b.Subject == subject && !(identities.IsSiteOperator(who) && who.Subject() == subject) {
				out = append(out, b.Role)
			}
		}
		slices.Sort(out)
		return nil
	})
	return out, err
}

func (d directory) checkWrite(ctx context.Context, p tenants.Permission) error {
	if who, ok := identities.FromContext(ctx); ok {
		return d.s.check(ctx, who.Subject(), p)
	}
	return nil
}

func (a authz) Check(ctx context.Context, subject string, p tenants.Permission) error {
	return a.s.locked(func() error { return a.s.check(ctx, subject, p) })
}

func (s *store) check(ctx context.Context, subject string, p tenants.Permission) error {
	h, _ := tenants.FromContext(ctx)
	if who, _ := identities.FromContext(ctx); identities.IsSiteOperator(who) && who.Subject() == subject {
		if p == tenants.ManagePlugins {
			return nil
		}
	} else if s.broken {
		return errors.New("tenants-test: broken")
	} else if p.Platform() {
		if slices.ContainsFunc(s.users, func(u tenants.PlatformUser) bool { return u.Subject == subject && u.Role.Allows(p) }) {
			return nil
		}
	} else if slices.ContainsFunc(s.bound[h.Tenant()], func(b tenants.Binding) bool { return b.Subject == subject && b.Role.Allows(p) }) {
		return nil
	}
	return fmt.Errorf("%w: %s", tenants.ErrDenied, p)
}
