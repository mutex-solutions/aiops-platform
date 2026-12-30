// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func readSite(t *testing.T, l Library, q def.SiteRequest) def.Site {
	t.Helper()
	s, err := l.Site(t.Context(), q)
	if err != nil {
		t.Fatalf("Site failed to read the fixture home (%T)", err)
	}
	return s
}

func siteAdded(t *testing.T, s def.Site, id string) def.Added {
	t.Helper()
	if len(s.Added) != 1 || s.Added[0].ID != id {
		t.Fatalf("Site must list just the addition %s; got %d additions", id, len(s.Added))
	}
	return s.Added[0]
}

const sitePackID = "acme/connector-x"
const sitePackRow = "connector-x:logs"

func sitePackBox() *patchBox {
	layer := launch.Layer{Number: 1, Source: "bundle:" + sitePackID, File: "bundles/" + sitePackID + "/bundle.yaml"}
	return &patchBox{installBox: installBox{&packBox{sum: packSummary()}}, base: &launch.Row{
		ID: sitePackRow, Plugin: "aiops/echoer", Origin: sitePackID, InsertedBy: layer, EnabledBy: layer, ConfigBy: layer,
		Config: map[string]any{"endpoint": "http://x.example.test"},
	}}
}

// The four layers are read in order. The last --patch changes config but not the
// switch, and the response holds names alone, including nested secret references.
func TestSiteReadsPackAndRedactsConfig(t *testing.T) {
	l := Library{Box: sitePackBox(), LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	ch, err := installed(t, l, h.Dir, pack, "acme")
	if err != nil {
		t.Fatal("could not install the fixture pack")
	}
	q := def.SiteRequest{Home: h.Dir, Profile: "dev"}
	check := func(s def.Site, on bool, enabled, config def.SiteLayer, settings, secrets []string) {
		t.Helper()
		a := siteAdded(t, s, sitePackID)
		if len(s.Blocked) != 0 || a.Bundle || a.Started || a.Why != "" || len(a.Runtimes) != 0 || a.Index != "" ||
			a.Title != "Acme connector for X" || a.Publisher != "acme" || a.License != "Apache-2.0" || a.Version != "0.1.0" ||
			a.Digest != ch.Artifact.Digest || len(s.Trust.Signers) != 1 || a.Signer == "" || a.Signer != s.Trust.Signers[0].KeyID {
			t.Error("Site did not project the installed pack and its verification record")
		}
		if len(a.Rows) != 1 {
			t.Fatal("Site did not return the one row the pack inserted")
		}
		r := a.Rows[0]
		if r.ID != sitePackRow || r.Plugin != "aiops/echoer" || r.Enabled != on || r.Denied != "" ||
			r.EnabledBy != enabled || r.ConfigBy != config || !slices.Equal(r.Settings, settings) || !slices.Equal(r.Secrets, secrets) {
			t.Errorf("Site did not report the effective switch, provenance and names for %s / %s", enabled.Layer, config.Layer)
		}
	}
	bundle := def.SiteLayer{Layer: def.LayerBundle}
	check(readSite(t, l, q), false, bundle, bundle, []string{"endpoint"}, nil)
	put(t, h, "profiles/dev/aiops.patch.yml", "- {id: '"+sitePackRow+"', enabled: true, config: {profileSetting: true}}\n")
	profile := def.SiteLayer{Layer: def.LayerProfile}
	check(readSite(t, l, q), true, profile, profile, []string{"profileSetting"}, nil)
	put(t, h, "aiops.patch.yml", "- {id: '"+sitePackRow+"', enabled: false, config: {siteSetting: true}}\n")
	siteLayer := def.SiteLayer{Layer: def.LayerSite}
	check(readSite(t, l, q), false, siteLayer, siteLayer, []string{"siteSetting"}, nil)
	patches := Home{Dir: t.TempDir()}
	const pasted = "fixture-pasted-token-never-on-the-wire"
	const nested = "fixture-nested-config-value-never-on-the-wire"
	put(t, patches, "switch.yml", "- {id: '"+sitePackRow+"', enabled: true}\n")
	put(t, patches, "settings.yml", `- id: `+sitePackRow+`
  config:
    zeta: ["${secret:z-key}", {nestedKey: '`+nested+`', ref: "${secret:a-key}"}]
    token: '`+pasted+`'
    alpha: "${secret:z-key}"
`)
	q.Patches = []string{patches.path("switch.yml"), patches.path("settings.yml")}
	before := tree(t, h)
	s := readSite(t, l, q)
	check(s, true, def.SiteLayer{Layer: def.LayerPatch, File: q.Patches[0]}, def.SiteLayer{Layer: def.LayerPatch, File: q.Patches[1]},
		[]string{"alpha", "token", "zeta"}, []string{"a-key", "z-key"})
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal("Site result did not marshal as JSON")
	}
	for _, text := range []string{pasted, nested, "nestedKey", "${secret:"} {
		if bytes.Contains(b, []byte(text)) {
			t.Fatal("Site JSON exposed config content instead of names alone")
		}
	}
	if !equal(tree(t, h), before) {
		t.Error("reading Site changed the home")
	}
}

