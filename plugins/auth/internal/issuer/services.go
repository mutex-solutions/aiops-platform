// SPDX-License-Identifier: Apache-2.0

package issuer

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

func (v view) MintService(ctx context.Context, s tokens.ServiceSpec) (tokens.Service, string, error) {
	tenant, leave, err := v.r.of(ctx)
	if err != nil {
		return tokens.Service{}, "", err
	}
	defer leave()
	life, err := s.Check()
	if err != nil {
		return tokens.Service{}, "", err
	}
	if err := v.r.active(ctx); err != nil {
		return tokens.Service{}, "", err
	}
	now := v.r.now()
	out := tokens.Service{ID: tokens.NewUUID(), Expires: now.Add(life)}
	kid, key, err := v.r.signer(ctx, tokens.Edge)
	if err != nil {
		return tokens.Service{}, "", err
	}
	// The key stays in the key set until the token has ended, before anybody has the token.
	if err := v.r.turnKeys(ctx, func(tx sql.Tx, held []tokens.SigningKey) error {
		i := slices.IndexFunc(held, func(h tokens.SigningKey) bool { return h.Kid == kid })
		if i < 0 {
			return tokens.ErrNoKey // dropped since it was read
		}
		until := out.Expires.Add(tokens.Skew)
		if !until.After(held[i].HeldUntil) {
			return nil
		}
		held[i].HeldUntil = until
		_, err := sql.Exec(ctx, tx, putKey, times(held[i]))
		return err
	}); err != nil {
		return tokens.Service{}, "", err
	}
	scopes := strings.Join(s.Scopes, " ")
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, addService, serviceRow{JTI: out.ID, Name: s.Name, Scopes: scopes, Status: statusActive, Expires: out.Expires, CreatedBy: actor(ctx), Updated: now}); err != nil {
			return err
		}
		return v.r.said(ctx, tx, "service_token.created", out.ID, map[string]string{"name": s.Name, "scopes": scopes, "expires": out.Expires.Format(rfc3339)})
	}); err != nil {
		return tokens.Service{}, "", err
	}
	raw, err := v.r.sign(kid, key, tokens.Claims{Type: tokens.ServiceType, Issuer: v.r.cfg.Issuer, Tenant: tenant, Subject: s.Name, Scopes: s.Scopes, ID: out.ID, Expires: out.Expires})
	return out, raw, err
}

// RevokeService writes the denylist first, which is of the platform, and then the token of the
// tenant: a call that ends between the two leaves a token that nobody takes, and the next one
// finishes it.
func (v view) RevokeService(ctx context.Context, id string) error {
	_, leave, err := v.r.of(ctx)
	if err != nil {
		return err
	}
	defer leave()
	var s serviceRow
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error {
		s, err = sql.Exec(ctx, tx, getService, ofJTI{id})
		return missing(err, tokens.ErrNotFound)
	}); err != nil || s.Status == statusRevoked {
		return err
	}
	// ponytail: it reads the whole list for each revocation, and two at once may pass the bound by one.
	if full, err := v.Denylist(ctx); err != nil {
		return err
	} else if len(full) >= tokens.MaxDenied && !slices.Contains(full, id) {
		return tokens.ErrDenylistFull
	}
	platform := v.r.asPlatform(ctx)
	if err := again(ctx, func() error {
		return v.r.db.InTx(platform, func(tx sql.Tx) error {
			_, err := sql.Exec(platform, tx, getDenied, ofJTI{id})
			if err == nil || !errors.Is(err, sql.ErrNotFound) {
				return err
			}
			if _, err := sql.Exec(platform, tx, addDenied, deniedRow{id, s.Expires}); err != nil {
				return err
			}
			return v.r.raise(tx, tokens.DenylistTopic, id, nil)
		})
	}); err != nil {
		return err
	}
	return v.r.db.InTx(ctx, func(tx sql.Tx) error {
		s, err := sql.Exec(ctx, tx, lockService, touchJTI{id, v.r.now()})
		if err != nil || s.Status == statusRevoked {
			return missing(err, tokens.ErrNotFound)
		}
		if _, err := sql.Exec(ctx, tx, denyService, serviceStatus{id, statusRevoked}); err != nil {
			return err
		}
		return v.r.said(ctx, tx, "service_token.revoked", id, map[string]string{"name": s.Name})
	})
}

