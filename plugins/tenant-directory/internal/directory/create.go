// SPDX-License-Identifier: Apache-2.0

package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// errPurged refuses an id of a tenant that was deleted (00-decisions.md section 5.1).
var errPurged = errors.New("tenant-directory: the id was of a tenant that is deleted, and is never used again")

// step is what the row does in the saga that makes a tenant: the record under the tenant, and
// then the index of the platform, so a tenant that is listed has its record. Whatever is there
// already stays as it is.
func (r *row) step(ctx context.Context, s lifecycle.Step) error {
	h, _ := tenants.FromContext(ctx)
	id := h.Tenant()
	if s.Undo {
		return r.unmake(ctx, id)
	}
	if id != "default" { // the reserved id of a self-host's one tenant, which its config names
		if err := lifecycle.CheckID(id); err != nil {
			return err
		}
	}
	if err := r.ofPlatform(ctx, func(ctx context.Context, tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, getTombstone, ofID{id})
		if there, err := absent(err); err != nil || !there {
			return err
		}
		return fmt.Errorf("%w: %q", errPurged, id)
	}); err != nil {
		return err
	}
	status := tenants.StatusActive
	if err := r.write(ctx, func(w *writes) error {
		held, err := sql.ExecList(ctx, w.tx, getTenant, none{})
		if err != nil {
			return err
		}
		if len(held) > 0 {
			status = held[0].Status
		} else {
			t := made{Plan: "standard", Status: status, Cohort: "stable", Pool: "shared", Cell: "default", CreatedAt: time.Now().UTC()}
			if _, err := sql.Exec(ctx, w.tx, addTenant, t); err != nil {
				return err
			}
			w.said("tenant.created", id, map[string]string{"plan": t.Plan, "cohort": t.Cohort, "pool": t.Pool, "cell": t.Cell})
		}
		return r.configure(ctx, w)
	}); err != nil {
		return err
	}
	if err := r.limit(ctx, false); err != nil {
		return err
	}
	return r.writePlatform(ctx, func(ctx context.Context, w *writes) error {
		_, err := sql.Exec(ctx, w.tx, getIndex, ofID{id})
		there, err := absent(err)
		if err == nil && !there {
			_, err = sql.Exec(ctx, w.tx, addIndex, listed{id, status})
			w.said("tenant.listed", id, nil)
		}
		if err != nil {
			return err
		}
		return r.configurePlatform(ctx, w)
	})
}

// unmake takes the step back, and does nothing for a tenant that has nothing of it. A platform
// user is of no tenant and stays.
func (r *row) unmake(ctx context.Context, id string) error {
	if err := r.writePlatform(ctx, func(ctx context.Context, w *writes) error {
		_, err := sql.Exec(ctx, w.tx, dropIndex, ofID{id})
		if there, err := absent(err); err != nil || !there {
			return err
		}
		w.said("tenant.unlisted", id, nil)
		return nil
	}); err != nil {
		return err
	}
	if err := r.limit(ctx, true); err != nil {
		return err
	}
	return r.write(ctx, func(w *writes) error {
		if _, err := sql.Exec(ctx, w.tx, dropTurn, turnOf{turnName}); err != nil { // held until the commit
			return err
		}
		held, err := sql.ExecList(ctx, w.tx, getTenant, none{})
		if err != nil || len(held) == 0 {
			return err
		}
		bound, err := grants(ctx, w.tx, listBindings, none{})
		if err != nil {
			return err
		}
		for _, g := range bound {
			if err := unbind(ctx, w, g); err != nil {
				return err
			}
		}
		named, err := grants(ctx, w.tx, listNamed, none{})
		if err != nil {
			return err
		}
		for _, g := range named {
			if _, err := sql.Exec(ctx, w.tx, dropNamed, g); err != nil {
				return err
			}
		}
		for {
			seen, err := sql.ExecList(ctx, w.tx, listMembers, none{})
			if err != nil {
				return err
			}
			if len(seen) == 0 {
				break
			}
			for _, m := range seen {
				if _, err := sql.Exec(ctx, w.tx, dropMember, m); err != nil {
					return err
				}
			}
		}
		for {
			old, err := sql.ExecList(ctx, w.tx, getLimits, none{})
			if err != nil {
				return err
			}
			if len(old) == 0 {
				break
			}
			for _, l := range old {
				if _, err := sql.Exec(ctx, w.tx, dropLimits, ofVersion{l.Version}); err != nil {
					return err
				}
			}
		}
		if _, err := sql.Exec(ctx, w.tx, dropTenant, inStatus{held[0].Status}); err != nil {
			return err
		}
		w.said("tenant.removed", id, nil)
		return nil
	})
}

