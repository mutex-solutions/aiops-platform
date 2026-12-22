// SPDX-License-Identifier: Apache-2.0

// Package bucket holds the token buckets of one replica in memory (03-c3-kernel.md §8.2;
// ADR-064 decision 15). A bucket is one time: when it is full again. What it lacks now is
// what its rate brings until then, so a full bucket equals an absent one.
package bucket

import (
	"math"
	"sync"
	"time"

	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
)

// Key names a bucket: that of a tenant, or with no tenant one that every caller shares.
type Key struct{ Tenant, Name string }

// keep is how many buckets a replica holds before it looks for full ones to drop.
const keep = 4096

// Set is the buckets of one of Replicas replicas that serve the same rates.
type Set struct {
	Replicas int64

	mu   sync.Mutex
	full map[Key]time.Time
	next int // the number of buckets at which the full ones are dropped
}

// Allow takes n units of the bucket k at now and reports whether the replica had them. The
// share of a replica is a part of the burst, refilled at that part of the rate. A request of
// more than the share, which may be less than one unit, passes on a full bucket and leaves it
// in debt, so the rate holds and no request that the whole burst covers is refused for ever.
func (s *Set) Allow(k Key, now time.Time, r limiter.Rate, n int64) bool {
	share := span(r.Burst, r, 1) // what refills a part of the burst at the same part of the rate
	cost := span(n, r, s.Replicas)
	s.mu.Lock()
	defer s.mu.Unlock()
	full := s.full[k]
	if full.Before(now) {
		full = now
	}
	if full.Sub(now) > share-min(cost, share) {
		return false
	}
	if s.full == nil {
		s.full, s.next = map[Key]time.Time{}, keep
	}
	s.full[k] = full.Add(cost)
	if len(s.full) > s.next {
		for k, full := range s.full {
			if !full.After(now) {
				delete(s.full, k)
			}
		}
		s.next = max(keep, 2*len(s.full)) // so that a call looks at a few buckets on average
	}
	return true
}

// span is how long a replica of the given number takes to refill the units. It ends below
// the longest time.Duration, so that a sum of two holds.
func span(units int64, r limiter.Rate, replicas int64) time.Duration {
	return time.Duration(min(float64(units)*float64(replicas)*float64(r.Per)/float64(r.Limit), math.MaxInt64/4))
}
