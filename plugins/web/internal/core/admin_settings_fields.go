// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

func newSettingsField(s settingSchema, name, form string, v any, set, hidden bool, budget *int) settingsField {
	(*budget)--
	f := settingsField{Form: form, Name: name, Kind: s.kind(), Hidden: hidden, Set: set, schema: s, value: v,
		Marked: s.marked(), Private: hidden || hasMarkedSchema(s)}
	// The actual property key never enters an HTML name; only the schema's display words do.
	f.Title = cmp.Or(settingWord(s["title"], 160), settingShort(name, 160))
	f.Description = settingWord(s["description"], 500)
	switch {
	case f.Marked:
		f.Kind = "string"
	case hidden:
		f.Kind = "yaml"
	case f.Kind == "object" && len(s.properties()) > 0:
		f.Kind = "group"
		m, _ := v.(map[string]any)
		if set && m == nil {
			f.Kind = "yaml"
			break
		}
		for i, key := range slices.Sorted(maps.Keys(s.properties())) {
			if *budget < 0 {
				break
			}
			x, found := m[key]
			f.Children = append(f.Children, newSettingsField(schemaOf(s.properties()[key]), key, fmt.Sprintf("%s-%d", form, i), x, found, false, budget))
		}
	case f.Kind == "array" && !f.Private:
		kind := schemaOf(s["items"]).kind()
		if kind == "string" || kind == "number" || kind == "integer" {
			f.Kind = "list-" + kind
		} else {
			f.Kind = "yaml"
		}
	case f.Kind == "object" && !f.Private && schemaOf(s["additionalProperties"]).kind() == "string":
		f.Kind = "map"
	case f.Kind == "number" || f.Kind == "integer":
		f.Min, f.Max = settingBound(s["minimum"]), settingBound(s["maximum"])
		f.Step = "any"
		if f.Kind == "integer" {
			f.Step = "1"
		}
	case f.Kind == "string":
		f.Pattern = settingWord(s["pattern"], 512)
		if f.Marked || strings.HasPrefix(f.Pattern, "(?") || len(f.Pattern) == 512 {
			f.Pattern = ""
		}
	case f.Kind != "boolean":
		f.Kind = "yaml"
	}
	if !hidden && set {
		var ok bool
		f.Text, ok = settingText(f.Kind, v)
		if !ok {
			f.Kind, f.Text = "yaml", printSettingYAML(yamlSettingNode(v))
		}
	}
	if !f.Private {
		if dv, ok := s["default"]; ok && checkSettingValue(s, dv) == "" {
			text, _ := settingText(f.Kind, dv)
			if f.Kind == "group" || text == "" {
				raw, _ := json.Marshal(dv)
				text = string(raw)
			}
			f.Default = settingShort(text, 180)
		}
	}
	return f
}

func settingBound(v any) string {
	if n, ok := v.(json.Number); ok {
		return string(n)
	}
	return ""
}

func (f *settingsField) setControls(disabled bool, prefix string) {
	f.Disabled, f.Control = disabled, prefix+f.Form
	f.Children = slices.Clone(f.Children)
	for i := range f.Children {
		f.Children[i].setControls(disabled, prefix)
	}
}

func (r settingsRow) GitFields() (out []settingsField) {
	for _, f := range r.Fields {
		if f.Above && !f.Hidden {
			f.setControls(false, "git-")
			out = append(out, f)
		}
	}
	return out
}

func (v settingsView) HasGit() bool {
	return slices.ContainsFunc(v.Rows, func(r settingsRow) bool { return len(r.GitFields()) > 0 })
}

func settingShort(s string, most int) string {
	if text, cut := clip(s, most); cut {
		return text + "…"
	}
	return s
}

func settingWord(v any, most int) string {
	s, _ := v.(string)
	return settingShort(s, most)
}

