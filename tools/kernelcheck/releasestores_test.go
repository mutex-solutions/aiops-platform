// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-064 decision 55: a release build runs the suites of every first-party plugin, and the
// builder hands them nothing of the caller's environment. So each build that a case hands
// the database gets the object store too: from the environment, or the two of suiteStores in
// test/internal/exitenv. Only jobs of CI run these cases.
func TestReleaseBuildsOfTheCasesGetBothStores(t *testing.T) {
	builds := 0
	for _, dir := range []string{"../../cmd", "../../test"} {
		if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(p, ".go") {
				return err
			}
			b, err := os.ReadFile(p)
			for _, build := range strings.Split(string(b), "builder.Request{")[1:] {
				build, _, _ = strings.Cut(build, "}")
				if !strings.Contains(build, "DSN: ") {
					continue
				}
				if builds++; !strings.Contains(build, "S3: os.Getenv(builder.S3Var)") && !strings.Contains(build, "DSN: dsn, S3: s3") {
					t.Errorf("%s: a release build takes the DSN and no S3 endpoint: %s", p, build)
				}
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if builds < 6 {
		t.Errorf("found %d release builds that take the DSN, want at least 6", builds)
	}
}
