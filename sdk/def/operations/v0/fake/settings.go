// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	ops "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// SettingPlugin supplies the manifest metadata of a test's row plugin.
type SettingPlugin struct {
	Schema             []byte
	Network, Registers []string
}

type rowConfig struct {
	whole  bool
	values map[string]any
}

type keptSetting struct {
	config         rowConfig
	enabled, hasOn bool
	byField        bool
}

const configureCommand = "plugin configure"

func (s served) Settings(ctx context.Context, r ops.SettingsRequest) (ops.RowSettings, error) {
	return do(s, "Settings", func() (ops.RowSettings, error) {
		q := ops.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile}
		v, err := s.f.settingsView(ctx, q)
		if err != nil {
			return ops.RowSettings{}, err
		}
		for _, row := range v.rd.Composition.Rows {
			if id := v.owners[row.ID]; row.ID == r.Row && id != "" {
				if row.Group || row.Plugin == "core:include" {
					return ops.RowSettings{}, refused("the row does not run a plugin")
				}
				m := s.f.cfg.SettingPlugins[row.Plugin]
				out := ops.SettingsFor(row, id, m.Schema, m.Registers)
				if by := ops.SiteLayerOf(s.f.wholeConfigBy(q, row)); by.Above() || ops.SiteLayerOf(row.ConfigBy).Above() {
					out.WholeConfigBy = &by
				}
				return out, nil
			}
		}
		return ops.RowSettings{}, ops.ErrNotAdded
	})
}

func (s served) Wants(ctx context.Context, r ops.WantsRequest) ([]ops.Want, error) {
	return do(s, "Wants", func() ([]ops.Want, error) {
		v, err := s.f.settingsView(ctx, ops.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile})
		if err != nil {
			return nil, err
		}
		if !v.added[r.ID] {
			return nil, ops.ErrNotAdded
		}
		var rows []ops.WantRow
		for _, x := range v.rd.Composition.Rows {
			if v.owners[x.ID] == r.ID && !x.Group && x.Plugin != "core:include" {
				m := s.f.cfg.SettingPlugins[x.Plugin]
				network := m.Network
				if r.ID != x.Plugin {
					network = slices.Concat(network, s.f.cfg.SettingPlugins[r.ID].Network)
				}
				rows = append(rows, ops.WantRow{Row: x, Scope: ops.RowSecretScope(x, v.rd.Composition.Rows), Schema: m.Schema, Network: network})
			}
		}
		return ops.WantsFor(rows), nil
	})
}

type settingsView struct {
	rd     launch.Rendered
	owners map[string]string
	added  map[string]bool
}

func (f *Fake) settingsView(ctx context.Context, r ops.SiteRequest) (settingsView, error) {
	site, err := f.settingsSite(ctx, r)
	if err != nil {
		return settingsView{}, err
	}
	f.mu.Lock()
	l := f.home(r.Home).state.layers[r.Profile]
	f.mu.Unlock()
	v := f.settingsOf(r, l, site)
	return v, settingsRenderError(v.rd, true)
}

func (f *Fake) settingsSite(ctx context.Context, r ops.SiteRequest) (ops.Site, error) {
	if err := settingsRequest(ctx, r); err != nil {
		return ops.Site{}, err
	}
	if f.cfg.Site != nil {
		return f.cfg.Site(ctx, r)
	}
	return ops.Site{}, nil
}

func settingsRequest(ctx context.Context, r ops.SiteRequest) error {
	if err := cmp.Or(ctx.Err(), homeOf(r.Home), ops.ProfileName(r.Profile)); err != nil {
		return err
	}
	if r.Trust != "" {
		if err := absolute("trust file", r.Trust); err != nil {
			return err
		}
	}
	for _, p := range r.Patches {
		if err := absolute("patch file", p); err != nil {
			return err
		}
	}
	return nil
}

