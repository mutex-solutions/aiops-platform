// SPDX-License-Identifier: Apache-2.0

package review

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Switch checks the scope and authority for changing rows together. Disable checks against the
// rows that remain, so two rows cannot together take away the last provider (ADR-061 decision 17).
func Switch(ctx context.Context, box launch.Toolbox, r def.RowRequest, rd launch.Rendered, s def.Site, ids []string, on bool) error {
	var commonPlugin, commonOwner string
	if len(ids) > 1 && !on {
		rd.Composition.Rows, rd.Keys = slices.Clone(rd.Composition.Rows), slices.Clone(rd.Keys)
	}
	for i, id := range ids {
		x, owner, plugin := Row(rd, id), ownerOf(s, id), ""
		if x != nil && trust.OKID(x.Plugin) {
			plugin = x.Plugin
		}
		if len(ids) > 1 && (id == "" || slices.Contains(ids[:i], id)) {
			return fmt.Errorf("%w: a row switch takes each row once, not %q", def.ErrUsage, id)
		}
		if on && x == nil {
			return fmt.Errorf("%w: %s composes no row %q", def.ErrRefused, r.Profile, id)
		}
		if !on {
			if err := def.CannotDisable(rd, r.Profile, id); err != nil {
				return err
			}
			if len(ids) > 1 {
				for _, k := range rd.Keys {
					if slices.Contains(rd.Required.Keys, k.Name) && slices.Equal(k.Rows, []string{id}) {
						return fmt.Errorf("%w: %s is the last enabled provider of the required key %s", def.ErrRefused, id, k.Name)
					}
				}
			}
		}
		if r.Person && owner == "" && (on || !slices.ContainsFunc(s.Blocked, func(b def.Blocked) bool { return b.Row == id })) {
			return fmt.Errorf("%w: %s", def.ErrNotAdded, id)
		}
		if err := Overruled(r.Home, x, on); err != nil {
			return err
		}
		if i == 0 {
			commonPlugin, commonOwner = plugin, owner
		} else {
			if commonPlugin != plugin {
				commonPlugin = ""
			}
			if commonOwner != owner {
				commonOwner = ""
			}
			if commonPlugin == "" && commonOwner == "" {
				return fmt.Errorf("%w: %s and %s do not share a plugin or an addition of %s", def.ErrUsage, ids[0], id, r.Profile)
			}
		}
		if r.Person && on {
			if x.Plugin == "core:group" || x.Plugin == "core:include" {
				return fmt.Errorf("%w: %s encloses other rows", def.ErrTwoPeople, id)
			}
			kept := slices.ContainsFunc(s.Added, func(a def.Added) bool { return !a.Bundle && a.ID == x.Plugin })
			if err := canEnable(ctx, box, r.Home, *x, kept); err != nil {
				return err
			}
		}
		if len(ids) > 1 && !on && x != nil {
			x.Enabled = false
			for j, k := range rd.Keys {
				rd.Keys[j].Rows = slices.DeleteFunc(slices.Clone(k.Rows), func(provider string) bool { return provider == id })
			}
		}
	}
	return nil
}

// ownerOf finds the site's addition, including the owner of a lost row.
func ownerOf(s def.Site, id string) string {
	for _, a := range s.Added {
		if slices.ContainsFunc(a.Rows, func(x def.AddedRow) bool { return x.ID == id }) {
			return a.ID
		}
	}
	for _, b := range s.Blocked {
		if b.Row == id {
			return b.Added
		}
	}
	return ""
}

// canEnable reads the manifest of the plugin the row runs. Feeds in the release catalogue
// lists only registrations whose definition has the same name as the key, not all of them.
func canEnable(ctx context.Context, box launch.Toolbox, home string, row launch.Row, kept bool) error {
	two := func(key string) bool { return key == "identities" || key == "chatSurfaces" }
	var readable, sensitive bool
	if kept {
		m, _, err := box.ReadManifest(ctx, launch.ManifestRequest{Dir: filepath.Join(home, "bundles", row.Plugin)})
		readable, sensitive = err == nil && m.ID == row.Plugin, slices.ContainsFunc(m.Registers, two)
	} else if release, err := box.Release(ctx, ""); err == nil {
		var d struct {
			Plugins map[string]struct{ Manifest string }
		}
		var m struct {
			ID        string
			Registers []struct{ Key string }
		}
		readable = yaml.Unmarshal(release.Manifest, &d) == nil && yaml.Unmarshal([]byte(d.Plugins[row.Plugin].Manifest), &m) == nil &&
			m.ID == row.Plugin && m.Registers != nil && !slices.ContainsFunc(m.Registers, func(x struct{ Key string }) bool { return x.Key == "" })
		sensitive = slices.ContainsFunc(m.Registers, func(x struct{ Key string }) bool { return two(x.Key) })
	}
	if !readable || sensitive || slices.ContainsFunc(row.Registers, two) {
		return fmt.Errorf("%w: %s", def.ErrTwoPeople, row.ID)
	}
	return nil
}

// Row returns the row id of rd, nil for none.
func Row(rd launch.Rendered, id string) *launch.Row {
	if i := slices.IndexFunc(rd.Composition.Rows, func(x launch.Row) bool { return x.ID == id }); i >= 0 {
		return &rd.Composition.Rows[i]
	}
	return nil
}

// Overruled refuses to switch x, nil for none, where a layer above the profile layer has the other value.
func Overruled(home string, x *launch.Row, on bool) error {
	if x == nil || x.Enabled == on || x.EnabledBy.Number < 3 {
		return nil
	}
	return Decided(home, *x)
}

// Decided is the refusal for x, whose enabled comes from a layer that the manager does not write.
func Decided(home string, x launch.Row) error {
	where := "the site layer " + filepath.Join(home, "aiops.patch.yml")
	if x.EnabledBy.Number == 4 { // the toolbox reads it from the root of the file system
		where = filepath.Join("/", x.EnabledBy.File) + ", a --patch file of the process"
	}
	return fmt.Errorf("%w: the row %s has enabled: %v in %s", def.ErrLayer, x.ID, x.Enabled, where)
}
