// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

type laterLayersView map[string][]laterItem

type laterItem struct {
	file             string
	whole, on, patch bool
	fields           []string
}

// laterLayers detects whole configs even when a later set owns the last config origin.
func laterLayers(home string, patches []string) (laterLayersView, error) {
	files := append([]string{filepath.Join(home, "aiops.patch.yml")}, patches...)
	v := laterLayersView{}
	for i := len(files) - 1; i >= 0; i-- {
		file := files[i]
		layer, exists, err := readLayer(file)
		if err != nil {
			return v, err
		}
		if !exists {
			continue
		}
		items := layer.items().Content
		for j := len(items) - 1; j >= 0; j-- {
			it := items[j]
			if name := nameOf(it); name != "" {
				v[name] = append(v[name], laterItem{file: file, patch: i > 0,
					whole: member(it, "config") != nil, on: member(it, "enabled") != nil, fields: keys(member(it, "set"))})
			}
		}
	}
	return v, nil
}

func wholeConfigBy(home string, patches []string, row launch.Row) *def.SiteLayer {
	by := def.SiteLayerOf(row.ConfigBy)
	if !by.Above() {
		return nil
	}
	if row.ConfigFields == nil {
		return &by
	}
	// A set can hide a whole config from the composed origins.
	upper, err := laterLayers(home, patches)
	if err != nil {
		return &by
	}
	for _, it := range upper[row.ID] {
		if !it.whole {
			continue
		}
		if it.patch {
			return &def.SiteLayer{Layer: def.LayerPatch, File: it.file}
		}
		return &def.SiteLayer{Layer: def.LayerSite}
	}
	return &def.SiteLayer{}
}

func (v laterLayersView) check(home string, row launch.Row, touched Fields) error {
	if !touched.All && !touched.Enabled && len(touched.Names) == 0 {
		return nil
	}
	for _, it := range v[row.ID] {
		if it.whole && (touched.All || len(touched.Names) != 0) {
			return above(row.ID, "config", it.file)
		}
		for _, name := range it.fields {
			if touched.All || slices.Contains(touched.Names, name) {
				return above(row.ID, "config."+name, it.file)
			}
		}
		if touched.Enabled && it.on {
			return above(row.ID, "enabled", it.file)
		}
	}
	return layerOrigins(home, row, touched)
}

func layerOrigins(home string, row launch.Row, touched Fields) error {
	from := func(field string, o launch.Layer) error {
		if o.Number < 3 {
			return nil
		}
		file := o.File
		if o.Number == 3 {
			file = filepath.Join(home, "aiops.patch.yml")
		}
		return above(row.ID, field, file)
	}
	if row.ConfigFields == nil && (touched.All || len(touched.Names) != 0) {
		if err := from("config", row.ConfigBy); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(row.ConfigFields)) {
		if touched.All || slices.Contains(touched.Names, name) {
			if err := from("config."+name, row.ConfigFields[name]); err != nil {
				return err
			}
		}
	}
	if touched.Enabled {
		return from("enabled", row.EnabledBy)
	}
	return nil
}

func above(row, field, file string) error {
	return fmt.Errorf("%w: %s of row %s is set by %s", def.ErrLayer, field, row, file)
}
