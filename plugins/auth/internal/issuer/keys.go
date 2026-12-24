// SPDX-License-Identifier: Apache-2.0

package issuer

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// ring is the signing keys as this process read them last, with the private halves that it
// opened. A key signs MinMargin after its publication at the earliest, so by then every process
// has read it.
type ring struct {
	turn chan struct{} // held by the one that reads

	mu      sync.Mutex
	rows    []keyRow
	read    time.Time // zero for rows that are to be read again
	failed  time.Time // when the last read failed, zero after one that did not
	private map[string]*ecdsa.PrivateKey
}

// How long the keys last in memory, and how often a token that names an unknown one has them read.
const ringFor, unknownEvery = 10 * time.Second, time.Second

// A database may be silent and not refuse. So who has keys waits readWait for newer ones, which is
// less than an agent has for its registration, and asks again no sooner than restFor after a failure.
const readWait, restFor = time.Second, 5 * time.Second

// held returns the keys, read again where they are old or do not hold kid, "" for any. Where the
// database does not answer it returns those that it has: a token is checked during an outage.
func (r *row) held(ctx context.Context, kid string) ([]keyRow, error) {
	// ok says that the keys will do, and known that they hold kid.
	look := func() (rows []keyRow, ok, known bool) {
		r.keys.mu.Lock()
		defer r.keys.mu.Unlock()
		known = kid == "" || slices.ContainsFunc(r.keys.rows, func(k keyRow) bool { return k.Kid == kid })
		within := func(since time.Time, d time.Duration) bool {
			age := r.now().Sub(since)
			return !since.IsZero() && age >= 0 && (known && age < d || age < unknownEvery)
		}
		return r.keys.rows, within(r.keys.read, ringFor) || r.keys.rows != nil && within(r.keys.failed, restFor), known
	}
	old, ok, known := look()
	if ok {
		return old, nil
	}
	short := ctx
	if old != nil {
		var cancel context.CancelFunc
		short, cancel = context.WithTimeout(ctx, readWait)
		defer cancel()
	}
	select {
	case r.keys.turn <- struct{}{}:
	default:
		if old != nil && known {
			return old, nil // another call reads newer ones, and may wait for them in vain
		}
		select {
		case r.keys.turn <- struct{}{}:
		case <-short.Done():
			if old != nil {
				return old, nil
			}
			return nil, ctx.Err()
		}
	}
	defer func() { <-r.keys.turn }()
	if old, ok, _ = look(); ok { // another call read them meanwhile
		return old, nil
	}
	at := r.now()
	rows, err := r.stored(short)
	r.keys.mu.Lock()
	defer r.keys.mu.Unlock()
	if err != nil {
		if old != nil {
			if ctx.Err() == nil { // or it is the caller who left
				r.keys.failed = r.now()
			}
			return old, nil
		}
		return nil, err
	}
	r.keys.rows, r.keys.read, r.keys.failed = rows, at, time.Time{}
	for kid := range r.keys.private {
		if !slices.ContainsFunc(rows, func(k keyRow) bool { return k.Kid == kid }) {
			delete(r.keys.private, kid)
		}
	}
	return rows, nil
}

// stored reads the keys as they are now, newest first.
func (r *row) stored(ctx context.Context) (rows []keyRow, err error) {
	err = r.cell.InTx(ctx, func(tx sql.Tx) error { rows, err = sql.ExecList(ctx, tx, listKey, none{}); return err })
	return rows, err
}

func (r *row) forget() {
	r.keys.mu.Lock()
	defer r.keys.mu.Unlock()
	r.keys.read, r.keys.failed = time.Time{}, time.Time{}
}

