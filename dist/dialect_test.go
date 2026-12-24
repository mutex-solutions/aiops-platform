// SPDX-License-Identifier: Apache-2.0

package dist

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// rowPlugin matches the plugin of a row of a bundle.
var rowPlugin = regexp.MustCompile(`\bplugin: *"?([a-z0-9-]+/[a-z0-9-]+)`)

// dialectNeeds lists the plugins of the bundle that take a query dialect, metricsQuery or
// logsQuery: those whose code holds query text.
func dialectNeeds(bundle []byte, modules map[string]boot.ModuleEntry) (ids []string) {
	for _, r := range rowPlugin.FindAllSubmatch(bundle, -1) {
		m := modules[string(r[1])]
		if slices.ContainsFunc(slices.Concat(m.Needs, m.Wants), func(k string) bool { return k == "metricsQuery" || k == "logsQuery" }) {
			ids = append(ids, string(r[1]))
		}
	}
	return ids
}

// Only the default connector pack and the stack bundle hold query text (00-decisions.md §1,
// principle 7; 07-c4-plugin-sdk.md §1.1), so the default stack stays one choice among others.
func TestNoOtherBundleTakesAQueryDialect(t *testing.T) {
	reg, _, _, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("bundles/*/bundle.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no bundle was read: %v", err)
	}
	for _, f := range files {
		if name := filepath.Base(filepath.Dir(f)); name == "aiops-datasources" || name == "aiops-stack" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if rows := dialectNeeds(b, reg.Modules); len(rows) > 0 {
			t.Errorf("%s holds plugins that take a query dialect: %q", f, rows)
		}
	}
	// The check sees such a row.
	seeded := map[string]boot.ModuleEntry{"x/reader": {Needs: []string{"sql", "logsQuery"}}, "x/other": {Needs: []string{"sql"}}}
	bundle := []byte("- insert:\n    - {id: a, plugin: x/other}\n    - {id: b, plugin: x/reader}\n")
	if rows := dialectNeeds(bundle, seeded); !slices.Equal(rows, []string{"x/reader"}) {
		t.Errorf("the plugins of the seeded bundle are %q, want x/reader", rows)
	}
}
