// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"go.yaml.in/yaml/v3"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
)

const (
	chartConfigType = "application/vnd.cncf.helm.config.v1+json"
	chartLayerType  = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	maxChartArchive = 64 << 20
	maxChartTar     = 256 << 20
	maxChartYAML    = 1 << 20
)

// chart writes the Helm manifest without a creation time, and to out the statement that a signature of it signs. The
// layer is the archive as it came.
func chart(ctx context.Context, archive, dir, repo string, out io.Writer) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxChartArchive+1))
	if err != nil {
		return err
	}
	if len(b) > maxChartArchive {
		return errors.New("the chart archive is too large")
	}
	root, metadata, err := chartMetadata(b)
	if err != nil {
		return fmt.Errorf("%s: %w", archive, err)
	}
	text := func(key string) string { s, _ := metadata[key].(string); return s }
	name, tag := text("name"), text("version")
	if name != root || tag == "" || filepath.Base(archive) != name+"-"+tag+".tgz" {
		return fmt.Errorf("%s: Chart.yaml name and version must match the directory and archive name", archive)
	}
	if _, err := registry.ParseReference("example.com/charts/" + name + ":" + tag); err != nil {
		return fmt.Errorf("%s: Chart.yaml name or version is not an OCI name or tag: %w", archive, err)
	}
	config, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	ann := map[string]string{
		ocispec.AnnotationTitle:       name,
		ocispec.AnnotationVersion:     tag,
		ocispec.AnnotationDescription: text("description"),
	}
	if sources, ok := metadata["sources"].([]any); ok && len(sources) > 0 {
		ann[ocispec.AnnotationSource], _ = sources[0].(string)
	}
	if annotations, ok := metadata["annotations"].(map[string]any); ok {
		if license, ok := annotations["artifacthub.io/license"].(string); ok {
			ann[ocispec.AnnotationLicenses] = license
		}
	}
	s, err := oci.NewWithContext(ctx, dir)
	if err != nil {
		return err
	}
	cfg := content.NewDescriptorFromBytes(chartConfigType, config)
	layer := content.NewDescriptorFromBytes(chartLayerType, b)
	m := ocispec.Manifest{MediaType: ocispec.MediaTypeImageManifest, Config: cfg, Layers: []ocispec.Descriptor{layer}, Annotations: ann}
	m.SchemaVersion = 2
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	d := content.NewDescriptorFromBytes(m.MediaType, raw)
	if err := errors.Join(pushAll(ctx, s, blob{cfg, config}, blob{layer, b}, blob{d, raw}), s.Tag(ctx, d, tag)); err != nil {
		return err
	}
	st, err := statement(repo+"/charts/"+name, d)
	if err == nil {
		_, err = out.Write(st)
	}
	return err
}

// Scan past Chart.yaml so a later entry cannot leave the chart directory either.
func chartMetadata(archive []byte) (string, map[string]any, error) {
	z, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", nil, err
	}
	defer z.Close()
	limited := &io.LimitedReader{R: z, N: maxChartTar + 1}
	t := tar.NewReader(limited)
	var root string
	var b []byte
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, tar.ErrInsecurePath) {
			return "", nil, fmt.Errorf("invalid chart archive path %q", h.Name)
		}
		if err != nil {
			return "", nil, err
		}
		p := h.Name
		if h.Typeflag == tar.TypeDir {
			p = strings.TrimSuffix(p, "/")
		}
		name, file, below := strings.Cut(p, "/")
		if !fs.ValidPath(p) || p == "." || strings.ContainsAny(p, `\:`) ||
			root != "" && name != root || h.Typeflag != tar.TypeDir && (h.Typeflag != tar.TypeReg || !below) {
			return "", nil, fmt.Errorf("invalid chart archive path %q", h.Name)
		}
		root = name
		if file != "Chart.yaml" || h.Typeflag != tar.TypeReg {
			continue
		}
		if b != nil || h.Size > maxChartYAML {
			return "", nil, errors.New("duplicate or oversized Chart.yaml")
		}
		b, err = io.ReadAll(t)
		if err != nil {
			return "", nil, err
		}
	}
	// Read to the gzip checksum, still within the tar limit.
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return "", nil, err
	}
	if limited.N == 0 {
		return "", nil, errors.New("the unpacked chart archive is too large")
	}
	if b == nil {
		return "", nil, errors.New("the archive has no <name>/Chart.yaml")
	}
	var metadata map[string]any
	if err := yaml.Unmarshal(b, &metadata); err != nil {
		return "", nil, err
	}
	return root, metadata, nil
}

