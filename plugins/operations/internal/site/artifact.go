// SPDX-License-Identifier: Apache-2.0

package site

import (
	"cmp"
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/layers"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func artifact(home fs.FS, id string, locked bool) bool {
	if !trust.OKID(id) {
		return false
	}
	info, err := fs.Stat(home, "bundles/"+id)
	return locked || err == nil && info.IsDir()
}

func readArtifact(a *def.Added, home fs.FS, digest string) {
	a.Digest = digest
	if digest == "" { // in-process code keeps a record but no lock entry
		digest = layers.KeptDigest(home, a.ID)
	}
	if hex, ok := strings.CutPrefix(digest, "sha256:"); ok && len(hex) == 64 && strings.Trim(hex, "0123456789abcdef") == "" {
		var rec struct{ ID, Digest, Signer, Index string }
		b, err := fs.ReadFile(home, "verified/sha256-"+hex+"/record.yaml")
		if err == nil && yaml.Unmarshal(b, &rec) == nil && rec.ID == a.ID && rec.Digest == digest {
			a.Signer, a.Index = rec.Signer, rec.Index
		}
	}
	b, err := fs.ReadFile(home, "bundles/"+a.ID+"/plugin.yaml")
	if err == nil {
		Manifest(a, b)
	}
}

// Manifest adds only the bounded publisher text that Site presents.
func Manifest(a *def.Added, b []byte) {
	var m struct {
		Title, Description, Version, License, Source string
		Publisher                                    struct{ ID, Name string }
		Support                                      struct{ URL, Email string }
		Runtimes                                     []string
		Registers                                    []struct{ Key string }
		Capabilities                                 struct{ Network []string }
	}
	if yaml.Unmarshal(b, &m) != nil {
		return // keep the addition even if its manifest is no longer readable
	}
	a.Title, a.Description = text(m.Title), text(m.Description)
	a.Version, a.License, a.Source = text(m.Version), text(m.License), text(m.Source)
	a.Publisher = cmp.Or(text(m.Publisher.Name), text(m.Publisher.ID))
	a.Support = appendTexts(a.Support, m.Support.URL, m.Support.Email)
	a.Runtimes = appendTexts(a.Runtimes, m.Runtimes...)
	a.Network = appendTexts(a.Network, m.Capabilities.Network...)
	for _, r := range m.Registers {
		a.Registers = appendTexts(a.Registers, r.Key)
	}
}

// Artifact describes the rows as written, before a profile can override them.
func Artifact(id, digest, signer, index string, manifest, bundle []byte) def.Added {
	a := newAdded(id)
	a.Digest, a.Signer, a.Index = digest, signer, index
	Manifest(&a, manifest)
	var items []struct {
		Insert []struct {
			ID, Plugin string
			Config     map[string]any
		}
	}
	if yaml.Unmarshal(bundle, &items) != nil {
		return a // the gate names the failure without exposing the bundle
	}
	l := launch.Layer{Number: 1}
	for _, it := range items {
		for _, row := range it.Insert {
			r := addedRow(launch.Row{ID: text(def.Group(id) + ":" + row.ID), Plugin: text(row.Plugin), Config: row.Config, EnabledBy: l, ConfigBy: l}, "")
			a.Rows = append(a.Rows, r)
		}
	}
	return a
}

func newAdded(id string) def.Added {
	return def.Added{ID: id, Rows: []def.AddedRow{}, Support: []string{}, Runtimes: []string{}, Registers: []string{}, Network: []string{}}
}

func appendTexts(dst []string, items ...string) []string {
	for _, item := range items {
		if s := text(item); s != "" {
			dst = append(dst, s)
		}
	}
	return dst
}

// text bounds what a publisher says without breaking UTF-8 on the page.
func text(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > 2<<10 {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