// siteGateBox reads the selected trust file for its verdict on an enabled pack
// row, and reports the bundle and any enabled row lost if the bundle is missing.
type siteGateBox struct {
	*patchBox
	signer string
}

func (b *siteGateBox) Render(ctx context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	r, err := b.patchBox.Render(ctx, q)
	if err != nil || q.Append.ID != "" || q.Home == "" {
		return r, err
	}
	on := r.Composition.Rows[0].Enabled
	if _, err := os.Stat(filepath.Join(q.Home, "bundles", sitePackID, "bundle.yaml")); os.IsNotExist(err) {
		r = launch.Rendered{Composition: launch.Composition{Uncomposed: []string{sitePackID}},
			Admission: launch.Admission{Denied: []launch.Denial{{Row: sitePackID, Check: "Layer rules", Reason: "the kept bundle does not compose"}}}}
		if on {
			r.Composition.Lost = []string{sitePackRow}
		}
		return r, nil
	}
	if !on {
		return r, nil
	}
	path := q.Trust
	if path == "" {
		path = filepath.Join(q.Home, "trust.yaml")
	}
	t, err := trust.Read(path)
	if err == nil && !slices.ContainsFunc(t.Signers, func(s def.Signer) bool { return s.KeyID == b.signer }) {
		r.Admission.Denied = []launch.Denial{{Row: sitePackRow, Check: "Trust", Reason: "the recorded signer is missing from trust.yaml"}}
	}
	return r, err
}

