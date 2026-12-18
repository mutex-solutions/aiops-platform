// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The SDK wheel of a release follows the version that Packages is given, by the
// mapping of ADR-041 decision 34 that python/_build/backend.py applies: the
// leading v is dropped, and -alpha.N, -beta.N and -rc.N become aN, bN and rcN.
// The cases are python/tests/data/versions.json, which the build backend's test
// reads too (G5-D5).
func TestSDKWheelFollowsTheVersion(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "python", "tests", "data", "versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Cases []struct {
			Release string `json:"release"`
			Version string `json:"version"`
			Refused bool   `json:"refused"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(src, &cases); err != nil {
		t.Fatal(err)
	}
	cases.Cases = append(cases.Cases, struct {
		Release string `json:"release"`
		Version string `json:"version"`
		Refused bool   `json:"refused"`
	}{Release: "v0.0.0-rc.1", Version: "0.0.0rc1"})
	for _, c := range cases.Cases {
		got, err := sdkWheel(c.Release)
		if c.Refused {
			if err == nil {
				t.Errorf("sdkWheel(%q) = %q, want a refusal", c.Release, got)
			}
			continue
		}
		want := "aiops_sdk-" + c.Version + "-py3-none-any.whl"
		if err != nil || got != want {
			t.Errorf("sdkWheel(%q) = %q, %v; want %s", c.Release, got, err, want)
		}
	}
}
