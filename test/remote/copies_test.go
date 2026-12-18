// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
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
			// Move the first member to the end. A missing config or
			// layer must not turn a 404 into a passing digest check.
			b = reorderImage(t, b)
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

func reorderImage(t *testing.T, b []byte) []byte {
	t.Helper()
	var before, after map[string]any
	if err := json.Unmarshal(b, &before); err != nil {
		t.Fatal(err)
	}
	start, end := bytes.IndexByte(b, '{')+1, bytes.LastIndexByte(b, '}')
	dec := json.NewDecoder(bytes.NewReader(b))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var first json.RawMessage
	if err := dec.Decode(&first); err != nil {
		t.Fatal(err)
	}
	comma := int(dec.InputOffset())
	if comma >= end || b[comma] != ',' {
		t.Fatal("expected another member of the image manifest")
	}
	next := bytes.Join([][]byte{b[:start], b[comma+1 : end], {','}, b[start:comma], b[end:]}, nil)
	if json.Unmarshal(next, &after) != nil || !reflect.DeepEqual(before, after) || len(next) != len(b) || bytes.Equal(next, b) {
		t.Fatal("the changed bytes must name the same image graph")
	}
	return next
}

func verifyCopies(t *testing.T, x *exitenv.Exit, clean *exitenv.Machine, home, netd string, echo artifact) {
	m := clean.With()
	m.T = t
	before := exitenv.HomeAndDirs(t, home)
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
			if got := exitenv.ImageGraphReads(requests(), imageGraphPaths(t, echo)); len(got) != 0 {
				t.Errorf("the rewritten manifest fetched the image graph %v before the check-5 refusal:\n%s", got, requests())
			}
		} else {
			_, detail, ok := strings.Cut(r.Out, "step image: fail: ")
			reason, rest, _ := strings.Cut(detail, "\nstep suites: ")
			if !ok || !copyFailure(kind, addr, c, reason) || rest != "not-run: the step image did not pass\n" {
				t.Errorf("the %s copy must fail the image digest check: %s%s", kind, r.Out, r.ErrOut)
			}
		}
		if diff := exitenv.Changed(before, exitenv.HomeAndDirs(t, home)); len(diff) != 0 {
			t.Errorf("verify %s changed %v", kind, diff)
		}
	}
}

// ADR-061 decision 54 distinguishes an engine refusing the pull from
// one holding a different digest. Only the former may omit the second
// digest, and it must report a digest error, not a missing blob.
func copyFailure(kind, addr string, c changedCopy, reason string) bool {
	if !strings.Contains(reason, c.original) {
		return false
	}
	if kind == "image" {
		ref := addr + "/acme/echo@" + c.original
		prefix := "the pull of " + ref + " by the pinned digest " + c.original + ": docker pull " + ref + ": "
		if msg, ok := strings.CutPrefix(reason, prefix); ok {
			msg = strings.ToLower(msg)
			return !strings.Contains(msg, "status code 404") && !strings.Contains(msg, "not found") &&
				(strings.Contains(msg, "digest") || strings.Contains(msg, "checksum")) &&
				(strings.Contains(msg, "mismatch") || strings.Contains(msg, "did not match") ||
					strings.Contains(msg, "does not match") || strings.Contains(msg, "unexpected") || strings.Contains(msg, c.changed))
		}
	}
	return strings.Contains(reason, c.changed)
}

// imageGraphPaths returns the registry paths of the image manifest, its
// config and its layers of a signed layout: what a check-5 refusal of a
// rewritten manifest must not GET.
func imageGraphPaths(t *testing.T, a artifact) []string {
	t.Helper()
	_, image, _ := strings.Cut(a.image, "@")
	paths := []string{"/v2/acme/echo/manifests/" + image}
	found := false
	for _, d := range exitenv.ReadIndex(t, a.signed) {
		if d.Digest.String() != image {
			continue
		}
		found = true
		doc := exitenv.ManifestOf(t, a.signed, d)
		paths = append(paths, "/v2/acme/echo/blobs/"+doc.Config.Digest.String())
		for _, l := range doc.Layers {
			paths = append(paths, "/v2/acme/echo/blobs/"+l.Digest.String())
		}
	}
	if !found || len(paths) < 2 {
		t.Fatalf("the signed layout of %s holds no image graph for %s", a.id, image)
	}
	return paths
}
