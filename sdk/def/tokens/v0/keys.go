// SPDX-License-Identifier: Apache-2.0

package tokens

import (
	"slices"
	"time"
)

// Purpose says whose tokens a signing key signs.
type Purpose string

// The purposes. A key is of one issuer: the edge's signs for agents and services.
const (
	Edge   Purpose = "edge"
	Admins Purpose = "admin"
)

// SigningKey is the state of one signing key, whose zero times are not reached.
type SigningKey struct {
	Kid     string
	Purpose Purpose
	Created time.Time
	// Rendered is when the gateway was asked for a render with the key, and Published when every
	// ready replica of it served the key.
	Rendered, Published time.Time
	// NotBefore is when the key signs from.
	NotBefore time.Time
	// RetireAfter is when the last token of an agent that it signed has ended, once another key
	// was published.
	RetireAfter time.Time
	// HeldUntil is when the last service token that it signed has ended: a service token lives
	// longer than the key signs.
	HeldUntil time.Time
}

// ended reports whether no token of k is left, and none comes.
func (k SigningKey) ended(now time.Time) bool {
	return !k.RetireAfter.IsZero() && !now.Before(k.RetireAfter) && !now.Before(k.HeldUntil)
}

// Listed returns the keys of the purpose that a verifier knows at now.
func Listed(keys []SigningKey, p Purpose, now time.Time) (out []SigningKey) {
	for _, k := range keys {
		if k.Purpose == p && !k.ended(now) {
			out = append(out, k)
		}
	}
	return out
}

// Ended returns the keys that Retire deletes at now.
func Ended(keys []SigningKey, now time.Time) (out []SigningKey) {
	for _, k := range keys {
		if k.ended(now) {
			out = append(out, k)
		}
	}
	return out
}

// Signer returns the key of the purpose that signs at now: of those that are published, whose
// NotBefore has passed and that no token would outlive, the newest. It is ErrNoKey for none.
func Signer(keys []SigningKey, p Purpose, now time.Time) (SigningKey, error) {
	var best SigningKey
	for _, k := range keys {
		short := !k.RetireAfter.IsZero() && k.RetireAfter.Before(now.Add(TTL+Skew))
		if k.Purpose == p && !k.Published.IsZero() && !now.Before(k.NotBefore) && !short && k.NotBefore.After(best.NotBefore) {
			best = k
		}
	}
	if best.Kid == "" {
		return SigningKey{}, ErrNoKey
	}
	return best, nil
}

// PublishKey returns the keys that change when kid is published at now with the margin: the key,
// and each published one of its purpose that had no end yet. It is nil for a key that is
// published already.
func PublishKey(keys []SigningKey, kid string, now time.Time, margin time.Duration) ([]SigningKey, error) {
	i := slices.IndexFunc(keys, func(k SigningKey) bool { return k.Kid == kid })
	switch {
	case i < 0:
		return nil, ErrNotFound
	case !keys[i].Published.IsZero():
		return nil, nil
	case keys[i].Rendered.IsZero() || margin < MinMargin:
		return nil, ErrInvalid
	}
	k := keys[i]
	k.Published, k.NotBefore = now, now.Add(margin)
	changed := []SigningKey{k}
	for _, old := range keys {
		if old.Purpose == k.Purpose && !old.Published.IsZero() && old.RetireAfter.IsZero() {
			old.RetireAfter = k.NotBefore.Add(TTL + Skew)
			changed = append(changed, old)
		}
	}
	return changed, nil
}

// DropKey returns the key that changes when kid is dropped at now: the newest that is left of its
// purpose, where the key that ended it is the one that goes. It signs again and has no end, since
// the gateway still serves it. ok is false for none.
func DropKey(keys []SigningKey, kid string, now time.Time) (changed SigningKey, ok bool, err error) {
	i := slices.IndexFunc(keys, func(k SigningKey) bool { return k.Kid == kid })
	if i < 0 {
		return SigningKey{}, false, ErrNotFound
	}
	for _, k := range keys {
		if k.Kid == kid || k.Purpose != keys[i].Purpose || k.Published.IsZero() || k.ended(now) {
			continue
		}
		if k.RetireAfter.IsZero() { // what ended the others is left
			return SigningKey{}, false, nil
		}
		if k.NotBefore.After(changed.NotBefore) {
			changed = k
		}
	}
	if changed.Kid == "" {
		return SigningKey{}, false, nil
	}
	changed.RetireAfter = time.Time{}
	return changed, true, nil
}
