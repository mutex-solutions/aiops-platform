// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// SettingPlugin is the schema and manifest network of one plugin in the settings fixture.
type SettingPlugin struct {
	Schema  []byte
	Network []string
}

const (
	settingPlugin   = "aiops/echoer"
	settingAudit    = "connector-x:audit"
	settingBase     = "https://original.example.test/logs"
	settingNext     = "https://updated.example.test/logs"
	settingGit      = "https://git.example.test/logs"
	settingAuditURL = "https://audit.example.test/events"
	settingNetwork  = "https://manifest.example.test"
	settingLiteral  = "fixture-marked-literal"
	settingSchema   = `{"type":"object","properties":{"endpoint":{"type":"string"},"mode":{"type":"string","default":"safe"},"token":{"type":"string","x-aiops-secret":true}},"additionalProperties":false}`
)

func settingsFixture(t *testing.T, mount Mount) (*user, operations.Caller) {
	t.Helper()
	group := operations.Group(Artifact.ID)
	bundle := launch.Layer{Number: 1, Source: "bundle:" + Artifact.ID}
	rows := []launch.Row{
		{ID: group, Plugin: "core:group", Origin: Artifact.ID, InsertedBy: bundle, Group: true},
		{ID: Row, Plugin: settingPlugin, Origin: Artifact.ID, Parent: group, InsertedBy: bundle, EnabledBy: bundle, ConfigBy: bundle,
			Config: map[string]any{"endpoint": settingBase, "token": settingLiteral}},
		{ID: settingAudit, Plugin: settingPlugin, Origin: Artifact.ID, Parent: group, InsertedBy: bundle, EnabledBy: bundle, ConfigBy: bundle,
			Registers: []string{"identities"}, Config: map[string]any{"endpoint": settingAuditURL, "token": launch.Ref{Scheme: "secret", Name: "api-token"}}},
		{ID: "loader", Plugin: settingPlugin, Enabled: true, InsertedBy: launch.Layer{Number: 1, Source: "bundle:aiops-core"}},
	}
	rd := launch.Rendered{Composition: launch.Composition{Rows: rows}}
	art := Artifact
	art.Rows = []operations.Row{{ID: "logs", Plugin: settingPlugin, Config: rows[1].Config.(map[string]any)},
		{ID: "audit", Plugin: settingPlugin, Config: rows[2].Config.(map[string]any)}}
	var git string
	u := use(t, mount, Setup{Artifact: art, Rendered: map[string]launch.Rendered{"dev": rd},
		Settings: map[string]SettingPlugin{settingPlugin: {Schema: []byte(settingSchema), Network: []string{settingNetwork}}},
		PatchRender: func(q launch.RenderRequest, d launch.Rendered) launch.Rendered {
			if q.Profile != "dev" || git == "" || !slices.Contains(q.Patches, git) {
				return d
			}
			d.Composition.Rows = slices.Clone(d.Composition.Rows)
			for i := range d.Composition.Rows {
				x := &d.Composition.Rows[i]
				if x.ID != Row {
					continue
				}
				config, _ := x.Config.(map[string]any)
				values, by := map[string]any{}, map[string]launch.Layer{}
				maps.Copy(values, config)
				for name := range values {
					by[name] = x.ConfigBy
				}
				maps.Copy(by, x.ConfigFields)
				upper := launch.Layer{Number: 4, Source: "patch:" + git, File: git}
				values["endpoint"], by["endpoint"] = settingGit, upper
				x.Config, x.ConfigBy, x.ConfigFields = values, upper, by
			}
			return d
		}})
	dir, pub := u.plugin(), u.key("author")
	file := "- insert:\n  - id: logs\n    plugin: " + settingPlugin + "\n    roles: [api]\n    enabled: false\n    config:\n      endpoint: " + settingBase +
		"\n      token: " + settingLiteral + "\n  - id: audit\n    plugin: " + settingPlugin + "\n    roles: [api]\n    enabled: false\n    config:\n      endpoint: " +
		settingAuditURL + "\n      token: '${secret:api-token}'\n"
	u.file("plugin/bundle.yaml", file)
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
	out := filepath.Join(dir, "artifact")
	u.packed(dir, out, private(pub))
	if err := u.install(out, "dev"); err != nil {
		t.Fatal(err)
	}
	git = u.file("git-settings.yml", "- id: '"+Row+"'\n  set:\n    endpoint: "+settingGit+"\n")
	return u, operations.Caller{Person: true, Patches: []string{git}}
}

