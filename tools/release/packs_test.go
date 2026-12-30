// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

func plugin(name string) string {
	return `manifestVersion: "1.0"
id: contrib/` + name + `
version: 2.1.0
title: Alerts
license: Apache-2.0
publisher: {id: contrib}
stability: experimental
scope: [process]
runtimes: []
requires: {definitions: {}}
`
}

func TestOnlyDataPacksOfContribReachTheSigner(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "code/go.mod"), "module code")
	write(t, filepath.Join(dir, "code/plugin.yaml"), "not a pack")
	write(t, filepath.Join(dir, "other/README"), "")
	for _, name := range []string{"zulu", "alerts"} {
		write(t, filepath.Join(dir, name, "plugin.yaml"), plugin(name))
	}
	var out bytes.Buffer
	if err := run(t.Context(), []string{"pack-sources", dir}, &out, io.Discard); err != nil || out.String() != "alerts\nzulu\n" {
		t.Fatalf("pack sources: %q, %v", out.String(), err)
	}
	for _, text := range []string{plugin("elsewhere"), strings.ReplaceAll(plugin("alerts"), "contrib", "aiops"), strings.Replace(plugin("alerts"), "[]", "[remote]", 1)} {
		write(t, filepath.Join(dir, "alerts/plugin.yaml"), text)
		if err := packSources(dir, io.Discard); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
	write(t, filepath.Join(dir, "alerts/plugin.yaml"), plugin("alerts"))
	if err := os.Symlink("../other/README", filepath.Join(dir, "alerts/bundle.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := packSources(dir, io.Discard); err == nil {
		t.Error("a link in a pack is taken")
	}
}

// The registry copies the bundles as blobs. plugin verify checks their signatures in prepare.sh.
func packLayout(t *testing.T, dir, name, predicate string) string {
	t.Helper()
	at := filepath.Join(dir, name)
	put := func(media, text string) ocispec.Descriptor {
		d := content.NewDescriptorFromBytes(media, []byte(text))
		write(t, filepath.Join(at, "blobs/sha256", d.Digest.Encoded()), text)
		return d
	}
	manifest := func(kind string, subject *ocispec.Descriptor, layer ocispec.Descriptor, pt string) ocispec.Descriptor {
		m := ocispec.Manifest{MediaType: ocitest.ManifestType, ArtifactType: kind, Subject: subject,
			Config: put(ocitest.EmptyType, "{}"), Layers: []ocispec.Descriptor{layer}, Annotations: map[string]string{predicateKey: pt}}
		m.SchemaVersion = 2
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		d := put(ocitest.ManifestType, string(b))
		d.ArtifactType = kind
		return d
	}
	art := manifest(pluginType, nil, put(manifestType, plugin(name)), "")
	sig := manifest(bundleType, &art, put(bundleType, "signature"), signatureType)
	att := manifest(bundleType, &art, put(bundleType, "attestation"), predicate)
	art.Annotations = map[string]string{ocispec.AnnotationRefName: "2.1.0"}
	index := ocispec.Index{Manifests: []ocispec.Descriptor{att, art, sig}}
	index.SchemaVersion = 2
	b, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(at, "oci-layout"), `{"imageLayoutVersion":"1.0.0"}`)
	write(t, filepath.Join(at, "index.json"), string(b))
	return art.Digest.String()
}

