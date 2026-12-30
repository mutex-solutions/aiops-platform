// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func (v view) Settings(ctx context.Context, row string) (operations.RowSettings, error) {
	return read(v, ctx, func(ctx context.Context) (operations.RowSettings, error) { return v.m.settings(ctx, row) })
}

func (m *manager) settings(ctx context.Context, row string) (_ operations.RowSettings, err error) {
	defer settingPanic(&err)
	return m.ops.Settings(ctx, operations.SettingsRequest{Caller: m.callerFor(ctx), Home: m.home, Profile: m.profile, Row: row})
}

func (v view) Wants(ctx context.Context, id string) ([]operations.Want, error) {
	m := v.m
	return readFor(v, ctx, tenants.SecretsWrite, func(ctx context.Context) (_ []operations.Want, err error) {
		defer settingPanic(&err)
		return m.ops.Wants(ctx, operations.WantsRequest{Caller: m.callerFor(ctx), Home: m.home, Profile: m.profile, ID: id})
	})
}

func settingPanic(err *error) {
	if recover() != nil {
		*err = errors.New("the settings could not be read")
	}
}

func cloneSettings(q def.Ask) def.Ask {
	q.Settings = slices.Clone(q.Settings)
	for i := range q.Settings {
		r := &q.Settings[i]
		r.Unset = slices.Clone(r.Unset)
		slices.Sort(r.Unset)
		r.Set = maps.Clone(r.Set)
		for k, v := range r.Set {
			r.Set[k] = slices.Clone(v)
		}
	}
	return q
}

func configNames(settings []operations.RowConfig) (rows, fields []string, err error) {
	for _, r := range settings {
		if !oneLine(r.Row) || slices.Contains(rows, r.Row) {
			return nil, nil, fmt.Errorf("%w: configure names each row once", operations.ErrUsage)
		}
		rows = append(rows, r.Row)
		if r.Config != "" {
			fields = append(fields, r.Row)
		}
		for _, name := range slices.Concat(slices.Collect(maps.Keys(r.Set)), r.Unset) {
			if !oneLine(name) {
				return nil, nil, fmt.Errorf("%w: a field name must fit on one line", operations.ErrUsage)
			}
			fields = append(fields, r.Row+"."+name)
		}
	}
	slices.Sort(rows)
	slices.Sort(fields)
	fields = slices.Compact(fields)
	if len(strings.Join(fields, ", ")) > 32<<10 {
		return nil, nil, fmt.Errorf("%w: the field names do not fit the audit row", operations.ErrUsage)
	}
	return rows, fields, nil
}

func (m *manager) formDigest(q def.Ask) (string, error) {
	if q.Do != def.Configure {
		// Keep the form identity of other acts, including a request to undo one.
		old := struct {
			ID, Do, Spec, Index, Digest string
			Rows                        []string
			Target, Undoes              string
		}{q.ID, q.Do, q.Spec, q.Index, q.Digest, q.Rows, q.Target, q.Undoes}
		b, err := json.Marshal(old)
		return fmt.Sprintf("%x", sha256.Sum256(b)), err
	}
	q.Settings = slices.Clone(q.Settings)
	slices.SortFunc(q.Settings, func(a, b operations.RowConfig) int { return strings.Compare(a.Row, b.Row) })
	b, err := json.Marshal(q)
	if err != nil {
		return "", fmt.Errorf("%w: a setting is not JSON", operations.ErrUsage)
	}
	key, err := m.formKey()
	if err != nil {
		return "", errors.New("the identity of a configure form could not be kept")
	}
	// The ID salts the hash across forms; the home key also prevents guessing short values from the record and its ID.
	return configMAC(key, "form", q.ID, b), nil
}

func configMAC(key []byte, use, id string, b []byte) string {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(use + ":" + id + ":"))
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func (m *manager) prepareConfigure(ctx context.Context, a *activity) error {
	site, err := m.site(ctx)
	if err != nil {
		return err
	}
	gen, _ := m.rows.Committed(composition.ScopeProcess)
	var target, plugin, scope string
	a.wasOn = make(map[string]bool, len(a.record.Rows))
	for i, row := range a.record.Rows {
		origin, id := rowPlugin(site, gen, row)
		if i == 0 {
			target, plugin, scope = origin, id, id
		} else if origin != target || id != plugin {
			return operations.ErrUsage
		}
		if added := configAddition(site, origin); added != nil {
			if !added.Bundle {
				scope = origin
			}
			if i := slices.IndexFunc(added.Rows, func(x operations.AddedRow) bool { return x.ID == row }); i >= 0 {
				a.wasOn[row] = added.Rows[i].Enabled
			}
		} else if origin != "" {
			scope = origin // Origin of a committed row is the artifact, not a release bundle.
		}
	}
	if secrets.CheckScope(scope) != nil {
		return operations.ErrNotAdded
	}
	a.record.Target = target
	if target == "" {
		a.record.Target = plugin
	}
	a.describe(site)
	return m.checkSecrets(ctx, gen, scope)
}