func (f *Fake) settingsOf(r ops.SiteRequest, l layer, site ops.Site) settingsView {
	rd := f.settingsRender(r, l)
	v := settingsView{rd: rd, owners: map[string]string{}, added: map[string]bool{}}
	if f.cfg.Site != nil {
		for _, a := range site.Added {
			v.added[a.ID] = true
			for _, row := range a.Rows {
				v.owners[row.ID] = a.ID
			}
		}
		return v
	}
	shipped := shippedBundles(f.cfg.Shipped["profiles/"+r.Profile+"/profile.yaml"])
	for _, b := range l.bundles {
		if ops.BundleName(b) && slices.Contains(shipped, b) {
			continue
		}
		v.added[b] = true
		for _, row := range rd.Composition.Rows {
			if ops.BundleName(b) && row.InsertedBy.Source == "bundle:"+b && !row.Group ||
				!ops.BundleName(b) && strings.HasPrefix(row.ID, ops.Group(b)+":") {
				v.owners[row.ID] = b
			}
		}
	}
	return v
}

func (f *Fake) settingsRender(r ops.SiteRequest, l layer) launch.Rendered {
	rd := f.cfg.Rendered[r.Profile]
	rd.Composition.Rows = slices.Clone(rd.Composition.Rows)
	p := launch.Layer{Number: 2, Source: "profile:" + r.Profile, File: "profiles/" + r.Profile + "/aiops.patch.yml"}
	for i := range rd.Composition.Rows {
		x := &rd.Composition.Rows[i]
		if c, ok := l.configs[x.ID]; ok {
			config, _ := x.Config.(map[string]any)
			switch {
			case x.ConfigBy.Number >= 3 && x.ConfigFields == nil:
			case c.whole:
				x.Config, x.ConfigBy, x.ConfigFields = maps.Clone(c.values), p, nil
			default:
				fields := make(map[string]launch.Layer, len(config)+len(c.values))
				cfg := make(map[string]any, len(config)+len(c.values))
				for k, v := range config {
					by, ok := x.ConfigFields[k]
					if !ok {
						by = x.ConfigBy
					}
					fields[k], cfg[k] = by, v
				}
				for k, v := range c.values {
					if fields[k].Number < 3 {
						fields[k], cfg[k] = p, v
					}
				}
				x.Config, x.ConfigFields = cfg, fields
				if x.ConfigBy.Number < 3 {
					x.ConfigBy = p
				}
			}
		}
		if on, ok := l.enabled[x.ID]; ok && x.EnabledBy.Number < 3 {
			x.Enabled, x.EnabledBy = on, p
		}
	}
	if f.cfg.PatchRender != nil {
		rd = f.cfg.PatchRender(launch.RenderRequest{Home: r.Home, Profile: r.Profile, Patches: r.Patches, Trust: r.Trust}, rd)
	}
	return rd
}

func settingsRenderError(rd launch.Rendered, composeOnly bool) error {
	if !composeOnly && len(rd.Admission.Denied) != 0 {
		return refused("the changed profile does not pass admission")
	}
	for _, d := range rd.Diagnostics {
		if !d.Warning && (!composeOnly || d.Check == "compose") {
			return refused("the profile does not compose")
		}
	}
	return nil
}

