// SPDX-License-Identifier: Apache-2.0

package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// claims is what a token signs (ADR-066 decision 8).
type claims struct {
	Tenant string    `json:"tenant"`
	ID     string    `json:"change"`
	Digest []byte    `json:"digest"`
	Ends   time.Time `json:"ends"`
	Nonce  string    `json:"nonce"`
}

// ring holds the key that signs and the one before it, which no token outlives: a key signs for
// longer than a token and the longest call last, as Validate has it. They are nowhere but here, so
// a restart voids every token.
type ring struct {
	mu        sync.Mutex
	key, last ed25519.PrivateKey
	made      time.Time
}

// rotate puts a new key in the place of one that is older than every.
func (k *ring) rotate(now time.Time, every time.Duration) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key != nil && now.Sub(k.made) < every {
		return nil
	}
	_, fresh, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	k.key, k.last, k.made = fresh, k.key, now
	return nil
}

func text(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func (k *ring) sign(c claims) (changes.ChangeToken, error) {
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return changes.ChangeToken(text(body) + "." + text(ed25519.Sign(k.key, body))), nil
}

// read returns what t signs, and false for a token that no key of the ring signed. A token has one
// spelling, since credential-lease knows the token that had its lease by its text.
func (k *ring) read(t changes.ChangeToken) (c claims, ok bool) {
	head, tail, _ := strings.Cut(string(t), ".")
	body, err := base64.RawURLEncoding.DecodeString(head)
	sig, serr := base64.RawURLEncoding.DecodeString(tail)
	if err != nil || serr != nil || text(body)+"."+text(sig) != string(t) {
		return c, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, key := range []ed25519.PrivateKey{k.key, k.last} {
		if key != nil && ed25519.Verify(key.Public().(ed25519.PublicKey), body, sig) {
			return c, json.Unmarshal(body, &c) == nil
		}
	}
	return c, false
}

// Memory is what the activations of the row share: the calls whose tokens they signed and that have
// no report. A row that leaves can write nothing any more, so the next one of the process ends what
// it left. Where no next one comes, or the process is gone, the job of the call does.
type Memory struct {
	mu    sync.Mutex
	calls map[string]call // by nonce
}

type call struct {
	handle tenants.Handle // of the caller of Dispatch
	change string
	signer *row // nil once that activation has left
}

func (m *Memory) add(nonce string, c call) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.calls == nil {
		m.calls = map[string]call{}
	}
	m.calls[nonce] = c
}

func (m *Memory) drop(nonce string) { m.mu.Lock(); defer m.mu.Unlock(); delete(m.calls, nonce) }

// live reports whether an activation of this process can take the report of the call.
func (m *Memory) live(nonce string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[nonce].signer != nil
}

// of returns the calls that signer signed for, and for nil those of the activations that left.
func (m *Memory) of(signer *row) map[string]call {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]call{}
	for nonce, c := range m.calls {
		if c.signer == signer {
			out[nonce] = c
		}
	}
	return out
}

func (m *Memory) leave(signer *row) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for nonce, c := range m.calls {
		if c.signer == signer {
			c.signer = nil
			m.calls[nonce] = c
		}
	}
}
