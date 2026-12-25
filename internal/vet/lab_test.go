// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"strings"
	"testing"
)

// Nothing of the lab ships, so no package outside lab/ imports one of it, a command and a test
// included (08-profiles-roadmap-adrs.md section 4; ADR-027 decision 1).
func TestNothingOutsideTheLabImportsIt(t *testing.T) {
	lab := mp + "/lab/eval"
	for _, rel := range []string{"boot/a.go", "plugins/a/plugin.go", "cmd/aiopsctl/a.go", "internal/a/a.go", "test/x/a_test.go", "label/a.go"} {
		if err := importsOf(t, rel, lab); err == nil || !strings.Contains(err.Error(), "nothing outside lab/ imports it") {
			t.Errorf("%s: %v", rel, err)
		}
	}
	for _, rel := range []string{"lab/eval/cmd/grade/main.go", "lab/run/a_test.go"} {
		if err := importsOf(t, rel, lab); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
}

func importsOf(t testing.TB, rel, path string) error {
	dir := t.TempDir()
	write(t, dir, rel, imp(path))
	return Imports(dir, testRegister, noList)
}
