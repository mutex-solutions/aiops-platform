// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pm "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// SetSettings puts the settings of a site-added row. With no Digest, the fake makes one.
func (f *Fake) SetSettings(s operations.RowSettings) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s = cloneSettings(s)
	slices.SortFunc(s.Fields, func(a, b operations.SettingField) int { return strings.Compare(a.Name, b.Name) })
	for i := range s.Fields {
		field := &s.Fields[i]
		if field.Hidden || field.Set && secretField(s.Schema, field.Name) && !secretRef(field.Value) {
			field.Hidden, field.Value = true, nil
		}
	}
	if s.Digest == "" {
		s.Digest = settingsDigest(s.Fields)
	}
	f.settings[s.Row] = s
}

// SetWants scripts what a plugin's config wants, independently of what the store already holds.
func (f *Fake) SetWants(id string, wants []operations.Want) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wants[id] = cloneWants(wants)
}

// PutSecret marks that the store holds a secret of scope. The fake never takes a secret value.
func (f *Fake) PutSecret(scope string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[scope] = true
}

func (v *view) Settings(ctx context.Context, row string) (operations.RowSettings, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return operations.RowSettings{}, err
	}
	defer leave()
	if row == "" {
		return operations.RowSettings{}, operations.ErrUsage
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	s, ok := v.f.settings[row]
	if !ok || s.Added == "" {
		return operations.RowSettings{}, operations.ErrNotAdded
	}
	return cloneSettings(s), nil
}

func (v *view) Wants(ctx context.Context, id string) ([]operations.Want, error) {
	leave, err := v.enterFor(ctx, tenants.SecretsWrite)
	if err != nil {
		return nil, err
	}
	defer leave()
	if id == "" {
		return nil, operations.ErrUsage
	}
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	if wants, ok := v.f.wants[id]; ok {
		return cloneWants(wants), nil
	}
	if v.f.added(id) == nil {
		return nil, operations.ErrNotAdded
	}
	return []operations.Want{}, nil
}

func cloneSettings(s operations.RowSettings) operations.RowSettings {
	s.Schema, s.Fields = bytes.Clone(s.Schema), slices.Clone(s.Fields)
	if s.WholeConfigBy != nil {
		by := *s.WholeConfigBy
		s.WholeConfigBy = &by
	}
	for i := range s.Fields {
		s.Fields[i].Value = bytes.Clone(s.Fields[i].Value)
	}
	return s
}

func cloneWants(wants []operations.Want) []operations.Want {
	out := append([]operations.Want{}, wants...)
	for i := range out {
		out[i].Rows, out[i].To = slices.Clone(out[i].Rows), slices.Clone(out[i].To)
	}
	return out
}

