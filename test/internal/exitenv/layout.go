// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The media types of an artifact and of its referrers (ADR-047 decision 1; ADR-020
// decisions 2 and 24).
const (
	LayerManifest  = "application/vnd.aiops.plugin.manifest.v1+yaml"
	LayerBundle    = "application/vnd.aiops.plugin.bundle.v1+yaml"
	LayerModule    = "application/vnd.aiops.plugin.module.v1+json"
	LayerFixtures  = "application/vnd.aiops.plugin.fixtures.v1.tar"
	LayerSBOM      = "application/spdx+json"
	StatementType  = "application/vnd.in-toto+json"
	BundleType     = "application/vnd.dev.sigstore.bundle.v0.3+json"
	PredicateKey   = "dev.sigstore.bundle.predicateType"
	Distribution   = "application/vnd.aiops.distribution.v1"
	AttestationURI = operations.AttestationType
)

// boolInt returns 1 when b holds, and 0 otherwise.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ReadIndex returns the manifests that index.json of the layout dir lists.
func ReadIndex(t *testing.T, dir string) []ocispec.Descriptor {
	t.Helper()
	var idx ocispec.Index
	b, err := os.ReadFile(filepath.Join(dir, ocispec.ImageIndexFile))
	if err == nil {
		err = json.Unmarshal(b, &idx)
	}
	if err != nil {
		t.Fatal(err)
	}
	return idx.Manifests
}

// WriteIndex replaces the index of the layout dir with the descriptors ms.
func WriteIndex(t *testing.T, dir string, ms []ocispec.Descriptor) {
	t.Helper()
	idx := ocispec.Index{MediaType: ocispec.MediaTypeImageIndex, Manifests: ms}
	idx.SchemaVersion = 2
	b, err := json.Marshal(idx)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, ocispec.ImageIndexFile), b, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Blob returns the blob d of the layout dir.
func Blob(t *testing.T, dir string, d ocispec.Descriptor) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", d.Digest.Encoded()))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Put writes data into the layout dir as a blob of mediaType and returns its descriptor.
func Put(t *testing.T, dir, mediaType string, data []byte) ocispec.Descriptor {
	t.Helper()
	d := content.NewDescriptorFromBytes(mediaType, data)
	if err := os.WriteFile(filepath.Join(dir, "blobs", "sha256", d.Digest.Encoded()), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// ManifestOf reads the manifest that d names in the layout dir.
func ManifestOf(t *testing.T, dir string, d ocispec.Descriptor) ocispec.Manifest {
	t.Helper()
	var m ocispec.Manifest
	if err := json.Unmarshal(Blob(t, dir, d), &m); err != nil {
		t.Fatalf("%s of %s: %v", d.Digest, dir, err)
	}
	return m
}

// PutManifest writes m into the layout dir and returns its descriptor, with the
// artifact type and the annotations that index.json carries.
func PutManifest(t *testing.T, dir string, m ocispec.Manifest, annotations map[string]string) ocispec.Descriptor {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	d := Put(t, dir, ocispec.MediaTypeImageManifest, b)
	d.ArtifactType, d.Annotations = m.ArtifactType, annotations
	return d
}
