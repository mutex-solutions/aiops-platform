// SPDX-License-Identifier: Apache-2.0

package directory

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func (r *row) enter() (leave func(), err error) {
	leave, ok := r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("tenant-directory after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

// of runs fn in a transaction of the tenant of ctx, with its record.
func (r *row) of(ctx context.Context, fn func(sql.Tx, record) error) error {
	return r.in(ctx, func(tx sql.Tx) error {
		t, err := recordOf(ctx, tx)
		if err != nil {
			return err
		}
		return fn(tx, t)
	})
}

// change runs fn with tell in a transaction of the tenant of ctx. It looks for the record once it
// has the turn: a writer that waited for the one that removes the tenant would else go on.
func (r *row) change(ctx context.Context, fn func(*writes) error) error {
	return r.in(ctx, func(tx sql.Tx) error {
		return r.tell(ctx, tx, func(w *writes) error {
			if _, err := recordOf(ctx, tx); err != nil {
				return err
			}
			return fn(w)
		})
	})
}

// recordOf returns the record of the tenant of tx, or tenants.ErrNotFound.
func recordOf(ctx context.Context, tx sql.Tx) (record, error) {
	held, err := sql.ExecList(ctx, tx, getTenant, none{})
	if err != nil {
		return record{}, err
	}
	if len(held) == 0 {
		h, _ := tenants.FromContext(ctx)
		return record{}, fmt.Errorf("%w: %q", tenants.ErrNotFound, h.Tenant())
	}
	return held[0], nil
}

// in runs fn in a transaction of the tenant of ctx.
func (r *row) in(ctx context.Context, fn func(sql.Tx) error) error {
	leave, err := r.enter()
	if err != nil {
		return err
	}
	defer leave()
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return tenants.ErrNoTenant
	}
	return r.db.InTx(ctx, fn)
}

// ofPlatform runs fn in a transaction of the reserved id, whatever handle ctx has.
func (r *row) ofPlatform(ctx context.Context, fn func(context.Context, sql.Tx) error) error {
	leave, err := r.enter()
	if err != nil {
		return err
	}
	defer leave()
	ctx = r.asPlatform(ctx)
	return r.db.InTx(ctx, func(tx sql.Tx) error { return fn(ctx, tx) })
}

type view struct{ r *row }

func (d view) Record(ctx context.Context) (out tenants.Record, err error) {
	h, _ := tenants.FromContext(ctx)
	err = d.r.of(ctx, func(_ sql.Tx, t record) error {
		out = tenants.Record{ID: h.Tenant(), Plan: t.Plan, Status: t.Status, Cohort: t.Cohort, Pool: t.Pool, Cell: t.Cell}
		return nil
	})
	return out, err
}

func (d view) Limits(ctx context.Context) (out tenants.Limits, err error) {
	err = d.r.of(ctx, func(tx sql.Tx, _ record) error {
		held, err := sql.ExecList(ctx, tx, getLimits, none{})
		if err != nil || len(held) == 0 {
			return err
		}
		doc, err := held[0].read()
		if err != nil {
			return err
		}
		out = tenants.Limits{Version: int(held[0].Version), JobRates: map[string]tenants.Rate{}, ModelBudget: doc.ModelBudget, Ingest: doc.Ingest}
		for class, n := range doc.JobRates {
			// A bucket of jobs holds what may start in one minute, and no more at once.
			out.JobRates[class] = tenants.Rate{PerMinute: n, Burst: n}
		}
		for of, b := range doc.RunBudgets {
			if out.RunBudgets == nil {
				out.RunBudgets = map[string]tenants.RunBudget{}
			}
			out.RunBudgets[strings.TrimPrefix(of, "default")] = tenants.RunBudget(b)
		}
		return nil
	})
	return out, err
}

func (l limitsRow) read() (doc Limits, err error) {
	if err := json.Unmarshal([]byte(l.Doc), &doc); err != nil {
		return doc, fmt.Errorf("tenant-directory: the limits of version %d: %w", l.Version, err)
	}
	return doc, nil
}

func (d view) List(ctx context.Context) (ids []string, err error) {
	err = d.r.ofPlatform(ctx, func(ctx context.Context, tx sql.Tx) error {
		ids, err = index(ctx, tx, tenants.StatusActive)
		return err
	})
	return ids, err
}

// index returns the ids of the tenants with the status, "" for any, sorted.
func index(ctx context.Context, tx sql.Tx, status string) (ids []string, err error) {
	for after := ""; ; {
		page, err := sql.ExecList(ctx, tx, listIndex, ofID{after})
		if err != nil {
			return nil, err
		}
		for _, t := range page {
			if status == "" || t.Status == status {
				ids = append(ids, t.ID)
			}
		}
		if len(page) < pageSize {
			slices.Sort(ids) // the order of the database is that of its collation
			return ids, nil
		}
		after = page[len(page)-1].ID
	}
}

// Enabled reads the overlay of the tenant, which has no row for what nobody turned off.
//
// ponytail: a transaction at each call. Keep the answers of a tenant, and drop them on an event
// of its overlay, once a gate on a hot path asks too often (S4b).
func (d view) Enabled(ctx context.Context, entry string) bool {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return false
	}
	at := ofTenant{h.Tenant(), tenants.RowID(entry)}
	on, err := d.Switch(ctx, entry)
	d.r.mu.Lock()
	defer d.r.mu.Unlock()
	if err != nil && !errors.Is(err, tenants.ErrNotFound) {
		return !d.r.off[at]
	}
	if on {
		delete(d.r.off, at)
	} else {
		d.r.off[at] = true
	}
	return on
}

