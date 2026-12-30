// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func plainly(data []byte, _ bool) (any, error) {
	var out map[string]any
	err := yaml.Unmarshal(data, &out)
	return out, err
}

func takes(string, any) error { return nil }

func TestSetAndUnsetLeaveOtherItemsInPlace(t *testing.T) {
	const before = `# top
- {id: before, enabled: true} # one
- id: change
  required: true # two
- {id: after, enabled: false} # three
`
	l, err := decodeLayer([]byte(before))
	if err != nil {
		t.Fatal(err)
	}
	rows := []def.RowConfig{{Row: "change", Set: map[string]json.RawMessage{"one": json.RawMessage(`4`), "two": json.RawMessage(`"text"`)}}}
	out, err := l.Edit(rows, nil, nil, plainly, takes)
	if err != nil {
		t.Fatal(err)
	}
	check, err := decodeLayer(out)
	if err != nil {
		t.Fatal(err)
	}
	items := check.items().Content
	if len(items) != 4 || nameOf(items[0]) != "before" || nameOf(items[1]) != "change" || nameOf(items[2]) != "after" || nameOf(items[3]) != "change" ||
		member(items[1], "required") == nil || !reflect.DeepEqual(keys(member(items[3], "set")), []string{"one", "two"}) {
		t.Fatal("the set was not added as one departure after the other items")
	}
	for _, comment := range []string{"# top", "# one", "# two", "# three"} {
		if !strings.Contains(string(out), comment) {
			t.Fatalf("the layer lost comment %q", comment)
		}
	}
	out, err = check.Edit(rows, nil, nil, plainly, takes)
	if err != nil || out != nil {
		t.Fatal("the same settings should leave the layer untouched")
	}
	out, err = check.Edit([]def.RowConfig{{Row: "change", Unset: []string{"one", "two"}}}, nil, nil, plainly, takes)
	if err != nil {
		t.Fatal(err)
	}
	after, err := decodeLayer(out)
	if err != nil || len(after.items().Content) != 3 {
		t.Fatal("an empty set left a departure")
	}
}

