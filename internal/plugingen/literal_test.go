// SPDX-License-Identifier: Apache-2.0

package plugingen

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The wire version belongs to the selected module directory, not a sibling
// matched by a bracket in that directory's name (ADR-044 decision 35).
func TestMajorsUseTheLiteralModuleDirectory(t *testing.T) {
	root := t.TempDir()
	for dir, major := range map[string]string{"remote[1]": "0", "remote1": "7"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		src := "package remote\nfunc Majors() []uint32 { return []uint32{" + major + "} }\n"
		if err := os.WriteFile(filepath.Join(root, dir, "remote.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Majors(filepath.Join(root, "remote[1]"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []int{0}) {
		t.Errorf("Majors = %v; want [0] from remote[1]", got)
	}
}

// ADR-047 decision 12: the ordered examples come from the plugin directory
// itself, even when its name contains characters used in a glob.
func TestConfigExamplesUseTheLiteralDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugin[1]")
	config := filepath.Join(dir, "testdata", "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b", "a"} {
		if err := os.WriteFile(filepath.Join(config, name+".json"), []byte(`{"name":"`+name+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var g plugin.Generated
	if err := configExamples(dir, &g); err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{"name": "a"}, map[string]any{"name": "b"}}
	if got := g.ConfigSchema["examples"]; !reflect.DeepEqual(got, want) {
		t.Errorf("examples = %v; want %v", got, want)
	}
}

// A config example must also be readable by the Python manifest writer.
// A YAML-only mapping is a valid layer, but not a JSON example (ADR-048
// decision 35).
func TestConfigExamplesRequireJSON(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "testdata", "config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "sample.json"), []byte("name: loud\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := configExamples(dir, &plugin.Generated{})
	expectfail.Run(t, "plugingen reads a YAML-only mapping as a JSON example", func(t testing.TB) {
		if err == nil || !strings.Contains(err.Error(), "sample.json") || !strings.Contains(err.Error(), "JSON") {
			t.Errorf("got %v; want a JSON diagnostic naming sample.json", err)
		}
	})
}
