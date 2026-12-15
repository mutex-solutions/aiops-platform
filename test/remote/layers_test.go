// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// Read only the three upstream examples named by the owner, from the
// same hash-verified module as the builder. No host GOROOT fallback.
func goExamples(t *testing.T, proxy string) map[string][]byte {
	t.Helper()
	// Use a fresh cache: Tree must verify the zip rather than reusing
	// the build's extraction, and checks the module's paths as well.
	cache := t.TempDir()
	t.Cleanup(func() { exitenv.Writable(cache) })
	root, err := builder.Tree(proxy, cache, builder.ToolchainSum)
	if err != nil {
		t.Fatalf("cannot verify the release toolchain: %v", err)
	}
	examples := map[string][]byte{}
	for _, p := range []string{"src/crypto/tls/example_test.go", "src/crypto/tls/testdata/example-key.pem", "src/crypto/x509/platform_root_key.pem"} {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil || !exitenv.PrivateHeader(b) {
			t.Fatalf("missing upstream example %s: %v", p, err)
		}
		examples["cache/aiopsctl/toolchain/"+builder.ToolchainVersion+"/"+p] = b
	}
	return examples
}

// The layouts of this exit have a single level of image manifests.
// Walk all files, not just reachable blobs: the rewritten D1 and D2
// layouts still have blobs of the original G2. Never extract an entry.
func (g *outputGuard) layout(t *testing.T, dir string, examples map[string][]byte) {
	t.Helper()
	layers := map[string]bool{}
	var builderLayer string
	for _, d := range exitenv.ReadIndex(t, dir) {
		if d.MediaType != ocispec.MediaTypeImageManifest || d.Digest.Validate() != nil {
			t.Fatal("expected an image manifest in the exit layout")
		}
		m := exitenv.ManifestOf(t, dir, d)
		builderImage := examples != nil && d.Annotations[ocispec.AnnotationRefName] == "builder"
		if builderImage && (builderLayer != "" || m.ArtifactType != "" || len(m.Layers) != 1) {
			t.Fatal("expected one builder and its one layer")
		}
		for _, l := range m.Layers {
			if m.ArtifactType != "" && !strings.Contains(l.MediaType, ".tar") {
				continue // the image.json of a plugin is a descriptor, not a tar
			}
			if l.Digest.Validate() != nil || l.Digest.Algorithm() != "sha256" ||
				(l.MediaType != ocispec.MediaTypeImageLayer && l.MediaType != ocispec.MediaTypeImageLayerGzip && l.MediaType != exitenv.LayerFixtures) {
				t.Fatalf("unexpected exit layer type or digest: %s", l.MediaType)
			}
			file := filepath.Join(dir, "blobs", "sha256", l.Digest.Encoded())
			if file == builderLayer || builderImage && layers[file] {
				t.Fatal("the builder layer is not unique to its image")
			}
			layers[file] = true
			if builderImage {
				builderLayer = file
			}
		}
	}
	if len(layers) == 0 || examples != nil && (len(examples) != 3 || builderLayer == "") {
		t.Fatal("missing image layer or builder examples")
	}
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return errors.New("non-regular file in the exit layout")
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		var allowed map[string][]byte
		if file == builderLayer {
			allowed = examples
		}
		if err := g.blob(f, layers[file], allowed); err != nil {
			return err
		}
		delete(layers, file)
		return nil
	})
	if err != nil || len(layers) != 0 {
		t.Fatalf("%s: checking layout, %d layers left: %v", dir, len(layers), err)
	}
}

func (g *outputGuard) blob(src io.Reader, tarLayer bool, examples map[string][]byte) error {
	r := bufio.NewReader(src)
	magic, _ := r.Peek(2)
	var stream io.Reader = r
	if bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		defer z.Close()
		stream = z
	}
	if !tarLayer {
		return g.reader(stream)
	}
	seen := map[string]bool{}
	tr := tar.NewReader(stream)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := g.check([]byte(h.Name+"\n"+h.Linkname), false); err != nil {
			return err
		}
		for k, v := range h.PAXRecords {
			if err := g.check([]byte(k+"\n"+v), false); err != nil {
				return err
			}
		}
		if want, ok := examples[h.Name]; ok {
			if seen[h.Name] || h.Typeflag != tar.TypeReg || h.Size != int64(len(want)) {
				return errors.New("duplicate or invalid Go example in builder")
			}
			seen[h.Name] = true
			b, err := io.ReadAll(tr)
			if err != nil || !bytes.Equal(b, want) {
				return errors.New("builder example differs from the verified Go module")
			}
			if err := g.check(b, true); err != nil {
				return err
			}
		} else if h.Size > 0 {
			if err := g.reader(tr); err != nil {
				return err
			}
		}
	}
	if len(seen) != len(examples) {
		return errors.New("missing Go example in builder")
	}
	// Consume the gzip checksum and check anything after the tar end.
	return g.reader(stream)
}

// Exercise the exception with inert data, including the cases where a
// header-only or compressed-byte-only check would give the wrong answer.
func TestExitLayerChecks(t *testing.T) {
	const name = "tree/example"
	example := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("a public example")})
	changed := bytes.Clone(example)
	changed[len(changed)/2] ^= 1
	allowed := map[string][]byte{name: example}
	body := bytes.Repeat([]byte("canary"), 32)
	g := &outputGuard{bodies: [][]byte{body}}
	wrapped := bytes.Join([][]byte{body[:64], body[64:128], body[128:]}, []byte(`\n`))
	for _, tc := range []struct {
		name     string
		paths    []string
		data     []byte
		examples map[string][]byte
		pass     bool
	}{
		{"public", []string{name}, example, allowed, true},
		{"ordinary", []string{"main"}, []byte("hello"), nil, true},
		{"unrelated image", []string{name}, example, nil, false},
		{"changed", []string{name}, changed, allowed, false},
		{"duplicate", []string{name, name}, example, allowed, false},
		{"elsewhere", []string{name, "moved"}, example, allowed, false},
		{"missing", []string{"main"}, []byte("hello"), allowed, false},
		{"project body at allowed path", []string{name}, body, map[string][]byte{name: body}, false},
		{"body across reads", []string{"main"}, append(make([]byte, (128<<10)-12), wrapped...), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw, zipped bytes.Buffer
			w := tar.NewWriter(&raw)
			for _, p := range tc.paths {
				if err := w.WriteHeader(&tar.Header{Name: p, Mode: 0o600, Size: int64(len(tc.data))}); err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write(tc.data); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			z := gzip.NewWriter(&zipped)
			if _, err := z.Write(raw.Bytes()); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			for _, b := range [][]byte{raw.Bytes(), zipped.Bytes()} {
				if err := g.blob(bytes.NewReader(b), true, tc.examples); (err == nil) != tc.pass {
					t.Errorf("layer check: %v, want pass=%v", err, tc.pass)
				}
			}
			if err := g.blob(bytes.NewReader(zipped.Bytes()[:zipped.Len()-3]), true, tc.examples); err == nil {
				t.Error("accepted a truncated layer")
			}
		})
	}
}
