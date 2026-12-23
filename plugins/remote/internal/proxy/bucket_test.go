// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"testing"
	"testing/synctest"
	"time"
)

// A row takes twice its rate at once, the rate each second after that, and never more than
// twice the rate again, however long it was quiet.
func TestBucket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const rate = 5
		var b bucket
		for _, step := range []struct {
			after time.Duration
			taken int
		}{{0, 2 * rate}, {0, 0}, {time.Second, rate}, {time.Second / rate, 1}, {time.Second / rate / 2, 0}, {time.Hour, 2 * rate}} {
			time.Sleep(step.after)
			n := 0
			for n <= 100 && b.take(rate) {
				n++
			}
			if n != step.taken {
				t.Errorf("%v later the row takes %d exports, want %d", step.after, n, step.taken)
			}
		}
	})
}
