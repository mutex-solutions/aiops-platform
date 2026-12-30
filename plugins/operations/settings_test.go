// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0/conformance"
)

func (box) ParseConfig(_ context.Context, data []byte, asJSON bool) (any, error) {
	var v map[string]any
	if asJSON && !json.Valid(data) {
		return nil, errors.New("not JSON")
	}
	if err := yaml.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return settingsTree(v), nil
}

func settingsTree(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, value := range x {
			x[k] = settingsTree(value)
		}
	case []any:
		for i, value := range x {
			x[i] = settingsTree(value)
		}
	case string:
		if name, ok := def.SecretReference(x); ok {
			return launch.Ref{Scheme: "secret", Name: name}
		}
	case int:
		return int64(x)
	}
	return v
}

func settingsRelease(settings map[string]conformance.SettingPlugin) (launch.Release, error) {
	d := struct {
		Plugins map[string]struct{ Manifest string }
	}{Plugins: map[string]struct{ Manifest string }{}}
	for id, m := range settings {
		var schema map[string]any
		if err := yaml.Unmarshal(m.Schema, &schema); err != nil {
			return launch.Release{}, err
		}
		raw, err := yaml.Marshal(map[string]any{"id": id, "configSchema": schema, "capabilities": map[string]any{"network": m.Network}})
		if err != nil {
			return launch.Release{}, err
		}
		d.Plugins[id] = struct{ Manifest string }{string(raw)}
	}
	raw, err := yaml.Marshal(d)
	return launch.Release{Manifest: raw}, err
}

func renderSettings(q launch.RenderRequest, rd launch.Rendered) (launch.Rendered, error) {
	rel := "profiles/" + q.Profile + "/aiops.patch.yml"
	if q.Home == "" || slices.Contains(q.Aside, rel) {
		return rd, nil
	}
	file := filepath.Join(q.Home, rel)
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return rd, nil
	}
	if err != nil {
		return rd, err
	}
	var items []struct {
		ID          string
		Enabled     *bool
		Config, Set yaml.Node
	}
	if err := yaml.Unmarshal(b, &items); err != nil {
		return rd, err
	}
	rd.Composition.Rows = slices.Clone(rd.Composition.Rows)
	for _, item := range items {
		at := slices.IndexFunc(rd.Composition.Rows, func(x launch.Row) bool { return x.ID == item.ID })
		if at < 0 {
			continue
		}
		row := &rd.Composition.Rows[at]
		origin := launch.Layer{Number: 2, Source: "profile:" + q.Profile, File: rel}
		if item.Enabled != nil {
			row.Enabled, row.EnabledBy = *item.Enabled, origin
		}
		if item.Config.Kind == 0 && item.Set.Kind == 0 {
			continue
		}
		n := item.Config
		if item.Set.Kind != 0 {
			n = item.Set
		}
		raw, err := yaml.Marshal(&n)
		if err != nil {
			return rd, err
		}
		v, err := (box{}).ParseConfig(context.Background(), raw, false)
		if err != nil {
			return rd, err
		}
		if item.Config.Kind != 0 {
			row.Config, row.ConfigBy, row.ConfigFields = v, origin, nil
			continue
		}
		old, _ := row.Config.(map[string]any)
		merged := map[string]any{}
		maps.Copy(merged, old)
		by := maps.Clone(row.ConfigFields)
		if by == nil {
			by = map[string]launch.Layer{}
			for name := range old {
				by[name] = row.ConfigBy
			}
		}
		for name, x := range v.(map[string]any) {
			merged[name], by[name] = x, origin
		}
		row.Config, row.ConfigBy, row.ConfigFields = merged, origin, by
	}
	return rd, nil
}
