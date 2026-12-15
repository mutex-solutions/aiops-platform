// SPDX-License-Identifier: Apache-2.0

package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The vendor rows of the licence record's 12.5 table name the licence files of the
// archive's pip wheel: every `src/pip/_vendor/` path under the common
// `pip-<version>.dist-info/licenses/` prefix of the wheel, at the version the
// register pins for it (S2b report §4 (bq) 4). The base image's pip 25.0.1 is a
// different wheel (12.6.1), and its paths are not of this table.
func TestVendorLicencePathsNameTheWheelPrefix(t *testing.T) {
	expectfail.Run(t, "licence record 12.5 gives the vendors' paths without the wheel's dist-info/licenses prefix", func(t testing.TB) {
		vendorLicencePathsNameTheWheelPrefix(t)
	})
}

func vendorLicencePathsNameTheWheelPrefix(t testing.TB) {
	e := entryOf(t, repositoryRegister(t), "cpython")
	i := slices.IndexFunc(e.Contains, func(c contained) bool { return c.Package == "pip" })
	if i < 0 {
		t.Fatal("the interpreter entry does not list pip")
	}
	prefix := "pip-" + e.Contains[i].Version + ".dist-info/licenses/"
	section := documentSection(t, "design/licence-audit-2026-11.md", "### 12.5 ", "### 12.6 ")
	paths := regexp.MustCompile(`src/pip/_vendor/[A-Za-z0-9_/.-]+`).FindAllString(section, -1)
	if len(paths) == 0 {
		t.Fatal("licence record 12.5 names no vendor path: this check moves with the table")
	}
	slices.Sort(paths)
	for _, p := range slices.Compact(paths) {
		if !strings.Contains(section, prefix+p) {
			t.Errorf("12.5 names %s under no %s prefix: the wheel holds it at %s%s", p, prefix, prefix, p)
		}
	}
}
