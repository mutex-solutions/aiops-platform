// SPDX-License-Identifier: Apache-2.0

// Package keklocalfile is the provider of kek for a self-host (03-c3-kernel.md:112; ADR-064
// decision 14): it wraps the data key of each tenant with AES-256-GCM under one key, which
// the row config reads from a file of the deployment. It keeps no store.
package keklocalfile

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/kek-local-file"

// Config is the row config.
type Config struct {
	// Key is the 32 bytes of the key as they are or their text in base64, normally the reference
	// ${file:kek-key}. Whoever loses the file loses every secret.
	Key string `json:"key" title:"Key encryption key" description:"32-byte key, raw or base64-encoded, that protects the site's stored secrets." aiops:"secret"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(launch.DrainedKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{kek.Key},
	Validate: func(cfg *Config) error { _, err := keyOf(cfg.Key); return err },
	Apply: func(c *kernel.Context, cfg *Config) error {
		key, err := keyOf(cfg.Key)
		if err != nil {
			return err
		}
		v, err := newView(c, key)
		if err != nil {
			return err
		}
		if err := kek.Key.Provide(c, v); err != nil {
			return err
		}
		return launch.DrainedKey.Of(c).Register(c, kek.Key, v.Drained)
	},
})

// A wrapped key is the format, the id of the key, the nonce, and the sealed data key.
const (
	keySize = 32
	format  = 1
	idSize  = 8
	head    = 1 + idSize // what stands before the nonce
)

// keyOf returns the key that text holds. 32 bytes are the key itself. A store of secrets that takes text alone
// has their standard base64, which is longer, so no text is read in two ways, and both forms of one key open the
// same secrets (ADR-064 decision 14, the note of 2026-12-29). A line end behind the base64 is no part of it.
func keyOf(text string) ([]byte, error) {
	if len(text) == keySize {
		return []byte(text), nil
	}
	key, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil || len(key) != keySize {
		return nil, fmt.Errorf("kek-local-file: key must be %d bytes, or their text in base64, and has %d", keySize, len(text))
	}
	return key, nil
}

// view is what an activation provides.
type view struct {
	act  *kernel.Context
	head []byte // the format and the id of the key
	aead cipher.AEAD
	ops  metrics.Instrument
}

func newView(c *kernel.Context, key []byte) (view, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return view{}, err
	}
	// The nonce is random. One key seals far fewer data keys, one a tenant, than the 2^32
	// that a random nonce of 12 bytes allows.
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return view{}, err
	}
	id := hmac.New(sha256.New, key)
	id.Write([]byte("aiops kek id"))
	return view{act: c, head: append([]byte{format}, id.Sum(nil)[:idSize]...), aead: aead,
		ops: metrics.For(c).Counter("aiops_kek_operation_total", "The operations of kek.", "operation", "outcome")}, nil
}

// additional is the data that the seal covers beside the data key: the format, the id of the
// key and the tenant, each after its length.
func (v view) additional(tenant string) []byte {
	var out []byte
	for _, part := range [][]byte{v.head[:1], v.head[1:], []byte(tenant)} {
		out = append(binary.BigEndian.AppendUint64(out, uint64(len(part))), part...)
	}
	return out
}

// count records an operation that ended with *err.
func (v view) count(ctx context.Context, operation string, err *error) {
	outcome := "ok"
	if *err != nil {
		outcome = "error"
	}
	v.ops.Record(ctx, 1, operation, outcome)
}

func (v view) enter() (func(), error) {
	leave, ok := v.act.Enter()
	if !ok {
		return nil, fmt.Errorf("kek-local-file after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func tenantOf(ctx context.Context) (string, error) {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return "", kek.ErrTenantRequired
	}
	return h.Tenant(), ctx.Err()
}

func (v view) Wrap(ctx context.Context, dek []byte) (wrapped []byte, err error) {
	defer v.count(ctx, "wrap", &err)
	leave, err := v.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if len(dek) == 0 {
		return nil, kek.ErrEmptyKey
	}
	nonce := make([]byte, v.aead.NonceSize())
	_, _ = rand.Read(nonce) // it never fails: the program ends instead
	return v.aead.Seal(append(bytes.Clone(v.head), nonce...), nonce, dek, v.additional(tenant)), nil
}

func (v view) Unwrap(ctx context.Context, wrapped []byte) (dek []byte, err error) {
	defer v.count(ctx, "unwrap", &err)
	leave, err := v.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	n := head + v.aead.NonceSize()
	if len(wrapped) < n || !bytes.Equal(wrapped[:head], v.head) {
		return nil, kek.ErrWrapped
	}
	dek, err = v.aead.Open(nil, wrapped[head:n], wrapped[n:], v.additional(tenant))
	if err != nil {
		return nil, kek.ErrWrapped
	}
	return dek, nil
}

func (v view) KeyID(wrapped []byte) (id string, err error) {
	defer v.count(context.Background(), "key_id", &err)
	leave, err := v.enter()
	if err != nil {
		return "", err
	}
	defer leave()
	if len(wrapped) <= head+v.aead.NonceSize()+v.aead.Overhead() || wrapped[0] != format {
		return "", kek.ErrWrapped
	}
	return "local-file:" + hex.EncodeToString(wrapped[1:head]), nil
}

// Drained is false always. The row keeps no store and may read no other plugin's schema, so
// it cannot know whether a stored data key is still wrapped under its key, and a swap away
// from it fails closed until the rewrap of kek-kms at P2 (ADR-064 decision 29).
func (v view) Drained(ctx context.Context) (bool, error) { return false, ctx.Err() }