// signer returns the key of the purpose that signs now, with its private half.
func (r *row) signer(ctx context.Context, p tokens.Purpose) (kid string, key *ecdsa.PrivateKey, err error) {
	rows, err := r.held(ctx, "")
	if err != nil {
		return "", nil, err
	}
	k, err := tokens.Signer(states(rows), p, r.now())
	if err != nil {
		return "", nil, err
	}
	r.keys.mu.Lock()
	key = r.keys.private[k.Kid]
	r.keys.mu.Unlock()
	if key != nil {
		return k.Kid, key, nil
	}
	i := slices.IndexFunc(rows, func(h keyRow) bool { return h.Kid == k.Kid })
	der, err := r.kek.Unwrap(r.asPlatform(ctx), rows[i].Wrapped)
	if err != nil {
		return "", nil, fmt.Errorf("auth: the signing key %s: %w", k.Kid, err)
	}
	defer clear(der)
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return "", nil, fmt.Errorf("auth: the signing key %s does not parse", k.Kid)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return "", nil, fmt.Errorf("auth: the signing key %s is a %T", k.Kid, parsed)
	}
	r.keys.mu.Lock()
	defer r.keys.mu.Unlock()
	if r.keys.private == nil {
		r.keys.private = map[string]*ecdsa.PrivateKey{}
	}
	r.keys.private[k.Kid] = key
	return k.Kid, key, nil
}

type keys struct{ r *row }

// turnKeys has fn change the keys of the cell, which it holds until the end of the transaction.
func (r *row) turnKeys(ctx context.Context, fn func(sql.Tx, []tokens.SigningKey) error) error {
	defer r.forget()
	return again(ctx, func() error {
		return r.cell.InTx(ctx, func(tx sql.Tx) error {
			rows, err := sql.ExecList(ctx, tx, listKey, none{})
			if err != nil {
				return err
			}
			slices.SortFunc(rows, func(a, b keyRow) int { return cmp.Compare(a.Kid, b.Kid) }) // one order for the locks
			for i, k := range rows {
				if rows[i], err = sql.Exec(ctx, tx, lockKey, touchKey{k.Kid, r.now()}); err != nil {
					return missing(err, errAgain)
				}
			}
			return fn(tx, states(rows))
		})
	})
}

func (k keys) List(ctx context.Context) ([]tokens.SigningKey, error) {
	leave, err := k.r.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	rows, err := k.r.stored(ctx)
	return states(rows), err
}

func (k keys) Next(ctx context.Context, p tokens.Purpose) (string, error) {
	leave, err := k.r.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	switch {
	case p != tokens.Edge && p != tokens.Admins:
		return "", tokens.ErrInvalid
	case p == tokens.Admins && !k.r.worker:
		return "", tokens.ErrRole
	}
	made, err := k.r.make(ctx, p)
	if err != nil {
		return "", err
	}
	var kid string
	err = k.r.turnKeys(ctx, func(tx sql.Tx, held []tokens.SigningKey) error {
		if i := slices.IndexFunc(held, func(h tokens.SigningKey) bool { return h.Purpose == p && h.Published.IsZero() }); i >= 0 {
			kid = held[i].Kid
			return nil
		}
		kid = made.Kid
		if _, err := sql.Exec(ctx, tx, addKey, made); err != nil { // of two at once an index refuses one
			return err
		}
		return k.r.said(ctx, tx, "signing_key.created", made.Kid, map[string]string{"purpose": string(p)})
	})
	return kid, err
}

// make returns a new key, whose private half is sealed for the reserved id platform (ADR-068
// decision 3).
func (r *row) make(ctx context.Context, p tokens.Purpose) (keyRow, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return keyRow{}, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return keyRow{}, err
	}
	defer clear(der)
	wrapped, err := r.kek.Wrap(r.asPlatform(ctx), der)
	if err != nil {
		return keyRow{}, err
	}
	now := r.now()
	k := keyRow{Kid: tokens.NewUUID(), Purpose: string(p), Wrapped: wrapped, Created: now, Updated: now}
	public, err := json.Marshal(jose.JSONWebKey{Key: key.Public(), KeyID: k.Kid, Algorithm: string(jose.ES256), Use: "sig"})
	k.Public = string(public)
	return k, err
}

func (k keys) Rendered(ctx context.Context, kid string) error {
	leave, err := k.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	return k.r.turnKeys(ctx, func(tx sql.Tx, held []tokens.SigningKey) error {
		i := slices.IndexFunc(held, func(h tokens.SigningKey) bool { return h.Kid == kid })
		if i < 0 {
			return tokens.ErrNotFound
		}
		if !held[i].Rendered.IsZero() {
			return nil
		}
		held[i].Rendered = k.r.now()
		_, err := sql.Exec(ctx, tx, putKey, times(held[i]))
		return err
	})
}