func settingsDigest(fields []operations.SettingField) string {
	set := map[string]json.RawMessage{}
	for _, field := range fields {
		if field.Set {
			set[field.Name] = field.Value
		}
	}
	b, _ := json.Marshal(set)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func settingsForm(a pm.Ask) (pm.Ask, error) {
	a.Settings = slices.Clone(a.Settings)
	for i := range a.Settings {
		r := &a.Settings[i]
		if !settingName(r.Row) {
			return a, operations.ErrUsage
		}
		r.Unset = slices.Clone(r.Unset)
		slices.Sort(r.Unset)
		r.Set = maps.Clone(r.Set)
		for name, value := range r.Set {
			if !settingName(name) || !json.Valid(value) {
				return a, operations.ErrUsage
			}
			r.Set[name] = bytes.Clone(value)
		}
		for _, name := range r.Unset {
			if !settingName(name) {
				return a, operations.ErrUsage
			}
		}
	}
	slices.SortFunc(a.Settings, func(a, b operations.RowConfig) int { return strings.Compare(a.Row, b.Row) })
	for i := 1; i < len(a.Settings); i++ {
		if a.Settings[i-1].Row == a.Settings[i].Row {
			return a, operations.ErrUsage
		}
	}
	return a, nil
}

func changedFields(settings []operations.RowConfig) (rows, fields []string) {
	for _, row := range settings {
		rows = append(rows, row.Row)
		if row.Config != "" {
			fields = append(fields, row.Row)
		}
		for _, key := range append(slices.Collect(maps.Keys(row.Set)), row.Unset...) {
			fields = append(fields, row.Row+"."+key)
		}
	}
	slices.Sort(fields)
	return rows, slices.Compact(fields)
}

type settingsUndo struct {
	before, after []operations.RowSettings
	touched       []settingsTouch
}

type settingsTouch struct {
	whole bool
	names []string
}

func (t settingsTouch) field(name string) bool { return t.whole || slices.Contains(t.names, name) }

func (f *Fake) undoSettings(r *actRecord) string {
	saved, ok := f.saved[r.ID]
	if !ok {
		return ""
	}
	for i, after := range saved.after {
		now, ok := f.settings[after.Row]
		if !ok || now.Digest != after.Digest || now.Enabled != after.Enabled || now.Plugin != after.Plugin || now.Added != after.Added ||
			f.settingsLayered(now, saved.touched[i], saved.before[i].Enabled != after.Enabled) {
			return ""
		}
	}
	return pm.Configure
}

// planConfigure checks the whole act before a submission. Values live in the fake's settings and undo snapshots.
func (f *Fake) planConfigure(r *actRecord) (func(), error) {
	var saved settingsUndo
	for i, id := range r.Rows {
		now, ok := f.settings[id]
		if !ok || now.Added == "" {
			return nil, operations.ErrNotAdded
		}
		if i == 0 {
			r.Target = now.Added
			if a := f.added(r.Target); a != nil {
				r.Title, r.Version, r.Digest = a.Title, a.Version, a.Digest
			}
		} else if now.Added != r.Target || now.Plugin != saved.before[0].Plugin {
			return nil, operations.ErrUsage
		}
		if r.person && now.TwoPeople {
			return nil, operations.ErrTwoPeople
		}
		scope := now.Added
		if a := f.added(now.Added); a != nil {
			if a.Bundle {
				scope = now.Plugin
			}
		}
		var touched settingsTouch
		if r.Undoes != "" {
			touched = f.saved[r.Undoes].touched[i]
		} else {
			q := r.settings[i]
			touched = settingsTouch{q.Config != "", slices.AppendSeq(slices.Clone(q.Unset), maps.Keys(q.Set))}
			if f.settingsLayered(now, touched, r.On) {
				return nil, operations.ErrLayer
			}
		}
		if f.secrets[scope] && !r.secretsWrite {
			return nil, pm.ErrSecretsWriteDenied
		}
		saved.before = append(saved.before, now)
		saved.touched = append(saved.touched, touched)
		var next operations.RowSettings
		if r.Undoes != "" {
			next = restoreSettings(now, f.saved[r.Undoes].before[i], touched)
		} else {
			var err error
			if next, err = editSettings(now, r.settings[i], r.On); err != nil {
				return nil, err
			}
		}
		saved.after = append(saved.after, next)
	}
	return func() {
		f.saved[r.ID] = saved
		for i, next := range saved.after {
			f.settings[next.Row] = next
			if saved.before[i].Enabled != next.Enabled {
				f.setEnabled(operations.AddedRow{ID: next.Row, Plugin: next.Plugin}, r.Target, next.Enabled)
			}
		}
		f.nameSettings(r.Target, saved.after)
	}, nil
}

func (f *Fake) settingsLayered(now operations.RowSettings, touched settingsTouch, switches bool) bool {
	var configBy operations.SiteLayer
	if a := f.added(now.Added); a != nil {
		for _, row := range a.Rows {
			if row.ID == now.Row {
				if switches && row.EnabledBy.Above() {
					return true
				}
				configBy = row.ConfigBy
				break
			}
		}
	}
	if touched.whole && configBy.Above() || (touched.whole || len(touched.names) > 0) && now.WholeConfigLayer(configBy).Above() {
		return true
	}
	return slices.ContainsFunc(now.Fields, func(field operations.SettingField) bool {
		return touched.field(field.Name) && (field.By.Above() || now.WholeConfigBy == nil && field.By.Layer == "" && field.Set && configBy.Above())
	})
}

func restoreSettings(now, before operations.RowSettings, touched settingsTouch) operations.RowSettings {
	// Undo leaves the current provenance of unrelated fields in place.
	fields := make([]operations.SettingField, 0, len(now.Fields))
	for _, field := range now.Fields {
		if !touched.field(field.Name) {
			fields = append(fields, field)
		}
	}
	for _, field := range before.Fields {
		if touched.field(field.Name) {
			fields = append(fields, field)
		}
	}
	slices.SortFunc(fields, func(a, b operations.SettingField) int { return strings.Compare(a.Name, b.Name) })
	now.Fields, now.Digest, now.Enabled = fields, before.Digest, before.Enabled
	return now
}

func (f *Fake) nameSettings(target string, settings []operations.RowSettings) {
	f.site.Added = slices.Clone(f.site.Added)
	if a := f.added(target); a != nil {
		a.Rows = slices.Clone(a.Rows)
		for _, next := range settings {
			if i := slices.IndexFunc(a.Rows, func(row operations.AddedRow) bool { return row.ID == next.Row }); i >= 0 {
				row := &a.Rows[i]
				row.Enabled, row.Settings = next.Enabled, nil
				for _, field := range next.Fields {
					if field.Set {
						row.Settings = append(row.Settings, field.Name)
					}
				}
			}
		}
	}
}

func editSettings(now operations.RowSettings, q operations.RowConfig, on bool) (operations.RowSettings, error) {
	if q.Digest != now.Digest {
		return now, operations.ErrChanged
	}
	set := q.Set
	bad := func(field, why string) (operations.RowSettings, error) {
		return now, &operations.FieldError{Row: now.Row, Fields: map[string]string{field: why}}
	}
	if q.Config != "" && (len(set)+len(q.Unset) != 0 || json.Unmarshal([]byte(q.Config), &set) != nil || set == nil) {
		return bad("", "the fake takes a JSON object for the whole config, with no field edits")
	}
	if len(set)+len(q.Unset) == 0 && q.Config == "" && !on {
		return now, operations.ErrUsage
	}
	fields := map[string]operations.SettingField{}
	for _, field := range now.Fields {
		if q.Config != "" || slices.Contains(q.Unset, field.Name) {
			field.Set, field.Value, field.By = false, nil, operations.SiteLayer{}
		}
		fields[field.Name] = field
	}
	for _, name := range slices.Sorted(maps.Keys(set)) {
		value := set[name]
		if !settingName(name) || slices.Contains(q.Unset, name) || forbiddenRef(value) {
			return bad("", "the field edits do not hold")
		}
		if (fields[name].Hidden || secretField(now.Schema, name)) && !secretRef(value) {
			return bad(name, "a secret reference is required")
		}
		fields[name] = operations.SettingField{Name: name, Set: true, Value: value, By: operations.SiteLayer{Layer: operations.LayerProfile}}
	}
	now.Fields = nil
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		now.Fields = append(now.Fields, fields[name])
	}
	now.Enabled = now.Enabled || on
	now.Digest = settingsDigest(now.Fields)
	return now, nil
}

