// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const (
	settingsPage = adminRoot + "settings/acme/runbooks"
	settingsMain = "runbooks:main"
	settingsAux  = "runbooks:extra"
	settingsGit  = "runbooks:git"
	settingsMark = "never-show-this-settings-test-marker"
)

type adminSettingsSource struct {
	adminActsSource
	settings map[string]operations.RowSettings
}

func (d *adminSettingsSource) Settings(_ context.Context, row string) (operations.RowSettings, error) {
	if s, ok := d.settings[row]; ok {
		return s, nil
	}
	return operations.RowSettings{}, operations.ErrNotAdded
}

func (d *adminSettingsSource) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/admin-settings", Provides: []kernel.AnyKey{pluginmanager.Key},
		Apply: func(c *kernel.Context, _ any) error { return pluginmanager.Key.Provide(c, pluginmanager.Manager(d)) }})
}

func withAdminSettings(t *testing.T, fresh bool) (*site, *adminSettingsSource) {
	t.Helper()
	x := pluginAdministration()
	x.Blocked = nil
	for i := range x.Added {
		if x.Added[i].ID == "acme/runbooks" {
			x.Added[i].Rows = []operations.AddedRow{{ID: settingsMain, Enabled: true}, {ID: settingsAux}, {ID: settingsGit}}
		}
	}
	d := &adminSettingsSource{adminActsSource: adminActsSource{adminSource: adminSource{answer: x}, records: map[string]pluginmanager.Act{}},
		settings: map[string]operations.RowSettings{
			settingsMain: {Row: settingsMain, Added: "acme/runbooks", Enabled: true, Digest: strings.Repeat("a", 64), Schema: []byte(`{
  "type":"object","properties":{
  "after":{"type":"string","title":"Wait before opening an incident","description":"Use the time the on-call team expects.","pattern":"[0-9]+m","default":"5m"},
  "auth":{"type":"string","title":"Credential reference","x-aiops-secret":true},
  "bands":{"type":"array","title":"Alert bands","items":{"type":"number"}},
  "count":{"type":"integer","title":"Maximum alerts","minimum":1,"maximum":90},
  "flags":{"type":"object","title":"More options","properties":{"label":{"type":"string","title":"Label"},"key":{"type":"string","title":"Other credential","x-aiops-secret":true}}},
  "labels":{"type":"object","title":"Labels","additionalProperties":{"type":"string"}},
  "night":{"type":"boolean","title":"Night mode","default":false},
  "servers":{"type":"array","title":"Servers","items":{"type":"object","properties":{"url":{"type":"string"}}}},
  "stores":{"type":"array","title":"Stores","items":{"type":"string"}}}}`), Fields: []operations.SettingField{
				{Name: "after", Set: true, Value: json.RawMessage(`"10m"`)}, {Name: "auth", Set: true, Hidden: true, Value: json.RawMessage(`"` + settingsMark + `"`)},
				{Name: "flags", Set: true, Value: json.RawMessage(`{"key":"${secret:other}","label":"north"}`)},
			}},
			settingsAux: {Row: settingsAux, Added: "acme/runbooks", Digest: strings.Repeat("b", 64), Schema: []byte(`{"type":"object","properties":{"endpoint":{"type":"string","title":"Endpoint"}}}`)},
			settingsGit: {Row: settingsGit, Added: "acme/runbooks", Digest: strings.Repeat("c", 64), Fields: []operations.SettingField{
				{Name: "origin", Set: true, Value: json.RawMessage(`"https://example.test/"`), By: operations.SiteLayer{Layer: operations.LayerPatch, File: "/etc/aiops/tills.yaml"}},
			}, Schema: []byte(`{"type":"object","properties":{"origin":{"type":"string","title":"Git endpoint"}}}`)},
		}}
	s := adminSite(t, siteOptions{config: map[string]any{"administration": true, "freshSignIn": fresh}}, nil, d.plugin())
	return s, d
}

