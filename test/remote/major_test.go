// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

const majorID = "acme/echo-major7"

// Keep the Go module path and entrypoint of G1. Only the id of the plugin
// changes, not the import of the implementation under internal/echo.
func majorSource(t *testing.T, from, dir string) {
	t.Helper()
	exitenv.CopyDir(t, from, dir)
	for name, edit := range map[string][2]string{
		"plugin.go":   {`const ID = "acme/echo"`, `const ID = "acme/echo-major7"`},
		"plugin.yaml": {"id: acme/echo\n", "id: " + majorID + "\n"},
		"bundle.yaml": {"plugin: acme/echo,", "plugin: " + majorID + ","},
		"go.mod":      {" " + version, " " + secondVersion},
	} {
		p := filepath.Join(dir, name)
		data := exitenv.Read(t, p)
		if !strings.Contains(data, edit[0]) {
			t.Fatalf("%s has no %q", name, edit[0])
		}
		exitenv.Write(t, p, strings.ReplaceAll(data, edit[0], edit[1]))
	}
}

// D1 builds one static main, just as the author's build does. It cannot
// use plugin pack: the distribution correctly denies this protocol major.
func majorImage(t *testing.T, author *exitenv.Machine, goDir string) (dir, image string) {
	t.Helper()
	m := author.With()
	m.T = t
	dir, image = filepath.Join(m.Work, "echo-major7"), filepath.Join(m.Root, "major-image")
	majorSource(t, goDir, dir)
	m.Must(dir, "go", "mod", "tidy")
	m.Run(dir, "aiopsctl", "plugin", "check", "--write")
	data := exitenv.Read(t, filepath.Join(dir, "plugin.yaml"))
	pm, err := boot.ReadManifest("plugin.yaml", []byte(data), boot.ManifestStrict)
	if err != nil || pm.ID != majorID || !slices.Equal(pm.Requires.RemoteProtocol, []int{7}) || pm.Entrypoint != "./echo" {
		t.Fatalf("the copy did not generate a major-7 manifest: %v\n%s", err, data)
	}
	ctx := filepath.Join(m.Root, "major-context")
	exitenv.CopyDir(t, dir, ctx)
	m.With("CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOFLAGS=-trimpath").Must(dir, "go", "build", "-trimpath", "-tags=grpcnotrace", "-o", filepath.Join(ctx, "echo"), "./cmd/echo")
	m.Must(dir, "docker", "buildx", "build", "--platform", "linux/amd64", "--provenance=false", "-f", filepath.Join(ctx, "Containerfile"),
		"--output", "type=oci,tar=false,dest="+image, ctx)
	return dir, image
}

