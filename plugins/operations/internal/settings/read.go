// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	inventory "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/site"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type reader struct {
	box     launch.Toolbox
	home    fs.FS
	rows    []launch.Row
	owners  map[string]string
	added   map[string]def.Added
	release map[string]struct{ Manifest string }
}

func read(ctx context.Context, box launch.Toolbox, home fs.FS, r def.SiteRequest) (reader, error) {
	rd, err := render(ctx, box, r)
	if err != nil {
		return reader{}, err
	}
	s, err := inventory.AddedRows(ctx, box, r, home, rd)
	v := reader{box: box, home: home, rows: rd.Composition.Rows, owners: map[string]string{}, added: map[string]def.Added{}}
	for _, a := range s.Added {
		v.added[a.ID] = a
		for _, row := range a.Rows {
			v.owners[row.ID] = a.ID
		}
	}
	return v, err
}

func render(ctx context.Context, box launch.Toolbox, r def.SiteRequest, aside ...string) (launch.Rendered, error) {
	if r.Trust != "" && !filepath.IsAbs(r.Trust) {
		return launch.Rendered{}, fmt.Errorf("%w: the trust file must have an absolute path", def.ErrUsage)
	}
	for _, file := range r.Patches {
		if !filepath.IsAbs(file) {
			return launch.Rendered{}, fmt.Errorf("%w: each patch file must have an absolute path", def.ErrUsage)
		}
	}
	rd, err := box.Render(ctx, launch.RenderRequest{Home: r.Home, Profile: r.Profile, Server: r.Profile != "cli", Trust: r.Trust, Patches: r.Patches, Aside: aside})
	if err != nil {
		if ctx.Err() != nil {
			return rd, ctx.Err()
		}
		if errors.Is(err, kernel.ErrInactive) {
			return rd, kernel.ErrInactive
		}
		return rd, fmt.Errorf("%w: cannot render profile %s", def.ErrRefused, r.Profile)
	}
	for _, d := range rd.Diagnostics {
		if !d.Warning && d.Check == "compose" {
			return rd, fmt.Errorf("%w: profile %s does not compose", def.ErrRefused, r.Profile)
		}
	}
	return rd, nil
}

func rowOf(rows []launch.Row, id string) launch.Row {
	if i := slices.IndexFunc(rows, func(x launch.Row) bool { return x.ID == id }); i >= 0 {
		return rows[i]
	}
	return launch.Row{}
}

func (v *reader) manifest(ctx context.Context, plugin string) (Manifest, error) {
	var b []byte
	if a, ok := v.added[plugin]; ok && !a.Bundle && trust.OKID(plugin) {
		b = keptManifest(v.home, a)
	} else {
		if v.release == nil {
			rel, releaseErr := v.box.Release(ctx, "")
			var d struct {
				Plugins map[string]struct{ Manifest string }
			}
			if releaseErr == nil && yaml.Unmarshal(rel.Manifest, &d) == nil {
				v.release = d.Plugins
			}
		}
		b = []byte(v.release[plugin].Manifest)
	}
	m, parseErr := ManifestOf(b)
	if parseErr != nil || m.ID != plugin {
		return Manifest{}, fmt.Errorf("%w: cannot read the manifest of %s", def.ErrRefused, plugin)
	}
	return m, nil
}

func keptManifest(home fs.FS, a def.Added) []byte {
	base := "bundles/" + a.ID + "/"
	raw, err := fs.ReadFile(home, base+"artifact.json")
	if err != nil || a.Digest != "" && a.Digest != fmt.Sprintf("sha256:%x", sha256.Sum256(raw)) {
		return nil
	}
	var art struct {
		Layers []struct{ MediaType, Digest string }
	}
	b, err := fs.ReadFile(home, base+"plugin.yaml")
	if err != nil || json.Unmarshal(raw, &art) != nil {
		return nil
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(b))
	for _, x := range art.Layers {
		if x.MediaType == "application/vnd.aiops.plugin.manifest.v1+yaml" && x.Digest == digest {
			return b
		}
	}
	return nil
}

// Read returns one composed row of an addition, not the settings of the release.
func Read(ctx context.Context, box launch.Toolbox, home fs.FS, r def.SettingsRequest) (def.RowSettings, error) {
	v, err := read(ctx, box, home, def.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile})
	if err != nil {
		return def.RowSettings{}, err
	}
	owner := v.owners[r.Row]
	if owner == "" {
		return def.RowSettings{}, fmt.Errorf("%w: %s", def.ErrNotAdded, r.Row)
	}
	row := rowOf(v.rows, r.Row)
	if row.Group || row.Plugin == "core:include" {
		return def.RowSettings{}, fmt.Errorf("%w: row %s does not run a plugin", def.ErrRefused, r.Row)
	}
	m, err := v.manifest(ctx, row.Plugin)
	if err != nil {
		return def.RowSettings{}, err
	}
	s := def.SettingsFor(row, owner, m.Schema, m.Registers)
	s.WholeConfigBy = wholeConfigBy(r.Home, r.Patches, row)
	return s, nil
}

// Wants includes switched-off rows because they can be enabled without editing their config.
func Wants(ctx context.Context, box launch.Toolbox, home fs.FS, r def.WantsRequest) ([]def.Want, error) {
	v, err := read(ctx, box, home, def.SiteRequest{Caller: r.Caller, Home: r.Home, Profile: r.Profile})
	if err != nil {
		return nil, err
	}
	a, ok := v.added[r.ID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", def.ErrNotAdded, r.ID)
	}
	manifests := map[string]Manifest{}
	var network []string
	var rows []def.WantRow
	for _, x := range a.Rows {
		row := rowOf(v.rows, x.ID)
		if row.Group || row.Plugin == "core:include" {
			continue
		}
		if !def.HasSecretReference(row.Config) {
			continue
		}
		if !a.Bundle && len(rows) == 0 {
			m, err := v.manifest(ctx, a.ID)
			if err != nil {
				return nil, err
			}
			network, manifests[a.ID] = m.Network, m
		}
		m, ok := manifests[row.Plugin]
		if !ok {
			m, err = v.manifest(ctx, row.Plugin)
			if err != nil {
				return nil, err
			}
			manifests[row.Plugin] = m
		}
		rows = append(rows, def.WantRow{Row: row, Scope: def.RowSecretScope(row, v.rows), Schema: m.Schema, Network: slices.Concat(m.Network, network)})
	}
	return def.WantsFor(rows), nil
}
