// SPDX-License-Identifier: Apache-2.0

package plugingen

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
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
	if err == nil || !strings.Contains(err.Error(), "sample.json") || !strings.Contains(err.Error(), "JSON") {
		t.Errorf("got %v; want a JSON diagnostic naming sample.json", err)
	}
}

// MaxFileBytes bounds the example file, not the intermediate representation
// of its strings. The byte after the limit still counts, even as whitespace.
func TestExampleFileLimit(t *testing.T) {
	const prefix, suffix = `{"name": "`, `"}`
	name := strings.Repeat("\u0085", (boot.MaxFileBytes-len(prefix)-len(suffix))/2)
	src := []byte(prefix + name + suffix)
	if len(src) != boot.MaxFileBytes {
		t.Fatal("the fixture must be exactly at the byte limit")
	}
	if _, err := ParseExample("large.json", append(src, ' ')); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("one byte over the limit: %v; want a size refusal", err)
	}
	got, err := ParseExample("large.json", src)
	expectfail.Run(t, "the layer reader measures the expanded JSON escapes instead of the example file", func(t testing.TB) {
		if err != nil || !reflect.DeepEqual(got, map[string]any{"name": name}) {
			t.Errorf("at the byte limit: %v; want the original string", err)
		}
	})
}

// Valid JSON escapes must reach the layer reader with their JSON meaning,
// without decoding an escaped backslash twice or dropping duplicate keys.
func TestParseExampleJSONStrings(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`{"name":"a\/b"}`, "a/b"},
		{`{"name":"\ud83d\uDE00"}`, "😀"},
		{`{"name":"\\/\\ud83d\\uDE00"}`, `\/\ud83d\uDE00`},
		{`{"name":"a` + "\u0085\u2028\u2029" + `b"}`, "a\u0085\u2028\u2029b"},
	} {
		got, err := ParseExample("example.json", []byte(tc.src))
		if err != nil || !reflect.DeepEqual(got, map[string]any{"name": tc.want}) {
			t.Errorf("ParseExample(%q) = %v, %v; want name %q", tc.src, got, err, tc.want)
		}
	}
	for _, bad := range []string{`{"name":"\ud800"}`, `{"name":"\udc00"}`, `{"a/b":1,"a\/b":2}`, `{"😀":1,"\ud83d\ude00":2}`} {
		if _, err := ParseExample("example.json", []byte(bad)); err == nil {
			t.Errorf("accepted an unpaired surrogate or a duplicate key in %s", bad)
		}
	}
}