// statement is what cosign sign signs of an image: that the reference of the repository has the digest. cosign
// signs it as a file, since the layout is in no registry yet (ADR-005 decision 27).
func statement(name string, d ocispec.Descriptor) ([]byte, error) {
	return json.Marshal(map[string]any{"_type": "https://in-toto.io/Statement/v1", "predicateType": signatureType, "predicate": map[string]any{},
		"subject": []any{map[string]any{"name": name, "digest": map[string]string{"sha256": d.Digest.Encoded()}}}})
}

// addSignature puts the bundle, the signature by cosign of the statement on the chart, into the layout as a referrer
// in the form of cosign, without a time. The script checked the signature.
func addSignature(ctx context.Context, from, file string) error {
	dir, tag, ok := strings.Cut(from, ":")
	bundle, err := os.ReadFile(file)
	if err != nil || !ok {
		return errors.Join(err, errors.New("sign-chart needs <layout>:<tag> and the bundle"))
	}
	if _, _, err := openLayout(ctx, dir); err != nil { // oci.NewWithContext makes one that is not there
		return err
	}
	s, err := oci.NewWithContext(ctx, dir)
	if err != nil {
		return err
	}
	subject, err := s.Resolve(ctx, tag)
	if err != nil {
		return err
	}
	subject.Annotations = nil // the tag belongs to the index of the layout
	layer := content.NewDescriptorFromBytes(bundleType, bundle)
	m := ocispec.Manifest{MediaType: ocispec.MediaTypeImageManifest, ArtifactType: bundleType, Config: ocispec.DescriptorEmptyJSON, Layers: []ocispec.Descriptor{layer}, Subject: &subject,
		Annotations: map[string]string{predicateKey: signatureType, "dev.sigstore.bundle.content": "dsse-envelope"}}
	m.SchemaVersion = 2
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return pushAll(ctx, s, blob{ocispec.DescriptorEmptyJSON, ocispec.DescriptorEmptyJSON.Data}, blob{layer, bundle}, blob{content.NewDescriptorFromBytes(m.MediaType, raw), raw})
}

type blob struct {
	d ocispec.Descriptor
	b []byte
}

func pushAll(ctx context.Context, s *oci.Store, blobs ...blob) error {
	for _, x := range blobs {
		if err := s.Push(ctx, x.d, bytes.NewReader(x.b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
			return err
		}
	}
	return nil
}

func checkCharts(ctx context.Context, tag, dir, repo string) error {
	var failures []error
	for _, name := range []string{"aiops", "aiops-agent"} {
		if err := checkChart(ctx, tag, filepath.Join(dir, name), repo+"/charts/"+name); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func checkChart(ctx context.Context, tag, dir, to string) error {
	src, _, err := openLayout(ctx, dir)
	if err != nil {
		return err
	}
	d, err := src.Resolve(ctx, tag)
	if err != nil {
		return err
	}
	refs, err := registry.Referrers(ctx, src, d, bundleType)
	if err != nil {
		return err
	}
	if len(refs) != 1 {
		return fmt.Errorf("%s:%s needs one signature referrer", dir, tag)
	}
	if err := readPublic(ctx, to, tag, append([]ocispec.Descriptor{d}, refs...)); err != nil {
		return fmt.Errorf("%s:%s cannot be read without a login: make the package public and start this run again: %w", to, tag, err)
	}
	return nil
}
