// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"encoding/json"
	"errors"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pm "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
)

func TestConfigureAndUndoRespectTheFieldsHeldAbove(t *testing.T) {
	const id, target = "runbooks:main", "acme/runbooks"
	f, _ := New()
	patch := operations.SiteLayer{Layer: operations.LayerPatch}
	f.SetSite(pm.Site{Site: operations.Site{Added: []operations.Added{
		{ID: target, Rows: []operations.AddedRow{{ID: id, ConfigBy: patch}}},
	}}})
	f.SetSettings(operations.RowSettings{Row: id, Added: target, WholeConfigBy: &operations.SiteLayer{}, Fields: []operations.SettingField{
		{Name: "origin", Set: true, Value: json.RawMessage(`"north"`), By: patch},
	}})
	before := f.settings[id]
	plan := func(change operations.RowConfig) (func(), error) {
		change.Row, change.Digest = id, f.settings[id].Digest
		return f.planConfigure(&actRecord{Act: pm.Act{ID: "edit", Rows: []string{id}}, settings: []operations.RowConfig{change}})
	}
	for _, change := range []operations.RowConfig{
		{Set: map[string]json.RawMessage{"origin": json.RawMessage(`"south"`)}},
		{Unset: []string{"origin"}},
		{Config: `{}`},
	} {
		if _, err := plan(change); !errors.Is(err, operations.ErrLayer) {
			t.Fatal("a change to the Git field was not refused")
		}
	}
	region := operations.RowConfig{Set: map[string]json.RawMessage{"region": json.RawMessage(`"west"`)}}
	apply, err := plan(region)
	if err != nil {
		t.Fatal("the absent field was not editable")
	}
	apply()
	edit := &actRecord{Act: pm.Act{ID: "edit"}}
	if f.undoSettings(edit) != pm.Configure {
		t.Fatal("an unrelated Git field blocked undo")
	}
	now := cloneSettings(f.settings[id])
	if len(now.Fields) != 2 || now.Fields[1].Name != "region" || !now.Fields[1].Set {
		t.Fatal("the absent field was not added")
	}
	now.Fields[1].By = patch
	f.SetSettings(now)
	if f.undoSettings(edit) != "" {
		t.Fatal("undo was offered after Git took the edited field")
	}
	now.Fields[1].By = operations.SiteLayer{Layer: operations.LayerProfile}
	now.WholeConfigBy = &patch
	f.SetSettings(now)
	if _, err := plan(region); !errors.Is(err, operations.ErrLayer) || f.undoSettings(edit) != "" {
		t.Fatal("a whole config should block both the field edit and undo")
	}
	now.WholeConfigBy = nil
	f.SetSettings(now)
	if f.undoSettings(edit) != pm.Configure {
		t.Fatal("a lower field with provenance should still allow undo")
	}
	now.WholeConfigBy = &operations.SiteLayer{}
	now.Fields[0].By.File = "/patches/renamed.yml"
	f.SetSettings(now)
	undo, err := f.planConfigure(&actRecord{Act: pm.Act{ID: "back", Target: target, Undoes: edit.ID, Rows: []string{id}}})
	if err != nil {
		t.Fatal("could not plan undo of the editable field")
	}
	undo()
	if after := f.settings[id]; after.Digest != before.Digest || len(after.Fields) != 1 || after.Fields[0].By != now.Fields[0].By {
		t.Fatal("undo did not restore only the changed field")
	}
}
