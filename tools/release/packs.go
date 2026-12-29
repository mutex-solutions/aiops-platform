// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// The release key signs data packs of contrib alone (ADR-020 decision 49).
func packManifest(name string, b []byte) (boot.Manifest, error) {
	m, err := boot.ReadManifest(name+"/plugin.yaml", b, boot.ManifestStrict)
	if err == nil && (m.ID != "contrib/"+name || len(m.Runtimes) != 0) {
		err = fmt.Errorf("contrib/%s must be a data pack of that id, not %s with runtimes %v", name, m.ID, m.Runtimes)
	}
	return m, err
}

func packSources(dir string, out io.Writer) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		at := filepath.Join(dir, e.Name())
		if _, err := os.Lstat(filepath.Join(at, "go.mod")); err == nil {
			continue // shipped in aiops-contrib
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		file := filepath.Join(at, "plugin.yaml")
		if _, err := os.Lstat(file); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		// A link could take the signer outside the archived commit.
		if err := filepath.WalkDir(at, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&fs.ModeSymlink != 0 {
				return fmt.Errorf("%s is a symbolic link", path)
			}
			return err
		}); err != nil {
			return err
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if _, err := packManifest(e.Name(), b); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, e.Name()); err != nil {
			return err
		}
	}
	return nil
}

type pack struct {
	ID                string `json:"id"`
	Version           string `json:"version"`
	Artifact          string `json:"artifact"`
	ManifestDigest    string `json:"manifestDigest"`
	AttestationDigest string `json:"attestationDigest"`

	src *oci.ReadOnlyStore
	all []ocispec.Descriptor // the artifact first, then its two referrers
}

func packs(ctx context.Context, dir, repo, prepared string, out io.Writer) error {
	list, err := readPacks(ctx, dir, repo)
	if err != nil {
		return err
	}
	var index bytes.Buffer
	if err := json.NewEncoder(&index).Encode(list); err != nil {
		return err
	}
	if prepared == "" {
		_, err := index.WriteTo(out)
		return err
	}
	// Compare the whole list before the first push. Never take a destination from the file.
	b, err := os.ReadFile(prepared)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, index.Bytes()) {
		return errors.New("the pack layouts and repository do not match the prepared packs.json")
	}
	for _, p := range list {
		if err := copyLayout(ctx, p.src, repo+"/"+p.ID, p.Version, p.all[0], p.all, out); err != nil {
			return err
		}
	}
	// A new package may start private. Name them all, so that the run has to start again once.
	var private []error
	for _, p := range list {
		if err := readPublic(ctx, repo+"/"+p.ID, p.Version, p.all); err != nil {
			private = append(private, fmt.Errorf("%s cannot be read without a login: make the package public and start this run again: %w", p.Artifact, err))
		}
	}
	return errors.Join(private...)
}

const (
	pluginType    = "application/vnd.aiops.plugin.v1"
	manifestType  = "application/vnd.aiops.plugin.manifest.v1+yaml"
	bundleType    = "application/vnd.dev.sigstore.bundle.v0.3+json"
	predicateKey  = "dev.sigstore.bundle.predicateType"
	signatureType = "https://sigstore.dev/cosign/sign/v1"
)

func readPacks(ctx context.Context, dir, repo string) ([]pack, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	list := make([]pack, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			return nil, fmt.Errorf("%s is not a pack layout", e.Name())
		}
		src, all, err := openLayout(ctx, filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		p := pack{src: src, all: all}
		if err := p.read(ctx, e.Name(), repo); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		list = append(list, p)
	}
	return list, nil
}

// plugin verify checked the signatures. The index needs the digest of the conformance
// bundle itself, not that of the manifest that refers to the artifact.
func (p *pack) read(ctx context.Context, name, repo string) error {
	i := slices.IndexFunc(p.all, func(d ocispec.Descriptor) bool { return d.Annotations[ocispec.AnnotationRefName] != "" })
	if i < 0 || len(p.all) != 3 {
		return errors.New("want one tagged artifact, its signature and its attestation")
	}
	p.all[0], p.all[i] = p.all[i], p.all[0]
	art := p.all[0]
	signed := false
	for i, d := range p.all {
		var m ocispec.Manifest
		b, err := content.FetchAll(ctx, p.src, d)
		if err := errors.Join(err, json.Unmarshal(b, &m)); err != nil {
			return err
		}
		if i == 0 {
			if m.ArtifactType != pluginType || m.Subject != nil || len(m.Layers) == 0 || m.Layers[0].MediaType != manifestType {
				return errors.New("not a plugin artifact with plugin.yaml")
			}
			b, err := content.FetchAll(ctx, p.src, m.Layers[0])
			if err != nil {
				return err
			}
			pm, err := packManifest(name, b)
			if err != nil {
				return err
			}
			if pm.Version != art.Annotations[ocispec.AnnotationRefName] {
				return fmt.Errorf("the artifact is not tagged with its version %s", pm.Version)
			}
			p.ID, p.Version, p.ManifestDigest = pm.ID, pm.Version, m.Layers[0].Digest.String()
			p.Artifact = "oci://" + repo + "/" + pm.ID + "@" + art.Digest.String()
			continue
		}
		if m.Subject == nil || m.Subject.Digest != art.Digest || m.ArtifactType != bundleType ||
			len(m.Layers) != 1 || m.Layers[0].MediaType != bundleType || d.Annotations[ocispec.AnnotationRefName] != "" {
			return fmt.Errorf("%s is not a bundle of %s", d.Digest, art.Digest)
		}
		if _, err := content.FetchAll(ctx, p.src, m.Layers[0]); err != nil {
			return err
		}
		switch m.Annotations[predicateKey] {
		case signatureType:
			signed = true
		case boot.AttestationType:
			p.AttestationDigest = m.Layers[0].Digest.String()
		}
	}
	if !signed || p.AttestationDigest == "" {
		return errors.New("the pack lacks its signature or conformance attestation")
	}
	return nil
}

// A fresh client has no login. A pull must find the tag and the bundles in the registry's listing.
func readPublic(ctx context.Context, to, tag string, all []ocispec.Descriptor) error {
	src, err := remote.NewRepository(to)
	if err != nil {
		return err
	}
	src.PlainHTTP = os.Getenv("REGISTRY_PLAIN_HTTP") != ""
	d, err := src.Resolve(ctx, tag)
	if err != nil {
		return err
	}
	if d.Digest != all[0].Digest {
		return fmt.Errorf("%s has digest %s, want %s", tag, d.Digest, all[0].Digest)
	}
	refs, err := registry.Referrers(ctx, src, d, bundleType)
	if err != nil {
		return err
	}
	kept := memory.New()
	for i, d := range all {
		if i > 0 && !slices.ContainsFunc(refs, func(r ocispec.Descriptor) bool { return r.Digest == d.Digest }) {
			return fmt.Errorf("no referrer %s", d.Digest)
		}
		if err := oras.CopyGraph(ctx, src, kept, d, oras.DefaultCopyGraphOptions); err != nil {
			return err
		}
	}
	return nil
}