func (u *user) settings(c operations.Caller, row string) operations.RowSettings {
	u.t.Helper()
	s, err := u.ops.Settings(u.t.Context(), operations.SettingsRequest{Caller: c, Home: u.s.Home, Profile: "dev", Row: row})
	if err != nil || s.Digest == "" {
		u.t.Fatalf("could not read settings of %s (error type %T)", row, err)
	}
	return s
}

func (u *user) configure(c operations.Caller, rows ...operations.RowConfig) operations.ConfigureRequest {
	return operations.ConfigureRequest{Caller: c, Home: u.s.Home, Profile: "dev", Rows: rows}
}

func setting(t *testing.T, s operations.RowSettings, name string) operations.SettingField {
	t.Helper()
	for _, f := range s.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("setting %q is missing", name)
	return operations.SettingField{}
}

func expectSetting(t *testing.T, s operations.RowSettings, name, value, layer string) {
	t.Helper()
	f := setting(t, s, name)
	var got string
	if !f.Set || f.Hidden || json.Unmarshal(f.Value, &got) != nil || got != value || f.By.Layer != layer {
		t.Errorf("setting %s does not report its value and %s provenance", name, layer)
	}
}

func readSettings(t *testing.T, mount Mount) {
	u, _ := settingsFixture(t, mount)
	files := u.settingFiles()
	s := u.settings(operations.Caller{}, Row)
	if s.Added != Artifact.ID || s.Plugin != settingPlugin || s.Row != Row || s.Enabled || s.TwoPeople || !json.Valid(s.Schema) {
		t.Error("Settings does not describe the added row and its schema")
	}
	if f := setting(t, s, "token"); !f.Set || !f.Hidden || len(f.Value) != 0 || f.By.Layer != operations.LayerBundle {
		t.Error("the marked literal was not hidden with its bundle provenance")
	}
	if f := setting(t, s, "mode"); f.Set || f.Hidden || len(f.Value) != 0 {
		t.Error("an unset default is presented as a configured value")
	}
	expectSetting(t, s, "endpoint", settingBase, operations.LayerBundle)
	if b, err := json.Marshal(s); err != nil || bytes.Contains(b, []byte(settingLiteral)) {
		t.Error("Settings does not serialize without the hidden literal")
	}
	if _, err := u.ops.Settings(t.Context(), operations.SettingsRequest{Home: u.s.Home, Profile: "dev", Row: "loader"}); !errors.Is(err, operations.ErrNotAdded) {
		t.Error("Settings did not refuse a release row")
	}
	if files != u.settingFiles() {
		t.Error("Settings wrote the home")
	}
}

func writeSettings(t *testing.T, mount Mount) {
	u, _ := settingsFixture(t, mount)
	c := operations.Caller{Person: true}
	s := u.settings(c, Row)
	first := u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{
		"endpoint": json.RawMessage(`"` + settingNext + `"`), "token": json.RawMessage(`"${secret:api-token}"`),
	}})
	u.applySettings(first)
	now := u.settings(c, Row)
	expectSetting(t, now, "endpoint", settingNext, operations.LayerProfile)
	expectSetting(t, now, "token", "${secret:api-token}", operations.LayerProfile)
	second := u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{"mode": json.RawMessage(`"other"`)}})
	u.refusedSettings(second, operations.ErrChanged)
	u.applySettings(u.configure(c, operations.RowConfig{Row: Row, Digest: now.Digest, Unset: []string{"endpoint"}}))
	now = u.settings(c, Row)
	expectSetting(t, now, "endpoint", settingBase, operations.LayerBundle)
	expectSetting(t, now, "token", "${secret:api-token}", operations.LayerProfile)
	whole := u.configure(c, operations.RowConfig{Row: Row, Digest: now.Digest, Config: `{"mode":"whole"}`})
	queue, _ := reloadfake.New()
	queue.Next = &reload.Result{Status: reload.Passed, Generation: 2, Report: composition.Report{Pass: true,
		Rows: []composition.RowReport{{ID: Row, Outcome: "pass", State: kernel.Active}}}}
	whole.On, whole.Reload = true, queue
	ch, err := u.ops.Configure(t.Context(), whole)
	if calls := queue.Submissions(); err != nil || ch.Result == nil || ch.Result.Status != reload.Passed || len(calls) != 1 || calls[0].Source != reload.SourcePrefix+"plugin configure" {
		t.Fatalf("the whole edit and switch did not pass in one submission (error type %T)", err)
	}
	now = u.settings(c, Row)
	expectSetting(t, now, "mode", "whole", operations.LayerProfile)
	if !now.Enabled || setting(t, now, "endpoint").Set || setting(t, now, "token").Set {
		t.Error("the whole write did not switch the row on and replace the config")
	}
	failed := u.configure(c, operations.RowConfig{Row: Row, Digest: now.Digest, Set: map[string]json.RawMessage{"mode": json.RawMessage(`"rolled-back"`)}})
	queue.Next = &reload.Result{Status: reload.RolledBack, Generation: 3, Err: errors.New(settingLiteral),
		Report: composition.Report{Rows: []composition.RowReport{{ID: Row, Outcome: "fail", State: kernel.Failed, Detail: settingLiteral}}}}
	failed.Reload = queue
	ch, err = u.ops.Configure(t.Context(), failed)
	if !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || ch.Result.Status != reload.RolledBack || len(queue.Submissions()) != 2 ||
		!reflect.DeepEqual(u.settings(c, Row), now) {
		t.Fatalf("a rolled back settings submission did not restore the row (error type %T)", err)
	}
	if b, marshalErr := json.Marshal(ch.Result); marshalErr != nil || bytes.Contains(b, []byte(settingLiteral)) || strings.Contains(err.Error(), settingLiteral) {
		t.Error("a rolled back settings submission exposed a detail value")
	}
}