func settingsStem(row string) string {
	key := sha256.Sum256([]byte(row))
	return fmt.Sprintf("r%x", key[:8])
}

func settingsValues(d *adminSettingsSource, intent string, rows ...string) url.Values {
	f := url.Values{"once": {formOnce}, "intent": {intent}}
	for _, row := range rows {
		s := d.settings[row]
		name := settingsStem(row)
		f.Set(name+"-digest", s.Digest)
		f.Set(name+"-schema", fmt.Sprintf("%x", sha256.Sum256(s.Schema)))
	}
	return f
}

func textSettingsValues(d *adminSettingsSource, row, text string) url.Values {
	s := d.settings[row]
	return url.Values{"once": {formOnce}, "intent": {"text"}, "row": {row}, "digest": {s.Digest},
		"schema": {fmt.Sprintf("%x", sha256.Sum256(s.Schema))}, "config": {text}}
}

func TestAdminSettingsPages(t *testing.T) {
	s, d := withAdminSettings(t, false)
	b := signedIn(s, "root")
	out := b.do("GET", packPage)
	if out.code != http.StatusOK {
		t.Fatalf("plugin = %d", out.code)
	}
	has(t, "schema form", html.UnescapeString(out.body), true, `action="`+settingsPage+`"`, `pattern="[0-9]+m"`, `min="1"`, `max="90"`, `step="1"`,
		`<select`, "One item on each line", "name: value", "Write this setting in YAML", "More options", "Default:", "Save and restart it")
	has(t, "schema form", out.body, false, settingsMark)
	hidden := b.do("GET", settingsPage+"?"+url.Values{"row": {settingsMain}}.Encode())
	has(t, "hidden text", hidden.body, true, "Value not shown", "Saving it could drop a hidden value", "readonly")
	has(t, "hidden text", hidden.body, false, settingsMark, `type="submit">Save`)
	f := settingsValues(d, "git", settingsGit)
	f.Set(settingsStem(settingsGit)+"-0", "https://new.example.test/")
	git := b.posts(settingsPage, f.Encode(), ours...)
	has(t, "Git preview", git.body, true, "set:", "https://new.example.test/", "/etc/aiops/tills.yaml", "disabled")
	has(t, "Git preview", git.body, false, "enabled:")
	has(t, "Git form", out.body, true, "Write the lines for Git", `/etc/aiops/tills.yaml`)
	text := b.do("GET", settingsPage+"?"+url.Values{"row": {settingsAux}}.Encode())
	has(t, "whole text", text.body, true, "Settings as text", "Settings in YAML", "This replaces the whole config")
	bad := settingsValues(d, "save", settingsMain)
	bad.Set(settingsStem(settingsMain)+"-2", "not a number")
	invalid := b.posts(settingsPage, bad.Encode(), ours...)
	has(t, "bad list", invalid.body, true, `aria-invalid="true"`, "Write one number on each line", "not a number")
	id := strings.Repeat("f", 64)
	e := &operations.FieldError{Row: settingsMain, Fields: map[string]string{"after": "Write a duration.", "flags.key": "Use the name of a secret."}}
	d.records[id] = pluginmanager.Act{ID: id, Do: pluginmanager.Configure, Target: "acme/runbooks", Rows: []string{settingsMain},
		End: pluginmanager.EndRefused, Cause: "config", Says: e.Error(), At: start, Ended: start}
	act := b.do("GET", activityPage+"/"+id)
	has(t, "config refusal", act.body, true, "after", "Write a duration.", "flags.key", "Use the name of a secret.")
	for name, res := range map[string]got{"hidden": hidden, "git": git, "text": text, "activity": act} {
		if res.code != http.StatusOK {
			t.Errorf("%s = %d", name, res.code)
		}
	}
	if invalid.code != http.StatusUnprocessableEntity || len(d.starts) != 0 {
		t.Errorf("invalid settings = %d after %d Start calls", invalid.code, len(d.starts))
	}
	invalid.code = http.StatusOK // checked above; the shared golden helper expects 200
	goldenAdmin(s, map[string]got{"admin-settings-fields": out, "admin-settings-hidden": hidden, "admin-settings-git": git,
		"admin-settings-text": text, "admin-settings-invalid": invalid, "admin-act-config-refused": act})
}

