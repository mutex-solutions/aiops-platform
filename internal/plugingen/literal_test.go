// SPDX-License-Identifier: Apache-2.0

package plugingen

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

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
	expectfail.Run(t, "plugingen interprets the plugin directory as a pattern", func(t testing.TB) {
		if got := g.ConfigSchema["examples"]; !reflect.DeepEqual(got, want) {
			t.Errorf("examples = %v; want %v", got, want)
		}
	})
}
