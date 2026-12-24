// SPDX-License-Identifier: Apache-2.0

package load_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/load"
)

func TestConfig(t *testing.T) {
	for _, c := range []struct {
		raw map[string]any
		ok  bool
	}{
		{nil, true},
		{map[string]any{"pause": []any{"events", "jobs", "kv"}}, true},
		{map[string]any{"pause": []any{"event"}}, false}, // a switch that would stop nothing
		{map[string]any{"pause": []any{"consume"}}, true},
		{map[string]any{"rate": int64(0)}, true}, // the driver has the schedule
		{map[string]any{"rate": int64(-1)}, false},
		{map[string]any{"rate": int64(1001)}, false},
		{map[string]any{"ttl": "0s"}, false},
	} {
		if _, err := load.Plugin.Decode(c.raw); (err == nil) != c.ok {
			t.Errorf("config %v = %v, want it accepted: %t", c.raw, err, c.ok)
		}
	}
}
