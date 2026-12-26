// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"encoding/json"
	"io/fs"
	"os"
	"slices"
	"testing"
)

// The release ships the external harness, its facade and its commands once a recording of the pinned upstream
// shows that every model call of it goes to one address, and not before (ADR-003 decision 4, point 4). The
// verdicts come from the recorder of test/spike/s8a/cassettes. Who adds them adds the three modules to
// dist.yaml and takes the bundles off the withheld ones, and this test holds all of it together.
func TestTheReleaseWaitsForTheReadingOfTheExternalHarness(t *testing.T) {
	agrees := false
	if b, err := os.ReadFile("../plugins/harness-external/testdata/readings/verdicts.json"); err == nil {
		var verdicts []struct {
			Point  string
			Agrees bool
		}
		if err := json.Unmarshal(b, &verdicts); err != nil || len(verdicts) != 6 {
			t.Fatalf("verdicts.json has %d verdicts, %v; want the six of the recorder", len(verdicts), err)
		}
		if _, err := os.Stat("../plugins/harness-external/testdata/readings/point-4.cassette.jsonl"); err != nil {
			t.Fatalf("a verdict stands on no cassette: %v", err)
		}
		agrees = verdicts[3].Agrees
	}
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"aiops/harness-external", "aiops/tools-mcp-facade", "aiops/command-harness"} {
		if _, ships := reg.Modules[id]; ships != agrees {
			t.Errorf("the release has %s: %v, and the reading of point 4 agrees: %v", id, ships, agrees)
		}
	}
	for _, bundle := range []string{"aiops-harness-external", "aiops-harness-external-cli"} {
		_, err := fs.Stat(Shipped(), "bundles/"+bundle+"/bundle.yaml")
		if (err == nil) != agrees || slices.Contains(withheld, bundle) == agrees {
			t.Errorf("the release has the bundle %s: %v, and the reading of point 4 agrees: %v", bundle, err == nil, agrees)
		}
	}
}
