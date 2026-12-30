// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// tenant is the one of a self-host, whose data a purge drops until S4b.
const tenant = "default"

// purgeTier is the tier of a purge, which a tenant can only raise (ADR-042 decision 9), and
// purgeClass the action by which it does.
const (
	purgeTier  = 2
	purgeClass = "plugin-purge"
)

// issuer is the plugin whose rows vouch for the people who approve (ADR-067 decision 12).
const issuer = "aiops/identity-oidc"

// Purge asks for the approval first. The library then holds the write lock over the one call of
// durablePurge, which keeps the checks of ADR-042 decisions 3 and 4.
func (v view) Purge(ctx context.Context, r def.PurgeRequest) (operations.Purged, error) {
	m := v.m
	q := operations.PurgeRequest{Caller: m.callerFor(ctx), Home: m.home, Profile: m.profile, Scope: r.Scope, Confirm: true, ExternalCleared: r.ExternalCleared}
	who, _ := identities.FromContext(ctx)
	return run(m, ctx, def.Purge, r.Scope, nil, nil, nil, false, func(ctx context.Context, ready error) (operations.Purged, entry, error) {
		if ready != nil {
			return operations.Purged{}, entry{}, ready
		}
		if err := operations.PurgeForm(q); err != nil {
			return operations.Purged{}, entry{}, err
		}
		ticket, use, err := m.approved(ctx, who.Subject(), r)
		var out operations.Purged
		if err == nil {
			q.Reload, q.Purger = m.queue, func(ctx context.Context, scope string, cleared []string) (*wire.Purged, *wire.Error) {
				return m.drop(ctx, who.Subject(), scope, cleared)
			}
			out, err = m.ops.Purge(ctx, q)
			spent := int64(1)
			if err != nil { // the same purge may be asked for again
				spent = 0
			}
			if late := use.Release(context.WithoutCancel(ctx), spent); late != nil { // which its provider goes on trying
				m.log.Warn("the use of an approval is recorded late", "approval", ticket, "error", late)
			}
		}
		outcome := outcomePurged
		if err != nil {
			outcome, _ = outcomeOf(operations.Change{}, err)
		}
		detail := map[string]string{"outcome": outcome, "tenant": tenant}
		if ticket != "" {
			detail["approval"] = ticket
		}
		var dropped []string
		for _, n := range out.Namespaces {
			dropped = append(dropped, n.Kind+" "+n.Name)
		}
		if len(dropped) > 0 {
			detail["namespaces"] = strings.Join(dropped, ", ")
		}
		// A purge that is not confirmed may have dropped a part.
		return out, entry{record: audit.Record{Action: def.Purge, Object: r.Scope, Detail: detail}, emit: err == nil || errors.Is(err, operations.ErrNotPurged),
			change: def.Change{Operation: def.Purge, Target: r.Scope, Outcome: outcome}}, err
	})
}

// drop has durable purge the scope, once what the operator cleared by hand is recorded for by
// (ADR-042 decision 11; ADR-062 decision 29).
func (m *manager) drop(ctx context.Context, by, scope string, cleared []string) (*wire.Purged, *wire.Error) {
	p := m.stores.get(ctx)
	if p == nil {
		return nil, wire.NewError("no durable row serves this process, so it reaches no store", wire.CauseUnavailable)
	}
	var dropped []durable.Dropped
	var err error
	if len(cleared) != 0 {
		err = (*p).Cleared(ctx, scope, tenant, by, cleared...)
	}
	if err == nil {
		dropped, err = (*p).Purge(ctx, scope, tenant)
	}
	for refusal, cause := range map[error]string{durable.ErrNotLeading: wire.CauseUnavailable, durable.ErrNotRecorded: wire.CauseNotRecorded, durable.ErrInUse: wire.CauseInUse, durable.ErrNoReconciler: wire.CauseNoReconciler} {
		if errors.Is(err, refusal) {
			return nil, wire.NewError(err.Error(), cause)
		}
	}
	if err != nil {
		return nil, wire.NewError(err.Error()) // with no cause: a part may be purged
	}
	ns := []wire.Namespace{}
	for _, name := range cleared {
		ns = append(ns, wire.Namespace{Kind: string(durable.KindExternal), Name: name})
	}
	for _, d := range dropped {
		ns = append(ns, wire.Namespace{Kind: string(d.Kind), Name: d.Name})
	}
	return &wire.Purged{Scope: scope, Namespaces: ns}, nil
}

