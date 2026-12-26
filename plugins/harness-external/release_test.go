// SPDX-License-Identifier: Apache-2.0

package harnessexternal_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// The SBOM of each platform of the pinned image has neither of the two packages of the model library that
// are not free (08-profiles-roadmap-adrs.md L21), and is of the pin of the register.
func TestTheImageHoldsNoProprietaryPackage(t *testing.T) {
	register, err := os.ReadFile("../../tools/upstream-components.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(register), "docker.io/robustadev/holmes:0.46.0@sha256:bec9d14eea6a8890ba498c91ab47adcce3af9b6d0c6ee26d642d4e3e0df6218e") {
		t.Error("the register pins another image than the one whose SBOMs are here: write them again with scripts/image-sbom.py")
	}
	// The manifests of that index.
	for arch, digest := range map[string]string{"amd64": "sha256:6f106c035d913dc8678dba7756df7750f6b4894b6d609d5652c2ffae7fe4d91f", "arm64": "sha256:dd2f8e36c8a9a355556b5df6dd4e406dc75f8afcf4411a19445239fca2d5a89d"} {
		raw, err := os.ReadFile("testdata/sbom-" + arch + ".spdx.json")
		if err != nil {
			t.Fatal(err)
		}
		var is struct {
			Name     string
			Packages []struct{ Name, VersionInfo string }
		}
		if err := json.Unmarshal(raw, &is); err != nil || !strings.HasSuffix(is.Name, "@"+digest) || len(is.Packages) < 300 {
			t.Fatalf("the SBOM for %s is of %s with %d packages, %v", arch, is.Name, len(is.Packages), err)
		}
		library := false
		for _, p := range is.Packages {
			name := strings.ToLower(strings.NewReplacer("_", "-", ".", "-").Replace(p.Name))
			library = library || name == "litellm" && p.VersionInfo == "1.103.5"
			if slices.Contains([]string{"litellm-enterprise", "litellm-proxy-extras"}, name) {
				t.Errorf("the image for %s holds %s %s", arch, p.Name, p.VersionInfo)
			}
		}
		if !library {
			t.Errorf("the SBOM for %s lacks the model library itself, so it says nothing of its extras", arch)
		}
	}
}
