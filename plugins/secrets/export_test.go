// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"context"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/secrets/internal/envelope"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// Rewrite is what a session that reached the database could do: under the handle of from it
// reads the stored secret of a scope and a name, and under that of to it stores what change
// returns for another. It opens nothing.
func Rewrite(db sql.DB, from, to context.Context, fromScope, fromName, toScope, toName string, change func(ciphertext []byte) []byte) error {
	var held sealed
	if err := db.InTx(from, func(tx sql.Tx) (err error) {
		held, err = sql.Exec(from, tx, getSecret, place{fromScope, fromName})
		return err
	}); err != nil {
		return err
	}
	return db.InTx(to, func(tx sql.Tx) error {
		_, err := sql.Exec(to, tx, putSecret, secret{toScope, toName, held.DEK, change(held.Ciphertext)})
		return err
	})
}

// Stored returns the sealed bytes of a secret, or sql.ErrNotFound.
func Stored(ctx context.Context, db sql.DB, scope, name string) (sealedValue []byte, err error) {
	err = db.InTx(ctx, func(tx sql.Tx) error {
		held, err := sql.Exec(ctx, tx, getSecret, place{scope, name})
		sealedValue = held.Ciphertext
		return err
	})
	return sealedValue, err
}

// StoredKey returns the id and the wrapped bytes of the data key of the tenant of ctx.
func StoredKey(ctx context.Context, db sql.DB) (id string, wrapped []byte, err error) {
	err = db.InTx(ctx, func(tx sql.Tx) error {
		keys, err := sql.ExecList(ctx, tx, getDEK, none{})
		for _, k := range keys {
			id, wrapped = k.ID, k.Wrapped
		}
		return err
	})
	return id, wrapped, err
}

// HeldKeys returns how many open data keys the row holds that s is a view of.
func HeldKeys(s secrets.Secrets) int { return s.(view).r.keys.Len() }

// OpenKeys runs what a row runs beside its calls, with one open data key, and returns how many
// the row holds once the key has been kept for long enough, before and after a sweep, and,
// with another key open, once the row has unloaded.
func OpenKeys(ctx context.Context) (before, after, unloaded int) {
	r := &row{}
	ctx, unload := context.WithCancel(ctx)
	done := make(chan error)
	go func() { done <- r.clearKeys(ctx) }()
	r.keys.Put("acme", []byte("wrapped"), []byte("open"))
	time.Sleep(envelope.Keep - time.Second)
	before = r.keys.Len()
	time.Sleep(envelope.Keep/4 + 2*time.Second)
	after = r.keys.Len()
	r.keys.Put("acme", []byte("wrapped"), []byte("open"))
	unload()
	<-done
	return before, after, r.keys.Len()
}
