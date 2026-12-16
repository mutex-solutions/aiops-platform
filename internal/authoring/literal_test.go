// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The argument of plugin check is a directory, not part of a glob. A
// similarly named sibling must supply neither examples nor suite evidence.
func TestCheckUsesTheLiteralDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "plugin[1]")
	writeTree(t, dir, map[string]string{
		"plugin.toml":              "id = \"acme/pyprobe\"\n",
		"plugin.yaml":              pyManifest,
		"testdata/config/bad.json": `[`,
		"mount_test.go":            "package echo_test\nfunc MountEchoers() {}\n",
		"ran.json":                 `["echo", "echoers", "obligations"]`,
	})
	writeTree(t, filepath.Join(root, "plugin1"), map[string]string{
		"testdata/config/other.json": `{}`,
		"ran.json":                   `["echo", "echoers", "guard"]`,
	})
	ds, err := (Tools{}).Vet(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].File != "testdata/config/bad.json" || ds[0].Check != "3" {
		t.Errorf("step 3: %v; want the invalid example in plugin[1]", ds)
	}
	if got := mountOf(dir, "echo", "echoers"); got != "MountEchoers" {
		t.Errorf("mount = %q; want MountEchoers", got)
	}
	if got := recorded(dir, "echoers"); !slices.Equal(got, []string{"obligations"}) {
		t.Errorf("recorded halves = %q; want obligations alone", got)
	}
}

// Step 3 and both manifest writers agree on the syntax of *.json examples.
func TestVetRequiresJSONExamples(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"plugin.toml":                 "id = \"acme/pyprobe\"\n",
		"plugin.yaml":                 pyManifest,
		"testdata/config/sample.json": "name: loud\n",
	})
	ds, err := (Tools{}).Vet(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	expectfail.Run(t, "step 3 accepts a YAML-only mapping as a JSON example", func(t testing.TB) {
		if len(ds) != 1 || ds[0].File != "testdata/config/sample.json" || ds[0].Check != "3" || !strings.Contains(ds[0].Text, "JSON") {
			t.Errorf("step 3: %v; want a JSON diagnostic for sample.json", ds)
		}
	})
}
