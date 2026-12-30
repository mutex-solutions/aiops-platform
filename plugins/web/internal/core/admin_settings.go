// SPDX-License-Identifier: Apache-2.0

package core

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

const settingsPath = "/ui/admin/settings"

type settingsMissing struct {
	Row    string
	Fields []string
}

type settingsView struct {
	Path, Plugin, Title, Once, Note, Button string
	SecretLink, NoSave                      string
	Rows                                    []settingsRow
	Missing                                 []settingsMissing
	Retype                                  []string
	Blocked, CanSave, CanSwitch, Secret     bool
	Git                                     []settingsGit
	Text                                    *settingsRow
}

type settingsGit struct{ Row, Place, File, Lines string }

type settingsRow struct {
	ID, Form, Digest, SchemaStamp, TextLink, Note, Where, File string
	YAML, Error                                                string
	On, Held, Limited, TwoPeople                               bool
	Fields                                                     []settingsField
	current                                                    map[string]any
	schema                                                     settingSchema
}

type settingsField struct {
	Form, Control, Name, Title, Description, Kind, Text, Default, Pattern, Min, Max, Step string
	Place, File, Error                                                                    string
	Above, Disabled, Hidden, Marked, Private, Set                                         bool
	Children                                                                              []settingsField
	schema                                                                                settingSchema
	value                                                                                 any
}

func (a *asker) settingsFor(x operations.Added, site pluginmanager.Site) (*settingsView, string) {
	d, ok := a.r.manager.get()
	if !ok {
		return nil, "Settings cannot be read now."
	}
	v := &settingsView{Path: settingsPath + "/" + x.ID, Plugin: addedPath(x.ID, x.Bundle), Title: cmp.Or(x.Title, x.ID), Once: rand.Text(), Button: "Save"}
	var on, off, unavailable bool
	secrets := false
	canSwitch := x.Why == "" && len(site.Blocked) == 0 && (!slices.Contains(x.Runtimes, plugininventory.RuntimeRemote) || x.Started)
	trust := addedPluginView{}
	trust.manifest(x, site.Trust)
	for _, row := range x.Rows {
		s, err := d.Settings(a.ctx, row.ID)
		if err != nil || s.Row != row.ID || s.Added != "" && s.Added != x.ID || s.Digest == "" {
			unavailable = true
			continue
		}
		r, missing := settingsRowOf(row, s, v.Path)
		if len(missing) > 0 {
			v.Missing = append(v.Missing, settingsMissing{row.ID, missing})
		}
		v.Blocked = v.Blocked || r.Note != ""
		secrets = secrets || len(row.Secrets) > 0
		v.CanSave = v.CanSave || r.canSave()
		on, off = on || r.On && r.canSave(), off || !r.On && r.canSave()
		if !r.On && (row.Denied != "" || row.EnabledBy.Above() || r.TwoPeople) {
			canSwitch = false
		}
		v.Rows = append(v.Rows, r)
	}
	if unavailable && len(v.Rows) == 0 {
		return nil, "Settings cannot be read now."
	}
	if unavailable {
		v.Note = "Some settings cannot be read now."
	}
	v.Blocked = v.Blocked || unavailable || len(v.Missing) > 0
	v.Secret = secrets
	v.CanSwitch = canSwitch && trust.Trusted && off && !v.Blocked
	maySecrets := a.refused(tenants.SecretsWrite) == ""
	if maySecrets && secrets {
		v.SecretLink = secretsPath(x.ID, x.Bundle)
	}
	if secrets && v.CanSwitch || !a.r.cfg.FreshSignIn && maySecrets {
		_, entries, _, no := a.secretEntries(x.ID)
		if secrets && v.CanSwitch {
			v.CanSwitch = no == ""
		}
		for _, e := range entries {
			if e.Digest != "" && !e.There {
				v.CanSwitch = false
			}
			if !a.r.cfg.FreshSignIn && e.There {
				v.NoSave = "With fresh sign-in off, changing settings of a plugin with a secret needs two people. These pages cannot take that change yet."
				v.CanSave, v.CanSwitch = false, false
			}
		}
	}
	if v.NoSave != "" {
		for i := range v.Rows {
			for j := range v.Rows[i].Fields {
				v.Rows[i].Fields[j].setControls(true, "")
			}
		}
	}
	if on {
		v.Button = "Save and restart it"
	}
	return v, ""
}

