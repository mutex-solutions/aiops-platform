// SPDX-License-Identifier: Apache-2.0

// Package payload is the parser of the sample sender. Its payload is one alarm:
//
//	{"event": "alarm.raised", "suppressed": 0, "alarm": {"id": "42", "raised": "2026-01-02T03:04:05Z",
//	  "title": "the disk is full", "grade": "major", "fields": {"app": "cart"}}}
package payload

import (
	"fmt"
	"maps"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
)

// Parse reads one alarm. An alarm and its end share the id, and no error says what the payload holds.
func Parse(raw *signals.RawGroup) (*signals.Parsed, error) {
	var p struct {
		Event      string
		Suppressed int
		Alarm      struct {
			ID, Title, Grade string
			Raised, Cleared  time.Time
			Fields           map[string]string
		}
	}
	if err := signals.Decode(raw.Body, &p); err != nil {
		return nil, err
	}
	state, ok := map[string]signals.State{"alarm.raised": signals.Firing, "alarm.cleared": signals.Resolved}[p.Event]
	if !ok || p.Alarm.ID == "" || p.Alarm.Raised.IsZero() {
		return nil, fmt.Errorf("%w: it is no alarm", signals.ErrPayload)
	}
	labels := map[string]string{}
	maps.Copy(labels, p.Alarm.Fields)
	if p.Alarm.Grade != "" { // an absent grade keeps one that fields gave, and invents none
		labels["grade"] = p.Alarm.Grade
	}
	out := &signals.Parsed{Truncated: p.Suppressed, Signals: []signals.Signal{{Kind: signals.Alert, State: state, SourceID: p.Alarm.ID,
		IdempotencyKey: p.Alarm.ID + "@" + p.Alarm.Raised.UTC().Format(time.RFC3339Nano), Labels: labels,
		Annotations: map[string]string{"summary": p.Alarm.Title}, StartsAt: p.Alarm.Raised.UTC(), EndsAt: p.Alarm.Cleared.UTC()}}}
	if err := out.Check(); err != nil {
		return nil, err
	}
	return out, nil
}