func TestAdminSettingsSendsOnlyChangedFieldsInOneAct(t *testing.T) {
	s, d := withAdminSettings(t, false)
	b := signedIn(s, "root")
	f := settingsValues(d, "save", settingsMain, settingsAux, settingsGit)
	row, extra := settingsStem(settingsMain), settingsStem(settingsAux)
	f.Set(row+"-0", "10m") // same setting
	f.Set(row+"-6", "")    // leave the default unwritten
	f.Set(row+"-1", "")    // keep the hidden value
	if out := b.posts(settingsPage, f.Encode(), ours...); out.code != http.StatusOK || len(d.starts) != 0 {
		t.Fatalf("no changes: %d and %d Start calls", out.code, len(d.starts))
	}
	f.Set(row+"-0", "")
	f.Set(row+"-2", "9007199254740993\r\n8")
	f.Set(row+"-4-1", "south")
	f.Set(extra+"-0", "https://example.test/")
	first, second := b.posts(settingsPage, f.Encode(), ours...), b.posts(settingsPage, f.Encode(), ours...)
	if first.code != http.StatusSeeOther || second.code != first.code || first.header.Get("Location") != second.header.Get("Location") || len(d.starts) != 2 {
		t.Fatalf("settings act/retry: %d/%d, records %d, starts %d", first.code, second.code, len(d.records), len(d.starts))
	}
	x := d.starts[0].ask
	if x.Do != pluginmanager.Configure || x.On || x.Target != "" || len(x.Settings) != 2 || x.Settings[0].Row != settingsMain || x.Settings[1].Row != settingsAux || d.starts[0].by != s.idp.server.URL+"#root" {
		t.Fatalf("settings ask = %+v", x)
	}
	main, other := x.Settings[0], x.Settings[1]
	if !slices.Equal(main.Unset, []string{"after"}) || len(main.Set) != 2 || string(main.Set["bands"]) != "[9007199254740993,8]" || string(main.Set["flags"]) != `{"key":"${secret:other}","label":"south"}` || main.Digest != d.settings[settingsMain].Digest || string(other.Set["endpoint"]) != `"https://example.test/"` {
		t.Errorf("settings changes = %+v", x.Settings)
	}
	f = textSettingsValues(d, settingsAux, "endpoint: https://another.example.test/\r\n")
	if out := b.posts(settingsPage, f.Encode(), ours...); out.code != http.StatusSeeOther || len(d.starts) != 3 {
		t.Fatalf("whole write = %d, starts %d", out.code, len(d.starts))
	}
	if got := d.starts[2].ask.Settings[0]; d.starts[2].ask.Target != "" || got.Row != settingsAux || got.Config != "endpoint: https://another.example.test/\n" || len(got.Set)+len(got.Unset) != 0 {
		t.Errorf("whole row = %+v", got)
	}
}

