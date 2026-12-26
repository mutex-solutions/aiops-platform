// SPDX-License-Identifier: Apache-2.0

package tokens_test

import (
	"testing"
	"time"

	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
)

// A clock that ran ahead published old, so its time comes after that of good, which replaced it. A drop
// has a key sign again only where it is good that goes, and not where another one does.
func TestADropRevivesOnlyWhatTheKeyEnded(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	old := tokens.SigningKey{Kid: "old", Purpose: tokens.Edge, Published: now.Add(10 * time.Minute), NotBefore: now.Add(15 * time.Minute)}
	keys, err := tokens.PublishKey([]tokens.SigningKey{{Kid: "good", Purpose: tokens.Edge, Rendered: now}, old}, "good", now, tokens.MinMargin)
	if err != nil || len(keys) != 2 {
		t.Fatalf("the publication changes %+v, %v", keys, err)
	}
	keys = append(keys, tokens.SigningKey{Kid: "next", Purpose: tokens.Edge, Created: now})
	for kid, revives := range map[string]string{"next": "", "old": "", "good": "old"} {
		if k, ok, err := tokens.DropKey(keys, kid, now); err != nil || ok != (revives != "") || k.Kid != revives {
			t.Errorf("without %s the key %q signs again, %t, %v; want %q", kid, k.Kid, ok, err, revives)
		}
	}
}