func (s served) Configure(ctx context.Context, r ops.ConfigureRequest) (ops.Change, error) {
	return do(s, "Configure", func() (ops.Change, error) {
		f := s.f
		q := ops.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile}
		if err := settingsRequest(ctx, q); err != nil {
			return ops.Change{}, err
		}
		if len(r.Rows) == 0 {
			return ops.Change{}, usage("name at least one row to configure")
		}
		var ch ops.Change
		var on []string
		var digest launch.Digest
		if told := r.Told; told != nil {
			r.Told = func(result wire.Result) { told(*hideSettingsResult(&result)) }
		}
		noWrite := errors.New("nothing to write")
		ch, kept, err := f.change(ctx, r.Caller, r.Home, r.Profile, configureCommand, "", &ch, func(l *layer, st *state) error {
			site, err := f.settingsSite(ctx, q)
			if err != nil {
				return err
			}
			v := f.settingsOf(q, *l, site)
			if err := settingsRenderError(v.rd, true); err != nil {
				return err
			}
			rows, err := settingsRows(v, r)
			if err != nil {
				return err
			}
			if r.Person {
				for _, row := range rows {
					if ops.SettingsTwoPeople(row, f.cfg.SettingPlugins[row.Plugin].Registers) {
						return fmt.Errorf("%w: %s", ops.ErrTwoPeople, row.ID)
					}
				}
			}
			back, err := readKeep(*l, r)
			if err != nil {
				return err
			}
			for i, row := range rows {
				if err := f.settingsLayer(r, r.Rows[i], row, departure(*l, row.ID), back[row.ID]); err != nil {
					return err
				}
			}
			for i, row := range rows {
				if r.Rows[i].Digest != ops.ConfigDigest(row.Config) {
					return fmt.Errorf("%w: %s", ops.ErrChanged, row.ID)
				}
			}
			if r.Keep != "" && !keepName(r.Keep) {
				return usage("a keep name takes 64 hexadecimal digits")
			}
			changed, former, err := f.editSettings(l, r, rows, back)
			if err != nil {
				return err
			}
			if !changed {
				return noWrite
			}
			if f.cfg.Running && r.Reload == nil {
				return usage("configure needs the reload queue of %s", r.Profile)
			}
			next := f.settingsRender(q, *l)
			digest = next.Composition.Digest
			for _, was := range rows {
				i := slices.IndexFunc(next.Composition.Rows, func(x launch.Row) bool { return x.ID == was.ID })
				if i < 0 || r.On && !next.Composition.Rows[i].Enabled {
					return refused("the changed profile does not show row %s", was.ID)
				}
				row := next.Composition.Rows[i]
				if fault := schemaErrors(row.Config, f.cfg.SettingPlugins[row.Plugin].Schema); len(fault) != 0 {
					return &ops.FieldError{Row: row.ID, Fields: fault}
				}
				if row.Enabled && (r.On || !was.Enabled) {
					on = append(on, row.ID)
				}
			}
			if err := settingsRenderError(next, false); err != nil {
				return err
			}
			remote := false
			for _, row := range next.Composition.Rows {
				if u, ok := st.remote[row.Plugin]; ok && slices.Contains(on, row.ID) {
					if u.endpoint == "" || u.pin == "" {
						return refused("%s needs an endpoint and pin: run plugin start", row.Plugin)
					}
					remote = true
				}
			}
			ch.Written = []string{filepath.Join(r.Home, "profiles", r.Profile, "aiops.patch.yml")}
			if r.Keep != "" {
				if _, held := l.keeps[r.Keep]; held {
					return refused("the keep already exists")
				}
				keeps := make(map[string]map[string]keptSetting, len(l.keeps)+1)
				maps.Copy(keeps, l.keeps)
				keeps[r.Keep] = former
				l.keeps = keeps
				ch.Written = append(ch.Written, actPath(r.Home, r.Profile, r.Keep))
			}
			if remote {
				ch.Written = append(ch.Written, filepath.Join(r.Home, "remote", "sidecars.json"))
			}
			return nil
		})
		if !kept {
			ch.Written = nil
		}
		if err == noWrite {
			return ch, nil
		}
		if len(on) != 0 {
			err = shown(&ch, err, reload.CommandEnable, on[0], on[1:]...)
		}
		if err == nil && ch.Result != nil && ch.Result.Digest != fmt.Sprintf("%x", digest) {
			err = fmt.Errorf("%w: the applied generation differs from the rendered change", ops.ErrSubmission)
		}
		ch.Error, ch.Result = hideSettingsError(ch.Error), hideSettingsResult(ch.Result)
		if ch.Error != nil && errors.Is(err, ops.ErrSubmission) {
			err = fmt.Errorf("%w: %s: %s", ops.ErrSubmission, ops.SubmitRefused, ch.Error.Text)
		}
		return ch, err
	})
}