// serves refuses a service token that is denied, or whose tenant is not active or has it no more.
func (r *row) serves(ctx context.Context, c tokens.Claims) error {
	// The denylist first: a revocation that was cut off wrote no more than that.
	platform := r.asPlatform(ctx)
	switch err := r.db.InTx(platform, func(tx sql.Tx) error {
		_, err := sql.Exec(platform, tx, getDenied, ofJTI{c.ID})
		return err
	}); {
	case err == nil:
		return tokens.ErrRevoked
	case !errors.Is(err, sql.ErrNotFound):
		return err
	}
	ctx, err := r.as(ctx, c.Tenant)
	if err != nil {
		return err
	}
	var s serviceRow
	if err := r.db.InTx(ctx, func(tx sql.Tx) error { s, err = sql.Exec(ctx, tx, getService, ofJTI{c.ID}); return err }); err != nil {
		return missing(err, tokens.ErrRevoked)
	}
	if s.Status == statusRevoked {
		return tokens.ErrRevoked
	}
	return r.active(ctx)
}

func (v view) Denylist(ctx context.Context) (out []string, err error) {
	leave, err := v.r.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	ctx = v.r.asPlatform(ctx)
	live := v.r.now().Add(-tokens.Skew) // the gateway takes a token for so long after its end
	err = v.r.db.InTx(ctx, func(tx sql.Tx) error {
		for after := ""; ; {
			page, err := sql.ExecList(ctx, tx, listDenied, ofJTI{after})
			if err != nil {
				return err
			}
			for _, d := range page {
				if d.Expires.After(live) {
					out = append(out, d.JTI)
				}
			}
			if len(page) < pageSize {
				return nil
			}
			after = page[len(page)-1].JTI
		}
	})
	slices.Sort(out)
	return out, err
}

// sweepEvery is how often the worker looks for what ends.
const sweepEvery = time.Hour

// follow sweeps at the start and then every hour.
func (r *row) follow(ctx context.Context) {
	for {
		if err := r.sweep(ctx); err != nil && ctx.Err() == nil {
			r.log.WarnContext(ctx, "what ends among the tokens was not seen to and is again", "in", sweepEvery, "error", err)
		}
		t, err := r.clk.After(r.act, sweepEvery)
		if err != nil {
			return // the row unloads
		}
		select {
		case <-t.C():
		case <-ctx.Done():
			return
		}
	}
}

// sweep raises ExpiringTopic for each service token of an active tenant that ends within Warn,
// once, and deletes what has ended.
func (r *row) sweep(ctx context.Context) error {
	ids, err := r.tenants.List(ctx)
	errs := []error{err}
	ended := r.now().Add(-tokens.Skew)
	for _, id := range ids {
		of, err := r.as(ctx, id)
		if err != nil {
			return err
		}
		errs = append(errs, r.warn(of), old(of, r, oldBootstraps, dropBootstrap, ended), old(of, r, oldServices, dropService, ended))
	}
	return errors.Join(append(errs, old(r.asPlatform(ctx), r, oldDenied, dropDenied, ended))...)
}

func (r *row) warn(ctx context.Context) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		due, err := sql.ExecList(ctx, tx, dueServices, dueWarning{Status: statusActive, Expires: r.now().Add(tokens.Warn)})
		if err != nil {
			return err
		}
		for _, s := range due {
			// Another worker may be at the same row: under its lock the row says so.
			s, err := sql.Exec(ctx, tx, lockService, touchJTI{s.JTI, r.now()})
			if errors.Is(err, sql.ErrNotFound) || err == nil && (s.Warned || s.Status != statusActive) {
				continue
			}
			if err != nil {
				return err
			}
			if _, err := sql.Exec(ctx, tx, warnedService, serviceWarned{s.JTI, true}); err != nil {
				return err
			}
			if err := r.raise(tx, tokens.ExpiringTopic, s.JTI, map[string]string{"name": s.Name, "expires": s.Expires.Format(rfc3339)}); err != nil {
				return err
			}
		}
		return nil
	})
}

// old deletes, for the tenant of ctx, the rows that list finds to have ended before the time.
func old[Row any](ctx context.Context, r *row, list sql.Operation[endsBefore, Row], drop sql.Operation[Row, none], before time.Time) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error {
		rows, err := sql.ExecList(ctx, tx, list, endsBefore{before})
		for _, row := range rows {
			if _, err := sql.Exec(ctx, tx, drop, row); err != nil && !errors.Is(err, sql.ErrNotFound) {
				return err
			}
		}
		return err
	})
}
