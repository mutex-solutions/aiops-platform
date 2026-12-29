// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// site is O72, the read-only view of a site beside its release (ADR-073 decisions 21 and 23).
func site(t *testing.T, mount Mount) {
	const (
		audit     = "connector-x:audit"
		literal   = "o72-literal-value"
		nested    = "o72-nested-value"
		patched   = "o72-patched-value"
		indexName = "project"
		indexURL  = "https://plugins.example.org/index.json"
	)
	const plugin = "aiops/echoer"
	bundle := launch.Layer{Number: 1, Source: "bundle:" + Artifact.ID}
	logs := launch.Row{ID: Row, Plugin: plugin, Origin: Artifact.ID, EnabledBy: bundle, ConfigBy: bundle,
		Config: map[string]any{"endpoint": literal, "options": []any{map[string]any{"internal": nested,
			"token": launch.Ref{Scheme: "secret", Name: "api-token"}}, launch.Ref{Scheme: "secret", Name: "api-token"}}}}
	auditRow := launch.Row{ID: audit, Plugin: plugin, Origin: Artifact.ID, EnabledBy: bundle, ConfigBy: bundle}
	rd := launch.Rendered{Composition: launch.Composition{Rows: []launch.Row{logs, auditRow}}}
	art := Artifact
	art.Rows = []operations.Row{{ID: "logs", Plugin: plugin, Config: logs.Config.(map[string]any)}, {ID: "audit", Plugin: plugin}}
	var patch string
	var answer operations.Site
	rowsFor := func(patches []string) []operations.AddedRow {
		rows := slices.Clone(answer.Added[0].Rows)
		if slices.Equal(patches, []string{patch}) {
			x := &rows[0]
			x.Enabled = true
			x.EnabledBy = operations.SiteLayer{Layer: operations.LayerPatch, File: patch}
			x.ConfigBy = x.EnabledBy
			x.Settings, x.Secrets = []string{"endpoint", "token"}, []string{"audit-token"}
		}
		return rows
	}
	u := use(t, mount, Setup{Artifact: art, Rendered: map[string]launch.Rendered{"dev": rd},
		PatchRender: func(q launch.RenderRequest, d launch.Rendered) launch.Rendered {
			if patch == "" || q.Profile != "dev" || !slices.Equal(q.Patches, []string{patch}) {
				return d
			}
			d.Composition.Rows = slices.Clone(d.Composition.Rows)
			x := &d.Composition.Rows[1]
			x.Enabled = true
			x.EnabledBy = launch.Layer{Number: 4, Source: "patch:" + patch, File: patch}
			x.ConfigBy = x.EnabledBy
			x.Config = map[string]any{"endpoint": patched, "token": launch.Ref{Scheme: "secret", Name: "audit-token"}}
			return d
		},
		Site: func(_ context.Context, q operations.SiteRequest) (operations.Site, error) {
			got := answer
			got.Added = slices.Clone(got.Added)
			got.Added[0].Rows = rowsFor(q.Patches)
			return got, nil
		}})
	dir, pub := u.plugin(), u.key("author")
	file := "- insert:\n  - id: logs\n    plugin: aiops/echoer\n    enabled: false\n    config:\n      endpoint: " + literal +
		"\n      options: [{internal: " + nested + ", token: '${secret:api-token}'}, '${secret:api-token}']\n" +
		"  - {id: audit, plugin: aiops/echoer, enabled: false}\n"
	if err := os.WriteFile(filepath.Join(dir, "bundle.yaml"), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}})
	out := filepath.Join(dir, "artifact")
	u.packed(dir, out, private(pub))
	if err := u.install(out, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.ops.AddIndex(t.Context(), operations.IndexRequest{Home: u.s.Home, Name: indexName, URL: indexURL, KeyFile: pub,
		IDs: []string{"acme/*"}, RequireAttestations: []string{operations.AttestationType}}); err != nil {
		t.Fatal(err)
	}
	patch = filepath.Join(u.s.Dir, "git.yml")
	file = "- {id: '" + audit + "', enabled: true, config: {endpoint: " + patched + ", token: '${secret:audit-token}'}}\n"
	if err := os.WriteFile(patch, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	before := u.homeOf("dev")
	if len(before.Locked) != 1 || len(before.Signers) != 1 || len(before.Indexes) != 1 {
		t.Fatalf("fixture did not install one pack, signer and index")
	}
	key, digest := before.Signers[0].KeyID, before.Locked[0].Digest
	layer := operations.SiteLayer{Layer: operations.LayerBundle}
	answer = operations.Site{Added: []operations.Added{{ID: art.ID, Title: "Acme connector for X", Version: art.Version,
		License: "Apache-2.0", Publisher: "acme", Source: "https://example.com/src", Support: []string{"https://example.com/help"},
		Digest: digest, Signer: key, Runtimes: []string{}, Registers: []string{}, Network: []string{}, Rows: []operations.AddedRow{
			{ID: audit, Plugin: plugin, EnabledBy: layer, ConfigBy: layer, Settings: []string{}, Secrets: []string{}},
			{ID: Row, Plugin: plugin, EnabledBy: layer, ConfigBy: layer, Settings: []string{"endpoint", "options"}, Secrets: []string{"api-token"}},
		}}}, Blocked: []operations.Blocked{}, Trust: operations.SiteTrust{Release: true, Additions: "two-people",
		AllowUnsigned: []string{}, Confirmers: []string{},
		Signers: []operations.SiteSigner{{KeyID: key, IDs: []string{"acme/*"}, Runtimes: []string{}, Signed: []string{}}},
		Indexes: []operations.SiteIndex{{Name: indexName, URL: indexURL, KeyID: key, IDs: []string{"acme/*"}, RequireAttestations: []string{operations.AttestationType}}},
	}}
	var files string
	if u.s.HomeFiles != nil {
		files = u.s.HomeFiles()
	}
	for _, patches := range [][]string{nil, {patch}} {
		q := operations.SiteRequest{Caller: operations.Caller{Patches: patches}, Home: u.s.Home, Profile: "dev"}
		got, err := u.ops.Site(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{literal, nested, patched, "${secret:", `"internal"`} {
			if bytes.Contains(data, []byte(value)) {
				t.Fatal("Site JSON exposes config values or nested config fields")
			}
		}
		if bytes.Contains(data, []byte(":null")) {
			t.Error("Site JSON contains null instead of an array")
		}
		if len(got.Added) != 1 || got.Added[0].ID != art.ID || got.Added[0].Bundle || got.Added[0].Digest != digest || got.Added[0].Signer != key {
			t.Fatal("Site did not report the installed pack and its verification record")
		}
		rows := slices.Clone(got.Added[0].Rows)
		slices.SortFunc(rows, func(a, b operations.AddedRow) int { return strings.Compare(a.ID, b.ID) })
		if !reflect.DeepEqual(rows, rowsFor(patches)) {
			t.Error("Site rows do not report the expected switches, layers, settings and secret names")
		}
		if !reflect.DeepEqual(got.Trust.Signers, answer.Trust.Signers) || !reflect.DeepEqual(got.Trust.Indexes, answer.Trust.Indexes) {
			t.Error("Site trust does not report the signer and index of trust.yaml")
		}
	}
	if after := u.homeOf("dev"); !reflect.DeepEqual(after, before) {
		t.Error("Site changed the home reported by Home")
	}
	if u.s.HomeFiles != nil && u.s.HomeFiles() != files {
		t.Error("Site changed the files of the home")
	}
}