func TestAdminSettingsLocksOnlyTheFieldsHeldAbove(t *testing.T) {
	s, d := withAdminSettings(t, false)
	b := signedIn(s, "root")
	x := d.settings[settingsGit]
	x.Schema = []byte(`{"type":"object","properties":{"origin":{"type":"string"},"region":{"type":"string","default":"east"}}}`)
	patch := x.Fields[0].By
	for i := range d.answer.Added {
		for j := range d.answer.Added[i].Rows {
			if row := &d.answer.Added[i].Rows[j]; row.ID == settingsGit {
				row.ConfigBy = patch
			}
		}
	}
	for _, tc := range []struct {
		name  string
		whole *operations.SiteLayer
		set   bool
		code  int
	}{
		{"set alone", &operations.SiteLayer{}, true, http.StatusSeeOther},
		{"empty config", &patch, false, http.StatusForbidden},
		{"set after config", &operations.SiteLayer{Layer: operations.LayerSite}, true, http.StatusForbidden},
		{"aggregate only", nil, false, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := x
			row.WholeConfigBy, row.Fields = tc.whole, nil
			if tc.set {
				row.Fields = slices.Concat(x.Fields, []operations.SettingField{{Name: "region"}})
			}
			d.settings[settingsGit] = row
			count := len(d.starts)
			stem := settingsStem(settingsGit)
			page := b.do("GET", packPage)
			if page.code != http.StatusOK {
				t.Fatalf("plugin page = %d", page.code)
			}
			for i, locked := range []bool{true, tc.code == http.StatusForbidden} {
				control := regexp.MustCompile(fmt.Sprintf(`<input id="%s-%d"[^>]*>`, stem, i)).FindString(page.body)
				if control == "" || strings.Contains(control, " disabled") != locked {
					t.Errorf("field %d: want disabled = %t", i, locked)
				}
			}
			f := settingsValues(d, "save", settingsGit)
			f.Set(stem+"-1", "west")
			if out := b.posts(settingsPage, f.Encode(), ours...); out.code != tc.code {
				t.Errorf("field save = %d, want %d", out.code, tc.code)
			}
			if tc.code == http.StatusSeeOther {
				if len(d.starts) != count+1 || len(d.starts[count].ask.Settings) != 1 {
					t.Fatal("the editable field did not reach Configure")
				}
				change := d.starts[count].ask.Settings[0]
				if change.Row != settingsGit || len(change.Set) != 1 || string(change.Set["region"]) != `"west"` || len(change.Unset) != 0 || change.Config != "" {
					t.Error("Configure did not get just the editable field")
				}
				count++
			}
			if out := b.do("GET", settingsPage+"?"+url.Values{"row": {settingsGit}}.Encode()); out.code != http.StatusOK || !strings.Contains(out.body, "readonly") {
				t.Errorf("whole editor is not read-only (status %d)", out.code)
			}
			if out := b.posts(settingsPage, textSettingsValues(d, settingsGit, "region: west\n").Encode(), ours...); out.code != http.StatusForbidden || len(d.starts) != count {
				t.Errorf("whole save = %d, Start calls = %d", out.code, len(d.starts))
			}
		})
	}
}

func TestAdminSettingsCanSaveAndSwitchOnAnOtherwiseReadyRow(t *testing.T) {
	s, d := withAdminSettings(t, false)
	for i := range d.answer.Added {
		if d.answer.Added[i].ID == "acme/runbooks" {
			d.answer.Added[i].Runtimes = nil
			d.answer.Added[i].Signer = "unsigned"
			d.answer.Trust.AllowUnsigned = append(d.answer.Trust.AllowUnsigned, "acme/runbooks")
		}
	}
	b := signedIn(s, "root")
	out := b.do("GET", packPage)
	has(t, "ready settings", out.body, true, "Save and switch it on")
	f := settingsValues(d, "on", settingsMain, settingsAux)
	f.Set(settingsStem(settingsMain)+"-0", "15m")
	if out = b.posts(settingsPage, f.Encode(), ours...); out.code != http.StatusBadRequest || len(d.starts) != 0 {
		t.Fatalf("switch after changing only an on row = %d, starts = %d", out.code, len(d.starts))
	}
	f.Set(settingsStem(settingsAux)+"-0", "https://ready.example.test/")
	if out = b.posts(settingsPage, f.Encode(), ours...); out.code != http.StatusSeeOther || len(d.starts) != 1 || !d.starts[0].ask.On {
		t.Fatalf("save and switch = %d, starts = %d", out.code, len(d.starts))
	}
}

