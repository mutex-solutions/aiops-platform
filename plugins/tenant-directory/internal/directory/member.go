// SPDX-License-Identifier: Apache-2.0

package directory

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// What a token said last of somebody counts behind his request for lastSeenFor, and a line that holds still is
// written again once it is of seenAgain (ADR-071 decision 6).
const lastSeenFor, seenAgain = 24 * time.Hour, time.Hour

// roles returns the roles of subject in the tenant of ctx, sorted: those that are bound to it, and those that the
// config gives to its groups. The token of the request decides which these are, where the caller in ctx is the
// subject and of that tenant, and what was seen last does where ctx asks for it. Nobody else has a group.
func (r *row) roles(ctx context.Context, subject string) (out []tenants.Role, err error) {
	h, _ := tenants.FromContext(ctx)
	who, _ := identities.FromContext(ctx)
	is := who.Subject() == subject
	if h.Tenant() == "" || h == r.platform || is && identities.IsSiteOperator(who) {
		return nil, nil
	}
	is = is && who.Tenant() == h.Tenant()
	var kept member
	if err := r.db.InTx(ctx, func(tx sql.Tx) error {
		held, err := grants(ctx, tx, rolesOf, ofSubject{subject})
		out = named(held)
		if err == nil && len(r.cfg.Groups) > 0 && (is || tenants.OfLastSeen(ctx)) {
			kept, err = memberOf(ctx, tx, subject)
		}
		return err
	}); err != nil {
		return nil, err
	}
	var groups []string
	var said []tenants.Role // by the record of the chain that came with the line
	if is {
		issuer, _, _ := strings.Cut(subject, "#")
		for _, name := range who.Groups() {
			groups = append(groups, issuer+"#"+name)
		}
	} else if time.Since(kept.SeenAt) <= lastSeenFor { // never for no line, whose time is the zero one
		if err := errors.Join(json.Unmarshal([]byte(kept.Groups), &groups), json.Unmarshal([]byte(kept.Roles), &said)); err != nil {
			return nil, err
		}
	}
	groups, roles := r.mapped(groups)
	if !is { // a role that the config gives since waits for the next request of the person, which records it
		roles = slices.DeleteFunc(roles, func(role tenants.Role) bool { return !slices.Contains(said, role) })
	}
	if is && len(r.cfg.Groups) > 0 {
		if err := r.keep(ctx, kept, newMember(subject, groups, roles)); errors.Is(err, tenants.ErrNotFound) {
			return out, nil // the directory does not hold the tenant, where nobody has a group
		} else if err != nil {
			return nil, err
		}
	}
	out = append(out, roles...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// mapped returns those of groups that the config names, and the roles that it gives them, both sorted. Every other
// name is text of a stranger, and goes no further.
func (r *row) mapped(groups []string) (known []string, roles []tenants.Role) {
	for _, g := range r.cfg.Groups {
		if slices.Contains(groups, g.Group) {
			known, roles = append(known, g.Group), append(roles, tenants.Role(g.Role))
		}
	}
	slices.Sort(known)
	slices.Sort(roles)
	return slices.Compact(known), slices.Compact(roles)
}

// newMember is the line of subject as of now, "" for the groups of nobody that the config names.
func newMember(subject string, groups []string, roles []tenants.Role) member {
	m := member{Subject: subject, SeenAt: time.Now().UTC()}
	if len(groups) > 0 {
		g, _ := json.Marshal(groups) // a list of texts always has a form
		r, _ := json.Marshal(roles)
		m.Groups, m.Roles = string(g), string(r)
	}
	return m
}

func memberOf(ctx context.Context, tx sql.Tx, subject string) (member, error) {
	m, err := sql.Exec(ctx, tx, getMember, ofSubject{subject})
	_, err = absent(err)
	return m, err
}

// stands reports whether m needs no write for now: it says the same, and was written lately or is no line at all.
func (m member) stands(now member) bool {
	return m.Groups == now.Groups && m.Roles == now.Roles && (m.Groups == "" || now.SeenAt.Sub(m.SeenAt) < seenAgain)
}

// keep has the table say now where had, the line that was read, does not. A change of the groups or the roles is a
// record of the chain and an event, before the role counts, and somebody who has no group any more has no line. The
// line is read again once the transaction has its turn, so requests at once say a change once.
func (r *row) keep(ctx context.Context, had, now member) error {
	if had.stands(now) {
		return nil
	}
	return r.change(ctx, func(w *writes) error {
		had, err := memberOf(ctx, w.tx, now.Subject)
		if err != nil || had.stands(now) {
			return err
		}
		if now.Groups == "" {
			_, err = sql.Exec(ctx, w.tx, dropMember, ofSubject{now.Subject})
		} else {
			_, err = sql.Exec(ctx, w.tx, putMember, now)
		}
		if err == nil && (had.Groups != now.Groups || had.Roles != now.Roles) {
			w.said("tenant_member.changed", now.Subject, map[string]string{"groups": now.Groups, "roles": now.Roles})
		}
		return err
	})
}
