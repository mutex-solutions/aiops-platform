// SPDX-License-Identifier: Apache-2.0

package socket

import (
	"os"
	"strings"
	"testing"
)

// A directory of mode 0700 that another user owns is refused: that user could put a socket of
// its own there (ADR-047 decision 14). TestTheDirectoryMustBeMode0700AndOwnedByTheProcess has
// the other cases, through the row.
func TestADirectoryOfAnotherUserIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkDir(dir, os.Geteuid()); err != nil {
		t.Errorf("the own directory: %v", err)
	}
	if err := checkDir(dir, os.Geteuid()+1); err == nil || !strings.Contains(err.Error(), "must be owned by uid") {
		t.Errorf("a directory of another user: %v; want a refusal that names the owner", err)
	}
}
