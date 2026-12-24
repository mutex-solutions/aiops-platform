// SPDX-License-Identifier: Apache-2.0

package envelope

import (
	"bytes"
	"sync"
	"time"
)

// Keep is how long an open data key stays in memory: the time for which a row reads its
// secrets on while kek does not answer, and for which a key that kek refuses still opens.
const Keep = time.Minute

// Keys holds the data keys that were opened lately (03-c3-kernel.md:481). A key is found by
// its tenant and by the wrapped bytes that it was opened from, so one that was changed in the
// store is asked of kek again. The zero value is ready.
type Keys struct {
	mu     sync.Mutex
	open   map[wrapped]kept
	closed bool
}

type wrapped struct{ tenant, bytes string }

type kept struct {
	key []byte
	at  time.Time
}

func (e kept) live() bool { return time.Since(e.at) < Keep }

// Get returns a copy of the key that Put was given for the tenant and the wrapped bytes, or
// nil once Keep has passed.
func (k *Keys) Get(tenant string, sealed []byte) []byte {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e, ok := k.open[wrapped{tenant, string(sealed)}]; ok && e.live() {
		return bytes.Clone(e.key)
	}
	return nil
}

// Put keeps a copy of key for Keep. A key that is kept already lives no longer by it.
func (k *Keys) Put(tenant string, sealed, key []byte) {
	at := wrapped{tenant, string(sealed)}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed || k.open[at].live() {
		return
	}
	if k.open == nil {
		k.open = map[wrapped]kept{}
	}
	k.open[at] = kept{bytes.Clone(key), time.Now()}
}

// Len is how many keys are held in memory, those whose time has passed included.
func (k *Keys) Len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.open)
}

// Sweep drops the keys whose time has passed.
func (k *Keys) Sweep() { k.drop(func(e kept) bool { return !e.live() }) }

// Close drops every key and keeps none from then on.
func (k *Keys) Close() {
	k.mu.Lock()
	k.closed = true
	k.mu.Unlock()
	k.drop(func(kept) bool { return true })
}

func (k *Keys) drop(gone func(kept) bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for at, e := range k.open {
		if gone(e) {
			clear(e.key)
			delete(k.open, at)
		}
	}
}
