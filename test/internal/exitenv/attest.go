// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// DeniedChecks returns the checks that the denials of out name: a clause whose outcome
// is deny, as plugin gate and the gate of dist build print it, and the refusal that
// aiopsctl prints as its error, but no clause that is not evaluated.
func DeniedChecks(out string) []int {
	var got []int
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "not evaluated") || !strings.Contains(l, ": deny") && !strings.HasPrefix(strings.TrimSpace(l), "aiopsctl: ") {
			continue
		}
		for _, mm := range checkRE.FindAllStringSubmatch(l, -1) {
			var n int
			fmt.Sscan(mm[1], &n)
			got = append(got, n)
		}
	}
	slices.Sort(got)
	return slices.Compact(got)
}

var checkRE = regexp.MustCompile(`\bcheck (\d+)\b`)

// Clauses returns the clauses of the gate that out prints, without their reasons, as
// "<check>[ <clause>]: <outcome>", once each, by check: the lines that plugin install
// prints as plugin gate prints them, "check <n>[ <clause>]: <outcome>[: <reason>]", and
// the lines "gate: check <n> <name>: ..." of dist build, whose clause that it does not
// evaluate leads the reason. A line on a row's result, or on the clauses of a later step,
// says nothing more.
func Clauses(out string) []string {
	type clause struct {
		check      int
		name, text string
	}
	var got []clause
	add := func(check, name, outcome string) {
		n, _ := strconv.Atoi(check)
		got = append(got, clause{n, name, strings.TrimSpace(check+" "+name) + ": " + outcome})
	}
	for _, l := range strings.Split(out, "\n") {
		if mm := installRE.FindStringSubmatch(l); mm != nil {
			add(mm[1], mm[2], mm[3])
		} else if mm := buildRE.FindStringSubmatch(l); mm != nil && mm[2] != "not evaluated until a later step" && mm[2] != "not evaluated on row" {
			add(mm[1], mm[3], map[bool]string{true: "pass", false: "not-evaluated"}[mm[2] == "pass"])
		}
	}
	slices.SortStableFunc(got, func(a, b clause) int {
		if a.check != b.check {
			return a.check - b.check
		}
		return strings.Compare(a.name, b.name)
	})
	var texts []string
	for _, c := range got {
		if !slices.Contains(texts, c.text) {
			texts = append(texts, c.text)
		}
	}
	return texts
}

var (
	installRE = regexp.MustCompile(`^check (\d+)(?: ([a-z-]+))?: (pass|deny|not-evaluated)(?:: |$)`)
	buildRE   = regexp.MustCompile(`^gate: check (\d+) [^:]+: (pass$|not evaluated until a later step|not evaluated on row|not evaluated at dist build)(?:: (?:(signed|fake|installed|signer|module|tie): )?)?`)
)

// Passed holds dist build, which r is, to each check of ADR-060 decision 22 that it runs
// on a site: the gate at dist build passes checks 1, 2, 6 and 7 and does not evaluate
// what decision 17 says it does not; the strict-version check, the module table and its
// ids, the package graph, the init deny-list and the licence scan of each binary pass;
// and so do the import boundary and plugin vet of the package of each site module of
// mods, a plugin at the module's root, and its tests, the suites among them.
func Passed(t *testing.T, r Result, mods ...string) {
	t.Helper()
	if got, want := Clauses(r.ErrOut), []string{"1: pass", "2: pass", "3: not-evaluated", "4: not-evaluated", "5: not-evaluated", "6: pass",
		"7: pass", "7 signed: not-evaluated", "8: not-evaluated", "9: not-evaluated", "10: not-evaluated"}; !slices.Equal(got, want) {
		t.Errorf("the gate at dist build printed the clauses %v; want %v", got, want)
	}
	want := []string{"versions: the strict-version check: pass", "manifest: the module table and the ids of its plugins: pass",
		"graph: no fake, sdk/testkit or testdata package: pass", "init: the deny-list scan: pass",
		"licences: the licence scan of aiops: pass", "licences: the licence scan of aiopsctl: pass"}
	for _, m := range mods {
		want = append(want, "boundary: the import boundary and plugin vet of "+m+": pass", "suites: go test "+m+"/...: pass")
	}
	lines := strings.Split(r.ErrOut, "\n")
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("dist build printed no line %q", w)
		}
	}
}