func (k keys) Publish(ctx context.Context, kid string, margin time.Duration) error {
	leave, err := k.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	return k.r.turnKeys(ctx, func(tx sql.Tx, held []tokens.SigningKey) error {
		changed, err := tokens.PublishKey(held, kid, k.r.now(), margin)
		if err != nil || len(changed) == 0 {
			return err
		}
		for _, c := range changed {
			if _, err := sql.Exec(ctx, tx, putKey, times(c)); err != nil {
				return err
			}
		}
		return k.r.said(ctx, tx, "signing_key.published", kid, map[string]string{"purpose": string(changed[0].Purpose), "notBefore": changed[0].NotBefore.Format(rfc3339)})
	})
}

func (k keys) Retire(ctx context.Context) (gone []string, err error) {
	leave, err := k.r.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	err = k.r.turnKeys(ctx, func(tx sql.Tx, held []tokens.SigningKey) error {
		gone = nil
		for _, h := range tokens.Ended(held, k.r.now()) {
			if err := k.r.drop(ctx, tx, h.Kid, "signing_key.retired"); err != nil {
				return err
			}
			gone = append(gone, h.Kid)
		}
		return nil
	})
	return gone, err
}

func (k keys) Drop(ctx context.Context, kid string) error {
	leave, err := k.r.enter()
	if err != nil {
		return err
	}
	defer leave()
	err = k.r.turnKeys(ctx, func(tx sql.Tx, held []tokens.SigningKey) error {
		changed, ok, err := tokens.DropKey(held, kid, k.r.now())
		if err != nil {
			return err
		}
		if ok {
			if _, err := sql.Exec(ctx, tx, putKey, times(changed)); err != nil {
				return err
			}
		}
		return k.r.drop(ctx, tx, kid, "signing_key.dropped")
	})
	if err == nil { // not even an outage brings it back
		k.r.keys.mu.Lock()
		defer k.r.keys.mu.Unlock()
		k.r.keys.rows = nil
	}
	return err
}

func (r *row) drop(ctx context.Context, tx sql.Tx, kid, action string) error {
	if _, err := sql.Exec(ctx, tx, dropKey, ofKid{kid}); err != nil {
		return missing(err, tokens.ErrNotFound)
	}
	return r.said(ctx, tx, action, kid, nil)
}

func (v view) JWKS(ctx context.Context) ([]byte, error) { return v.jwks(ctx, tokens.Edge) }

func (v view) AdminJWKS(ctx context.Context) ([]byte, error) { return v.jwks(ctx, tokens.Admins) }

// jwks reads the keys of the purpose from the database, since the gateway renders what it gets.
func (v view) jwks(ctx context.Context, p tokens.Purpose) ([]byte, error) {
	leave, err := v.r.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	rows, err := v.r.stored(ctx)
	if err != nil {
		return nil, err
	}
	var set bytes.Buffer
	set.WriteString(`{"keys":[`)
	for i, k := range tokens.Listed(states(rows), p, v.r.now()) {
		if i > 0 {
			set.WriteByte(',')
		}
		set.WriteString(rows[slices.IndexFunc(rows, func(h keyRow) bool { return h.Kid == k.Kid })].Public)
	}
	set.WriteString(`]}`)
	return set.Bytes(), nil
}

// known returns the public key that a token names, with the purpose that it signs for.
func (r *row) known(ctx context.Context, kid string) (jose.JSONWebKey, tokens.Purpose, error) {
	rows, err := r.held(ctx, kid)
	if err != nil {
		return jose.JSONWebKey{}, "", err
	}
	i := slices.IndexFunc(rows, func(h keyRow) bool { return h.Kid == kid && kid != "" })
	if i < 0 {
		return jose.JSONWebKey{}, "", tokens.ErrRefused
	}
	p := tokens.Purpose(rows[i].Purpose)
	var k jose.JSONWebKey
	if len(tokens.Listed([]tokens.SigningKey{rows[i].state()}, p, r.now())) == 0 {
		return k, p, tokens.ErrRefused
	}
	if err := k.UnmarshalJSON([]byte(rows[i].Public)); err != nil {
		return k, p, errors.New("auth: the public half of a signing key does not parse")
	}
	return k, p, nil
}