func secretField(schema []byte, name string) bool {
	var s struct{ Properties map[string]any }
	if json.Unmarshal(schema, &s) != nil {
		return false
	}
	return secretMarked(s.Properties[name])
}

func secretMarked(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		if mark, _ := v[operations.SecretMark].(bool); mark {
			return true
		}
		if p, ok := v["properties"].(map[string]any); ok && slices.ContainsFunc(slices.Collect(maps.Values(p)), secretMarked) {
			return true
		}
		return secretMarked(v["items"]) || secretMarked(v["additionalProperties"])
	case []any:
		return slices.ContainsFunc(v, secretMarked)
	}
	return false
}

func secretRef(value json.RawMessage) bool {
	var s string
	if json.Unmarshal(value, &s) != nil || !strings.HasPrefix(s, "${secret:") || !strings.HasSuffix(s, "}") {
		return false
	}
	name := s[len("${secret:") : len(s)-1]
	return settingName(name) && !strings.ContainsAny(name, "{}")
}

func forbiddenRef(value json.RawMessage) bool {
	var decoded any
	_ = json.Unmarshal(value, &decoded)
	b, _ := json.Marshal(decoded)
	return bytes.Contains(b, []byte("${env:")) || bytes.Contains(b, []byte("${file:"))
}

func settingsSays(cause string, err error) string {
	switch cause {
	case wire.CauseConfig:
		if field, ok := errors.AsType[*operations.FieldError](err); ok && field != nil {
			return field.Error()
		}
	case wire.CauseChanged:
		return operations.ErrChanged.Error()
	case wire.CauseSecretsWrite:
		return pm.ErrSecretsWriteDenied.Error()
	}
	return "the settings could not be written"
}
