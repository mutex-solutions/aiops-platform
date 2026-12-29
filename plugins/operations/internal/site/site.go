// SPDX-License-Identifier: Apache-2.0

// Package site describes the additions and trust of a profile without changing the home.
package site

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/profile"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Read projects the toolbox's render and the home's read-only files onto the Site answer.
func Read(ctx context.Context, box launch.Toolbox, r def.SiteRequest, home fs.FS, started func(string) bool) (def.Site, error) {
	rd, err := box.Render(ctx, launch.RenderRequest{Home: r.Home, Profile: r.Profile, Server: r.Profile != "cli", Patches: r.Patches, Trust: r.Trust})
	if err != nil {
		return def.Site{}, err
	}
	// The text of the diagnostic can quote a value of a config, and this answer goes to a page.
	if slices.ContainsFunc(rd.Diagnostics, func(d launch.Diagnostic) bool { return !d.Warning && d.Check == "compose" }) {
		return def.Site{}, fmt.Errorf("%w: %[2]s does not compose: \"aiopsctl profile render --profile %[2]s\" on the host names the file", def.ErrRefused, r.Profile)
	}
	a, err := additions(ctx, box, r, home, started)
	if err != nil {
		return def.Site{}, err
	}
	t, err := trustOf(ctx, box, r, home)
	if err != nil {
		return def.Site{}, err
	}
	return def.Site{Added: a, Blocked: rowsOf(a, rd), Trust: t}, nil
}

func additions(ctx context.Context, box launch.Toolbox, r def.SiteRequest, home fs.FS, started func(string) bool) ([]def.Added, error) {
	out := []def.Added{}
	file := "profiles/" + r.Profile + "/profile.yaml"
	b, err := fs.ReadFile(home, file)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil // the shipped profile has no additions
	}
	if err != nil {
		return nil, err
	}
	var local, base struct{ Bundles []string }
	if yaml.Unmarshal(b, &local) != nil {
		return nil, fmt.Errorf("%w: cannot read %s", def.ErrRefused, file)
	}
	shipped, err := box.Shipped(ctx)
	if err != nil {
		return nil, err
	}
	if b := shipped[file]; b != nil && yaml.Unmarshal(b, &base) != nil {
		return nil, fmt.Errorf("%w: cannot read shipped %s", def.ErrRefused, file)
	}
	// Boot can render past an unreadable lock and deny the rows; still show kept artifacts.
	locked, err := profile.ReadLock(r.Home, r.Profile)
	if err != nil {
		locked = nil
	}
	byID := map[string]string{}
	for _, e := range locked {
		byID[e.ID] = e.Digest
	}
	for _, id := range local.Bundles {
		a := def.Added{ID: id, Rows: []def.AddedRow{}, Support: []string{}, Runtimes: []string{}, Registers: []string{}, Network: []string{}}
		switch digest, held := byID[id]; {
		case artifact(home, id, held):
			readArtifact(&a, home, digest)
			a.Started = slices.Contains(a.Runtimes, "remote") && started(id)
		case def.BundleName(id) && !slices.Contains(base.Bundles, id):
			a.Bundle = true
		default:
			continue
		}
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b def.Added) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func rowsOf(added []def.Added, rd launch.Rendered) []def.Blocked {
	denied := map[string]string{}
	for _, d := range rd.Admission.Denied {
		denied[d.Row] = d.Reason
	}
	owners := map[string]string{}
	uncomposed := map[string]bool{}
	for _, id := range rd.Composition.Uncomposed {
		uncomposed[id] = true
	}
	for i := range added {
		a := &added[i]
		if uncomposed[a.ID] {
			a.Why = cmp.Or(denied[a.ID], "the bundle does not compose")
			continue
		}
		group := def.Group(a.ID) + ":"
		for _, row := range rd.Composition.Rows {
			if a.Bundle && row.InsertedBy.Source == "bundle:"+a.ID || !a.Bundle && strings.HasPrefix(row.ID, group) {
				owners[row.ID] = a.ID
				if !a.Bundle || row.Plugin != "core:group" { // as when the bundle is added
					a.Rows = append(a.Rows, addedRow(row, denied[row.ID]))
				}
			} else if !a.Bundle && row.Origin == a.ID { // the artifact's enclosing group
				owners[row.ID] = a.ID
			}
		}
	}
	lost := map[string]string{}
	for _, row := range rd.Composition.Lost {
		lost[row] = "the bundle does not compose"
		for _, a := range added {
			if a.Why != "" && strings.HasPrefix(row, def.Group(a.ID)+":") {
				owners[row], lost[row] = a.ID, a.Why
				break
			}
		}
	}
	blocked := []def.Blocked{}
	for _, d := range rd.Admission.Denied {
		if !uncomposed[d.Row] { // an artifact verdict stands in for its lost rows below
			blocked = append(blocked, def.Blocked{Row: d.Row, Added: owners[d.Row], Reason: d.Reason})
			delete(lost, d.Row)
		}
	}
	for row, why := range lost {
		blocked = append(blocked, def.Blocked{Row: row, Added: owners[row], Reason: why})
	}
	slices.SortFunc(blocked, func(a, b def.Blocked) int { return cmp.Compare(a.Row, b.Row) })
	return blocked
}

func addedRow(row launch.Row, denied string) def.AddedRow {
	out := def.AddedRow{ID: row.ID, Plugin: row.Plugin, Enabled: row.Enabled, Denied: denied,
		EnabledBy: layerOf(row.EnabledBy), ConfigBy: layerOf(row.ConfigBy)}
	config, _ := row.Config.(map[string]any)
	out.Settings = list(slices.Sorted(maps.Keys(config)))
	names := map[string]bool{}
	secretNames(row.Config, names)
	out.Secrets = list(slices.Sorted(maps.Keys(names)))
	return out
}

func layerOf(l launch.Layer) (out def.SiteLayer) {
	switch l.Number {
	case 1:
		out.Layer = def.LayerBundle
	case 2:
		out.Layer = def.LayerProfile
	case 3:
		out.Layer = def.LayerSite
	case 4:
		file, _ := strings.CutPrefix(l.Source, "patch:")
		out.Layer, out.File = def.LayerPatch, "/"+strings.TrimPrefix(cmp.Or(file, l.File), "/")
	}
	return out
}

func secretNames(v any, names map[string]bool) {
	switch v := v.(type) {
	case launch.Ref:
		if v.Scheme == "secret" {
			names[v.Name] = true
		}
	case map[string]any:
		for _, x := range v {
			secretNames(x, names)
		}
	case []any:
		for _, x := range v {
			secretNames(x, names)
		}
	}
}

func list(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
