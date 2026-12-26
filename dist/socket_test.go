// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"bytes"
	"io/fs"
	"testing"
)

// No row of the release listens on a Unix socket: the plugin operations have the one path of
// admin-api and plugin-manager (ADR-062 decisions 15 and 25; ADR-067 decision 11).
func TestNoRowListensOnAUnixSocket(t *testing.T) {
	if bytes.Contains(signed, []byte("aiops/reload-socket")) {
		t.Error("the signed manifest names aiops/reload-socket")
	}
	if err := fs.WalkDir(Shipped(), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := fs.ReadFile(Shipped(), p)
		if bytes.Contains(b, []byte("aiops/reload-socket")) || bytes.Contains(b, []byte("id: reload-socket")) {
			t.Errorf("%s has the row reload-socket", p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
