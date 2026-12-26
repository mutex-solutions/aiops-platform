// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

const imageLayer = "application/vnd.aiops.plugin.image.v1+json"

// G2 and P2 share an artifact contract. Read both manifests through boot:
// the Python writer quotes fields that the Go writer leaves unquoted.
func checkPacked(t *testing.T, x *exitenv.Exit, dir, id, registry string) (string, string) {
	t.Helper()
	return checkSignedLayout(t, x, dir, id, registry, 0)
}

func checkSignedLayout(t *testing.T, x *exitenv.Exit, dir, id, registry string, declared int) (string, string) {
	t.Helper()
	dist, err := boot.ReadDistribution("distribution.yaml", x.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	art, layers := exitenv.ArtifactOf(t, dir)
	m := exitenv.ManifestOf(t, dir, art)
	// The fixtures go with the artifact, for the suites that a site runs on it.
	types := []string{exitenv.LayerManifest, exitenv.LayerBundle, imageLayer, exitenv.LayerFixtures, exitenv.LayerSBOM}
	for _, typ := range types {
		if len(m.Layers) != len(types) || len(layers[typ]) == 0 {
			t.Fatalf("%s: expected %d nonempty layers including %s, got %+v", id, len(types), typ, m.Layers)
		}
	}
	pm, err := boot.ReadManifest("plugin.yaml", layers[exitenv.LayerManifest], boot.ManifestStrict)
	if err != nil || pm.ManifestVersion != "1.0" || pm.ID != id || pm.Version != "0.1.0" ||
		!slices.Equal(pm.Runtimes, []string{"remote"}) || !slices.Equal(pm.Requires.Definitions[registry], []string{"0.2"}) ||
		!slices.Equal(pm.Requires.RemoteProtocol, []int{declared}) || pm.Requires.PluginAPI != "" || art.Annotations[ocispec.AnnotationRefName] != pm.Version {
		t.Fatalf("%s: unexpected manifest or version tag: %+v, %v", id, pm, err)
	}
	if rows := exitenv.BundleRows(t, layers[exitenv.LayerBundle]); len(rows) != 1 || rows[0]["enabled"] != false || rows[0]["plugin"] != id {
		t.Fatalf("%s: want one disabled row, got %v", id, rows)
	}
	var image ocispec.Descriptor
	var manifest ocispec.Manifest
	var refs []string
	for _, d := range exitenv.ReadIndex(t, dir) {
		if d.MediaType != ocispec.MediaTypeImageManifest {
			t.Fatalf("%s: unexpected descriptor %s", id, d.MediaType)
		}
		doc := exitenv.ManifestOf(t, dir, d)
		switch {
		case d.Digest == art.Digest:
		case doc.Subject != nil && doc.Subject.Digest == art.Digest:
			refs = append(refs, doc.Annotations[exitenv.PredicateKey])
		case doc.Subject == nil && doc.ArtifactType == "" && image.Digest == "":
			image, manifest = d, doc
		default:
			t.Fatalf("%s: unexpected manifest %s", id, d.Digest)
		}
	}
	if len(refs) != 2 || !slices.Contains(refs, "https://sigstore.dev/cosign/sign/v1") || !slices.Contains(refs, exitenv.AttestationURI) {
		t.Fatalf("%s: want a signature and an attestation, got %v", id, refs)
	}
	if image.Digest == "" || image.Annotations[ocispec.AnnotationRefName] != "image-"+image.Digest.Encoded() {
		t.Fatalf("%s: missing image or digest tag: %+v", id, image)
	}
	if n := len(manifest.Layers); registry == "echoers" && n != 1 || registry == "stampers" && n <= 4 {
		t.Errorf("%s: unexpected layer count %d for the plugin image", id, n)
	}
	var ref ocispec.Descriptor
	i := slices.IndexFunc(m.Layers, func(d ocispec.Descriptor) bool { return d.MediaType == imageLayer })
	if err := json.Unmarshal(layers[imageLayer], &ref); err != nil || ref.MediaType != image.MediaType || ref.Digest != image.Digest ||
		ref.Size != image.Size || m.Layers[i].Annotations["aiops.plugin.image.digest"] != image.Digest.String() {
		t.Fatalf("%s: image.json or its annotation disagrees with %s: %v", id, image.Digest, err)
	}
	checkSBOM(t, layers[exitenv.LayerSBOM], layers[exitenv.LayerFixtures], pm, image, manifest)
	defs := dist.Serves.Definitions[registry]
	idx := slices.IndexFunc(defs, func(d boot.ServedDefinition) bool { return d.Version == "0.2" })
	if idx < 0 {
		t.Fatalf("the release does not serve %s 0.2", registry)
	}
	st := exitenv.AttestationOf(t, dir, art)
	want := map[string]any{"version": defs[idx].Version, "suite": defs[idx].Suite, "halves": []string{"obligations"}}
	if st.Subject != art.Digest.Encoded() || st.Name != id+"@"+pm.Version || len(st.Predicate.Definitions) != 1 || !exitenv.JSONEqual(st.Predicate.Definitions[registry], want) {
		t.Errorf("%s: attestation %+v, want %s at %s with %v", id, st, registry, art.Digest, want)
	}
	return art.Digest.String(), image.Digest.String()
}

// ADR-047 decision 26: the image is the package, its config and layers
// are files with their own checksums and sizes, not an inventory of files
// installed inside the image.
func checkSBOM(t *testing.T, data, fixtures []byte, pm boot.Manifest, image ocispec.Descriptor, m ocispec.Manifest) {
	t.Helper()
	type checksum struct{ Algorithm, ChecksumValue string }
	var doc struct {
		SPDXVersion, Name string
		Packages          []struct {
			Name, VersionInfo string
			Checksums         []checksum
		}
		Files []struct {
			FileName, Comment string
			Checksums         []checksum
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.SPDXVersion != "SPDX-2.3" || doc.Name != pm.ID+"@"+pm.Version ||
		len(doc.Packages) != 1 || doc.Packages[0].Name != pm.ID || doc.Packages[0].VersionInfo != pm.Version ||
		!slices.Contains(doc.Packages[0].Checksums, checksum{"SHA256", image.Digest.Encoded()}) {
		t.Fatalf("%s: unexpected image SBOM: %+v, %v", pm.ID, doc, err)
	}
	blobs := append([]ocispec.Descriptor{m.Config}, m.Layers...)
	want := map[string]string{}
	for r := tar.NewReader(bytes.NewReader(fixtures)); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg {
			t.Fatalf("%s: the fixtures layer: %+v, %v", pm.ID, h, err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		want["./fixtures/"+h.Name] = hex.EncodeToString(sum[:])
	}
	if len(doc.Files) != len(blobs)+len(want) {
		t.Fatalf("%s: %d SBOM files, want %d of the image and %d of the fixtures", pm.ID, len(doc.Files), len(blobs), len(want))
	}
	for i, d := range blobs {
		f := doc.Files[i]
		if f.FileName != "./image/"+d.Digest.Encoded() || !slices.Contains(f.Checksums, checksum{"SHA256", d.Digest.Encoded()}) ||
			f.Comment != fmt.Sprintf("%s, %d bytes", d.MediaType, d.Size) {
			t.Errorf("%s: SBOM file %+v does not describe %s", pm.ID, f, d.Digest)
		}
	}
	for _, f := range doc.Files[len(blobs):] {
		sum, ok := want[f.FileName]
		if !ok || !slices.Equal(f.Checksums, []checksum{{"SHA256", sum}}) {
			t.Errorf("%s: the SBOM file %+v is not a fixture with its SHA-256", pm.ID, f)
		}
		delete(want, f.FileName)
	}
	if len(want) != 0 {
		t.Errorf("%s: the SBOM omits the fixtures %v", pm.ID, slices.Sorted(maps.Keys(want)))
	}
}
