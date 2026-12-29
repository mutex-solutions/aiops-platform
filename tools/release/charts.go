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

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

const (
	chartConfigType = "application/vnd.cncf.helm.config.v1+json"
	chartLayerType  = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	maxChartArchive = 64 << 20
	maxChartTar     = 256 << 20
	maxChartYAML    = 1 << 20
)

// chart writes the Helm manifest without a creation time. The layer is the archive as it came.
func chart(ctx context.Context, archive, dir string) error {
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
	for _, blob := range []struct {
		d ocispec.Descriptor
		b []byte
	}{{cfg, config}, {layer, b}, {d, raw}} {
		if err := s.Push(ctx, blob.d, bytes.NewReader(blob.b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
			return err
		}
	}
	return s.Tag(ctx, d, tag)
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

func signChart(ctx context.Context, from, to, key, pub string) error {
	dir, tag, ok := strings.Cut(from, ":")
	if !ok || tag == "" {
		return errors.New("sign-chart needs the chart tag")
	}
	password, ok := os.LookupEnv(def.KeyPasswordVar)
	if !ok {
		return fmt.Errorf("%s must be set, even if empty", def.KeyPasswordVar)
	}
	return operations.SignLayout(ctx, dir, tag, to, key, pub, password)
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
