// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// A private read-only copy of the four manifests of G2. Only the fixture
// ever serves inconsistent bytes. The signed layout and the registry used
// by the positive cases remain unchanged.
type changedCopy struct {
	dir, subject, path, original, changed string
}

func copyOfEcho(t *testing.T, dir string, a artifact, kind string) changedCopy {
	t.Helper()
	art, _ := exitenv.ArtifactOf(t, a.signed)
	_, image, _ := strings.Cut(a.image, "@")
	c := changedCopy{dir: dir, subject: art.Digest.String()}
	var refs []ocispec.Descriptor
	write := func(path string, b []byte) { exitenv.Write(t, filepath.Join(dir, path), string(b)) }
	for _, d := range exitenv.ReadIndex(t, a.signed) {
		m := exitenv.ManifestOf(t, a.signed, d)
		if m.Subject != nil && m.Subject.Digest == art.Digest {
			d.ArtifactType = m.ArtifactType
			refs = append(refs, d)
		}
		for _, blob := range append(slices.Clone(m.Layers), m.Config) {
			if blob.Digest == "" {
				continue
			}
			path := "/v2/acme/echo/blobs/" + blob.Digest.String()
			b := exitenv.Blob(t, a.signed, blob)
			if kind == "layer" && d.Digest == art.Digest && blob.MediaType == imageLayer {
				c.path, c.original = path, blob.Digest.String()
				b[len(b)/2] ^= 1
				c.changed = fmt.Sprintf("sha256:%x", sha256.Sum256(b))
			}
			write(path, b)
		}
		b := exitenv.Blob(t, a.signed, d)
		path := "/v2/acme/echo/manifests/" + d.Digest.String()
		switch {
		case kind == "manifest" && d.Digest == art.Digest:
			// Another valid digest, but neither signature names it.
			b = append(b, '\n')
			c.original, c.changed = c.subject, fmt.Sprintf("sha256:%x", sha256.Sum256(b))
			c.subject = c.changed
			path, c.path = "/v2/acme/echo/manifests/"+c.subject, "/v2/acme/echo/referrers/"+c.subject
		case kind == "image" && d.Digest.String() == image:
			// Change a single hex digit in the image manifest without
			// changing its length or making it invalid JSON.
			i := bytes.Index(b, []byte(m.Config.Digest.Encoded()))
			if i < 0 {
				t.Fatal("the image manifest does not name its config")
			}
			if b[i] == '0' {
				b[i] = '1'
			} else {
				b[i] = '0'
			}
			c.path, c.original, c.changed = path, image, fmt.Sprintf("sha256:%x", sha256.Sum256(b))
		}
		write(path, b)
	}
	if a.id != "acme/echo" || len(refs) != 2 || c.path == "" || c.original == c.changed {
		t.Fatalf("incomplete %s copy: %+v, %d referrers", kind, c, len(refs))
	}
	if kind == "manifest" {
		refs = []ocispec.Descriptor{}
	}
	index := ocispec.Index{MediaType: ocispec.MediaTypeImageIndex, Manifests: refs}
	index.SchemaVersion = 2
	b, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	write("/v2/acme/echo/referrers/"+c.subject, b)
	return c
}

func verifyCopies(t *testing.T, x *exitenv.Exit, clean *exitenv.Machine, home, netd string, echo artifact) {
	m := clean.With()
	m.T = t
	before := exitenv.Tree(t, exitenv.HomeKeeps(home), home)
	for _, kind := range []string{"manifest", "layer", "image"} {
		c := copyOfEcho(t, filepath.Join(x.Root, "copies", kind), echo, kind)
		addr, requests := m.Copies(netd, kind, c.dir)
		r := m.Run("", "aiopsctl", "plugin", "verify", "oci://"+addr+"/acme/echo@"+c.subject)
		if r.Code != 1 || !slices.Contains(strings.Split(requests(), "\n"), "GET "+c.path) {
			t.Fatalf("verify %s: exit %d, expected a fetch of %s: %s%s\n%s", kind, r.Code, c.path, r.Out, r.ErrOut, requests())
		}
		if kind == "manifest" {
			if r.Out != "" || !slices.Equal(exitenv.DeniedChecks(r.ErrOut), []int{5}) || !strings.Contains(r.ErrOut, c.changed) {
				t.Errorf("the rewritten manifest must fail check 5 before any step: %s%s", r.Out, r.ErrOut)
			}
		} else {
			_, detail, ok := strings.Cut(r.Out, "step image: fail: ")
			line, _, _ := strings.Cut(detail, "\n")
			if !ok || !strings.Contains(line, c.original) || !strings.Contains(line, c.changed) ||
				!strings.Contains(r.Out, "step suites: not-run: the step image did not pass\n") {
				t.Errorf("the %s copy must fail at image and name %s and %s: %s%s", kind, c.original, c.changed, r.Out, r.ErrOut)
			}
		}
		if diff := exitenv.Changed(before, exitenv.Tree(t, exitenv.HomeKeeps(home), home)); len(diff) != 0 {
			t.Errorf("verify %s changed %v", kind, diff)
		}
	}
}