func settingText(kind string, v any) (string, bool) {
	switch kind {
	case "string":
		x, ok := v.(string)
		return x, ok && strings.TrimSpace(x) != "" && !strings.ContainsAny(x, "\r\n")
	case "number", "integer":
		x, ok := v.(json.Number)
		return string(x), ok
	case "boolean":
		x, ok := v.(bool)
		if x {
			return "true", ok
		}
		return "false", ok
	case "list-integer", "list-number", "list-string":
		list, ok := v.([]any)
		if !ok || len(list) == 0 {
			return "", false
		}
		var lines []string
		for _, v := range list {
			x, ok := settingText(strings.TrimPrefix(kind, "list-"), v)
			if !ok || strings.TrimSpace(x) != x || x == "" {
				return "", false
			}
			lines = append(lines, x)
		}
		return strings.Join(lines, "\n"), true
	case "map":
		m, ok := v.(map[string]any)
		if !ok || len(m) == 0 {
			return "", false
		}
		var lines []string
		for _, key := range slices.Sorted(maps.Keys(m)) {
			x, ok := m[key].(string)
			if !ok || key == "" || strings.ContainsAny(key, ":\r\n") || strings.ContainsAny(x, "\r\n") || strings.TrimSpace(key) != key || strings.TrimSpace(x) != x {
				return "", false
			}
			lines = append(lines, key+": "+x)
		}
		return strings.Join(lines, "\n"), true
	case "group":
		return "", true
	}
	return printSettingYAML(yamlSettingNode(v)), true
}

// submitted builds one top-level value without copying defaults or unsubmitted controls into it.
// A group preserves other keys, since set: replaces the value as a whole.
func (f *settingsField) submitted(form url.Values, keep *[]field, retype *[]string, label string) (v any, set, changed, ok bool) {
	if f.Kind == "group" {
		old, _ := f.value.(map[string]any)
		m := make(map[string]any, len(old))
		maps.Copy(m, old)
		ok = true
		for i := range f.Children {
			child := &f.Children[i]
			x, set, edited, valid := child.submitted(form, keep, retype, label+" / "+child.Title)
			ok = ok && valid
			if edited && set {
				m[child.Name] = x
			} else if edited {
				delete(m, child.Name)
			}
			changed = changed || edited
		}
		return m, len(m) != 0, changed, ok
	}
	if !form.Has(f.Form) {
		return nil, false, false, true
	}
	if len(form[f.Form]) != 1 {
		f.Error = "Send one value for this field."
		return nil, false, false, false
	}
	x := settingsLines(form.Get(f.Form))
	if x == f.Text || strings.TrimSpace(x) == "" && !f.Set {
		return nil, false, false, true
	}
	if f.Hidden && strings.TrimSpace(x) == "" {
		return nil, false, false, true
	}
	set, ok = strings.TrimSpace(x) != "", true
	var forbidden bool
	if set {
		v, f.Error = f.parse(x)
		if f.Error == "" {
			f.Error = checkSettingValue(f.schema, v)
			forbidden = f.Error != ""
		}
		ok = f.Error == ""
		if ok && f.Set && !f.Hidden && settingMatches(v, f.value) {
			return nil, false, false, true
		}
	}
	if !f.Private && !forbidden && !strings.Contains(x, "${env:") && !strings.Contains(x, "${file:") {
		f.Text = x
	}
	if ok {
		if f.Private {
			*retype = append(*retype, label)
			if f.Marked {
				f.Text = "" // even a valid reference from this POST is not echoed
			}
		} else {
			*keep = append(*keep, field{f.Form, label})
		}
	}
	return v, set, true, ok
}

func settingsLines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func (f settingsField) parse(text string) (any, string) {
	switch f.Kind {
	case "string":
		return text, ""
	case "number", "integer":
		if number, ok := settingNumber(strings.TrimSpace(text)); ok {
			return number, ""
		}
		return nil, "Write a number."
	case "boolean":
		if text == "true" || text == "false" {
			return text == "true", ""
		}
		return nil, "Choose Yes, No, or leave it unset."
	case "list-string", "list-number", "list-integer":
		out := []any{}
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if f.Kind == "list-string" {
				out = append(out, line)
			} else if number, ok := settingNumber(line); ok {
				out = append(out, number)
			} else {
				return nil, "Write one number on each line."
			}
		}
		return out, ""
	case "map":
		out := map[string]any{}
		for _, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			key, text, ok := strings.Cut(line, ":")
			key = strings.TrimSpace(key)
			if _, dup := out[key]; dup || !ok || key == "" {
				return nil, "Write name: value on each line, with each name once."
			}
			out[key] = strings.TrimSpace(text)
		}
		return out, ""
	default:
		if v, err := settingYAML(text); err == nil {
			return v, ""
		}
		return nil, "Write one YAML value, without anchors or duplicate keys."
	}
}