func settingsRows(v settingsView, r ops.ConfigureRequest) ([]launch.Row, error) {
	var rows []launch.Row
	var owner string
	for _, q := range r.Rows {
		id := v.owners[q.Row]
		i := slices.IndexFunc(v.rd.Composition.Rows, func(x launch.Row) bool { return x.ID == q.Row })
		if id == "" || i < 0 || owner != "" && id != owner || v.rd.Composition.Rows[i].Group || v.rd.Composition.Rows[i].Plugin == "core:include" {
			return nil, fmt.Errorf("%w: %s", ops.ErrNotAdded, q.Row)
		}
		owner = id
		if slices.ContainsFunc(rows, func(x launch.Row) bool { return x.ID == q.Row }) {
			return nil, usage("configure takes each row once")
		}
		rows = append(rows, v.rd.Composition.Rows[i])
	}
	return rows, nil
}

func readKeep(l layer, r ops.ConfigureRequest) (map[string]keptSetting, error) {
	if r.Back == "" {
		return nil, nil
	}
	if !keepName(r.Back) || r.Back == r.Keep || r.On {
		return nil, usage("a restore takes a name of 64 hex digits, no switch, and a different name to keep its undo")
	}
	back, ok := l.keeps[r.Back]
	if !ok {
		return nil, refused("no settings were kept by that name")
	}
	if len(back) != len(r.Rows) {
		return nil, refused("the saved settings do not hold the requested rows")
	}
	for _, q := range r.Rows {
		if q.Config != "" || len(q.Set) != 0 || len(q.Unset) != 0 {
			return nil, &ops.FieldError{Row: q.Row, Fields: map[string]string{"": "A restore takes only the row and its digest."}}
		}
		if _, ok := back[q.Row]; !ok {
			return nil, refused("the saved settings do not hold the requested rows")
		}
	}
	return back, nil
}

func departure(l layer, row string) keptSetting {
	on, held := l.enabled[row]
	return keptSetting{config: l.configs[row], enabled: on, hasOn: held}
}

func (f *Fake) settingsLayer(r ops.ConfigureRequest, q ops.RowConfig, x launch.Row, old, back keptSetting) error {
	keys := append(slices.Clone(q.Unset), slices.Collect(maps.Keys(q.Set))...)
	whole, enabled := q.Config != "", r.On
	if r.Back != "" {
		whole = old.config.whole != back.config.whole || !back.byField && old.config.whole && !sameConfig(old.config, back.config)
		enabled = old.hasOn != back.hasOn || old.enabled != back.enabled
		for _, c := range []rowConfig{old.config, back.config} {
			for k := range c.values {
				if !sameValue(old.config.values, back.config.values, k) {
					keys = append(keys, k)
				}
			}
		}
	}
	refuse := func(by launch.Layer, field string) error {
		file := ops.SiteLayerOf(by).File
		if by.Number == 3 {
			file = filepath.Join(r.Home, "aiops.patch.yml")
		}
		return fmt.Errorf("%w: %s field %s is set in %s", ops.ErrLayer, x.ID, field, file)
	}
	if enabled && x.EnabledBy.Number >= 3 {
		return refuse(x.EnabledBy, "enabled")
	}
	if whole || len(keys) != 0 {
		if by := f.wholeConfigBy(ops.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile}, x); by.Number >= 3 {
			return refuse(by, "config")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(x.ConfigFields)) {
		if by := x.ConfigFields[k]; by.Number >= 3 && (whole || slices.Contains(keys, k)) {
			return refuse(by, "config."+k)
		}
	}
	return nil
}

func (f *Fake) wholeConfigBy(r ops.SiteRequest, x launch.Row) launch.Layer {
	if x.ConfigFields == nil && x.ConfigBy.Number >= 3 {
		return x.ConfigBy
	}
	if f.cfg.WholeConfigBy != nil {
		q := launch.RenderRequest{Home: r.Home, Profile: r.Profile, Trust: r.Trust, Patches: r.Patches}
		return f.cfg.WholeConfigBy(q, x.ID)
	}
	return launch.Layer{}
}

