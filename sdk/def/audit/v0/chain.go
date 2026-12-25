// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// maxRecord bounds the strings of a record together, in bytes.
const maxRecord = 64 << 10

// ChainOf returns the id of the chain that an append in tx goes to: that of the platform for a
// transaction of platformSql, and every other one is of the tenant of its handle. It returns
// ErrInvalid for a transaction that takes no record, since it has ended.
func ChainOf(tx sql.Tx) (string, error) {
	if tx == nil {
		return "", fmt.Errorf("%w: an append needs a transaction", ErrInvalid)
	}
	if sql.Ended(tx) {
		return "", fmt.Errorf("%w: the transaction has ended", ErrInvalid)
	}
	if sql.OfPlatform(tx) {
		return Platform, nil
	}
	if id := tx.Tenant().Tenant(); id != "" {
		return id, nil
	}
	return "", ErrTenantRequired
}

// Check returns ErrInvalid for a record that every provider refuses from a caller: no
// action, the reserved one, a string that is not text on one line, or too long a record.
func (r Record) Check() error {
	switch {
	case r.Action == "":
		return fmt.Errorf("%w: a record needs an action", ErrInvalid)
	case r.Action == Sealed:
		return fmt.Errorf("%w: the action %s belongs to the provider", ErrInvalid, Sealed)
	case !r.text():
		return fmt.Errorf("%w: a string of the record of %q is not UTF-8 or holds a control character", ErrInvalid, r.Action)
	}
	n := len(r.Actor) + len(r.Action) + len(r.Object)
	for k, v := range r.Detail {
		n += len(k) + len(v)
	}
	if n > maxRecord {
		return fmt.Errorf("%w: the record of %q holds %d bytes, over %d", ErrInvalid, r.Action, n, maxRecord)
	}
	return nil
}

func (r Record) text() bool {
	for k, v := range r.Detail {
		if !text(k, v) {
			return false
		}
	}
	return text(r.Actor, r.Action, r.Object)
}

// text reports whether each string has one canonical form: JSON writes any byte that is no
// UTF-8 as the same replacement character.
func text(all ...string) bool {
	for _, s := range all {
		if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
			return false
		}
	}
	return true
}

// Digest is the SHA-256 of a detail as a JSON object with its keys in byte order; no detail
// is the empty object.
func Digest(detail map[string]string) [32]byte {
	if detail == nil {
		detail = map[string]string{}
	}
	return sha256.Sum256(canonical(detail))
}

// Link folds the event into the chain of a tenant: the SHA-256 of prev and of the canonical
// form of the event, a JSON object with the fields tenant, seq, at, plugin, row, actor,
// action, object and digest in this order. At is RFC 3339 in UTC with the digits of the
// second that are not zero, and the digest is in hexadecimal and stands for the detail.
func Link(prev [32]byte, tenant string, e Event) [32]byte {
	return sha256.Sum256(append(prev[:], canonical(struct {
		Tenant string `json:"tenant"`
		Seq    int64  `json:"seq"`
		At     string `json:"at"`
		Plugin string `json:"plugin"`
		Row    string `json:"row"`
		Actor  string `json:"actor"`
		Action string `json:"action"`
		Object string `json:"object"`
		Digest string `json:"digest"`
	}{tenant, e.Seq, e.At.UTC().Format(time.RFC3339Nano), e.Plugin, e.Row, e.Actor, e.Action, e.Object, hex.EncodeToString(e.Digest[:])})...))
}

// canonical is v as encoding/json writes it with no escape for HTML and no space.
func canonical(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // strings and integers alone: no error
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// Record is the record that a provider appends for a seal.
func (c Checkpoint) Record() Record {
	return Record{Action: Sealed, Detail: map[string]string{"seq": strconv.FormatInt(c.Seq, 10), "hash": hex.EncodeToString(c.Hash[:])}}
}

// Checkpoint returns the seal that a record of the action Sealed holds.
func (r Record) Checkpoint() (Checkpoint, bool) {
	seq, err := strconv.ParseInt(r.Detail["seq"], 10, 64)
	hash, errHash := hex.DecodeString(r.Detail["hash"])
	if r.Action != Sealed || err != nil || errHash != nil || len(hash) != 32 {
		return Checkpoint{}, false
	}
	return Checkpoint{seq, [32]byte(hash)}, true
}

// Verify computes a chain again from consecutive pages of its export and returns ErrBroken
// for the first thing that does not agree: a gap, a detail that its digest does not match, a
// page that does not follow the one before, or a seal, of a page or of an event of the action
// Sealed, whose hash is not the one that the events give. A first page with an After above 0
// is taken from its Prev, which the caller compares with a hash that it holds.
//
// A nil result proves the events up to the Head of the last page. Those behind it are not
// sealed yet. Pages that end before that Head are ErrPartial.
func Verify(first Page, more ...Page) error {
	broken := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrBroken}, a...)...)
	}
	at := Checkpoint{first.After, first.Prev}
	if at.Seq < 0 || at.Seq == 0 && at.Hash != [32]byte{} {
		return broken("the first page begins at %d with the hash %x", at.Seq, at.Hash)
	}
	hashes := map[int64][32]byte{at.Seq: at.Hash}
	var seals []Checkpoint
	var head int64
	for _, p := range append([]Page{first}, more...) {
		if p.Tenant != first.Tenant || p.After != at.Seq || p.Prev != at.Hash {
			return broken("the page of %q after %d does not follow the event %d of %q", p.Tenant, p.After, at.Seq, first.Tenant)
		}
		for _, e := range p.Events {
			switch {
			case e.Seq != at.Seq+1:
				return broken("the event %d follows the event %d", e.Seq, at.Seq)
			case !e.text() || !text(e.Plugin, e.Row) || e.Digest != Digest(e.Detail):
				return broken("the event %d does not match its digest", e.Seq)
			}
			at = Checkpoint{e.Seq, Link(at.Hash, p.Tenant, e)}
			hashes[at.Seq] = at.Hash
			if e.Action == Sealed {
				c, ok := e.Checkpoint()
				if !ok {
					return broken("the event %d holds no seal", e.Seq)
				}
				seals = append(seals, c)
			}
		}
		seals = append(append(seals, p.Checkpoints...), p.Head)
		head = p.Head.Seq
	}
	partial := false
	for _, c := range seals {
		hash, held := hashes[c.Seq]
		switch {
		case c.Seq > head:
			return broken("a seal of the event %d is above the head %d", c.Seq, head)
		case c.Seq > at.Seq:
			partial = true
		case held && hash != c.Hash:
			return broken("the seal of the event %d holds another hash", c.Seq)
		}
	}
	if partial {
		return fmt.Errorf("%w: at %d of %d", ErrPartial, at.Seq, head)
	}
	return nil
}
