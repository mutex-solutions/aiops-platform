// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A remote row whose kept files no longer hash to the locked digest is denied before the
// ten checks, as its manifest does not read, and at boot and in profile render the denial
// says that its unit may still run and names the command that stops it, as a denial of
// checks 5 and 10 does (ADR-020 decision 32; ADR-061 decision 52, its note of 2026-12-07).
// The entry points that start no unit say nothing of a unit.
func TestTheDenialOfAChangedRemoteRowNamesItsUnit(t *testing.T) {
	for _, kept := range []string{"bundle.yaml", "plugin.yaml"} {
		for _, entry := range []Entry{EntryBoot, EntryRender, EntryInstall, EntryCheck, EntryOffline} {
			fx := newRemoteFix(remoteText("acme/echo"))
			f := fx.home["bundles/acme/echo/"+kept]
			f.Data = append(append([]byte{}, f.Data...), "# changed\n"...)
			d, denied := fx.gateAt(t, entry).Denial("echo:e1")
			switch {
			case !denied || !strings.Contains(d.Reason, "does not hash"):
				t.Errorf("a changed %s at %s: %+v, %t; want the row denied by its kept files", kept, entry, d, denied)
			case entry == EntryBoot || entry == EntryRender:
				if !strings.HasSuffix(d.Reason, stillRuns) || strings.Count(d.Reason, `run "aiopsctl`) != 1 {
					t.Errorf("a changed %s at %s: %q; want it to end with %q", kept, entry, d.Reason, stillRuns)
				}
			case strings.Contains(d.Reason, "its unit may still run"):
				t.Errorf("a changed %s at %s, which starts no unit: %q", kept, entry, d.Reason)
			}
		}
	}
}

// A locked remote row whose kept files hash to the locked digest, but whose kept manifest
// does not read under the reader of this release, as one that an earlier build installed
// and a stricter reader refuses, is denied naming that check and not the text of the
// reader, which quotes what the artifact supplied; at boot and in profile render the
// denial says that its unit may still run (ADR-020 decision 32; ADR-061 decision 52, its
// note of 2026-12-07).
func TestTheDenialOfAnUnreadableKeptManifestNamesItsUnit(t *testing.T) {
	for _, entry := range []Entry{EntryBoot, EntryRender, EntryInstall, EntryCheck, EntryOffline} {
		fx := newRemoteFix(remoteText("acme/echo"))
		installUnread(fx.home, remoteText("acme/echo", "entrypoint: -bad"))
		expectfail.Run(t, "the denial says that plugins.lock locks no remote code of the id: round 3 of group 3 fixes it", func(tb testing.TB) {
			d, denied := fx.gateAt(t, entry).Denial("echo:e1")
			switch {
			case !denied || strings.Contains(d.Reason, "locks no remote code") || strings.Contains(d.Reason, "-bad") ||
				!strings.Contains(d.Reason, "plugins.lock locks it, and its kept plugin.yaml does not read as the manifest of remote code under the reader of this release"):
				tb.Errorf("an unreadable kept manifest at %s: %+v, %t; want the row denied naming the check", entry, d, denied)
			case entry == EntryBoot || entry == EntryRender:
				if !strings.HasSuffix(d.Reason, stillRuns) {
					tb.Errorf("an unreadable kept manifest at %s: %q; want it to end with %q", entry, d.Reason, stillRuns)
				}
			case strings.Contains(d.Reason, "its unit may still run"):
				tb.Errorf("an unreadable kept manifest at %s, which starts no unit: %q", entry, d.Reason)
			}
		})
	}
}

// installUnread writes into home, as installHome does for acme/echo at 0.1.0, remote code,
// the kept files of an artifact whose manifest is text, which the reader of this release
// does not read, with its record and its lock entry, so that the kept files hash to the
// locked digest.
func installUnread(home fstest.MapFS, text string) {
	layer := func(typ, data string) map[string]any {
		return map[string]any{"mediaType": typ, "digest": digestOf([]byte(data))}
	}
	art, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ociManifest, "artifactType": artifactType,
		"config": map[string]any{"mediaType": ociEmpty}, "layers": []any{layer(layerManifest, text), layer(layerBundle, remoteBundle)}})
	d := digestOf(art)
	rdir := "verified/" + strings.Replace(d, ":", "-", 1) + "/"
	for name, data := range map[string]string{"bundles/acme/echo/artifact.json": string(art), "bundles/acme/echo/plugin.yaml": text,
		"bundles/acme/echo/bundle.yaml": remoteBundle, "profiles/p/plugins.lock": "lockVersion: 1\nartifacts:\n  - {id: acme/echo, digest: " + d + "}\n",
		rdir + "record.yaml": "kind: artifact\ndigest: " + d + "\nsigner: " + keyP256ID + "\nid: acme/echo\nversion: 0.1.0\nruntimes: [remote]\n", rdir + "attestation.json": ""} {
		home[name] = &fstest.MapFile{Data: []byte(data)}
	}
}