func TestEachPackKeepsItsVersionAndBothReferrers(t *testing.T) {
	t.Setenv("REGISTRY_PLAIN_HTTP", "1")
	for _, fallback := range []bool{false, true} {
		reg := ocitest.New(t, ocitest.Options{NoReferrers: fallback})
		dir, repo, file := t.TempDir(), reg.Host+"/x", filepath.Join(t.TempDir(), "packs.json")
		digests := map[string]string{}
		for _, name := range []string{"rules", "alerts"} {
			digests[name] = packLayout(t, dir, name, boot.AttestationType)
		}
		var out bytes.Buffer
		if err := run(t.Context(), []string{"packs", dir, repo}, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		var list []pack
		if err := json.Unmarshal(out.Bytes(), &list); err != nil || len(list) != 2 {
			t.Fatalf("packs.json: %s, %v", out.String(), err)
		}
		push := func() error { return run(t.Context(), []string{"push-packs", dir, repo, file}, io.Discard, io.Discard) }
		write(t, file, strings.Replace(out.String(), digests["rules"], digests["alerts"], 1))
		if err := push(); err == nil || len(reg.Requests()) != 0 {
			t.Fatalf("before confirmation of the whole list: %v, requests %v", err, reg.Requests())
		}
		write(t, file, out.String())
		for range 2 {
			if err := push(); err != nil {
				t.Fatal(err)
			}
		}
		for i, name := range []string{"alerts", "rules"} {
			p, path := list[i], "x/contrib/"+name
			if p.ID != "contrib/"+name || p.Version != "2.1.0" || p.Artifact != "oci://"+reg.Host+"/"+path+"@"+digests[name] ||
				p.ManifestDigest != ocitest.Digest([]byte(plugin(name))) || p.AttestationDigest != ocitest.Digest([]byte("attestation")) {
				t.Errorf("the entry of %s: %+v", name, p)
			}
			if b, ok := reg.Fetch(path, "2.1.0"); !ok || ocitest.Digest(b) != digests[name] || len(reg.Referrers(path, digests[name])) != 2 {
				t.Errorf("%s lacks the pack or its referrers", path)
			}
		}
		reg.Manifest("x/contrib/alerts", "2.1.0", ocitest.ManifestType, []byte("{}"))
		if err := push(); err == nil || !strings.Contains(err.Error(), "a published version does not change") {
			t.Errorf("another pack under the same version: %v", err)
		}
	}
}

func TestAPackNeedsItsConformanceAttestationAndAPublicRead(t *testing.T) {
	t.Setenv("REGISTRY_PLAIN_HTTP", "1")
	t.Setenv("REGISTRY_USER", "publisher")
	t.Setenv("REGISTRY_PASSWORD", "test")
	reg := ocitest.New(t, ocitest.Options{User: "publisher", Password: "test"})
	dir, repo, file := t.TempDir(), reg.Host+"/x", filepath.Join(t.TempDir(), "packs.json")
	packLayout(t, dir, "alerts", signatureType)
	if err := packs(t.Context(), dir, repo, "", io.Discard); err == nil {
		t.Error("two signatures stand in for an attestation")
	}
	packLayout(t, dir, "alerts", boot.AttestationType)
	packLayout(t, dir, "rules", boot.AttestationType)
	var out bytes.Buffer
	if err := packs(t.Context(), dir, repo, "", &out); err != nil {
		t.Fatal(err)
	}
	write(t, file, out.String())
	if err := packs(t.Context(), dir, repo, file, io.Discard); err == nil || strings.Count(err.Error(), "without a login") != 2 {
		t.Errorf("a registry that asks for a login has to be told of each pack: %v", err)
	}
}

// Run the pack steps with a stand-in that sees only what a child process would inherit.
func TestOnlyPluginSignGetsThePasswordOfThePack(t *testing.T) {
	b, err := os.ReadFile("../../scripts/release/prepare.sh")
	if err != nil {
		t.Fatal(err)
	}
	before, rest, ok := strings.Cut(string(b), `step "the data packs of contrib, each at its own version"`)
	steps, _, end := strings.Cut(rest, "\n)\n")
	if !ok || !end {
		t.Fatal("no preparation of the packs")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "ctl"), `#!/bin/bash
set -eu
[[ ! -v COSIGN_PASSWORD && ! -v AIOPS_RELEASE_KEY && ! -v AIOPS_RELEASE_UPDATE_KEY ]]
if [[ $2 == sign ]]; then
  [[ $AIOPS_KEY_PASSWORD == rehearsal && $3 == --key && $4 == unused ]]
else
  [[ ! -v AIOPS_KEY_PASSWORD ]]
fi
echo "$2"
`)
	if err := os.Chmod(filepath.Join(dir, "ctl"), 0o755); err != nil {
		t.Fatal(err)
	}
	var env string
	for line := range strings.Lines(before) {
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "unset ") {
			env += line
		}
	}
	cmd := exec.Command("bash", "-euo", "pipefail", "-c", env+`
work=$PWD files=$PWD ctl=$PWD/ctl key=unused commit=tag bare=1 repository=x
git() { [[ $1 == archive && $2 == tag && $3 == go.mod && $4 == contrib ]]; tar -cf - --files-from /dev/null; }
go() { case $3 in pack-sources) echo alerts;; packs) echo '[]';; *) exit 1;; esac; }
pack() { [[ $1 == packs-1.tar.gz && $3 == packs ]]; }
`+steps+"\n)")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "AIOPS_KEY_PASSWORD=rehearsal", "COSIGN_PASSWORD=rehearsal", "AIOPS_RELEASE_KEY=unused", "AIOPS_RELEASE_UPDATE_KEY=unused"}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "check\npack\nsign\nverify\n" {
		t.Fatalf("the pack steps: %v, %s", err, out)
	}
}

