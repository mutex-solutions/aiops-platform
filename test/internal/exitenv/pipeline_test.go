// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// A registry with no referrers API, as the pinned image of the exit has none, refuses the
// DELETE of the old referrers index with 405: PushLayout skips that GC, so both referrers
// of one subject stay in the fallback index of the referrers tag.
func TestPushLayoutKeepsBothReferrersInTheFallbackIndex(t *testing.T) {
	reg := ocitest.New(t, ocitest.Options{NoReferrers: true}) // as the pinned image of the exit
	dir := t.TempDir()
	Write(t, filepath.Join(dir, "oci-layout"), `{"imageLayoutVersion": "1.0.0"}`)
	if err := os.MkdirAll(filepath.Join(dir, "blobs", "sha256"), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := Put(t, dir, ocitest.EmptyType, []byte("{}"))
	subject := PutManifest(t, dir, ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    empty,
		Layers:    []ocispec.Descriptor{},
	}, nil)
	referrer := func(data string) ocispec.Descriptor {
		return PutManifest(t, dir, ocispec.Manifest{
			Versioned:    specs.Versioned{SchemaVersion: 2},
			MediaType:    ocispec.MediaTypeImageManifest,
			ArtifactType: BundleType,
			Config:       empty,
			Layers:       []ocispec.Descriptor{Put(t, dir, BundleType, []byte(data))},
			Subject:      &subject,
		}, nil)
	}
	signature, attestation := referrer("signature"), referrer("attestation")
	WriteIndex(t, dir, []ocispec.Descriptor{subject, signature, attestation})
	PushLayout(t, dir, reg.Host+"/aiops/subject")
	b, ok := reg.Fetch("aiops/subject", strings.Replace(subject.Digest.String(), ":", "-", 1))
	if !ok {
		t.Fatalf("the registry holds no referrers index at the tag of %s", subject.Digest)
	}
	var idx ocispec.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		t.Fatalf("the referrers index of %s: %v\n%s", subject.Digest, err, b)
	}
	for _, d := range []ocispec.Descriptor{signature, attestation} {
		if !slices.ContainsFunc(idx.Manifests, func(m ocispec.Descriptor) bool { return m.Digest == d.Digest }) {
			t.Errorf("the referrers index holds no %s: %s", d.Digest, b)
		}
	}
}