// configure gives the tenant of w, which has its record, what the config says: the limits as
// the next version where they are others, and each administrator that it names for the first time. Whom it names no
// more loses the role.
func (r *row) configure(ctx context.Context, w *writes) error {
	held, err := sql.ExecList(ctx, w.tx, getLimits, none{})
	if err != nil {
		return err
	}
	next, same := limitsRow{Version: 1}, false
	if len(held) > 0 {
		doc, err := held[0].read()
		if err != nil {
			return err
		}
		next.Version, same = held[0].Version+1, doc.same(r.cfg.Limits)
	}
	if !same {
		b, err := json.Marshal(r.cfg.Limits)
		if err != nil {
			return err
		}
		next.Doc = string(b)
		if _, err := sql.Exec(ctx, w.tx, addLimits, next); err != nil {
			return err
		}
		w.said("tenant_limits.changed", strconv.FormatInt(next.Version, 10), nil)
	}
	for _, a := range r.cfg.Admins {
		if b := a.binding(); b.Validate() == nil {
			if err := r.name(ctx, w, a, getBinding, func() error { return bind(ctx, w, b) }); err != nil {
				return err
			}
		}
	}
	return r.forget(ctx, w, func(g grant) error { return unbind(ctx, w, g) })
}

// configurePlatform admits each platform user that the config names for the first time, and then removes whom it
// names no more, but for the last one.
func (r *row) configurePlatform(ctx context.Context, w *writes) error {
	for _, a := range r.cfg.Admins {
		if u := a.user(); u.Validate() == nil {
			if err := r.name(ctx, w, a, getUser, func() error { return admit(ctx, w, u) }); err != nil {
				return err
			}
		}
	}
	return r.forget(ctx, w, func(g grant) error { return expel(ctx, w, g) })
}

// forget has take take back the role of each administrator that an earlier config named and this one does not. One
// who was bound by hand as well loses it too, since a binding does not say who made it (ADR-071 decision 9).
func (r *row) forget(ctx context.Context, w *writes, take func(grant) error) error {
	named, err := grants(ctx, w.tx, listNamed, none{})
	if err != nil {
		return err
	}
	for _, g := range named {
		if slices.Contains(r.cfg.Admins, Admin(g)) {
			continue
		}
		if err := take(g); errors.Is(err, tenants.ErrLast) {
			r.log.Warn("the config names a platform user no more, who stays, since there is no other one", "subject", g.Subject, "role", g.Role)
			continue
		} else if err != nil {
			return err
		}
		if _, err := sql.Exec(ctx, w.tx, dropNamed, g); err != nil {
			return err
		}
	}
	return nil
}

// name has give give a its role, once for the tenant of w or the platform: what somebody took back
// since stays so, and the log says that the config still names it.
func (r *row) name(ctx context.Context, w *writes, a Admin, held sql.Operation[grant, grant], give func() error) error {
	g := grant{a.Subject, a.Role}
	_, err := sql.Exec(ctx, w.tx, getNamed, g)
	if there, err := absent(err); err != nil {
		return err
	} else if !there {
		if _, err := sql.Exec(ctx, w.tx, addNamed, granted{g.Subject, g.Role, time.Now().UTC()}); err != nil {
			return err
		}
		return give()
	}
	_, err = sql.Exec(ctx, w.tx, held, g)
	there, err := absent(err)
	if err == nil && !there {
		h, _ := tenants.FromContext(ctx)
		r.log.Warn("the config names an administrator whose role was taken back, and it stays so", "tenant", h.Tenant(), "subject", a.Subject, "role", a.Role)
	}
	return err
}

// limit hands the job rates of the tenant of ctx to the provider of jobs, which keeps them
// (ADR-065 decision 15). A class that only an older version has, or with undo every class, goes
// back to the rate of that provider. It is repeated at each start of the row, so a process that
// ended between the commit of a version and this call leaves nothing behind.
func (r *row) limit(ctx context.Context, undo bool) error {
	rates := map[string]jobs.Rate{}
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		held, err := sql.ExecList(ctx, tx, getLimits, none{})
		for i, l := range held {
			doc, err := l.read()
			if err != nil {
				return err
			}
			for class, n := range doc.JobRates {
				switch _, current := rates[class]; {
				case i == 0 && !undo:
					rates[class] = jobs.Rate(n)
				case !current:
					rates[class] = jobs.DefaultRate
				}
			}
		}
		return err
	}); err != nil {
		return err
	}
	for class, rate := range rates {
		if err := r.jobs.Limit(ctx, durable.QueueClass(class), rate); err != nil {
			return err
		}
	}
	return nil
}

// follow brings each tenant that is there to the config of this start, and tries until the
// database took it.
func (r *row) follow(ctx context.Context) {
	for {
		err := r.followOnce(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		r.log.Warn("the config was not given to every tenant and is again", "in", retryEvery, "error", err)
		select {
		case <-time.After(retryEvery):
		case <-ctx.Done():
			return
		}
	}
}

func (r *row) followOnce(ctx context.Context) error {
	var ids []string
	if err := r.ofPlatform(ctx, func(ctx context.Context, tx sql.Tx) (err error) {
		if ids, err = index(ctx, tx, ""); err != nil || len(ids) == 0 {
			return err
		}
		return r.tell(ctx, tx, func(w *writes) error { return r.configurePlatform(ctx, w) })
	}); err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		h, err := r.mint.Mint(id)
		if err != nil {
			return err
		}
		of := tenants.With(ctx, h)
		if err = r.change(of, func(w *writes) error { return r.configure(of, w) }); err == nil {
			err = r.limit(of, false)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("tenant %q: %w", id, err))
		}
	}
	return errors.Join(errs...)
}