func TestSiteKeepsAnArtifactWhoseBundleDoesNotCompose(t *testing.T) {
	l := Library{Box: &siteGateBox{patchBox: sitePackBox()}, LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	ch, err := installed(t, l, h.Dir, pack, "acme")
	if err != nil {
		t.Fatal("could not install the fixture pack")
	}
	if err := os.Remove(h.path("bundles/" + sitePackID + "/bundle.yaml")); err != nil {
		t.Fatal("could not remove the kept bundle")
	}
	q := def.SiteRequest{Home: h.Dir, Profile: "dev"}
	put(t, h, "profiles/dev/aiops.patch.yml", "- {id: '"+sitePackRow+"', enabled: false}\n")
	s := readSite(t, l, q)
	a := siteAdded(t, s, sitePackID)
	if a.Bundle || a.Digest != ch.Artifact.Digest || a.Why == "" || len(a.Rows) != 0 || len(s.Blocked) != 0 {
		t.Error("Site must still list the kept artifact with a reason but no rows or blocker while its rows are off")
	}
	put(t, h, "profiles/dev/aiops.patch.yml", "- {id: '"+sitePackRow+"', enabled: true}\n")
	s = readSite(t, l, q)
	if len(s.Blocked) != 1 || s.Blocked[0].Row != sitePackRow || s.Blocked[0].Added != sitePackID || s.Blocked[0].Reason == "" {
		t.Error("Site must name the enabled lost row, not the artifact ID, as the blocker")
	}
}

func TestSiteShowsTrustDenialAndUsesExplicitTrust(t *testing.T) {
	box := &siteGateBox{patchBox: sitePackBox()}
	l := Library{Box: box, LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	if _, err := installed(t, l, h.Dir, pack, "acme"); err != nil {
		t.Fatal("could not install the fixture pack")
	}
	p, err := trust.Read(h.path("trust.yaml"))
	if err != nil || len(p.Signers) != 1 {
		t.Fatal("the install did not leave its signer in trust.yaml")
	}
	box.signer = p.Signers[0].KeyID
	put(t, h, "profiles/dev/aiops.patch.yml", "- {id: '"+sitePackRow+"', enabled: true}\n")
	q := def.SiteRequest{Home: h.Dir, Profile: "dev"}
	if s := readSite(t, l, q); len(s.Blocked) != 0 {
		t.Fatal("Site lists a blocked row while its signer is trusted")
	}
	saved, err := os.ReadFile(h.path("trust.yaml"))
	if err != nil {
		t.Fatal("could not save fixture trust")
	}
	external := Home{Dir: t.TempDir()}
	const confirm = "https://login.example.test#reviewer"
	put(t, external, "operator.yaml", string(saved)+"additions: one-person\nconfirmers: ['"+confirm+"']\n")
	put(t, h, "trust.yaml", "signers: []\nadditions: off\n")
	s := readSite(t, l, q)
	a := siteAdded(t, s, sitePackID)
	if len(s.Blocked) != 1 || s.Blocked[0].Row != sitePackRow || s.Blocked[0].Added != sitePackID || !strings.Contains(s.Blocked[0].Reason, "signer") ||
		len(a.Rows) != 1 || a.Rows[0].Denied != s.Blocked[0].Reason || a.Signer != box.signer || s.Trust.Additions != "off" || len(s.Trust.Signers) != 0 {
		t.Error("Site did not report the row denied after its recorded signer was removed")
	}
	q.Trust = external.path("operator.yaml")
	s = readSite(t, l, q)
	a = siteAdded(t, s, sitePackID)
	if len(s.Blocked) != 0 || len(a.Rows) != 1 || a.Rows[0].Denied != "" || s.Trust.File != q.Trust || s.Trust.Additions != "one-person" ||
		!slices.Equal(s.Trust.Confirmers, []string{confirm}) || len(s.Trust.Signers) != 1 || s.Trust.Signers[0].KeyID != box.signer {
		t.Error("the explicit trust file did not replace the home's policy for both the view and the gate")
	}
}

const siteReleaseBundle = "aiops-chatops-slack"
const siteReleaseRow = "chat-surface-slack"
const siteReleaseYAML = "- insert: [{id: chat-surface-slack, plugin: aiops/chat-surface-slack, roles: [api]}]\n"

type siteBundleBox struct{ patchBox }

func (siteBundleBox) ParseConfig(context.Context, []byte, bool) (any, error) {
	return nil, launch.ErrNotCarried
}

func (siteBundleBox) Shipped(context.Context) (map[string][]byte, error) {
	return map[string][]byte{
		"profiles/dev/profile.yaml":                     []byte("bundles: [aiops-core]\n"),
		"bundles/aiops-core/bundle.yaml":                []byte("- insert: [{id: echo, plugin: acme/echo}]\n"),
		"bundles/" + siteReleaseBundle + "/bundle.yaml": []byte(siteReleaseYAML),
	}, nil
}

func (b *siteBundleBox) Render(ctx context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	var p struct{ Bundles []string }
	if q.Home != "" {
		if err := readYAML(filepath.Join(q.Home, "profiles", q.Profile, "profile.yaml"), &p); err != nil {
			return launch.Rendered{}, err
		}
	}
	r := launch.Rendered{Composition: launch.Composition{Rows: []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true,
		InsertedBy: launch.Layer{Number: 1, Source: "bundle:aiops-core", File: "bundles/aiops-core/bundle.yaml"}}}}}
	if slices.Contains(p.Bundles, siteReleaseBundle) {
		bundle := launch.Layer{Number: 1, Source: "bundle:" + siteReleaseBundle, File: "bundles/" + siteReleaseBundle + "/bundle.yaml"}
		b.patchBox.base = &launch.Row{ID: siteReleaseRow, Plugin: "aiops/chat-surface-slack", Enabled: true, InsertedBy: bundle, EnabledBy: bundle, ConfigBy: bundle}
		layered, err := b.patchBox.Render(ctx, q)
		if err != nil {
			return launch.Rendered{}, err
		}
		r.Composition.Rows = append(r.Composition.Rows, layered.Composition.Rows...)
	}
	return r, nil
}

