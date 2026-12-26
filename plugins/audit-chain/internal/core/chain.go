// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// head is the one row of a chain that changes, in one state. The events up to last are those
// of that state, whatever was committed since: an event stays as it is, but for a purge, after
// which Verify refuses what was read on both sides of it.
type head struct {
	last   int64
	sealed audit.Checkpoint
}

// readHead reads the head of a chain with query, which returns no row for a chain that has no
// event.
func readHead(ctx context.Context, tx pgx.Tx, query string) (h head, err error) {
	var next int64
	var hash []byte
	err = tx.QueryRow(ctx, query).Scan(&next, &h.sealed.Seq, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return head{}, nil
	}
	h.last = next - 1
	copy(h.sealed.Hash[:], hash)
	return h, err
}

const (
	lookQuery = "SELECT next_seq, sealed_seq, hash FROM audit_chain.audit_chain_head"
	holdQuery = "SELECT next_seq, sealed_seq, hash FROM audit_chain.hold()"
)

// fold reads the events behind at up to the event last and links each into the chain, and hands
// it to each, if there is one. It returns the chain after the last. A chain that lacks an event
// is an error: a purge took it meanwhile, or somebody past the trigger.
func fold(ctx context.Context, tx pgx.Tx, id string, at audit.Checkpoint, last int64, each func(audit.Event)) (audit.Checkpoint, error) {
	rows, err := tx.Query(ctx, `SELECT seq, at, plugin, row_id, actor, action, object, detail, digest FROM audit_chain.audit_event
		WHERE seq > $1 AND seq <= $2 ORDER BY seq`, at.Seq, last)
	if err != nil {
		return at, err
	}
	defer rows.Close()
	for rows.Next() {
		var e audit.Event
		var detail string
		var digest []byte
		if err := rows.Scan(&e.Seq, &e.At, &e.Plugin, &e.Row, &e.Actor, &e.Action, &e.Object, &detail, &digest); err != nil {
			return at, err
		}
		if e.Seq != at.Seq+1 {
			break
		}
		copy(e.Digest[:], digest)
		at = audit.Checkpoint{Seq: e.Seq, Hash: audit.Link(at.Hash, id, e)}
		if each != nil {
			// A detail that is no object stays nil, which its digest does not match.
			_ = json.Unmarshal([]byte(detail), &e.Detail)
			each(e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return at, err
	}
	if at.Seq != last {
		return at, fmt.Errorf("%w: the event %d of %q is gone", audit.ErrBroken, at.Seq+1, id)
	}
	return at, nil
}

// seal seals the chain of the handle in ctx, or that of the platform for the job of one of its
// transactions, which has none. It holds the head, folds the events that are not sealed yet and
// appends the event that says so. A chain is at rest when that event is the only one behind the
// last seal, or it would never be: its append enqueues no job.
//
// ponytail: the appends to the chain wait for the fold, which is short for one interval. Fold
// before the hold, and tell a chain that was purged meanwhile, once a chain has too many events.
func (r *row) seal(ctx context.Context) error {
	began, outcome := time.Now(), "error" // also when it panics
	defer func() { r.took.Record(ctx, time.Since(began).Seconds(), outcome) }()
	err := r.drv.InTx(ctx, func(tx sql.Tx) error {
		raw, id := r.drv.Pgx(tx), tx.Tenant().Tenant()
		if id == "" {
			id = tenants.Platform
			if _, err := raw.Exec(ctx, "SELECT set_config($1, $2, true)", driver.TenantSetting, id); err != nil {
				return err
			}
		}
		h, err := readHead(ctx, raw, holdQuery)
		if err != nil {
			return err
		}
		if h.last == h.sealed.Seq || h.last == h.sealed.Seq+1 && h.sealed.Seq > 0 {
			return nil
		}
		at, err := fold(ctx, raw, id, h.sealed, h.last, nil)
		if err != nil {
			return err
		}
		detail, digest := stored(at.Record())
		_, err = raw.Exec(ctx, "SELECT audit_chain.seal($1, $2, $3, $4, $5, $6, $7)", at.Seq, at.Hash[:], ID, r.id, detail, digest, r.clock.Now())
		return err
	})
	if err == nil {
		outcome = "ok"
	}
	return err
}

// export reads the page of the chain id behind the event after.
func export(ctx context.Context, tx pgx.Tx, id string, after int64, limit int) (audit.Page, error) {
	h, err := readHead(ctx, tx, lookQuery)
	if err != nil {
		return audit.Page{}, err
	}
	if after > h.last {
		return audit.Page{}, fmt.Errorf("%w: an export after the event %d of %d", audit.ErrInvalid, after, h.last)
	}
	p := audit.Page{Tenant: id, After: after, Head: h.sealed}
	end := min(after+int64(limit), h.last)
	// The event of a seal follows the last one that it seals. The seal before the page is
	// where the hash of its beginning is computed from.
	rows, err := tx.Query(ctx, `SELECT detail FROM audit_chain.audit_event WHERE action = $3 AND seq <= $2
		AND seq >= coalesce((SELECT max(seq) FROM audit_chain.audit_event WHERE action = $3 AND seq <= $1), 0) ORDER BY seq`,
		after+1, min(end+1, h.last), audit.Sealed)
	if err != nil {
		return p, err
	}
	details, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return p, err
	}
	var at audit.Checkpoint
	for _, detail := range details {
		r := audit.Record{Action: audit.Sealed}
		_ = json.Unmarshal([]byte(detail), &r.Detail) // Verify finds a seal that is none in the event itself
		switch c, ok := r.Checkpoint(); {
		case !ok:
		case c.Seq <= after:
			at = c
		default:
			p.Checkpoints = append(p.Checkpoints, c)
		}
	}
	if at, err = fold(ctx, tx, id, at, after, nil); err != nil {
		return p, err
	}
	p.Prev = at.Hash
	_, err = fold(ctx, tx, id, at, end, func(e audit.Event) { p.Events = append(p.Events, e) })
	return p, err
}
