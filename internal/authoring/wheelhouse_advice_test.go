// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The wheels/ advice an author reads must name whole the two wheelhouse directories its
// repository's Makefile copies from: stale or mutated names fail (S2b 4 bo 2).
func TestWheelsAdviceNamesTheWheelSources(t *testing.T) {
	expectfail.Run(t, "the Python READMEs name wheel sources their Makefile does not copy from",
		func(t testing.TB) { wheelsAdviceNamesTheWheelSources(t) })
}

func wheelsAdviceNamesTheWheelSources(t testing.TB) {
	mk, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	disk, diskErr := os.ReadFile(filepath.Join("..", "..", "examples", "stamper-remote", "README.md"))
	if err != nil || diskErr != nil {
		t.Fatal(err, diskErr)
	}
	// the two sources as the Makefile itself uses them; every other name stays free
	for _, src := range []string{"$(WHEELHOUSE)/grpcio", "$(PYLOCAL)/wheelhouse/aiops_sdk"} {
		if !strings.Contains(string(mk), src) {
			t.Fatalf("the Makefile copies from no %s: this check moves with it", src)
		}
	}
	for name, readme := range map[string]string{"template": string(pythonTemplate(t, "stampers")["README.md"]), "example": string(disk)} {
		for _, want := range []string{"`WHEELHOUSE`", "`$(PYLOCAL)/wheelhouse`"} {
			if !strings.Contains(readme, want) {
				t.Errorf("%s names no %s", name, want)
			}
		}
		for _, stale := range []string{"`WHEELS`", "`SDK_WHEEL`"} {
			if strings.Contains(readme, stale) {
				t.Errorf("%s still names the stale %s", name, stale)
			}
		}
	}
}