func TestSiteReadsAddedReleaseBundle(t *testing.T) {
	l := Library{Box: &siteBundleBox{patchBox: patchBox{installBox: installBox{&packBox{}}}}, LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	put(t, h, "profiles/dev/profile.yaml", "bundles: [aiops-core, "+siteReleaseBundle+"]\n")
	put(t, h, "profiles/dev/aiops.patch.yml", "- {id: "+siteReleaseRow+", enabled: false, config: {setting: true}}\n")
	a := siteAdded(t, readSite(t, l, def.SiteRequest{Home: h.Dir, Profile: "dev"}), siteReleaseBundle)
	if !a.Bundle || len(a.Rows) != 1 {
		t.Fatal("Site must list the optional bundle with only the row it inserted")
	}
	r := a.Rows[0]
	profile := def.SiteLayer{Layer: def.LayerProfile}
	if r.ID != siteReleaseRow || r.Plugin != "aiops/chat-surface-slack" || r.Enabled || r.EnabledBy != profile || r.ConfigBy != profile || !slices.Equal(r.Settings, []string{"setting"}) {
		t.Error("Site lost the optional bundle's row after both of its values changed in the profile layer")
	}
	if a.Title != "" || a.Description != "" || a.Version != "" || a.License != "" || a.Publisher != "" ||
		a.Source != "" || a.Digest != "" || a.Signer != "" || a.Index != "" || a.Why != "" || a.Started ||
		len(a.Support)+len(a.Runtimes)+len(a.Registers)+len(a.Network) != 0 {
		t.Error("Site reported artifact metadata for a release bundle")
	}
}

func TestSiteReadsRemoteCredentialAndEndpointAfterStart(t *testing.T) {
	const id = "acme/echo-remote"
	b := newUnitBox()
	b.started.FromNone = false
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: id, Origin: id}}
	l := Library{Box: b, LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	p.trusts(t, h.Dir)
	put(t, h, "image.yaml", "image: "+siteImage+"\n")
	const supportURL = "https://example.test/support"
	const supportEmail = "help@example.test"
	spec, _ := p.publish(t, networkPlugin(`support: {url: `+supportURL+`, email: `+supportEmail+`}
capabilities: {network: [api.example]}
registers: [{key: echoers, major: 0}]
`), true)
	if _, err := p.install(t, h.Dir, "dev", spec); err != nil {
		t.Fatal("could not install remote fixture")
	}
	b.calls = nil
	q := def.SiteRequest{Home: h.Dir, Profile: "dev"}
	// Install preprovisions a pin and an endpoint. Remove each in turn to prove
	// Site checks both, then run Start to re-create them.
	pin := h.path("remote/pins/" + id + "/cert.pem")
	if err := os.Remove(pin); err != nil {
		t.Fatal("could not remove fixture pin")
	}
	if a := siteAdded(t, readSite(t, l, q), id); a.Started {
		t.Error("Site reported Started with an endpoint but no pin")
	}
	if err := Pair(t.Context(), h.Dir, id); err != nil {
		t.Fatal("could not restore fixture pin")
	}
	put(t, h, tableFile, `{"tableVersion":1,"endpoints":[]}`)
	if a := siteAdded(t, readSite(t, l, q), id); a.Started || len(b.calls) != 0 {
		t.Error("Site reported Started without an endpoint or contacted the runtime")
	}
	if err := os.Remove(pin); err != nil {
		t.Fatal("could not remove the restored fixture pin")
	}
	if _, err := start(t, l, h.Dir, nil); err != nil {
		t.Fatal("could not start the remote fixture")
	}
	b.calls = nil
	a := siteAdded(t, readSite(t, l, q), id)
	if !a.Started || len(b.calls) != 0 || !slices.Equal(a.Runtimes, []string{"remote"}) || !slices.Equal(a.Network, []string{"api.example"}) ||
		!slices.Equal(a.Registers, []string{"echoers"}) || len(a.Support) != 2 || !slices.Contains(a.Support, supportURL) || !slices.Contains(a.Support, supportEmail) {
		t.Error("Site did not report the kept remote metadata and its provisioned credential without calling the runtime")
	}
	if len(a.Rows) != 1 || a.Rows[0].Plugin != id || a.Rows[0].Enabled {
		t.Error("Site did not report the remote row as still switched off after Start")
	}
}

