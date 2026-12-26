// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"strconv"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// pageSize is the limit of a request that names none.
const pageSize = 100

// serve adds GET /v1/audit?after={seq}&limit={n}, one page of the chain of the caller's tenant with
// all that a third party needs to compute it again (03-c3-kernel.md sections 8.5 and 8.8; ADR-066,
// the addition on P09), where the role has the public listener. It takes http in a sub-fiber: the
// row appends without it, and a restart of http-server ends no provider of audit, on which every
// stateful row rests. GET /v1/admin/audit is the same for the chain of the platform, on the internal
// listener and for who holds platform.audit (ADR-066, the addition on P19).
func (r *row) serve(c *kernel.Context) {
	c.When([]kernel.Dep{kernel.Need(httpdef.Key)}, func(w *kernel.Context) error {
		for _, x := range []httpdef.Route{{Listener: httpdef.Public, Pattern: "GET /v1/audit", Permission: tenants.AuditRead, Handler: r.page((&view{r: r}).Export)},
			{Listener: httpdef.Internal, Pattern: "GET /v1/admin/audit", Permission: tenants.ReadPlatformAudit, Handler: r.page(r.exportPlatform)}} {
			if err := httpdef.Key.Of(w).Handle(w, x); err != nil && !errors.Is(err, httpdef.ErrListener) {
				return err
			}
		}
		return nil
	})
}

// object is a JSON object. An answer is an audit.Page: its times are RFC 3339 in UTC and its hashes in
// hex, as audit.Link writes them.
type object = map[string]any

func sealOf(c audit.Checkpoint) object {
	return object{"seq": c.Seq, "hash": hex.EncodeToString(c.Hash[:])}
}

// exportPlatform is Export of the chain of the platform, whose handle no request has.
func (r *row) exportPlatform(ctx context.Context, after int64, limit int) (page audit.Page, err error) {
	leave, err := r.enter()
	if err != nil {
		return page, err
	}
	defer leave()
	if after < 0 || limit < 1 || limit > audit.MaxPage {
		return page, fmt.Errorf("%w: an export of %d events after %d", audit.ErrInvalid, limit, after)
	}
	err = r.drv.InTx(tenants.With(ctx, tenants.Handle{}), func(tx sql.Tx) (err error) {
		raw := r.drv.Pgx(tx)
		if _, err = raw.Exec(ctx, "SELECT set_config($1, $2, true)", driver.TenantSetting, tenants.Platform); err == nil {
			page, err = export(ctx, raw, tenants.Platform, after, limit)
		}
		return err
	})
	return page, err
}

// page answers with what export reads.
func (r *row) page(export func(context.Context, int64, int) (audit.Page, error)) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, q *nethttp.Request) { r.answer(w, q, export) }
}

func (r *row) answer(w nethttp.ResponseWriter, q *nethttp.Request, export func(context.Context, int64, int) (audit.Page, error)) {
	w.Header().Set("Cache-Control", "no-store")
	number := func(name string, or int) (int, error) {
		if s := q.URL.Query().Get(name); s != "" {
			return strconv.Atoi(s)
		}
		return or, nil
	}
	after, err := number("after", 0)
	limit, bad := number("limit", pageSize)
	if errors.Join(err, bad) != nil {
		nethttp.Error(w, "after and limit are numbers", nethttp.StatusBadRequest)
		return
	}
	p, err := export(q.Context(), int64(after), limit)
	if err != nil {
		r.refuse(w, q, err)
		return
	}
	events, seals := make([]object, 0, len(p.Events)), make([]object, 0, len(p.Checkpoints))
	for _, e := range p.Events {
		events = append(events, object{"seq": e.Seq, "at": e.At.UTC(), "plugin": e.Plugin, "row": e.Row, "actor": e.Actor, "action": e.Action, "object": e.Object,
			"detail": e.Detail, "digest": hex.EncodeToString(e.Digest[:])})
	}
	for _, c := range p.Checkpoints {
		seals = append(seals, sealOf(c))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(object{"tenant": p.Tenant, "after": p.After, "prev": hex.EncodeToString(p.Prev[:]), "events": events, "checkpoints": seals, "head": sealOf(p.Head)}) // or the caller has left
}

func (r *row) refuse(w nethttp.ResponseWriter, q *nethttp.Request, err error) {
	code, says := nethttp.StatusInternalServerError, "the chain cannot be read now"
	switch {
	case errors.Is(err, audit.ErrInvalid):
		code, says = nethttp.StatusBadRequest, err.Error()
	case errors.Is(err, kernel.ErrInactive):
		code, says = nethttp.StatusServiceUnavailable, "the provider restarts: try again"
		w.Header().Set("Retry-After", "1")
	case errors.Is(err, audit.ErrBroken):
		says = audit.ErrBroken.Error()
		fallthrough
	default:
		r.log.WarnContext(q.Context(), "an export of a chain failed", "error", err)
	}
	nethttp.Error(w, says, code)
}
