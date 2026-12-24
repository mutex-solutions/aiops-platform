// SPDX-License-Identifier: Apache-2.0

package notifiers

import (
	"context"
	"sync"
)

// Turns lets the Sends of one message go one after the other, so that a notifier which records
// what it delivered finds the record of the one before. Its zero value is ready. It knows one
// process: where two send a message at once, the target alone can tell, by the id of the message.
type Turns struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

// Take waits for the turn of the message id. done ends the turn.
func (t *Turns) Take(ctx context.Context, id string) (done func(), err error) {
	for {
		t.mu.Lock()
		before, busy := t.held[id]
		if !busy {
			own := make(chan struct{})
			if t.held == nil {
				t.held = map[string]chan struct{}{}
			}
			t.held[id] = own
			t.mu.Unlock()
			return func() {
				t.mu.Lock()
				defer t.mu.Unlock()
				delete(t.held, id)
				close(own)
			}, nil
		}
		t.mu.Unlock()
		select {
		case <-before:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