func TestSiteReadsKeptIndexesWithoutFetching(t *testing.T) {
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	put(t, h, "trust.yaml", siteTrust(publisherKey))
	l := Library{Box: indexBox{installBox: installBox{&packBox{}}, key: []byte(publisherKey)}, LockWait: time.Second}
	d := document("acme-plugins", 17, listed(sitePackID, "0.1.0"))
	d.Expires = time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	const rel = "index/acme-plugins.json"
	put(t, h, rel, string(bytesOf(t, d)))
	read := time.Date(2000, 1, 1, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(h.path(rel), read, read); err != nil {
		t.Fatal("could not set the fixture index read time")
	}
	dialled := false
	q := def.SiteRequest{Caller: def.Caller{Dial: failDial(&dialled)}, Home: h.Dir, Profile: "dev"}
	s := readSite(t, l, q)
	if dialled || len(s.Trust.Indexes) != 2 || len(s.Trust.Signers) != 1 {
		t.Fatal("Site fetched an index or did not report both indexes and the signer")
	}
	if s.Trust.ReleaseKey == "" || !s.Trust.Release || s.Trust.ReleaseKey != s.Trust.Signers[0].KeyID {
		t.Error("Site did not report the trusted fingerprint of the release key the binary carries")
	}
	kept, empty := s.Trust.Indexes[0], s.Trust.Indexes[1]
	if kept.Name != "acme-plugins" || kept.Serial != d.Serial || !kept.Expires.Equal(d.Expires) || !kept.Read.Equal(read) || kept.KeyID != s.Trust.Signers[0].KeyID ||
		kept.URL != "https://plugins.example.com/index.json" || !slices.Equal(kept.IDs, []string{"acme/*"}) || !slices.Equal(kept.RequireAttestations, []string{reviewType}) {
		t.Error("Site did not report the last kept index document, even though it has expired")
	}
	if empty.Name != "project" || empty.KeyID != def.Release || empty.Serial != 0 || !empty.Expires.IsZero() || !empty.Read.IsZero() {
		t.Error("Site did not report the index with no kept document and no serial or dates")
	}
	put(t, h, "trust.yaml", siteTrust(publisherKey)+"distributions: []\n")
	if next := readSite(t, l, q); dialled || next.Trust.Release || next.Trust.ReleaseKey != s.Trust.ReleaseKey {
		t.Error("Site confused the fingerprint that the binary carries with a trust root the operator disabled")
	}
}