// ArtifactOf returns the artifact of the layout dir, its descriptor and its layers by
// media type.
func ArtifactOf(t *testing.T, dir string) (ocispec.Descriptor, map[string][]byte) {
	t.Helper()
	for _, d := range ReadIndex(t, dir) {
		m := ManifestOf(t, dir, d)
		if m.Subject == nil && m.ArtifactType == "application/vnd.aiops.plugin.v1" {
			layers := map[string][]byte{}
			for _, l := range m.Layers {
				layers[l.MediaType] = Blob(t, dir, l)
			}
			return d, layers
		}
	}
	t.Fatalf("the layout %s holds no artifact", dir)
	return ocispec.Descriptor{}, nil
}

// Statement is what the exit reads of an attestation.
type Statement struct {
	Name, Subject string
	Predicate     struct {
		Definitions map[string]any
		NotRun      []string
	}
}

// AttestationOf returns the attestation of art in the layout dir, from the payload of
// the bundle that plugin sign wrote.
func AttestationOf(t *testing.T, dir string, art ocispec.Descriptor) Statement {
	t.Helper()
	for _, d := range ReadIndex(t, dir) {
		m := ManifestOf(t, dir, d)
		if m.Subject == nil || m.Subject.Digest != art.Digest || m.Annotations[PredicateKey] != AttestationURI {
			continue
		}
		var b struct{ DsseEnvelope struct{ Payload string } }
		if err := json.Unmarshal(Blob(t, dir, m.Layers[0]), &b); err != nil {
			t.Fatal(err)
		}
		payload, err := base64.StdEncoding.DecodeString(b.DsseEnvelope.Payload)
		var raw struct {
			Subject []struct {
				Name   string
				Digest map[string]string
			}
			Predicate struct {
				Definitions map[string]any
				NotRun      []string
			}
		}
		if err == nil {
			err = json.Unmarshal(payload, &raw)
		}
		if err != nil || len(raw.Subject) != 1 {
			t.Fatalf("the attestation of %s: %v\n%s", dir, err, payload)
		}
		return Statement{Name: raw.Subject[0].Name, Subject: raw.Subject[0].Digest["sha256"], Predicate: raw.Predicate}
	}
	t.Fatalf("the layout %s holds no signed attestation of %s", dir, art.Digest)
	return Statement{}
}

// Rewrite copies the unsigned layout from, which plugin pack wrote, into to, with the
// layers of its artifact that edit changes, by media type, and the statement that pack
// recorded naming the new artifact, its definitions changed by defs.
func Rewrite(t *testing.T, from, to string, edit map[string]func([]byte) []byte, defs func(map[string]any)) {
	t.Helper()
	CopyDir(t, from, to)
	art, _ := ArtifactOf(t, to)
	m := ManifestOf(t, to, art)
	for i, l := range m.Layers {
		if f := edit[l.MediaType]; f != nil {
			d := Put(t, to, l.MediaType, f(Blob(t, to, l)))
			d.Annotations = l.Annotations
			m.Layers[i] = d
		}
	}
	newArt := PutManifest(t, to, m, art.Annotations)
	var idx []ocispec.Descriptor
	for _, d := range ReadIndex(t, to) {
		sm := ManifestOf(t, to, d)
		switch {
		case d.Digest == art.Digest:
			idx = append(idx, newArt)
		case sm.Subject != nil && sm.Subject.Digest == art.Digest && sm.ArtifactType == StatementType:
			var st map[string]any
			if err := json.Unmarshal(Blob(t, to, sm.Layers[0]), &st); err != nil {
				t.Fatal(err)
			}
			st["subject"].([]any)[0].(map[string]any)["digest"] = map[string]any{"sha256": newArt.Digest.Encoded()}
			if defs != nil {
				defs(st["predicate"].(map[string]any)["definitions"].(map[string]any))
			}
			b, _ := json.Marshal(st)
			sm.Layers[0] = Put(t, to, StatementType, b)
			sm.Subject = &ocispec.Descriptor{MediaType: newArt.MediaType, Digest: newArt.Digest, Size: newArt.Size, ArtifactType: newArt.ArtifactType}
			idx = append(idx, PutManifest(t, to, sm, d.Annotations))
		default:
			idx = append(idx, d)
		}
	}
	WriteIndex(t, to, idx)
}