func (r settingsRow) canSave() bool {
	return !r.TwoPeople && slices.ContainsFunc(r.Fields, func(f settingsField) bool { return !f.Above })
}

func (r settingsRow) CanText() bool { return !r.Held && !r.TwoPeople && r.Note == "" && r.YAML != "" }

func settingsRowOf(row operations.AddedRow, s operations.RowSettings, path string) (r settingsRow, missing []string) {
	key := sha256.Sum256([]byte(row.ID))
	form := fmt.Sprintf("r%x", key[:8])
	stamp := sha256.Sum256(s.Schema)
	r = settingsRow{ID: row.ID, Form: form, Digest: s.Digest, On: s.Enabled, TwoPeople: s.TwoPeople,
		SchemaStamp: fmt.Sprintf("%x", stamp),
		TextLink:    path + "?" + url.Values{"row": {row.ID}}.Encode(), current: map[string]any{}}
	var ok bool
	r.schema, ok = parseSettingSchema(s.Schema)
	if !ok || r.schema.marked() || unknownSettingMarks(r.schema) {
		r.Note = "The description of these settings cannot be read safely."
		r.Held = true
		return r, nil
	}
	fields := map[string]operations.SettingField{}
	var names []string
	for _, f := range s.Fields {
		fields[f.Name] = f
	}
	for k := range r.schema.properties() {
		if _, exists := fields[k]; !exists {
			fields[k] = operations.SettingField{Name: k}
		}
	}
	for k := range fields {
		names = append(names, k)
	}
	slices.Sort(names)
	var hidden []string
	wholeBy := s.WholeConfigLayer(row.ConfigBy)
	budget := maxSettingFields
	for i, name := range names {
		f := fields[name]
		schema, ok := r.schema.properties()[name]
		if !ok {
			schema = r.schema["additionalProperties"]
		}
		fSchema := schemaOf(schema)
		value, err := settingJSON(f.Value)
		f.Hidden = f.Hidden || f.Set && (err != nil || !settingTreeDepth(value, 0) || hasMarkedSchema(fSchema) && checkSettingValue(fSchema, value) != "")
		if wholeBy.Above() && !f.By.Above() {
			f.By = wholeBy
		} else if s.WholeConfigBy == nil && f.By.Layer == "" && f.Set && row.ConfigBy.Above() {
			f.By = row.ConfigBy
		}
		r.Held = r.Held || f.Hidden || f.By.Above()
		if f.Hidden {
			hidden = append(hidden, name)
			value = nil
		} else if f.Set {
			r.current[name] = value
		}
		if !f.Hidden {
			missing = append(missing, settingMissing(fSchema, settingShort(name, 160), value, f.Set, settingRequired(r.schema, name))...)
			if len(missing) > maxSettingFields {
				missing = missing[:maxSettingFields]
			}
		}
		if !r.Limited {
			view := newSettingsField(fSchema, name, fmt.Sprintf("%s-%d", form, i), value, f.Set, f.Hidden, &budget)
			view.Place, view.File = layerPlace(f.By)
			view.Above = f.By.Above()
			view.setControls(view.Above || r.TwoPeople, "")
			r.Fields = append(r.Fields, view)
			if budget < 0 {
				r.Limited, r.Fields = true, nil
				// Inspect every field before deciding whether the whole editor can write.
			}
		}
	}
	by := row.ConfigBy
	if !by.Above() {
		by = wholeBy
	}
	if by.Above() {
		r.Where, r.File = layerPlace(by)
		r.Held = true
	}
	r.YAML = settingYAMLMap(r.current, hidden)
	return r, missing
}