func TestAdminSettingsRefusesUnsafeOrStaleWrites(t *testing.T) {
	s, d := withAdminSettings(t, false)
	b := signedIn(s, "root")
	row := settingsStem(settingsMain)
	posts := []struct {
		name, field, value string
		code               int
	}{
		{"literal marked", row + "-1", settingsMark, http.StatusUnprocessableEntity},
		{"nested literal marked", row + "-4-0", settingsMark, http.StatusUnprocessableEntity},
		{"env reference", row + "-0", "${env:" + settingsMark + "}", http.StatusUnprocessableEntity},
		{"file reference", row + "-1", "${file:" + settingsMark + "}", http.StatusUnprocessableEntity},
		{"digest changed", row + "-digest", "old", http.StatusConflict},
		{"schema changed", row + "-schema", "old", http.StatusConflict},
		{"above", settingsStem(settingsGit) + "-0", "https://edited.test/", http.StatusForbidden},
	}
	for _, tc := range posts {
		f := settingsValues(d, "save", settingsMain, settingsGit)
		f.Set(tc.field, tc.value)
		out := b.posts(settingsPage, f.Encode(), ours...)
		if out.code != tc.code {
			t.Errorf("%s = %d; want %d", tc.name, out.code, tc.code)
		}
		has(t, tc.name, out.body, false, settingsMark)
	}
	f := settingsValues(d, "save", settingsMain)
	f.Set(row+"-0", "15m")
	if out := b.posts(settingsPage, f.Encode(), "Origin", "https://other.example"); out.code != http.StatusForbidden {
		t.Errorf("other origin = %d", out.code)
	}
	for _, role := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin} {
		s.bind(string(role), role)
		out := signedIn(s, string(role)).posts(settingsPage, f.Encode(), ours...)
		if out.code != http.StatusSeeOther || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
			t.Errorf("%s settings POST = %d, Location %q", role, out.code, out.header.Get("Location"))
		}
	}
	if out := b.posts(settingsPage, textSettingsValues(d, settingsMain, "auth: "+settingsMark).Encode(), ours...); out.code != http.StatusForbidden {
		t.Errorf("whole write with a hidden field = %d", out.code)
	}
	for _, yaml := range []string{"endpoint: ${env:" + settingsMark + "}", "endpoint: [broken", "endpoint: x\nendpoint: y", "endpoint: &a x\nother: *a"} {
		out := b.posts(settingsPage, textSettingsValues(d, settingsAux, yaml).Encode(), ours...)
		if out.code != http.StatusUnprocessableEntity {
			t.Errorf("bad whole text = %d", out.code)
		}
		has(t, "bad whole text", out.body, false, settingsMark)
	}
	if len(d.starts) != 0 {
		t.Fatal("an unsafe or stale write reached Start")
	}
}

func TestAdminSettingsEscapesAndCapsPublisherSchema(t *testing.T) {
	s, d := withAdminSettings(t, false)
	b := signedIn(s, "root")
	x := d.settings[settingsAux]
	properties := map[string]any{"hostile": map[string]any{"type": "string", "title": hostile, "description": hostile, "default": hostile}}
	x.Schema, _ = json.Marshal(map[string]any{"type": "object", "properties": properties})
	d.settings[settingsAux] = x
	out := b.do("GET", packPage)
	if out.code != http.StatusOK || strings.Count(out.body, "<script") != 1 {
		t.Errorf("hostile settings page = %d, scripts = %d", out.code, strings.Count(out.body, "<script"))
	}
	has(t, "hostile schema", out.body, true, "&lt;script&gt;")
	has(t, "hostile schema", out.body, false, turned, "ZgotmplZ")
	for i := range 120 {
		properties[fmt.Sprintf("setting%d", i)] = map[string]any{"type": "string"}
	}
	x.Schema, _ = json.Marshal(map[string]any{"type": "object", "properties": properties})
	d.settings[settingsAux] = x
	out = b.do("GET", packPage)
	has(t, "capped schema", out.body, true, "There are too many fields", "Edit as text")
	has(t, "capped schema", out.body, false, "setting119")
}

