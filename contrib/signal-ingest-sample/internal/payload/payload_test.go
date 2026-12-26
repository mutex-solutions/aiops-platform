// SPDX-License-Identifier: Apache-2.0

package payload_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/contrib/signal-ingest-sample/internal/payload"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

// A grade that the sender put in fields keeps when no top-level grade is given, and a
// top-level grade still goes before one in fields. With neither, no grade label is made.
func TestGrade(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		want    string
		present bool
	}{
		{"in fields alone", `{"event":"alarm.raised","alarm":{"id":"42","raised":"2026-01-02T03:04:05Z","fields":{"app":"cart","grade":"major"}}}`, "major", true},
		{"top grade wins", `{"event":"alarm.raised","alarm":{"id":"42","raised":"2026-01-02T03:04:05Z","grade":"critical","fields":{"app":"cart","grade":"major"}}}`, "critical", true},
		{"no grade", `{"event":"alarm.raised","alarm":{"id":"42","raised":"2026-01-02T03:04:05Z","fields":{"app":"cart"}}}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := payload.Parse(&signals.RawGroup{Body: []byte(tc.body)})
			if err != nil || len(out.Signals) != 1 {
				t.Fatalf("Parse = %+v, %v", out, err)
			}
			got, ok := out.Signals[0].Labels["grade"]
			if ok != tc.present || got != tc.want {
				t.Errorf("grade = %q, present %v, want %q, present %v", got, ok, tc.want, tc.present)
			}
		})
	}
}
