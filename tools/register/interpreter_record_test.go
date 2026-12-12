// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

func documentSection(t testing.TB, path, start, end string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", path))
	if err != nil {
		t.Fatal(err)
	}
	_, tail, found := strings.Cut(string(b), start)
	section, _, closed := strings.Cut(tail, end)
	if !found || !closed {
		t.Fatalf("%s: missing section between %q and %q", path, start, end)
	}
	return strings.Join(strings.Fields(section), " ")
}

// ADR-054 decision 31 records the interpreter's licence separately from contains.
func TestInterpreterLicenceRecord(t *testing.T) {
	do := func(t testing.TB) {
		entry := entryOf(t, repositoryRegister(t), "cpython")
		note := documentSection(t, "adr/ADR-054-upstream-register.md", "31. **An interpreter.**", "32. **A plugin base image.**")
		if !strings.Contains(note, "`"+entry.Licence+"`") {
			t.Errorf("ADR-054 decision 31 does not give the licence of cpython %s: %s", entry.Pin, entry.Licence)
		}
	}
	expectfail.Run(t, "the interpreter note includes bundled licences in the licence of CPython itself", do)
}
