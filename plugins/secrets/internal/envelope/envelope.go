// SPDX-License-Identifier: Apache-2.0

// Package envelope seals the value of a secret under the data key of its tenant, bound to
// the row it is written to (ADR-064 decision 13, "The additional data").
package envelope

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
)

// NewKey returns a data key of AES-256 and a random id for it. The two are independent, so
// the id says nothing of the key.
func NewKey() (id string, key []byte) {
	random := make([]byte, 16+32)
	_, _ = rand.Read(random) // it never fails: the program ends instead
	return hex.EncodeToString(random[:16]), random[16:]
}

// Row is the row that a sealed value opens in: its tenant, scope and name, and the id of the
// data key that it is under.
type Row struct{ Tenant, Scope, Name, KeyID string }

// additional is what the seal covers beside the value: each part of r after its length, so
// no two rows give the same bytes.
func (r Row) additional() []byte {
	var out []byte
	for _, part := range []string{r.Tenant, r.Scope, r.Name, r.KeyID} {
		out = append(binary.BigEndian.AppendUint64(out, uint64(len(part))), part...)
	}
	return out
}

// gcm puts a random nonce before what it seals. One key seals every value that a tenant ever
// writes, far fewer than the 2^32 that such a nonce of 12 bytes allows.
func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Seal returns value sealed under key for r.
func Seal(key []byte, r Row, value []byte) ([]byte, error) {
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, value, r.additional()), nil
}

// Open returns the value that Seal was given for r under key, never nil, and an error for
// anything else. No error holds a part of the value or of the key.
func Open(key []byte, r Row, sealed []byte) ([]byte, error) {
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	return aead.Open([]byte{}, nil, sealed, r.additional())
}
