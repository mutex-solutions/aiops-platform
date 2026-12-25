// SPDX-License-Identifier: Apache-2.0

package issuer

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

func (v view) CreateBootstrap(ctx context.Context, s tokens.BootstrapSpec) (tokens.Bootstrap, string, error) {
	none := tokens.Bootstrap{}
	tenant, leave, err := v.r.of(ctx)
	if err != nil {
		return none, "", err
	}
	defer leave()
	if err := s.Check(); err != nil {
		return none, "", err
	}
	if err := v.r.active(ctx); err != nil {
		return none, "", err
	}
	attributes, err := json.Marshal(s.Attributes)
	if err != nil {
		return none, "", err
	}
	secret, now := tokens.NewSecret(), v.r.now()
	hash := tokens.Hash(secret)
	b := bootstrapRow{ID: tokens.NewUUID(), Hash: hash[:], Expires: now.Add(s.TTL), MaxUses: int32(s.MaxUses), Attributes: string(attributes), CreatedBy: actor(ctx), CreatedAt: now}
	if s.CIDR.IsValid() {
		b.CIDR = s.CIDR.Masked().String()
	}
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, addBootstrap, b); err != nil {
			return err
		}
		return v.r.said(ctx, tx, "bootstrap_token.created", b.ID, map[string]string{"expires": b.Expires.Format(rfc3339), "maxUses": strconv.Itoa(s.MaxUses), "cidr": b.CIDR})
	}); err != nil {
		return none, "", err
	}
	out, err := b.read()
	return out, tokens.BootstrapToken(tenant, secret), err
}

const rfc3339 = "2006-01-02T15:04:05Z07:00"

func (b bootstrapRow) read() (tokens.Bootstrap, error) {
	out := tokens.Bootstrap{ID: b.ID, Expires: b.Expires, MaxUses: int(b.MaxUses), Uses: int(b.Uses)}
	err := json.Unmarshal([]byte(b.Attributes), &out.Attributes)
	if b.CIDR != "" {
		cidr, cerr := netip.ParsePrefix(b.CIDR)
		out.CIDR, err = cidr, errors.Join(err, cerr)
	}
	return out, err
}

func (v view) RevokeBootstrap(ctx context.Context, id string) error {
	_, leave, err := v.r.of(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, dropBootstrap, ofID{id}); err != nil {
			return missing(err, tokens.ErrNotFound)
		}
		return v.r.said(ctx, tx, "bootstrap_token.deleted", id, nil)
	})
}

func (v view) CheckBootstrap(ctx context.Context, raw string, from netip.Addr) (tokens.Grant, error) {
	leave, err := v.r.enter()
	if err != nil {
		return tokens.Grant{}, err
	}
	defer leave()
	tenant, secret, ok := tokens.ParseBootstrap(raw)
	if !ok {
		return tokens.Grant{}, tokens.ErrRefused
	}
	if ctx, err = v.r.as(ctx, tenant); err != nil {
		return tokens.Grant{}, err
	}
	hash := tokens.Hash(secret)
	var held bootstrapRow
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error {
		held, err = sql.Exec(ctx, tx, findBootstrap, ofHash{hash[:]})
		return missing(err, tokens.ErrRefused)
	}); err != nil {
		return tokens.Grant{}, err
	}
	if subtle.ConstantTimeCompare(held.Hash, hash[:]) != 1 || !v.r.now().Before(held.Expires) {
		return tokens.Grant{}, tokens.ErrRefused
	}
	if err := v.r.active(ctx); err != nil {
		return tokens.Grant{}, err
	}
	b, err := held.read()
	switch {
	case err != nil:
		return tokens.Grant{}, err
	case b.CIDR.IsValid() && !b.CIDR.Contains(from.Unmap()):
		return tokens.Grant{}, tokens.ErrAddress
	case b.Uses >= b.MaxUses:
		return tokens.Grant{}, tokens.ErrSpent
	}
	return tokens.Grant{Tenant: tenant, ID: b.ID, Attributes: b.Attributes}, nil
}

// spend counts one use of the token in tx, which commits with the secret that it gave. The guard
// keeps the uses within the bound when fifty hosts arrive together.
func (r *row) spend(ctx context.Context, tx sql.Tx, id string) error {
	b, err := sql.Exec(ctx, tx, getBootstrap, ofID{id})
	if err != nil {
		return missing(err, tokens.ErrRefused)
	}
	if !r.now().Before(b.Expires) {
		return tokens.ErrRefused
	}
	if _, err = sql.Exec(ctx, tx, useBootstrap, spend{ID: id, Uses: 1}); errors.Is(err, sql.ErrGuardNotHeld) {
		return tokens.ErrSpent
	}
	return err
}
