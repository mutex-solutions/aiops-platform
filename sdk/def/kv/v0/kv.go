// SPDX-License-Identifier: Apache-2.0

// Package kv is the definition of small keyed state with TTL under the caller's
// tenant and scope prefix (00-decisions.md:215; ADR-064 decision 10). Writes in
// SetTx and DeleteTx join the caller's sql transaction; all other calls commit on
// their own under the provider's role and the caller's tenant handle.
package kv

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the kv key, class -: open provider and consumer (ADR-064 decision 10).
var Key = kernel.NewKey[KV]("kv", 0)

// Errors of the kv definition.
var (
	// ErrKeyRequired refuses a key that breaks the rule of CheckKey.
	ErrKeyRequired    = errors.New("kv: a key is required, 1 to 512 bytes of UTF-8 with no control character")
	ErrTenantRequired = errors.New("kv: a tenant handle is required")
	ErrInvalidTTL     = errors.New("kv: ttl must not be negative")
)

const maxKey = 512 // bytes

// CheckKey is the rule of a key, which every provider applies: ErrKeyRequired or nil.
func CheckKey(key string) error {
	if key == "" || len(key) > maxKey || !utf8.ValidString(key) || strings.ContainsFunc(key, unicode.IsControl) {
		return ErrKeyRequired
	}
	return nil
}

// KV is the kv view of one row. Its entries belong to the scope of that row, the installed
// artifact it mounts under or else its plugin, and to one tenant: that of the handle in ctx,
// or of the transaction (ADR-064 decision 26). Without one a call is ErrTenantRequired. A
// TTL of zero means no expiry, and any other counts from the call. Every method but Drained returns kernel.ErrInactive once the
// provider is released.
type KV interface {
	// Get returns a copy of the value, and false when the key is absent or expired.
	Get(ctx context.Context, key string) ([]byte, bool, error)
	// Set writes the entry in a transaction of its own. A nil value is stored as an empty one.
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	// SetTx and DeleteTx join the caller's transaction: they take effect when it commits,
	// and leave the caller's own statements before and after them as they were.
	SetTx(tx sql.Tx, key string, value []byte, ttl time.Duration) error
	DeleteTx(tx sql.Tx, key string) error
	// Sweep removes the expired entries of every tenant and scope now and reports how many
	// it removed. A provider also sweeps on its own, so no caller has to.
	Sweep(ctx context.Context) (int, error)
	// Drained is true only when the provider holds no entry of any scope or tenant, expired
	// ones included (ADR-064 decision 29). It takes no lease on the provider, so it answers
	// from a disposer after the provider quiesced.
	Drained(ctx context.Context) (bool, error)
}
