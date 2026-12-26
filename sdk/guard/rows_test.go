// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"testing"
	"time"
)

// A guard keeps nothing of a row that has no call in flight and no failure behind it, so its
// memory does not grow with the tenants that ever called.
func TestAGuardForgetsAQuietRow(t *testing.T) {
	g := New(Limits{Deadline: time.Minute, InFlight: 1, BreakAfter: 2, Rest: time.Minute}, time.Now, slog.New(slog.DiscardHandler))
	do := func(tenant string, err error) {
		_ = g.Do(t.Context(), tenant, "row", func() (func(), bool) { return func() {}, true }, func(context.Context) error { return err })
	}
	for i := range 100 {
		do(strconv.Itoa(i), nil)
	}
	do("acme", errors.New("down"))
	if len(g.rows) != 1 {
		t.Errorf("the guard holds %d rows, want the one that failed", len(g.rows))
	}
}