func settingYAMLMap(m map[string]any, hidden []string) string {
	var out strings.Builder
	for _, name := range hidden {
		fmt.Fprintf(&out, "# Value not shown for %q\n", name)
	}
	out.WriteString(printSettingYAML(yamlSettingNode(m)))
	return out.String()
}

func settingRequired(s settingSchema, name string) bool {
	names, _ := s["required"].([]any)
	return slices.Contains(names, any(name))
}

func settingMissing(s settingSchema, path string, v any, set, required bool) (out []string) {
	if !set {
		if _, has := s["default"]; has && !hasMarkedSchema(s) {
			return nil
		}
		if required {
			return []string{path}
		}
		return nil
	}
	if required && (v == nil || v == "") {
		return []string{path}
	}
	if m, ok := v.(map[string]any); ok {
		for _, k := range slices.Sorted(maps.Keys(s.properties())) {
			v, set := m[k]
			out = append(out, settingMissing(schemaOf(s.properties()[k]), settingShort(path+"."+k, 160), v, set, settingRequired(s, k))...)
		}
	}
	return out
}

func (a *asker) openSettings(q *nethttp.Request) (*settingsView, int, string) {
	id, bundle := addedTarget(q)
	if addedPath(id, bundle) == "" || q.URL.EscapedPath() != settingsPath+"/"+id {
		return nil, nethttp.StatusNotFound, noSuchPlugin
	}
	site, code, note := a.adminSite()
	if note != "" {
		return nil, code, note
	}
	for _, x := range site.Added {
		if x.ID == id && x.Bundle == bundle {
			v, no := a.settingsFor(x, site)
			if no != "" {
				return nil, nethttp.StatusServiceUnavailable, no
			}
			return v, nethttp.StatusOK, ""
		}
	}
	return nil, nethttp.StatusNotFound, noSuchPlugin
}

func (v *settingsView) textRow(name string) *settingsRow {
	if name == "" && len(v.Rows) == 1 {
		return &v.Rows[0]
	}
	i := slices.IndexFunc(v.Rows, func(r settingsRow) bool { return r.ID == name })
	if i < 0 {
		return nil
	}
	return &v.Rows[i]
}

func (r *row) adminSettings(w nethttp.ResponseWriter, q *nethttp.Request) {
	a := r.asks(q)
	v, code, no := a.openSettings(q)
	if no != "" {
		r.adminMessage(w, a, code, "Settings", no)
		return
	}
	if id := q.URL.Query().Get("retry"); validActID(id) {
		a.settingsAgain(q, v, id)
		r.adminRender(w, a, nethttp.StatusOK, "admin-settings", "Settings", v)
		return
	}
	v.Text = v.textRow(q.URL.Query().Get("row"))
	if v.Text == nil {
		r.adminMessage(w, a, nethttp.StatusNotFound, "Settings", "This plugin has no such row.")
		return
	}
	r.adminRender(w, a, nethttp.StatusOK, "admin-settings", "Settings as text", v)
}

func (a *asker) settingsAgain(q *nethttp.Request, v *settingsView, id string) {
	v.Note = "The earlier form is not kept. Review the settings and fill it in again."
	r := a.r
	as, tenant, key, err := r.entry(q.Context(), q)
	if err != nil {
		return
	}
	p, err := r.readForm(as, tenant, key)
	if err != nil || p.Name != id || p.Path != v.Path {
		return
	}
	d, ok := r.manager.get()
	if !ok {
		return
	}
	x, err := d.Act(a.ctx, id)
	by, _ := identities.FromContext(a.ctx)
	if err != nil || x.By != by.Subject() || x.Do != pluginmanager.Configure || x.End != pluginmanager.EndRefused && x.End != pluginmanager.EndUndone {
		return
	}
	// Match digests and schema stamps again before placing the kept values back in the editor.
	once := v.Once
	form := p.values()
	if form.Get("intent") == "on" {
		form.Set("intent", "save")
	}
	_, _, _, code, no := v.submitted(form)
	v.Once = once
	if code != 0 {
		v.Note = no
		return
	}
	if x.Cause == "config" {
		for _, item := range actFieldErrors(x.Says) {
			v.applyFieldErrors(&operations.FieldError{Row: item.Row, Fields: map[string]string{item.Path: item.Says}})
		}
	}
	v.Note, v.Retype = "Only the kept settings came back. Review them before saving again.", p.Retype
}