// approved returns the ticket by which people approved this purge for who, with the lease that
// holds its one use, or ErrApproval, which says what it waits for. One ticket is for one purge of
// what was asked, by the one who asked, and is good until its time is over.
//
// The use is one unit of a lease of limiter that has one, named after the ticket and kept: no
// other purge of any process gets it, and it stays charged when it is released as spent and when
// the process ends before that (ADR-067, the note on the end of the socket).
func (m *manager) approved(ctx context.Context, who string, r def.PurgeRequest) (string, limiter.Lease, error) {
	no := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{def.ErrApproval}, a...)...)
	}
	floor, uses := m.floor.get(ctx), m.uses.get(ctx)
	now, _ := m.rows.Committed(composition.ScopeProcess)
	switch {
	case !slices.ContainsFunc(now.Rows, func(x composition.Row) bool { return x.Plugin == issuer }):
		return "", nil, no("a purge needs the approval of a person other than who asks, and no approver exists on a site with no identity issuer: enable a row of %s", issuer)
	case floor == nil:
		return "", nil, no("no row of this process serves approval")
	case uses == nil:
		return "", nil, no("no row of this process serves limiter, which holds the approvals that are used")
	}
	cleared := slices.Sorted(slices.Values(r.ExternalCleared))
	plan, err := json.Marshal(map[string]any{"operation": def.Purge, "scope": r.Scope, "tenant": tenant, "externalCleared": cleared})
	if err != nil {
		return "", nil, err
	}
	digest := sha256.Sum256(plan)
	held, err := (*floor).List(ctx, approval.Approved)
	if err != nil {
		return "", nil, no("the approvals do not read: %v", err)
	}
	for _, t := range held {
		if t.Digest != digest || t.Requester != who || !time.Now().Before(t.Expires) {
			continue
		}
		if t, err = (*floor).Recheck(ctx, t.ID); err != nil {
			return "", nil, no("the approval %s does not hold now: %v", t.ID, err)
		}
		if t.State != approval.Approved {
			continue
		}
		use, err := (*uses).Acquire(m.act, ctx, limiter.Request{Name: "plugin-manager/approval/" + t.ID, Amount: 1, Limit: 1, Keep: true})
		switch {
		case errors.Is(err, limiter.ErrLimit): // it is used
		case err != nil:
			return "", nil, no("whether the approval %s is used cannot be told now: %v", t.ID, err)
		default:
			return t.ID, use, nil
		}
	}
	target, err := entity.New(entity.Datastore, "aiops", r.Scope)
	if err != nil {
		return "", nil, err
	}
	says := approval.Matter{Kind: approval.ForPurge, ID: r.Scope, Says: [][2]string{{"drops", "all durable data of the tenant " + tenant + ", which cannot be recovered"}, {"cleared by hand", strings.Join(cleared, ", ")}}}
	t, err := (*floor).Request(ctx, approval.Request{Digest: digest, ActionClass: purgeClass, Targets: []entity.Ref{target}, Tier: purgeTier, Requester: who, For: says})
	switch {
	case errors.Is(err, kernel.ErrInactive):
		return "", nil, err
	case errors.Is(err, tenanttrees.ErrNoTree):
		return "", nil, no("%w", err)
	case err != nil:
		return "", nil, no("%v", err)
	case t.State == approval.Open:
		return t.ID, nil, no("it waits as the approval %s at the tier L%d until %s: purge again once it is approved", t.ID, t.Tier, t.Expires.UTC().Format(time.RFC3339))
	}
	return t.ID, nil, no("the approval %s is %s: %s", t.ID, t.State, t.Reason)
}
