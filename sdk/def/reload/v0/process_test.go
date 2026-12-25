// SPDX-License-Identifier: Apache-2.0

package reload_test

import (
	"encoding/json"
	"testing"

	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The type reads the file as every release has written it: aiopsctl may be of another one than the
// process (ADR-062 decisions 8 and 24).
func TestProcessStatusReadsTheFile(t *testing.T) {
	for line, want := range map[string]reload.ProcessStatus{
		`{"phase":"running","profile":"dev"}`:                               {Phase: "running", Profile: "dev"},
		`{"phase":"stopped","ready":false,"profile":"dev","role":"worker"}`: {Phase: reload.PhaseStopped, Profile: "dev", Role: "worker"},
	} {
		var got reload.ProcessStatus
		if err := json.Unmarshal([]byte(line), &got); err != nil || got != want {
			t.Errorf("%s reads as %+v, %v", line, got, err)
		}
	}
}
