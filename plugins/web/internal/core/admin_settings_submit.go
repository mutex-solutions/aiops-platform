// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"encoding/json"
	"maps"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
)

func prepareSettings(a *asker, q *nethttp.Request, form url.Values) (keep []field, retype []string, code int, no string) {
	v, code, no := a.openSettings(q)
	if no != "" {
		return nil, nil, code, no + " Nothing was done."
	}
	_, keep, retype, code, no = v.submitted(form)
	return
}

func (v *settingsView) submitted(form url.Values) (ask pluginmanager.Ask, keep []field, retype []string, code int, no string) {
	const changed = "The settings changed meanwhile. Open the settings again. Nothing was done."
	const invalid = "Check the fields named below. Nothing was done."
	intent := form.Get("intent")
	if !onceID.MatchString(form.Get("once")) || len(form["once"]) != 1 || len(form["intent"]) != 1 {
		return ask, nil, nil, nethttp.StatusBadRequest, "Open the settings and try again. Nothing was done."
	}
	keep = []field{{"once", ""}, {"intent", ""}}
	v.Once = form.Get("once")
	ask = pluginmanager.Ask{Do: pluginmanager.Configure, On: intent == "on"}
	switch intent {
	case "text":
		r := v.textRow(form.Get("row"))
		v.Text = r
		if r == nil || len(form["row"]) != 1 {
			return ask, nil, nil, nethttp.StatusNotFound, "This plugin has no such row. Nothing was done."
		}
		if v.NoSave != "" {
			return ask, nil, nil, nethttp.StatusForbidden, v.NoSave + " Nothing was done."
		}
		if !r.CanText() {
			return ask, nil, nil, nethttp.StatusForbidden, "These settings cannot be saved as a whole. Nothing was done."
		}
		if len(form["digest"]) != 1 || form.Get("digest") != r.Digest || len(form["schema"]) != 1 || form.Get("schema") != r.SchemaStamp {
			return ask, nil, nil, nethttp.StatusConflict, changed
		}
		keep = append(keep, field{"row", ""}, field{"digest", ""}, field{"schema", ""})
		if !form.Has("config") { // a confidential YAML field is absent when a form is resumed
			return ask, keep, nil, 0, ""
		}
		private := hasMarkedSchema(r.schema)
		text := settingsLines(form.Get("config"))
		x, err := settingYAML(text)
		m, mapping := x.(map[string]any)
		if len(form["config"]) != 1 || err != nil || !mapping {
			r.Error = "Write one YAML mapping, without anchors or duplicate keys."
		} else {
			r.Error = checkSettingValue(r.schema, m)
			if !private && r.Error == "" {
				r.YAML = text
			}
		}
		if r.Error != "" {
			return ask, nil, nil, nethttp.StatusUnprocessableEntity, invalid
		}
		if !settingMatches(m, r.current) {
			ask.Settings = append(ask.Settings, operations.RowConfig{Row: r.ID, Digest: r.Digest, Config: text})
			if private {
				retype = append(retype, "Settings for "+r.ID+" as text")
			} else {
				keep = append(keep, field{"config", "Settings as text"})
			}
		}
		return ask, keep, retype, 0, ""
	case "save", "on", "git":
	default:
		return ask, nil, nil, nethttp.StatusBadRequest, "This form does not say what to do. Nothing was done."
	}
	if v.NoSave != "" && intent != "git" {
		return ask, nil, nil, nethttp.StatusForbidden, v.NoSave + " Nothing was done."
	}
	if ask.On && !v.CanSwitch {
		return ask, nil, nil, nethttp.StatusForbidden, "This plugin is not ready to switch on. Nothing was done."
	}
	git := intent == "git"
	var touched, switchChanged bool
	for i := range v.Rows {
		r := &v.Rows[i]
		digestName, schemaName := r.Form+"-digest", r.Form+"-schema"
		if !form.Has(digestName) {
			continue
		}
		touched = true
		if len(form[digestName]) != 1 || form.Get(digestName) != r.Digest || len(form[schemaName]) != 1 || form.Get(schemaName) != r.SchemaStamp {
			return ask, nil, nil, nethttp.StatusConflict, changed
		}
		keep = append(keep, field{digestName, ""}, field{schemaName, ""})
		p := operations.RowConfig{Row: r.ID, Digest: r.Digest, Set: map[string]json.RawMessage{}}
		byFile := map[[2]string]map[string]any{}
		for j := range r.Fields {
			f := &r.Fields[j]
			if (git != f.Above || git && f.Hidden || !git && r.TwoPeople) && f.hasInput(form) {
				return ask, nil, nil, nethttp.StatusForbidden, "A field in this form is not editable here. Nothing was done."
			}
			if git != f.Above || git && f.Hidden || !git && r.TwoPeople {
				continue
			}
			x, set, edit, ok := f.submitted(form, &keep, &retype, r.ID+" / "+f.Title)
			if !ok {
				code = nethttp.StatusUnprocessableEntity
			} else if edit {
				if git {
					if !set {
						f.Error = "To remove this setting, edit its source file."
						code = nethttp.StatusUnprocessableEntity
						continue
					}
					file := [2]string{f.Place, f.File}
					if byFile[file] == nil {
						byFile[file] = map[string]any{}
					}
					byFile[file][f.Name] = x
				} else if set {
					p.Set[f.Name], _ = json.Marshal(x)
					if ask.On && hasSecretReference(x) {
						f.Error = "Save a changed secret reference on its own, then give its secret before switching on."
						code = nethttp.StatusUnprocessableEntity
					}
				} else {
					p.Unset = append(p.Unset, f.Name)
				}
			}
		}
		if len(p.Set)+len(p.Unset) > 0 {
			switchChanged = switchChanged || !r.On
			ask.Settings = append(ask.Settings, p)
		}
		for _, file := range slices.SortedFunc(maps.Keys(byFile), func(a, b [2]string) int {
			return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1]))
		}) {
			lines := printSettingYAML(yamlSettingNode([]any{map[string]any{"id": r.ID, "set": byFile[file]}}))
			v.Git = append(v.Git, settingsGit{r.ID, file[0], file[1], lines})
		}
	}
	if code != 0 {
		v.Git = nil
		return ask, nil, nil, code, invalid
	}
	if !touched {
		return ask, nil, nil, nethttp.StatusBadRequest, "Open the settings and try again. Nothing was done."
	}
	if ask.On && len(ask.Settings) != 0 && !switchChanged {
		return ask, nil, nil, nethttp.StatusBadRequest, "None of the changed rows are switched off. Use Save instead. Nothing was done."
	}
	if git && len(v.Git) == 0 {
		v.Note = "No settings changed. There are no new lines to copy."
	}
	return ask, keep, retype, 0, ""
}

func hasSecretReference(v any) bool {
	switch v := v.(type) {
	case string:
		return strings.HasPrefix(v, "${secret:")
	case []any:
		return slices.ContainsFunc(v, hasSecretReference)
	case map[string]any:
		for _, x := range v {
			if hasSecretReference(x) {
				return true
			}
		}
	}
	return false
}

func (f settingsField) hasInput(form url.Values) bool {
	if form.Has(f.Form) {
		return true
	}
	for _, child := range f.Children {
		if child.hasInput(form) {
			return true
		}
	}
	return false
}