func (d view) Switch(ctx context.Context, entry string) (on bool, err error) {
	err = d.r.of(ctx, func(tx sql.Tx, _ record) error {
		o, err := sql.Exec(ctx, tx, getOverlay, ofRow{tenants.RowID(entry)})
		there, err := absent(err)
		on = !there || o.Enabled
		return err
	})
	return on && err == nil, err
}

// Overlay has the fields of no row until S4b, whose saga writes them.
func (d view) Overlay(ctx context.Context, _ string) (map[string]any, error) {
	return nil, d.r.of(ctx, func(sql.Tx, record) error { return nil })
}

func (d view) Audience(ctx context.Context) ([]kernel.Audience, error) {
	if err := d.r.of(ctx, func(sql.Tx, record) error { return nil }); err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(ctx)
	return tenants.AudienceFor(d.r.act, d.r.rows, h)
}

type roots struct{ r *row }

func (t roots) Tree(h tenants.Handle) (*kernel.Context, error) {
	if err := t.r.of(tenants.With(t.r.act.Std(), h), func(sql.Tx, record) error { return nil }); err != nil {
		return nil, err
	}
	return tenants.Scope.With(t.r.act, h)
}

func (d view) PutBinding(ctx context.Context, b tenants.Binding) error {
	return d.r.change(ctx, func(w *writes) error {
		if err := d.r.may(ctx, w, tenants.BindingsWrite); err != nil {
			return err
		}
		if err := b.Validate(); err != nil {
			return err
		}
		return bind(ctx, w, b)
	})
}

func bind(ctx context.Context, w *writes, b tenants.Binding) error {
	g := grant{b.Subject, string(b.Role)}
	_, err := sql.Exec(ctx, w.tx, getBinding, g)
	if there, err := absent(err); err != nil || there {
		return err
	}
	if _, err := sql.Exec(ctx, w.tx, putBinding, granted{g.Subject, g.Role, time.Now().UTC()}); err != nil {
		return err
	}
	w.said("tenant_binding.added", g.Subject, map[string]string{"role": g.Role})
	return nil
}

func (d view) DeleteBinding(ctx context.Context, b tenants.Binding) error {
	return d.r.change(ctx, func(w *writes) error {
		if err := d.r.may(ctx, w, tenants.BindingsWrite); err != nil {
			return err
		}
		return unbind(ctx, w, grant{b.Subject, string(b.Role)})
	})
}

func unbind(ctx context.Context, w *writes, g grant) error {
	_, err := sql.Exec(ctx, w.tx, dropBinding, g)
	if there, err := absent(err); err != nil || !there {
		return err
	}
	w.said("tenant_binding.removed", g.Subject, map[string]string{"role": g.Role})
	return nil
}

func (d view) Bindings(ctx context.Context) (out []tenants.Binding, err error) {
	err = d.r.of(ctx, func(tx sql.Tx, _ record) error {
		held, err := grants(ctx, tx, listBindings, none{})
		for _, g := range held {
			out = append(out, tenants.Binding{Subject: g.Subject, Role: tenants.Role(g.Role)})
		}
		return err
	})
	return out, err
}

func (d view) PutPlatformUser(ctx context.Context, u tenants.PlatformUser) error {
	return d.r.writePlatform(ctx, func(ctx context.Context, w *writes) error {
		if err := d.r.may(ctx, w, tenants.ManagePlatform); err != nil {
			return err
		}
		if err := u.Validate(); err != nil {
			return err
		}
		return admit(ctx, w, u)
	})
}

// DeletePlatformUser looks for another one in the turn of the platform, so of two at once one stays.
func (d view) DeletePlatformUser(ctx context.Context, u tenants.PlatformUser) error {
	return d.r.writePlatform(ctx, func(ctx context.Context, w *writes) error {
		if err := d.r.may(ctx, w, tenants.ManagePlatform); err != nil {
			return err
		}
		return expel(ctx, w, grant{u.Subject, string(u.Role)})
	})
}