func refuseSettings(t *testing.T, mount Mount) {
	u, _ := settingsFixture(t, mount)
	c := operations.Caller{Person: true}
	s := u.settings(c, Row)
	for _, tc := range []struct{ field, value string }{
		{"endpoint", `"${env:ENDPOINT}"`},
		{"endpoint", `"${file:/mounted/private}"`},
		{"token", `"` + settingLiteral + `"`},
	} {
		r := u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{tc.field: json.RawMessage(tc.value)}})
		err := u.refusedSettings(r, operations.ErrUsage)
		var fields *operations.FieldError
		if !errors.As(err, &fields) || fields.Fields[tc.field] == "" || strings.Contains(err.Error(), settingLiteral) {
			t.Errorf("refusal does not name field %s safely", tc.field)
		}
	}
	if after := u.settings(c, Row); after.Digest != s.Digest {
		t.Error("a refusal changed the settings")
	}
}

func guardSettings(t *testing.T, mount Mount) {
	u, c := settingsFixture(t, mount)
	s := u.settings(c, Row)
	expectSetting(t, s, "endpoint", settingGit, operations.LayerPatch)
	if s.WholeConfigBy == nil || s.WholeConfigBy.Above() || setting(t, s, "endpoint").By.File != c.Patches[0] {
		t.Error("the patch must own the endpoint but not the whole config")
	}
	q := u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{"endpoint": json.RawMessage(`"` + settingNext + `"`)}})
	u.refusedSettings(q, operations.ErrLayer)
	q.Rows[0].Set = map[string]json.RawMessage{"mode": json.RawMessage(`"another-field"`)}
	u.applySettings(q)
	now := u.settings(c, Row)
	expectSetting(t, now, "endpoint", settingGit, operations.LayerPatch)
	expectSetting(t, now, "mode", "another-field", operations.LayerProfile)
	u.refusedSettings(u.configure(c, operations.RowConfig{Row: Row, Digest: now.Digest, Config: `{"mode":"whole"}`}), operations.ErrLayer)
	audit := u.settings(c, settingAudit)
	if !audit.TwoPeople {
		t.Error("the identity row does not say that settings take two people")
	}
	u.refusedSettings(u.configure(c,
		operations.RowConfig{Row: Row, Digest: now.Digest, Set: map[string]json.RawMessage{"mode": json.RawMessage(`"partial"`)}},
		operations.RowConfig{Row: settingAudit, Digest: audit.Digest, Set: q.Rows[0].Set}), operations.ErrTwoPeople)
	if after := u.settings(c, Row); after.Digest != now.Digest {
		t.Error("the two-person refusal did not protect every row of the change")
	}
	u.refusedSettings(u.configure(c, operations.RowConfig{Row: "loader", Digest: now.Digest, Set: q.Rows[0].Set}), operations.ErrNotAdded)
}