// SwapAttestation replaces, in the signed layout dir, the attestation of its artifact
// with the signed attestation of the artifact of the signed layout other, which names
// that other artifact.
func SwapAttestation(t *testing.T, dir, other string) {
	t.Helper()
	art, _ := ArtifactOf(t, dir)
	oart, _ := ArtifactOf(t, other)
	var att ocispec.Manifest
	for _, d := range ReadIndex(t, other) {
		if m := ManifestOf(t, other, d); m.Subject != nil && m.Subject.Digest == oart.Digest && m.Annotations[PredicateKey] == AttestationURI {
			att = m
		}
	}
	if att.Subject == nil {
		t.Fatalf("the layout %s holds no signed attestation", other)
	}
	b := Put(t, dir, BundleType, Blob(t, other, att.Layers[0]))
	att.Layers[0].Digest, att.Layers[0].Size = b.Digest, b.Size
	att.Subject = &ocispec.Descriptor{MediaType: art.MediaType, Digest: art.Digest, Size: art.Size, ArtifactType: art.ArtifactType}
	var idx []ocispec.Descriptor
	for _, d := range ReadIndex(t, dir) {
		if m := ManifestOf(t, dir, d); m.Subject != nil && m.Annotations[PredicateKey] == AttestationURI {
			continue
		}
		idx = append(idx, d)
	}
	WriteIndex(t, dir, append(idx, PutManifest(t, dir, att, nil)))
}

// ImageFiles returns the names of the files of the one layer of the image tagged
// latest in the layout dir.
func ImageFiles(t *testing.T, dir string) map[string]bool {
	t.Helper()
	for _, d := range ReadIndex(t, dir) {
		if d.Annotations[ocispec.AnnotationRefName] != "latest" {
			continue
		}
		m := ManifestOf(t, dir, d)
		if len(m.Layers) != 1 {
			t.Fatalf("the image %s has %d layers: one, on no base layer", d.Digest, len(m.Layers))
		}
		return tarNames(t, Blob(t, dir, m.Layers[0]))
	}
	t.Fatalf("the layout %s holds no image tagged latest", dir)
	return nil
}

// BundleRows returns the rows that the insert items of a bundle insert, read by boot's
// reader of a config, under a key that makes the list a mapping.
func BundleRows(t *testing.T, src []byte) []map[string]any {
	t.Helper()
	tree, err := boot.ParseConfig("bundle.yaml", []byte("items:\n  "+strings.ReplaceAll(string(src), "\n", "\n  ")))
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	items, _ := tree.(map[string]any)["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		ins, _ := m["insert"].([]any)
		for _, r := range ins {
			row, _ := r.(map[string]any)
			rows = append(rows, row)
		}
	}
	return rows
}

// tarNames returns the names of the entries of the tar b, directories without their
// slash.
func tarNames(t *testing.T, b []byte) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	for r := tar.NewReader(bytes.NewReader(b)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names[strings.TrimSuffix(h.Name, "/")] = true
	}
}

// KeyID returns the base64 SHA-256 of the public key in pubFile.
func KeyID(t *testing.T, pubFile string) string {
	t.Helper()
	b, _ := pem.Decode([]byte(Read(t, pubFile)))
	if b == nil {
		t.Fatalf("%s holds no PEM block", pubFile)
	}
	if _, err := x509.ParsePKIXPublicKey(b.Bytes); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// Read returns the contents of p or fails the test.
func Read(t testing.TB, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Write creates the parent directories of p and writes data to it.
func Write(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// JSONEqual compares the JSON encodings of two encodable values.
func JSONEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
