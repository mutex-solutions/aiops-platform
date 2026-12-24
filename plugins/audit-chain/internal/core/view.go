// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// view is the audit view of one consumer.
type view struct {
	r *row
	c *kernel.Context
}

var _ audit.Audit = (*view)(nil)

func (v *view) AppendTx(tx sql.Tx, rec audit.Record) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if _, err := audit.ChainOf(tx); err != nil {
		return err
	}
	return v.append(tx, rec)
}

func (v *view) Append(ctx context.Context, rec audit.Record) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	if _, err := chainOf(ctx); err != nil {
		return err
	}
	return v.r.drv.InTx(ctx, func(tx sql.Tx) error { return v.append(tx, rec) })
}

func (v *view) Export(ctx context.Context, after int64, limit int) (page audit.Page, err error) {
	leave, err := v.r.enter()
	if err != nil {
		return page, err
	}
	defer leave()
	id, err := chainOf(ctx)
	if err != nil {
		return page, err
	}
	if after < 0 || limit < 1 || limit > audit.MaxPage {
		return page, fmt.Errorf("%w: an export of %d events after %d", audit.ErrInvalid, limit, after)
	}
	err = v.r.drv.InTx(ctx, func(tx sql.Tx) (err error) {
		page, err = export(ctx, v.r.drv.Pgx(tx), id, after, limit)
		return err
	})
	return page, err
}

// chainOf is the chain of the handle in ctx.
func chainOf(ctx context.Context) (string, error) {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return "", audit.ErrTenantRequired
	}
	return h.Tenant(), ctx.Err()
}

// append writes rec to the chain of tx, stamped with the plugin and the row of the caller, and
// has the chain sealed: while the chain has the same last seal, the appends of one interval
// share a job, which is due at its end. An append holds the head of its chain, as the seal
// does, so an append that a seal did not see is one that finds the new seal, and makes a job
// of its own, whatever its clock says.
func (v *view) append(tx sql.Tx, rec audit.Record) error {
	if err := rec.Check(); err != nil {
		return err
	}
	entry, _ := kernel.EntryOf(v.c)
	origin, _ := loader.OriginScope.From(v.c)
	info, _ := v.r.modules.Lookup(entry, origin)
	if info.ID == "" {
		return errors.New("audit-chain: the module table names no plugin for the caller")
	}
	id, _ := composition.RowOf(v.c)
	detail, digest := stored(rec)
	var seq, sealed int64
	if err := v.r.drv.As(tx, func(ctx context.Context) error {
		return v.r.drv.Pgx(tx).QueryRow(ctx, "SELECT o_seq, o_sealed FROM audit_chain.append($1, $2, $3, $4, $5, $6, $7, $8)",
			info.ID, id, rec.Actor, rec.Action, rec.Object, detail, digest, v.r.clock.Now()).Scan(&seq, &sealed)
	}); err != nil {
		return err
	}
	end := v.r.clock.Now().Truncate(v.r.sealEvery).Add(v.r.sealEvery)
	_, err := v.r.jobs.EnqueueTx(tx, jobs.Job{Kind: sealKind, Unique: fmt.Sprintf("%d %s", sealed, end.UTC().Format(time.RFC3339)), RunAt: end})
	return err
}

// stored is the detail of a record as the table keeps it, a JSON object, and its digest.
func stored(rec audit.Record) (detail string, digest []byte) {
	if rec.Detail == nil {
		rec.Detail = map[string]string{}
	}
	b, _ := json.Marshal(rec.Detail) // strings alone always marshal
	sum := audit.Digest(rec.Detail)
	return string(b), sum[:]
}
