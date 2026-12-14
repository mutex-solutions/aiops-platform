// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"encoding/json"
	"path/filepath"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// seedPython copies the pinned linux/amd64 manifest and its five blobs
// directly between registries through a temporary layout. No host tag or
// shared engine is involved (ADR-063 decision 27, G5-D8 and G5-D9).
func seedPython(t *testing.T, x *exitenv.Exit) []string {
	t.Helper()
	const digest = "sha256:4a68d3169325c47e1bafbb86425220f03fbdff6f079a419e8d39407183288217"
	src, err := remote.NewRepository("docker.io/library/python")
	if err != nil {
		t.Fatal(err)
	}
	src.Client = &auth.Client{Cache: auth.NewCache()}
	ctx := t.Context()
	d, err := src.Resolve(ctx, digest)
	if err != nil || d.Digest.String() != digest || d.MediaType != ocispec.MediaTypeImageManifest {
		t.Fatalf("resolve the pinned Python base: %v, %v", d, err)
	}
	dir := filepath.Join(x.Root, "python-base")
	dst, err := oci.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := oras.CopyGraph(ctx, src, dst, d, oras.DefaultCopyGraphOptions); err != nil {
		t.Fatal(err)
	}
	d.Annotations = nil
	exitenv.WriteIndex(t, dir, []ocispec.Descriptor{d})
	m := exitenv.ManifestOf(t, dir, d)
	if len(m.Layers) != 4 || m.Config.Digest == "" {
		t.Fatalf("the pinned base does not have a config and four layers: %+v", m)
	}
	var cfg ocispec.Image
	if err := json.Unmarshal(exitenv.Blob(t, dir, m.Config), &cfg); err != nil || cfg.OS != "linux" || cfg.Architecture != "amd64" {
		t.Fatalf("base platform %s/%s, want linux/amd64: %v", cfg.OS, cfg.Architecture, err)
	}
	exitenv.PushLayout(t, dir, x.Reg+"/library/python")
	const prefix = "/v2/library/python/"
	paths := []string{prefix + "manifests/" + digest, prefix + "blobs/" + m.Config.Digest.String()}
	for _, layer := range m.Layers {
		paths = append(paths, prefix+"blobs/"+layer.Digest.String())
	}
	return paths
}
