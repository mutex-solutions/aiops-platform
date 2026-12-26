// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"slices"
	"testing"
)

// TestTheClosedListIsRead: X7 holds the calls of the dashboards against the table of ADR-053 as it
// is written there.
func TestTheClosedListIsRead(t *testing.T) {
	list := closedList(t)
	for path, want := range map[string]bool{"/prometheus/api/v1/label/job/values": true, "/prometheus/api/v1/label/a/b/values": false,
		"/loki/api/v1/patterns": true, "/loki/api/v1/tail": false, "/querier.v1.QuerierService/SelectHeatmap": true} {
		if got := slices.ContainsFunc(list, func(r listed) bool { return r.path.MatchString(path) }); got != want {
			t.Errorf("%s is in the list: %t, want %t", path, got, want)
		}
	}
}

// TestABlockOfSnappyIsRead: a literal, and a copy that reaches into itself.
func TestABlockOfSnappyIsRead(t *testing.T) {
	got, err := unsnap([]byte{10, 1 << 2, 'a', 'b', (8-4)<<2 | 1, 2})
	if err != nil || string(got) != "ababababab" {
		t.Errorf("%q, %v", got, err)
	}
}