const secretNamesUnavailable = "the store could not report whether this plugin has secrets; try again when it answers"

var errSecretNames = fmt.Errorf("%w: %s", def.ErrSecretsWriteDenied, secretNamesUnavailable)

func (m *manager) checkSecrets(ctx context.Context, gen composition.Generation, scope string) error {
	admin := m.secrets.get(ctx)
	if admin == nil {
		declared := slices.ContainsFunc(gen.Rows, func(r composition.Row) bool { return r.Plugin == "aiops/secrets" }) ||
			slices.ContainsFunc(gen.Unmounted, func(r composition.Row) bool { return r.Plugin == "aiops/secrets" && (r.Denied || r.Elsewhere) })
		if state, err := m.secrets.on.State(ctx); err == nil && state == kernel.Pending && !declared {
			return nil // a site without a provider still configures plugins
		}
		return errSecretNames
	}
	names, err := (*admin).Names(ctx, scope)
	if err != nil {
		return errSecretNames
	}
	if len(names) != 0 {
		who, _ := identities.FromContext(ctx)
		if err := m.authz.Check(ctx, who.Subject(), tenants.SecretsWrite); err != nil {
			return def.ErrSecretsWriteDenied
		}
	}
	return nil
}

// Configure can reach a plugin's own validator, which is not bound to FieldError's rules.
func configureSays(err error) string {
	var field *operations.FieldError
	if errors.As(err, &field) {
		return safeText(field.Error(), maxSays)
	}
	if errors.Is(err, errSecretNames) {
		return secretNamesUnavailable
	}
	for _, safe := range []error{def.ErrSecretsWriteDenied, operations.ErrChanged, operations.ErrLayer, operations.ErrTwoPeople, operations.ErrNotAdded, operations.ErrLocked, operations.ErrRefused, operations.ErrUsage, context.Canceled} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	return "the settings could not be applied"
}

type configState struct {
	Digest   string `json:"digest"`
	Enabled  bool   `json:"enabled"`
	Switched bool   `json:"switched"`
	Plugin   string `json:"plugin"`
}

func (m *manager) configLeft(ctx context.Context, a *activity) map[string]configState {
	key, err := m.formKey()
	if err != nil {
		return nil
	}
	left := make(map[string]configState, len(a.record.Rows))
	for _, row := range a.record.Rows {
		s, err := m.settings(ctx, row)
		if err != nil || s.Digest == "" {
			return nil
		}
		left[row] = configState{configMAC(key, "settings", a.record.ID, []byte(s.Digest)), s.Enabled, a.wasOn[row] != s.Enabled, s.Plugin}
	}
	return left
}

func (m *manager) configBack(ctx context.Context, a def.Act) ([]operations.RowConfig, error) {
	if a.End != def.EndPassed || a.Undone != "" || timeExpired(a.At) || !m.hasKept(a.ID) {
		return nil, nil
	}
	l, err := m.acts.line(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	left, err := l.configLeft()
	if err != nil || len(left) != len(a.Rows) {
		return nil, err
	}
	site, err := m.site(ctx)
	if err != nil {
		return nil, err
	}
	added := configAddition(site, a.Target)
	if added == nil || added.Why != "" || added.Digest != a.Digest {
		return nil, nil
	}
	key, err := m.formKey()
	if err != nil {
		return nil, err
	}
	var back []operations.RowConfig
	for _, row := range a.Rows {
		want := left[row]
		i := slices.IndexFunc(added.Rows, func(r operations.AddedRow) bool { return r.ID == row })
		if i < 0 || want.Switched && added.Rows[i].EnabledBy.Above() {
			return nil, nil
		}
		s, err := m.settings(ctx, row)
		if err != nil {
			return nil, err
		}
		if s.Digest == "" || want.Digest != configMAC(key, "settings", a.ID, []byte(s.Digest)) || want.Enabled != s.Enabled || want.Plugin != s.Plugin {
			return nil, nil
		}
		// Git may hold one field of a row and the act another, which it can take back.
		if s.WholeConfigLayer(added.Rows[i].ConfigBy).Above() || slices.ContainsFunc(s.Fields, func(f operations.SettingField) bool {
			return f.By.Above() && (slices.Contains(a.Fields, row) || slices.Contains(a.Fields, row+"."+f.Name))
		}) {
			return nil, nil
		}
		back = append(back, operations.RowConfig{Row: row, Digest: s.Digest})
	}
	return back, nil
}

func configAddition(site operations.Site, id string) *operations.Added {
	if i := slices.IndexFunc(site.Added, func(x operations.Added) bool { return x.ID == id }); i >= 0 {
		return &site.Added[i]
	}
	return nil
}
