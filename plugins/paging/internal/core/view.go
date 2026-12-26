// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// view is what the row serves: the methods of oncallproviders.Registry and no other.
type view struct{ r *row }

func (v view) Register(c *kernel.Context, name string, p oncallproviders.Provider) error {
	if p == nil {
		return oncallproviders.ErrProvider
	}
	return c.Effect(oncallproviders.Label(name), func() (kernel.Disposer, error) { return v.r.table.Add(c, name, p) })
}

func (v view) Inventory() []oncallproviders.Registration { return v.r.table.Inventory() }

func (v view) Providers(ctx context.Context) (out []string, err error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	if err := v.r.trees(ctx); err != nil {
		return nil, err
	}
	for _, e := range v.r.table.All(ctx) {
		out = append(out, e.Name)
	}
	return out, nil
}

func (v view) Bindings(ctx context.Context) ([]oncallproviders.Binding, error) {
	return v.r.bindings(ctx)
}

func (v view) Bind(ctx context.Context, by identities.Caller, b oncallproviders.Binding) error {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	who, err := oncallproviders.Who(tenantOf(ctx), by)
	if err == nil {
		b, err = b.Check()
	}
	if err == nil {
		err = v.r.trees(ctx)
	}
	if err == nil {
		// One that is not ready is there.
		if _, err = v.r.table.Lookup(ctx, b.Provider); errors.Is(err, tenants.ErrNotMounted) {
			err = nil
		}
	}
	if err != nil {
		return err
	}
	return v.r.in(ctx, func(u *unit) error {
		list, err := u.bindings()
		if err != nil {
			return err
		}
		if len(list) >= most {
			return fmt.Errorf("%w: a tenant has %d of them at most", oncallproviders.ErrBinding, most-1)
		}
		_, err = exec(u, putBinding, bindingRow{b.Match, b.Provider, b.Policy, b.MinPriority, who, u.now})
		return err
	})
}

func (v view) Unbind(ctx context.Context, by identities.Caller, match string) error {
	return v.r.in(ctx, func(u *unit) error {
		if _, err := oncallproviders.Who(tenantOf(ctx), by); err != nil {
			return err
		}
		if _, _, err := absent(exec(u, dropBinding, ofMatch{match})); err != nil {
			return err
		}
		if len(whoKey+match) > 512 {
			return nil // no binding has one that long
		}
		return v.r.kv.DeleteTx(u.tx, whoKey+match)
	})
}

func (v view) WhoIsOnCall(ctx context.Context) (out []oncallproviders.Duty, err error) {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	list, err := v.r.bindings(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range list {
		d := oncallproviders.Duty{Binding: b}
		raw, there, err := v.r.kv.Get(ctx, whoKey+b.Match)
		if err != nil {
			return nil, err
		}
		if there {
			var x duty
			if err := json.Unmarshal(raw, &x); err != nil {
				return nil, fmt.Errorf("paging: who is on call does not read: %w", err)
			}
			if x.Provider == b.Provider && x.Policy == b.Policy { // of the binding as it is now
				d.OnCall, d.At, d.Known = x.OnCall, x.At, v.r.now().Sub(x.At) <= oncallproviders.Stale
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func (v view) Page(ctx context.Context, by identities.Caller, incident string) error {
	leave, err := v.r.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	if _, err := oncallproviders.Who(tenantOf(ctx), by); err != nil {
		return err
	}
	cases := v.r.cases.Load()
	if cases == nil {
		return fmt.Errorf("paging: the incidents are away: %w", errAway)
	}
	in, err := (*cases).Get(ctx, incident)
	if err == nil && in.State.Ended() {
		err = incidents.ErrState
	}
	if err != nil {
		return err
	}
	pages, err := v.Pages(ctx, in.ID)
	if err != nil || len(pages) > 0 {
		return err
	}
	list, err := v.r.bindings(ctx)
	if err != nil {
		return err
	}
	b, bound := oncallproviders.For(list, in.Key)
	if err := v.r.usable(ctx, b, bound); err != nil {
		return err
	}
	return v.r.in(ctx, func(u *unit) error { return u.leaves(kindPage, in.ID, patient, ask{in.ID}) })
}

func (v view) Ack(ctx context.Context, by identities.Caller, via oncallproviders.Via, incident string) error {
	return v.r.in(ctx, func(u *unit) error {
		who, err := oncallproviders.Who(tenantOf(ctx), by)
		if err != nil {
			return err
		}
		pages, err := sql.ExecList(ctx, u.tx, listPages, ofIncident{incident})
		if err != nil {
			return err
		}
		open := false
		for _, p := range pages {
			p, err := exec(u, holdPage, pageHeld{p.Incident, p.Provider, u.now})
			if err != nil {
				return err
			}
			switch oncallproviders.Status(p.Status) {
			case oncallproviders.Resolved, oncallproviders.Failed:
				continue
			case oncallproviders.Acked:
				open = true
				continue
			}
			open = true
			if err := u.acks(&p, who, via); err != nil {
				return err
			}
			if err := u.owes(&p, owesAck); err != nil {
				return err
			}
		}
		if !open {
			return oncallproviders.ErrNoPage
		}
		return nil
	})
}

func (v view) Pages(ctx context.Context, incident string) (out []oncallproviders.Page, err error) {
	err = v.r.in(ctx, func(u *unit) error {
		pages, err := sql.ExecList(ctx, u.tx, listPages, ofIncident{incident})
		for _, p := range pages {
			out = append(out, p.page())
		}
		return err
	})
	return out, err
}

func (v view) Watch(ctx context.Context) (out oncallproviders.Watch, err error) {
	err = v.r.in(ctx, func(u *unit) error {
		w, _, err := absent(exec(u, getWatch, ofID{watchID}))
		out = w.watch()
		return err
	})
	return out, err
}
