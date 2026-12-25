// SPDX-License-Identifier: Apache-2.0

package issuer

import (
	"context"
	"errors"
	"slices"
	"strconv"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// lock reads the lines of an agent and holds them until tx ends. It is errAgain where another
// transaction opened or ended one meanwhile. An agent with no line has nothing to hold: of two
// calls that open its first line the database refuses one, and again tries it once more.
func (r *row) lock(ctx context.Context, tx sql.Tx, id string) ([]lineRow, error) {
	seen, err := sql.ExecList(ctx, tx, listLines, ofClient{id})
	if err != nil {
		return nil, err
	}
	var held []lineRow
	for _, l := range seen {
		got, err := sql.Exec(ctx, tx, lockLine, touchLine{Client: id, Line: l.Line, Updated: r.now()})
		if err != nil {
			return nil, missing(err, errAgain)
		}
		held = append(held, got)
	}
	now, err := sql.ExecList(ctx, tx, listLines, ofClient{id})
	if err == nil && !slices.EqualFunc(now, held, func(a, b lineRow) bool { return a.Line == b.Line }) {
		err = errAgain
	}
	return held, err
}

// change has fn change an agent of the tenant of ctx, writes what it leaves and says it, in one
// transaction. Where fn answers an error that matches keep, what it left is written all the same.
func (r *row) change(ctx context.Context, id string, keep error, fn func(sql.Tx, *tokens.Client) (action string, detail map[string]string, err error)) error {
	return again(ctx, func() error {
		var refused error
		err := r.db.InTx(ctx, func(tx sql.Tx) error {
			held, err := r.lock(ctx, tx, id)
			if err != nil {
				return err
			}
			c := client(id, held)
			action, detail, err := fn(tx, &c)
			if refused = nil; err != nil {
				if keep == nil || !errors.Is(err, keep) {
					return err
				}
				refused = err
			}
			left := lines(c, r.now())
			for _, l := range left {
				op := addLine
				if slices.ContainsFunc(held, func(h lineRow) bool { return h.Line == l.Line }) {
					op = putLine
				}
				if _, err := sql.Exec(ctx, tx, op, l); err != nil {
					return err
				}
			}
			for _, h := range held {
				if !slices.ContainsFunc(left, func(l lineRow) bool { return l.Line == h.Line }) {
					if _, err := sql.Exec(ctx, tx, dropLine, lineKey{id, h.Line}); err != nil {
						return err
					}
				}
			}
			if action == "" {
				return nil
			}
			return r.said(ctx, tx, action, id, detail)
		})
		return errors.Join(err, refused)
	})
}

func (v view) Issue(ctx context.Context, g tokens.Grant, a tokens.Agent) (string, error) {
	leave, err := v.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	if err := a.Check(g.Tenant); err != nil {
		return "", err
	}
	if ctx, err = v.r.as(ctx, g.Tenant); err != nil {
		return "", err
	}
	if err := v.r.active(ctx); err != nil {
		return "", err
	}
	secret := tokens.NewSecret()
	if err := v.r.change(ctx, a.ID, nil, func(tx sql.Tx, c *tokens.Client) (string, map[string]string, error) {
		if err := v.r.spend(ctx, tx, g.ID); err != nil {
			return "", nil, err
		}
		n, err := c.Open(tokens.Hash(secret), v.r.now())
		c.Kind, c.Pods = a.Kind, a.Pods
		return "agent_client.issued", map[string]string{"line": strconv.Itoa(n), "bootstrapToken": g.ID}, err
	}); err != nil {
		return "", err
	}
	return secret, nil
}

// proven returns the agent that holds the secret, and where, once its tenant is seen to be active.
// With use the call is a use of the secret.
func (r *row) proven(ctx context.Context, id, secret string, use bool) (_ context.Context, c tokens.Client, p tokens.Place, err error) {
	hash := tokens.Hash(secret)
	tenant, ok := tokens.ParseClientID(id)
	if !ok {
		_, err := c.Find(hash, r.now()) // as long as one that is a client id
		return ctx, c, p, err
	}
	if ctx, err = r.as(ctx, tenant); err != nil {
		return ctx, c, p, err
	}
	if err := again(ctx, func() error {
		return r.db.InTx(ctx, func(tx sql.Tx) error {
			held, err := sql.ExecList(ctx, tx, listLines, ofClient{id})
			if err != nil {
				return err
			}
			now := r.now()
			c = client(id, held)
			if p, err = c.Find(hash, now); err != nil || !use || !c.Use(p, now) {
				return err
			}
			// The hash is in the key: the use of a secret that was replaced meanwhile is nothing.
			if p.Newer {
				_, err = sql.Exec(ctx, tx, noteNewer, useNewer{Client: id, Line: int32(p.Line), Hash: hash[:], Used: now})
			} else {
				_, err = sql.Exec(ctx, tx, noteUse, useSecret{Client: id, Line: int32(p.Line), Hash: hash[:], Used: now})
			}
			return missing(err, errAgain)
		})
	}); err != nil {
		return ctx, c, p, err
	}
	return ctx, c, p, r.active(ctx)
}

func (v view) CheckClient(ctx context.Context, id, secret string) error {
	leave, err := v.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	_, _, _, err = v.r.proven(ctx, id, secret, false)
	return err
}

func (v view) Reissue(ctx context.Context, id, secret string, pods int) (string, error) {
	leave, err := v.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	if err := tokens.CheckPods(pods); err != nil {
		return "", err
	}
	if ctx, _, _, err = v.r.proven(ctx, id, secret, false); err != nil {
		return "", err
	}
	next := tokens.NewSecret()
	if err := v.r.change(ctx, id, tokens.ErrRotating, func(_ sql.Tx, c *tokens.Client) (string, map[string]string, error) {
		p, err := c.Find(tokens.Hash(secret), v.r.now())
		if err != nil {
			return "", nil, err
		}
		if err := c.Rotate(p, tokens.Hash(next), v.r.now()); err != nil {
			return "", nil, err
		}
		if pods != 0 && c.Kind == tokens.Cluster {
			c.Pods = pods
		}
		return "agent_client.rotated", map[string]string{"line": strconv.Itoa(p.Line)}, nil
	}); err != nil {
		return "", err
	}
	return next, nil
}

func (v view) Client(ctx context.Context, id string) (tokens.Client, error) {
	_, leave, err := v.r.of(ctx)
	if err != nil {
		return tokens.Client{}, err
	}
	defer leave()
	var held []lineRow
	if err := v.r.db.InTx(ctx, func(tx sql.Tx) error { held, err = sql.ExecList(ctx, tx, listLines, ofClient{id}); return err }); err != nil {
		return tokens.Client{}, err
	}
	if len(held) == 0 {
		return tokens.Client{}, tokens.ErrNotFound
	}
	return client(id, held).Shown(v.r.now()), nil
}

// operate is change for the operator of the tenant of ctx.
func (v view) operate(ctx context.Context, id string, fn func(*tokens.Client) (string, map[string]string, error)) error {
	tenant, leave, err := v.r.of(ctx)
	if err != nil {
		return err
	}
	defer leave()
	if of, ok := tokens.ParseClientID(id); !ok || of != tenant {
		return tokens.ErrNotFound
	}
	return v.r.change(ctx, id, nil, func(_ sql.Tx, c *tokens.Client) (string, map[string]string, error) { return fn(c) })
}

func (v view) SetPods(ctx context.Context, id string, pods int) error {
	return v.operate(ctx, id, func(c *tokens.Client) (string, map[string]string, error) {
		switch {
		case len(c.Lines) == 0:
			return "", nil, tokens.ErrNotFound
		case c.Kind != tokens.Cluster:
			return "", nil, tokens.ErrInvalid
		}
		c.Pods = pods
		return "", nil, tokens.CheckPods(pods) // the sweeper calls it, and it gives nobody anything
	})
}

func (v view) Retire(ctx context.Context, id string, line int, older bool) error {
	return v.operate(ctx, id, func(c *tokens.Client) (string, map[string]string, error) {
		return "agent_client.retired", map[string]string{"line": strconv.Itoa(line), "older": strconv.FormatBool(older)}, c.End(line, older)
	})
}

func (v view) Revoke(ctx context.Context, id string) error {
	return v.operate(ctx, id, func(c *tokens.Client) (string, map[string]string, error) {
		if c.Revoked {
			return "", nil, nil
		}
		c.Revoked = true
		return "agent_client.revoked", nil, nil
	})
}