func backSettings(t *testing.T, mount Mount) {
	u, git := settingsFixture(t, mount)
	c := operations.Caller{Person: true}
	s := u.settings(c, Row)
	u.applySettings(u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{"mode": json.RawMessage(`"prior"`)}}))
	prior := u.settings(c, Row)
	q := u.configure(c, operations.RowConfig{Row: Row, Digest: prior.Digest, Config: `{"mode":"later"}`})
	q.On, q.Keep = true, strings.Repeat("a", 64)
	u.applySettings(q)
	later := u.settings(c, Row)
	expectSetting(t, later, "mode", "later", operations.LayerProfile)
	if !later.Enabled {
		t.Error("the forward change did not enable the row")
	}
	back := u.configure(c, operations.RowConfig{Row: Row, Digest: later.Digest})
	back.Back = q.Keep
	u.applySettings(back)
	if now := u.settings(c, Row); now.Digest != prior.Digest || now.Enabled || !reflect.DeepEqual(now.Fields, prior.Fields) {
		t.Error("Back did not restore the profile departures and switch")
	}
	if err := u.ops.Forget(t.Context(), operations.ForgetRequest{Caller: c, Home: u.s.Home, Profile: "dev", Keep: q.Keep}); err != nil {
		t.Fatalf("Forget failed (error type %T)", err)
	}
	back.Rows[0].Digest = prior.Digest
	u.refusedSettings(back, operations.ErrRefused)

	// A field edit inside a profile config can still be undone beside Git's set.
	u.applySettings(u.configure(c, operations.RowConfig{Row: Row, Digest: prior.Digest, Config: `{"mode":"before"}`}))
	base := u.settings(git, Row)
	edit := u.configure(git, operations.RowConfig{Row: Row, Digest: base.Digest, Set: map[string]json.RawMessage{"mode": json.RawMessage(`"after"`)}})
	edit.Keep = strings.Repeat("b", 64)
	u.applySettings(edit)
	back = u.configure(git, operations.RowConfig{Row: Row, Digest: u.settings(git, Row).Digest})
	back.Back = edit.Keep
	u.applySettings(back)
	if restored := u.settings(git, Row); restored.Digest != base.Digest {
		t.Error("undo changed the composed settings beside a Git field")
	}
}

func wantSecrets(t *testing.T, mount Mount) {
	u, _ := settingsFixture(t, mount)
	c := operations.Caller{Person: true}
	s := u.settings(c, Row)
	u.applySettings(u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{"token": json.RawMessage(`"${secret:api-token}"`)}}))
	q := operations.WantsRequest{Caller: c, Home: u.s.Home, Profile: "dev", ID: Artifact.ID}
	files := u.settingFiles()
	before, err := u.ops.Wants(t.Context(), q)
	if err != nil || len(before) != 1 || before[0].Scope != Artifact.ID || before[0].Name != "api-token" || before[0].Digest == "" ||
		!slices.Equal(before[0].Rows, []string{settingAudit, Row}) || !slices.Equal(before[0].To, []string{settingAuditURL, settingNetwork, settingBase}) {
		t.Fatal("Wants did not report the scoped name, rows, and config and manifest destinations")
	}
	if same, err := u.ops.Wants(t.Context(), q); err != nil || !reflect.DeepEqual(same, before) || files != u.settingFiles() {
		t.Error("Wants was not stable or wrote the home")
	}
	s = u.settings(c, Row)
	u.applySettings(u.configure(c, operations.RowConfig{Row: Row, Digest: s.Digest, Set: map[string]json.RawMessage{"endpoint": json.RawMessage(`"` + settingNext + `"`)}}))
	after, err := u.ops.Wants(t.Context(), q)
	if err != nil || len(after) != 1 || after[0].Digest == before[0].Digest || slices.Contains(after[0].To, settingBase) || !slices.Contains(after[0].To, settingNext) {
		t.Error("Wants did not change the digest and destinations when an address changed")
	}
	q.ID = "example/missing"
	if _, err := u.ops.Wants(t.Context(), q); !errors.Is(err, operations.ErrNotAdded) {
		t.Error("Wants did not refuse an addition that is not installed")
	}
}

func (u *user) settingFiles() string {
	if u.s.HomeFiles != nil {
		return u.s.HomeFiles()
	}
	return ""
}

func (u *user) applySettings(q operations.ConfigureRequest) {
	u.t.Helper()
	if _, err := u.ops.Configure(u.t.Context(), q); err != nil {
		u.t.Fatalf("Configure failed (error type %T)", err)
	}
}

func (u *user) refusedSettings(q operations.ConfigureRequest, want error) error {
	u.t.Helper()
	files := u.settingFiles()
	ch, err := u.ops.Configure(u.t.Context(), q)
	if !errors.Is(err, want) || len(ch.Written) != 0 || files != u.settingFiles() {
		u.t.Fatalf("Configure failed to refuse with %v and leave the home unchanged (error type %T)", want, err)
	}
	return err
}