func TestThePackListAndArchiveMustBothBeInTheSignedSums(t *testing.T) {
	b, err := os.ReadFile("../../scripts/release/publish.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), `trap 'rm -rf "$tmp"' EXIT`)
	steps, _, end := strings.Cut(rest, `mkdir "$tmp/nologin"`)
	if !ok || !end {
		t.Fatal("no publication of the packs and charts")
	}
	const list, packsFile, chartsFile = "packs.json", "packs-$bare.tar.gz", "charts-$bare.tar.gz"
	all := list + " " + packsFile + " " + chartsFile
	for _, tc := range []struct{ bare, sums, missing, want string }{
		{"1.0.0", packsFile + " " + chartsFile, list, ""},
		{"1.0.0", list + " " + chartsFile, "packs-1.0.0.tar.gz", ""},
		{"1.0.0", list + " " + packsFile, "charts-1.0.0.tar.gz", ""},
		{"1.0.0", all, "", "aiops\naiops-contrib\naiopsctl\ncharts/aiops\ncharts/aiops-agent\nchecked charts\npushed packs\n"},
		{"1.0.0-rc.1", list + " " + packsFile, "charts-1.0.0-rc.1.tar.gz", ""},
		{"1.0.0-rc.1", all, "", "aiops\naiops-contrib\naiopsctl\npushed packs\n"},
	} {
		cmd := exec.Command("bash", "-euo", "pipefail", "-c", `
files=$PWD tmp=$PWD/tmp bare=$1 version=v$1 repository=x
mkdir -p packs tmp image charts/{aiops,aiops-agent}
echo '[]' > packs.json
tar -czf "packs-$bare.tar.gz" packs
tar -czf "charts-$bare.tar.gz" charts
for name in aiops aiops-contrib; do tar -czf "$name-image-$bare.tar.gz" image; done
sha256sum `+tc.sums+` > SHA256SUMS
die() { echo "$1"; exit 1; }
go() {
  case $3 in
    push) [[ $4 == "$version" && -d ${5%:*} ]]; echo "${6#x/}" ;;
    check-charts) [[ $4 == "$version" && $5 == "$tmp/charts" && -d $5 && $6 == x ]]; echo 'checked charts' ;;
    push-packs) [[ $4 == "$tmp/packs" && -d $4 && $5 == x && $6 == "$files/packs.json" ]]; echo 'pushed packs' ;;
    *) exit 1 ;;
  esac
}
`+steps+`[ "$packages_ok" -eq 1 ]`, "bash", tc.bare)
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		if tc.missing == "" {
			if err != nil || string(out) != tc.want {
				t.Errorf("all files for %s: %v, %s", tc.bare, err, out)
			}
		} else if err == nil || string(out) != tc.missing+" is not in the signed sums\n" {
			t.Errorf("without %s: %v, %s", tc.missing, err, out)
		}
	}
}

func TestAReleaseWithNoDataPacks(t *testing.T) {
	reg := ocitest.New(t, ocitest.Options{})
	dir, repo, file := t.TempDir(), reg.Host+"/x", filepath.Join(t.TempDir(), "packs.json")
	source := t.TempDir()
	write(t, filepath.Join(source, "code/go.mod"), "module code")
	write(t, filepath.Join(source, "code/plugin.yaml"), "not a pack")
	var out bytes.Buffer
	if err := packSources(source, &out); err != nil || out.Len() != 0 {
		t.Fatalf("pack sources: %q, %v", out.String(), err)
	}
	if err := packs(t.Context(), dir, repo, "", &out); err != nil || out.String() != "[]\n" {
		t.Fatalf("packs.json: %q, %v", out.String(), err)
	}
	write(t, file, out.String())
	if err := packs(t.Context(), dir, repo, file, io.Discard); err != nil || len(reg.Requests()) != 0 {
		t.Errorf("no packs: %v, requests %v", err, reg.Requests())
	}
}