// majorLayout derives a test-only artifact and statement from the unsigned
// G2 layout. D2 reuses the actual image of D1, not another build of it.
func majorLayout(t *testing.T, echo artifact, src, image, out string, major int) (string, string) {
	t.Helper()
	idx := exitenv.ReadIndex(t, image)
	if len(idx) != 1 || idx[0].MediaType != ocispec.MediaTypeImageManifest {
		t.Fatalf("expected one image manifest, got %v", idx)
	}
	img := idx[0]
	built := exitenv.ManifestOf(t, image, img)
	if len(built.Layers) != 1 {
		t.Fatalf("the major-7 main must have a single layer: %v", built.Layers)
	}
	exitenv.CopyDir(t, echo.unsigned, out)
	for _, d := range []ocispec.Descriptor{img, built.Config, built.Layers[0]} {
		if got := exitenv.Put(t, out, d.MediaType, exitenv.Blob(t, image, d)); got.Digest != d.Digest || got.Size != d.Size {
			t.Fatalf("the image blob does not match %s", d.Digest)
		}
	}
	img.Annotations = map[string]string{ocispec.AnnotationRefName: "image-" + img.Digest.Encoded()}
	old, layers := exitenv.ArtifactOf(t, out)
	art := exitenv.ManifestOf(t, out, old)
	manifest := exitenv.Read(t, filepath.Join(src, "plugin.yaml"))
	if major == 0 {
		manifest = strings.Replace(manifest, "remoteProtocol: [7]", "remoteProtocol: [0]", 1)
	}
	pm, err := boot.ReadManifest("plugin.yaml", []byte(manifest), boot.ManifestStrict)
	if err != nil || pm.ID != majorID || !slices.Equal(pm.Requires.RemoteProtocol, []int{major}) {
		t.Fatalf("invalid copy for major %d: %v", major, err)
	}
	layers[exitenv.LayerManifest] = []byte(manifest)
	layers[exitenv.LayerBundle] = []byte(exitenv.Read(t, filepath.Join(src, "bundle.yaml")))
	layers[imageLayer] = fmt.Appendf(nil, `{"mediaType":%q,"digest":%q,"size":%d}`, img.MediaType, img.Digest, img.Size)
	layers[exitenv.LayerSBOM] = majorSBOM(t, layers[exitenv.LayerSBOM], img, built)
	checkSBOM(t, layers[exitenv.LayerSBOM], layers[exitenv.LayerFixtures], pm, img, built)
	for i, d := range art.Layers {
		next := exitenv.Put(t, out, d.MediaType, layers[d.MediaType])
		next.Annotations = d.Annotations
		if d.MediaType == imageLayer {
			next.Annotations["aiops.plugin.image.digest"] = img.Digest.String()
		}
		art.Layers[i] = next
	}
	subject := exitenv.PutManifest(t, out, art, old.Annotations)
	for _, d := range exitenv.ReadIndex(t, out) {
		m := exitenv.ManifestOf(t, out, d)
		if m.ArtifactType != exitenv.StatementType || m.Subject == nil || m.Subject.Digest != old.Digest {
			continue
		}
		b := exitenv.Blob(t, out, m.Layers[0])
		b = bytes.Replace(b, []byte(old.Digest.Encoded()), []byte(subject.Digest.Encoded()), 1)
		b = bytes.Replace(b, []byte(echo.id+"@0.1.0"), []byte(majorID+"@0.1.0"), 1)
		if st, err := boot.ReadAttestation("statement", b); err != nil || st.Digest != subject.Digest.String() || st.Name != majorID+"@0.1.0" {
			t.Fatalf("the statement does not name the new subject: %v", err)
		}
		m.Layers[0] = exitenv.Put(t, out, exitenv.StatementType, b)
		m.Subject = &ocispec.Descriptor{MediaType: subject.MediaType, Digest: subject.Digest, Size: subject.Size, ArtifactType: subject.ArtifactType}
		statement := exitenv.PutManifest(t, out, m, d.Annotations)
		exitenv.WriteIndex(t, out, []ocispec.Descriptor{img, subject, statement})
		return subject.Digest.String(), img.Digest.String()
	}
	t.Fatal("the G2 layout has no unsigned statement")
	return "", ""
}