func (f *Fake) editSettings(l *layer, r ops.ConfigureRequest, rows []launch.Row, back map[string]keptSetting) (bool, map[string]keptSetting, error) {
	configs := make(map[string]rowConfig, len(l.configs)+len(rows))
	maps.Copy(configs, l.configs)
	former, changed := map[string]keptSetting{}, false
	base := f.cfg.Rendered[r.Profile].Composition.Rows
	for i, row := range rows {
		old := departure(*l, row.ID)
		old.byField = len(r.Rows[i].Set)+len(r.Rows[i].Unset) != 0 || back[row.ID].byField
		former[row.ID] = old
		next, err := f.settingsEdit(r.Rows[i], old, back, f.cfg.SettingPlugins[row.Plugin].Schema)
		if err != nil {
			return false, nil, err
		}
		if r.On {
			baseOn := slices.ContainsFunc(base, func(x launch.Row) bool { return x.ID == row.ID && x.Enabled })
			next.enabled, next.hasOn = !baseOn, !baseOn
		}
		changed = changed || !sameConfig(old.config, next.config) || old.enabled != next.enabled || old.hasOn != next.hasOn
		if next.config.whole || len(next.config.values) != 0 {
			configs[row.ID] = next.config
		} else {
			delete(configs, row.ID)
		}
		if next.hasOn {
			l.enabled[row.ID] = next.enabled
		} else {
			delete(l.enabled, row.ID)
		}
	}
	l.configs = configs
	return changed, former, nil
}

func sameConfig(a, b rowConfig) bool {
	return a.whole == b.whole && len(a.values) == len(b.values) && ops.ConfigDigest(a.values) == ops.ConfigDigest(b.values)
}

func sameValue(a, b map[string]any, field string) bool {
	x, xok := a[field]
	y, yok := b[field]
	return xok == yok && ops.ConfigDigest(x) == ops.ConfigDigest(y)
}

func keepName(name string) bool {
	if len(name) != 64 {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

func actPath(home, profile, name string) string {
	return filepath.Join(home, "profiles", profile, "acts", name+".yml")
}

func (s served) Forget(ctx context.Context, r ops.ForgetRequest) error {
	_, err := do(s, "Forget", func() (struct{}, error) {
		if err := cmp.Or(homeOf(r.Home), ops.ProfileName(r.Profile)); err != nil {
			return struct{}{}, err
		}
		if !keepName(r.Keep) {
			return struct{}{}, usage("a keep name takes 64 hexadecimal digits")
		}
		_, err := s.f.write(ctx, r.Home, func(st *state) error {
			l := st.layers[r.Profile]
			if _, ok := l.keeps[r.Keep]; ok {
				l.keeps = maps.Clone(l.keeps)
				delete(l.keeps, r.Keep)
				st.layers[r.Profile] = l
			}
			return nil
		})
		return struct{}{}, err
	})
	return err
}

func hideSettingsError(in *wire.Error) *wire.Error {
	if in == nil {
		return nil
	}
	out := *in
	out.Causes = slices.Clone(out.Causes)
	if out.Text != "" {
		out.Text = "the generation did not accept the settings"
	}
	return &out
}

func hideSettingsResult(in *wire.Result) *wire.Result {
	if in == nil {
		return nil
	}
	out := *in
	out.Error = hideSettingsError(in.Error)
	out.Admission.Denied = slices.Clone(in.Admission.Denied)
	for i := range out.Admission.Denied {
		out.Admission.Denied[i].Reason = "the row was denied"
	}
	hideDetails := func(r wire.Report) wire.Report {
		r.Rows = slices.Clone(r.Rows)
		for i := range r.Rows {
			r.Rows[i].Detail = ""
		}
		return r
	}
	out.Report = hideDetails(in.Report)
	if in.Rollback != nil {
		r := *in.Rollback
		r.Error, r.Report = hideSettingsError(r.Error), hideDetails(r.Report)
		out.Rollback = &r
	}
	return &out
}
