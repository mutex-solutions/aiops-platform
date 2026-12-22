// SPDX-License-Identifier: Apache-2.0

package bucket

import (
	"fmt"
	"math"
	"testing"
	"time"

	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
)

// Each of four replicas serves a fourth of the burst and a fourth of the rate, so together
// they serve the rate and no more.
func TestBucketShareOfReplicas(t *testing.T) {
	now := time.Unix(1000, 0)
	r := limiter.Rate{Limit: 40, Per: time.Second, Burst: 8}
	replicas := []*Set{{Replicas: 4}, {Replicas: 4}, {Replicas: 4}, {Replicas: 4}}
	serve := func() (n int) {
		for _, s := range replicas {
			for s.Allow(Key{"acme", "calls"}, now, r, 1) {
				n++
			}
		}
		return n
	}
	if n := serve(); n != 8 {
		t.Errorf("four replicas serve a burst of %d; want 8", n)
	}
	total := 0
	for range 10 {
		now = now.Add(100 * time.Millisecond)
		total += serve()
	}
	if total != 40 {
		t.Errorf("four replicas serve %d units in a second; want 40", total)
	}
	now = now.Add(time.Hour)
	if n := serve(); n != 8 {
		t.Errorf("four replicas serve %d units after an hour with no call; want the burst of 8", n)
	}
}

// A request that the burst covers passes on a full bucket, however small the share of the
// replica is, and pays for it: the rate holds.
func TestRequestAboveTheShareOfAReplica(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Set{Replicas: 4}
	r := limiter.Rate{Limit: 4, Per: time.Second, Burst: 2}
	served, wait := 0, 100*time.Millisecond
	for range 200 { // twenty seconds at one unit a second
		if s.Allow(Key{"acme", "calls"}, now, r, 2) {
			served += 2
		}
		now = now.Add(wait)
	}
	if served < 20 || served > 22 {
		t.Errorf("a replica of four served %d units in 20 s of a rate of 4 a second; want its share of 20", served)
	}
}

// Past the bound the full buckets go, and only those: a drop changes no answer.
func TestFullBucketsAreDropped(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Set{Replicas: 1}
	r := limiter.Rate{Limit: 1, Per: time.Second, Burst: 1}
	slow := limiter.Rate{Limit: 1, Per: time.Hour, Burst: 1}
	if !s.Allow(Key{"acme", "slow"}, now, slow, 1) {
		t.Fatal("a new bucket is not full")
	}
	for i := range 3 * keep {
		if !s.Allow(Key{"acme", fmt.Sprint(i)}, now, r, 1) {
			t.Fatal("a new bucket is not full")
		}
		now = now.Add(time.Millisecond)
	}
	if n := len(s.full); n > keep+1 {
		t.Errorf("%d buckets are held, of which 1001 are not full; want at most %d", n, keep+1)
	}
	if s.Allow(Key{"acme", "slow"}, now, slow, 1) {
		t.Error("a bucket that was not full is dropped")
	}
	// Where none is full, all stay, and the next look is a doubling away.
	busy := &Set{Replicas: 1}
	for i := range 3 * keep {
		busy.Allow(Key{"acme", fmt.Sprint(i)}, now, slow, 1)
	}
	if len(busy.full) != 3*keep || busy.next < 3*keep {
		t.Errorf("%d buckets are held and the next look is at %d; want all %d", len(busy.full), busy.next, 3*keep)
	}
}

// The largest rate, burst and period overflow nothing.
func TestLargestRate(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Set{Replicas: 1000}
	r := limiter.Rate{Limit: 1, Per: math.MaxInt64, Burst: limiter.MaxLimit}
	k := Key{"acme", "calls"}
	if !s.Allow(k, now, r, limiter.MaxLimit) || s.Allow(k, now, r, 1) || s.Allow(k, now.Add(time.Hour), r, 1) {
		t.Error("the largest burst is not one burst")
	}
}