func TestWholeConfigAndBackLeaveOtherDepartures(t *testing.T) {
	const before = `# profile
- {id: change, required: true, set: {one: 1}} # retained
- {id: around, enabled: true}
- {id: change, config: {two: 2}}
- {id: change, set: {three: 3}, enabled: false}
`
	l, err := decodeLayer([]byte(before))
	if err != nil {
		t.Fatal(err)
	}
	rows := []def.RowConfig{{Row: "change"}}
	saved, err := l.Keep(rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "kept.yml")
	if err := os.WriteFile(file, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := l.Edit([]def.RowConfig{{Row: "change", Config: "one: 8\n"}}, map[string]bool{"change": true}, nil, plainly, takes)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := decodeLayer(out)
	if err != nil {
		t.Fatal(err)
	}
	d := departures(changed.items().Content, "change", false)
	if len(d.config) != 1 || len(d.enabled) != 1 || len(d.set) != 0 {
		t.Fatal("the whole config did not replace each prior config and set")
	}
	b, err := changed.ReadBack(file, rows)
	if err != nil {
		t.Fatal(err)
	}
	touched, err := changed.Touched(rows[0], b)
	if err != nil || !touched.All || !touched.Enabled || !reflect.DeepEqual(touched.Names, []string{"one", "three"}) {
		t.Fatal("the restore did not account for each changed departure")
	}
	out, err = changed.Edit(rows, nil, b, plainly, takes)
	if err != nil {
		t.Fatal(err)
	}
	old, err := decodeLayer([]byte(before))
	if err != nil {
		t.Fatal(err)
	}
	want, err := yaml.Marshal(old.doc)
	if err != nil || string(out) != string(want) {
		t.Fatal("restoring the departures changed the old layer")
	}
}

func TestLayerAboveControlsOnlyTheFieldsItSets(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "manual.yml")
	if err := os.WriteFile(file, []byte("- {id: change, set: {elsewhere: true}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := launch.Layer{Number: 4, Source: "patch:" + file, File: file}
	row := launch.Row{ID: "change", Config: map[string]any{"elsewhere": true}, ConfigBy: patch, ConfigFields: map[string]launch.Layer{"elsewhere": patch}}
	check := func(fields Fields) error {
		v, err := laterLayers(home, []string{file})
		if err != nil {
			return err
		}
		return v.check(home, row, fields)
	}
	if err := check(Fields{Names: []string{"independent"}}); err != nil {
		t.Fatal(err)
	}
	if err := check(Fields{Names: []string{"elsewhere"}}); !errors.Is(err, def.ErrLayer) || !strings.Contains(err.Error(), "config.elsewhere") || !strings.Contains(err.Error(), file) {
		t.Fatal("the overridden field did not name its controlling file")
	}
	if by := wholeConfigBy(home, []string{file}, row); by == nil || by.Above() {
		t.Fatal("a set alone should not mask absent fields")
	}
	site := filepath.Join(home, "aiops.patch.yml")
	if err := os.WriteFile(site, []byte("- {id: change, config: {}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := check(Fields{Names: []string{"absent"}}); !errors.Is(err, def.ErrLayer) || !strings.Contains(err.Error(), site) {
		t.Fatal("the whole config did not mask an absent field")
	}
	if by := wholeConfigBy(home, []string{file}, row); by == nil || by.Layer != def.LayerSite {
		t.Fatal("a later set hid the origin of an empty whole config")
	}
	row.Config, row.ConfigFields, row.ConfigBy = map[string]any{}, nil, launch.Layer{Number: 3, Source: "site", File: "aiops.patch.yml"}
	if by := wholeConfigBy(home, nil, row); by == nil || by.Layer != def.LayerSite {
		t.Fatal("an empty whole config lost its composed origin")
	}
}

func TestInputFaultsHoldPathsButNoValues(t *testing.T) {
	const value = "submitted-example-value"
	for _, tt := range []struct {
		name, field string
		row         def.RowConfig
	}{
		{"conflicting whole and set", "", def.RowConfig{Config: "one: " + value, Set: map[string]json.RawMessage{"one": json.RawMessage(`1`)}}},
		{"conflicting set and unset", "one", def.RowConfig{Unset: []string{"one"}, Set: map[string]json.RawMessage{"one": json.RawMessage(`"` + value + `"`)}}},
		{"big config", "", def.RowConfig{Config: strings.Repeat(value, layerLimit/len(value)+1)}},
		{"more than one document", "", def.RowConfig{Config: "one: " + value + "\n---\n{}"}},
		{"bad JSON", "one", def.RowConfig{Set: map[string]json.RawMessage{"one": json.RawMessage(`{` + value)}}},
		{"bad key", "", def.RowConfig{Set: map[string]json.RawMessage{"${secret:key}": json.RawMessage(`"` + value + `"`)}}},
		{"bad layer value", "one", def.RowConfig{Set: map[string]json.RawMessage{"one": json.RawMessage(`"` + value + `"`)}}},
		{"big set", "", def.RowConfig{Set: map[string]json.RawMessage{"one": json.RawMessage(`"` + strings.Repeat(value, layerLimit/len(value)+1) + `"`)}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.row.Row = "change"
			parse := func([]byte, bool) (any, error) { return nil, errors.New(value) }
			_, err := readInput(tt.row, parse, takes)
			var got *def.FieldError
			if !errors.As(err, &got) || got.Fields[tt.field] == "" || strings.Contains(got.Error(), value) {
				t.Fatal("not a value-free field error at the expected path")
			}
		})
	}
}

func TestForgetDoesNotFollowActDirectoryLinks(t *testing.T) {
	home := t.TempDir()
	rel, err := ActPath("dev", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, rel)
	if ok, err := CanForget(file); ok || err != nil {
		t.Fatal("forgetting an absent record must do nothing")
	}
	parent := filepath.Dir(filepath.Dir(file))
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Dir(file)); err != nil {
		t.Fatal(err)
	}
	if ok, err := CanForget(file); ok || !errors.Is(err, def.ErrRefused) {
		t.Fatal("forget must not follow an acts directory link")
	}
}

func TestUnsetKeepsAnExistingWholeConfig(t *testing.T) {
	l, err := decodeLayer([]byte("- {id: change, config: {field: 1}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := l.Edit([]def.RowConfig{{Row: "change", Unset: []string{"field"}}}, nil, nil, plainly, takes)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := decodeLayer(data)
	if err != nil || len(updated.items().Content) != 1 {
		t.Fatal("unsetting the last field must not remove a whole config departure")
	}
	if n := member(updated.items().Content[0], "config"); n == nil || n.Kind != yaml.MappingNode || len(n.Content) != 0 {
		t.Fatal("unsetting the last field must leave an empty whole config")
	}
}