func (r *row) saveAdminSettings(w nethttp.ResponseWriter, q *nethttp.Request) {
	r.surePrepared("Save settings", prepareSettings, r.writeSettings)(w, q)
}

func (r *row) writeSettings(a *asker, w nethttp.ResponseWriter, q *nethttp.Request, form url.Values) {
	v, code, no := a.openSettings(q)
	if no != "" {
		r.adminMessage(w, a, code, "Settings", no+" Nothing was done.")
		return
	}
	in, keep, retype, code, no := v.submitted(form)
	v.Retype = a.retype
	if code != 0 {
		v.Note = no
		r.adminRender(w, a, code, "admin-settings", "Settings", v)
		return
	}
	if form.Get("intent") == "git" {
		r.adminRender(w, a, nethttp.StatusOK, "admin-settings", "Lines for the settings", v)
		return
	}
	if len(in.Settings) == 0 {
		v.Note = "No settings changed. Nothing was done."
		r.adminRender(w, a, nethttp.StatusOK, "admin-settings", "Settings", v)
		return
	}
	d, ok := r.manager.get()
	if ok {
		who, _ := identities.FromContext(a.ctx)
		in.ID = actID(form.Get("once"), who.Subject(), in)
		_, err := d.Start(a.ctx, in)
		var fields *operations.FieldError
		switch {
		case err == nil:
			if as, tenant, key, err := r.entry(q.Context(), q); err == nil {
				p := keptForm{Name: in.ID, Path: v.Path, Until: r.clk.Now().Add(keepFor), Retype: slices.Concat(retype, a.retype)}
				p.take(form, keep)
				_ = r.keepForm(as, tenant, key, p)
			}
			w.Header().Set("Location", activityPath+"/"+in.ID)
			w.WriteHeader(nethttp.StatusSeeOther)
			return
		case errors.As(err, &fields):
			v.applyFieldErrors(fields)
			code, no = nethttp.StatusUnprocessableEntity, "Check the fields named below."
		case errors.Is(err, operations.ErrChanged), errors.Is(err, operations.ErrLayer):
			code, no = nethttp.StatusConflict, "The settings or the layer that controls them changed. Open the settings again."
		case errors.Is(err, operations.ErrTwoPeople):
			code, no = nethttp.StatusForbidden, "These settings need two people. They cannot be saved from this page."
		case errors.Is(err, tenants.ErrDenied), errors.Is(err, pluginmanager.ErrCaller):
			code, no = nethttp.StatusForbidden, "You cannot save these settings. If the plugin has a secret, you also need the tenant admin role."
		case errors.Is(err, operations.ErrRefused), errors.Is(err, operations.ErrUsage):
			code, no = nethttp.StatusBadRequest, "The site did not take these settings."
		}
	}
	if no == "" {
		code, no = nethttp.StatusServiceUnavailable, "The service that saves the settings does not answer."
	}
	v.Note = no + " Nothing was done."
	r.adminRender(w, a, code, "admin-settings", "Settings", v)
}

func (v *settingsView) applyFieldErrors(e *operations.FieldError) {
	if r := v.textRow(e.Row); r != nil {
		for _, path := range slices.Sorted(maps.Keys(e.Fields)) {
			if path == "" {
				r.Error += e.Fields[path] + " "
			} else if v.Text != nil || !markSettingsError(r.Fields, path, e.Fields[path]) {
				r.Error += settingShort(path, 160) + ": " + e.Fields[path] + " "
			}
		}
	}
}

func markSettingsError(fields []settingsField, path, says string) bool {
	for i := range fields {
		f := &fields[i]
		if f.Name == path {
			f.Error = says
			return true
		}
		if rest, ok := strings.CutPrefix(path, f.Name+"."); ok && markSettingsError(f.Children, rest, says) {
			return true
		}
	}
	return false
}