func expel(ctx context.Context, w *writes, g grant) error {
	held, err := grants(ctx, w.tx, listUsers, none{})
	if err != nil || !slices.Contains(held, g) {
		return err
	}
	if len(held) == 1 {
		return tenants.ErrLast
	}
	if _, err := sql.Exec(ctx, w.tx, dropUser, g); err != nil {
		return err
	}
	w.said("platform_user.removed", g.Subject, map[string]string{"role": g.Role})
	return nil
}

func admit(ctx context.Context, w *writes, u tenants.PlatformUser) error {
	g := grant{u.Subject, string(u.Role)}
	_, err := sql.Exec(ctx, w.tx, getUser, g)
	if there, err := absent(err); err != nil || there {
		return err
	}
	if _, err := sql.Exec(ctx, w.tx, putUser, granted{g.Subject, g.Role, time.Now().UTC()}); err != nil {
		return err
	}
	w.said("platform_user.added", g.Subject, map[string]string{"role": g.Role})
	return nil
}

func (d view) PlatformUsers(ctx context.Context) (out []tenants.PlatformUser, err error) {
	err = d.r.ofPlatform(ctx, func(ctx context.Context, tx sql.Tx) error {
		held, err := grants(ctx, tx, listUsers, none{})
		for _, g := range held {
			out = append(out, tenants.PlatformUser{Subject: g.Subject, Role: tenants.Role(g.Role)})
		}
		return err
	})
	return out, err
}

// grants runs op and sorts what it returns.
func grants[In any](ctx context.Context, tx sql.Tx, op sql.Operation[In, grant], in In) ([]grant, error) {
	held, err := sql.ExecList(ctx, tx, op, in)
	if err != nil {
		return nil, err
	}
	if len(held) > grantsMax {
		return nil, fmt.Errorf("tenant-directory: more than %d roles to read", grantsMax)
	}
	slices.SortFunc(held, func(a, b grant) int { return cmp.Or(cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Role, b.Role)) })
	return held, nil
}

type authz struct{ r *row }

// may refuses the caller in ctx who lacks p, by what holds in the turn of the write: a role may have been taken back
// while it waited. A role by group counts as it does for Check. No caller is the config of the site (ADR-073
// decision 3).
func (r *row) may(ctx context.Context, w *writes, p tenants.Permission) error {
	who, ok := identities.FromContext(ctx)
	if !ok {
		return nil
	}
	if identities.IsSiteOperator(who) { // its one permission is ManagePlugins
		return allows(nil, p)
	}
	if p.Platform() {
		users, err := grants(ctx, w.tx, usersOf, ofSubject{who.Subject()})
		if err != nil {
			return err
		}
		return allows(named(users), p)
	}
	_, held, now, err := r.rolesIn(ctx, w.tx, who.Subject())
	if err == nil && now != nil {
		err = w.keep(ctx, *now)
	}
	if err != nil {
		return err
	}
	return allows(held, p)
}

// Check reads the roles of subject at each call, so a role that was taken back stops at the next.
func (a authz) Check(ctx context.Context, subject string, p tenants.Permission) (err error) {
	defer func(ctx context.Context) {
		outcome := "granted"
		if errors.Is(err, tenants.ErrDenied) {
			outcome = "denied"
		} else if err != nil {
			outcome = "error"
		}
		a.r.checks.Record(ctx, 1, outcome)
	}(ctx)
	leave, err := a.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if who, _ := identities.FromContext(ctx); identities.IsSiteOperator(who) && who.Subject() == subject {
		if p == tenants.ManagePlugins { // no role or tenant is needed on first start
			return nil
		}
		return fmt.Errorf("%w: %s", tenants.ErrDenied, p)
	}
	var held []tenants.Role
	if p.Platform() { // by who is named for it alone, and by no group
		ctx = a.r.asPlatform(ctx)
		err = a.r.db.InTx(ctx, func(tx sql.Tx) error {
			users, err := grants(ctx, tx, usersOf, ofSubject{subject})
			held = named(users)
			return err
		})
	} else {
		held, err = a.r.roles(ctx, subject)
	}
	if err != nil {
		return err
	}
	return allows(held, p)
}

// allows refuses p to whoever holds held.
func allows(held []tenants.Role, p tenants.Permission) error {
	if !slices.ContainsFunc(held, func(r tenants.Role) bool { return r.Allows(p) }) {
		return fmt.Errorf("%w: %s", tenants.ErrDenied, p)
	}
	return nil
}

func (a authz) Roles(ctx context.Context, subject string) ([]tenants.Role, error) {
	leave, err := a.r.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	return a.r.roles(ctx, subject)
}

// named are the roles of held.
func named(held []grant) (out []tenants.Role) {
	for _, g := range held {
		out = append(out, tenants.Role(g.Role))
	}
	return out
}