func TestAdminSettingsFreshReviewKeepsNoMarkedInputs(t *testing.T) {
	s, d := withAdminSettings(t, true)
	b := signedIn(s, "root")
	s.idp.who = "root"
	s.idp.lies = func(claims map[string]any) { claims["auth_time"] = s.clock.Now().Unix() }
	f := settingsValues(d, "save", settingsMain)
	row := settingsStem(settingsMain)
	f.Set(row+"-0", "22m")
	f.Set(row+"-1", "${secret:replacement}")
	f.Set(row+"-4-0", "${secret:nested-replacement}")
	out := b.posts(settingsPage, f.Encode(), ours...)
	if out.code != http.StatusSeeOther || len(d.starts) != 0 {
		t.Fatalf("old settings POST = %d; Start calls %d", out.code, len(d.starts))
	}
	for _, c := range (&http.Response{Header: out.header}).Cookies() {
		if c.Name == pending {
			b.cookies[c.Name] = c.Value
		}
	}
	back := s.idp.authorize(t, out.header.Get("Location"))
	out = b.sends(t.Context(), "GET", "/ui/sign-in/back?"+back.Encode(), "")
	for _, c := range (&http.Response{Header: out.header}).Cookies() {
		if c.Name == session || c.Name == "__Secure-aiops-admin" {
			b.cookies[c.Name] = c.Value
		}
	}
	again := b.do("GET", out.header.Get("Location"))
	has(t, "review settings", again.body, true, "22m", "Credential reference", "Other credential", "not kept")
	has(t, "review settings", again.body, false, "${secret:replacement}", "${secret:nested-replacement}")
	m := regexp.MustCompile(`name="_again" value="([^"]+)"`).FindStringSubmatch(again.body)
	if m == nil {
		t.Fatal("fresh callback did not return to the form")
	}
	out = b.posts(settingsPage, url.Values{"_again": {html.UnescapeString(m[1])}}.Encode(), ours...)
	if out.code != http.StatusSeeOther || len(d.starts) != 1 {
		t.Fatalf("resuming settings = %d; Start calls %d", out.code, len(d.starts))
	}
	if fields := d.starts[0].ask.Settings[0].Set; len(fields) != 1 || string(fields["after"]) != `"22m"` {
		t.Errorf("resumed fields = %+v", fields)
	}
}

func TestRefusedSettingsRestoreOnlyTheAskersUnmarkedInput(t *testing.T) {
	s, d := withAdminSettings(t, false)
	b := signedIn(s, "root")
	form := settingsValues(d, "save", settingsMain)
	stem := settingsStem(settingsMain)
	form.Set(stem+"-0", "41m")
	form.Set(stem+"-1", "${secret:"+settingsMark+"}")
	out := b.posts(settingsPage, form.Encode(), ours...)
	if out.code != http.StatusSeeOther || len(d.starts) != 1 {
		t.Fatalf("settings post = %d, Start calls = %d", out.code, len(d.starts))
	}
	id := d.starts[0].ask.ID
	x := d.records[id]
	x.Target = d.settings[settingsMain].Added // The manager derives the target from the row, not the form.
	x.End, x.Cause = pluginmanager.EndRefused, "config"
	d.records[id] = x
	link := settingsPage + "?retry=" + id
	act := b.do("GET", out.header.Get("Location"))
	has(t, "config refusal", act.body, true, `href="`+link+`"`)
	has(t, "config refusal", act.body+out.header.Get("Location"), false, settingsMark, "41m")
	kept := b.do("GET", link)
	has(t, "kept settings", kept.body, true, `value="41m"`, "Type these fields again:", "Credential reference")
	has(t, "kept settings", kept.body, false, settingsMark)
	s.platformAdmin("another")
	other := signedIn(s, "another").do("GET", link)
	has(t, "another session", other.body, false, `value="41m"`, settingsMark)
	if len(d.starts) != 1 {
		t.Fatal("a retry page started an act")
	}
}