// The package checksum names the image. The two files describe its config
// and layer, not the contents of the plugin's filesystem.
func majorSBOM(t *testing.T, b []byte, img ocispec.Descriptor, m ocispec.Manifest) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(bytes.ReplaceAll(b, []byte("acme/echo"), []byte(majorID)), &doc); err != nil {
		t.Fatal(err)
	}
	checks := func(d ocispec.Descriptor) []map[string]string {
		return []map[string]string{{"algorithm": "SHA256", "checksumValue": d.Digest.Encoded()}}
	}
	pkg := doc["packages"].([]any)[0].(map[string]any)
	pkg["checksums"] = checks(img)
	pkg["comment"] = "the plugin image " + img.Digest.String() + "; the declared licence is what the publisher declares for the plugin's own code"
	for i, d := range []ocispec.Descriptor{m.Config, m.Layers[0]} {
		file := doc["files"].([]any)[i].(map[string]any)
		file["fileName"], file["checksums"] = "./image/"+d.Digest.Encoded(), checks(d)
		file["comment"] = fmt.Sprintf("%s, %d bytes", d.MediaType, d.Size)
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func publishMajor(t *testing.T, x *exitenv.Exit, author *exitenv.Machine, echo artifact, src, image string, major int) artifact {
	m := author.With()
	m.T = t
	out := filepath.Join(m.Root, "layouts", fmt.Sprintf("declared-%d", major))
	digest, pin := majorLayout(t, echo, src, image, out, major)
	m.Must(src, "aiopsctl", "plugin", "sign", "--key", filepath.Join(m.Work, "author.key"), "--out", out)
	// G5-D21 deliberately keeps G2's predicate in these synthetic
	// negative fixtures. It is not evidence of a suite run at major 7.
	if subject, imageDigest := checkSignedLayout(t, x, out, majorID, "echoers", major); subject != digest || imageDigest != pin {
		t.Fatalf("the signed copy does not name %s at %s", majorID, digest)
	}
	repo := x.Reg + "/" + majorID
	spec := strings.TrimSpace(m.Must(src, "aiopsctl", "plugin", "push", repo, "--out", out).Out)
	if spec != "oci://"+repo+"@"+digest {
		t.Fatalf("unexpected spec of the major-%d copy: %s", major, spec)
	}
	return artifact{id: majorID, key: echo.key, signed: out, spec: spec, image: repo + "@" + pin}
}

func denyMajor(t *testing.T, x *exitenv.Exit, clean *exitenv.Machine, home string, a artifact) {
	m := clean.With()
	m.T = t
	for _, args := range [][]string{{"gate", a.spec, "--against", x.Signed}, {"install", a.spec, "--profile", "dev"}} {
		before := exitenv.HomeAndDirs(t, home)
		r := m.Run("", append([]string{"aiopsctl", "plugin"}, args...)...)
		if r.Code != 1 || !slices.Equal(exitenv.DeniedChecks(r.Out+r.ErrOut), []int{3}) {
			t.Errorf("%s: expected denial by check 3 alone: %d, %s%s", args[0], r.Code, r.Out, r.ErrOut)
		}
		if diff := exitenv.Changed(before, exitenv.HomeAndDirs(t, home)); len(diff) != 0 {
			t.Errorf("%s of the incompatible copy changed %v", args[0], diff)
		}
	}
}

func denyHandshake(t *testing.T, clean *exitenv.Machine, home string, server process, a artifact) {
	m := clean.With()
	m.T = t
	m.Must("", "aiopsctl", "plugin", "install", a.spec, "--profile", "dev")
	unit := checkUnit(t, home, a)
	m.Must("", "aiopsctl", "plugin", "start", a.id)
	instance := inspectProcess(t, m, unit)
	if instance.Image != a.image {
		t.Fatalf("the running copy has image %s, want %s", instance.Image, a.image)
	}
	checkMembers(t, m, unit, instance, server)
	const reason = "gate check 3: no common major: the kernel speaks [0], the plugin [7]"
	rolledBack(t, m, home, "echo-major7:echo", "FAILED", reason)
	// There is no session at all. Check the transport's close on the
	// receiving side, after the incompatible Hello, with both processes live.
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		r := m.Must("", "docker", "logs", instance.ID)
		_, after, found := strings.Cut(r.Out+r.ErrOut, "no common major")
		if found && strings.Contains(after, "the connection ended after incompatible majors") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the incompatible connection was not observed to end")
		}
	}
	var instanceLog, kernelLog string
	for _, p := range []process{server, instance} {
		p.unchanged(t, m)
		r := m.Must("", "docker", "logs", p.ID)
		if p == instance {
			instanceLog = r.Out + r.ErrOut
		} else {
			kernelLog = r.Out + r.ErrOut
		}
		found := false
		for line := range strings.Lines(r.Out + r.ErrOut) {
			if strings.Contains(line, "no common major") && strings.Contains(line, "[0]") && strings.Contains(line, "[7]") &&
				(p == instance || strings.Contains(line, majorID)) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s did not log the incompatible lists [0] and [7]", p.ID)
		}
	}
	if err := exitenv.CheckNoSessionOpened(instanceLog, kernelLog); err != nil {
		t.Errorf("D2 opened a session stream: %v", err)
	}
}
