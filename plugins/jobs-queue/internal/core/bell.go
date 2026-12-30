// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"time"
)

// doorbell is the channel on which River says, as a transaction commits, that it has a job for a queue.
// Every login of the database may write to it, so all that this row does for it is to look for the jobs of
// that queue at the next glance: whoever rings it makes no more than that look.
const doorbell = schema + ".river_insert"

// bell says when the database is asked for the jobs of a queue.
type bell struct {
	rung bool      // since the last look: a job came, or that look found more than it could take
	next time.Time // the next look without that
}

// looks reports whether it is time to ask for the jobs of the queue, and takes the ring if so. What comes
// from then on rings again.
func (r *row) looks(queue string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, now := r.bells[queue], time.Now()
	if b == nil {
		if r.bells == nil {
			r.bells = map[string]*bell{}
		}
		b = &bell{}
		r.bells[queue] = b
	}
	if !b.rung && now.Before(b.next) {
		return false
	}
	b.rung, b.next = false, now.Add(r.pace+rand.N(r.pace/10+1))
	return true
}

// ring has the next glance look for the jobs of the queue, or of every one where it is "". A queue that this
// process does not work is none.
func (r *row) ring(queue string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, b := range r.bells {
		b.rung = b.rung || queue == "" || name == queue
	}
}

// listen rings for each job that is enqueued, on a connection of its own. One that is lost is made again and
// rings for all, since PostgreSQL repeats no notification. Without it jobs start by the pace alone.
func (r *row) listen(std context.Context) error {
	for wait := time.Second; ; wait = min(2*wait, 10*time.Second) {
		l, err := r.drv.Listen(std, doorbell)
		if err == nil {
			wait = time.Second
			r.ring("")
			for {
				n, lost := l.WaitForNotification(std)
				if err = lost; err != nil {
					break
				}
				var of struct{ Queue string }
				if json.Unmarshal([]byte(n.Payload), &of) == nil && of.Queue != "" {
					r.ring(of.Queue)
				}
			}
			_ = l.Close(std) // it is lost, or the row unloads
		}
		if std.Err() != nil {
			return nil
		}
		r.log.Warn("the doorbell of the jobs is lost and is connected again", "in", wait, "error", err)
		select {
		case <-std.Done():
			return nil
		case <-time.After(wait):
		}
	}
}
