// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The embedded plugin.yaml is the one of the fixture whose directory the authoring case
// runs, so that the digest that Identify carries is the digest of the file that the run
// keeps, as TestTheProberEmbedsItsManifest holds the copy of the prober.
func TestTheManifestIsTheFixtures(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "internal", "authoring", "testdata", "pyprobe", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(manifest) {
		t.Errorf("plugin.yaml is not the fixture's plugin.yaml: %q", string(manifest))
	}
}
