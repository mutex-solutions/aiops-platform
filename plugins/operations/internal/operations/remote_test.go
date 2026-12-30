// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/layers"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The artifact of remote code (ADR-047 decisions 23 to 26 and 47): plugin pack builds
// the plugin image through the toolbox's Image and writes the image layer, its
// annotation, the image in the layout under image-<hex> and the SBOM of the image;
// plugin push sends the image before the artifact; plugin inspect prints the image
// reference with no image fetched; and install holds the layer to its closed form.

const remoteManifest = `manifestVersion: "1.0"
id: acme/echo-remote
version: 0.1.0
title: Acme remote echoer
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./echo-remote
requires: {definitions: {echoers: ["0.2"]}}
`

// remotePlugin is the plugin directory of remote code of these tests, by path.
var remotePlugin = map[string]string{
	"plugin.yaml":   remoteManifest,
	"bundle.yaml":   "- insert: [{id: echo, plugin: acme/echo-remote, enabled: false}]\n",
	"Containerfile": "FROM scratch\nCOPY echo-remote /echo-remote\nWORKDIR /\n",
}

func remoteSummary() launch.ManifestSummary {
	return launch.ManifestSummary{ID: "acme/echo-remote", Version: "0.1.0", Runtimes: []string{"remote"}, Registers: []string{"echoers"},
		Definitions: map[string][]string{"echoers": {"0.2"}}, Entrypoint: "./echo-remote"}
}

// remoteBox is installBox whose Image writes a plugin image of the directory into the
// layout asked, as the build of the container runtime exports it, or answers imageErr;
// it keeps each request of Image and of Suite. ReadManifest answers the summary of remote
// code under the id that plugin.yaml names; Shipped holds the profiles dev, ops and cli;
// Release carries releaseKey as the release key of the binary; and with runtimes the gate
// denies check 10 at plugin install where the statement names no runtime remote, as
// boot's gate does (ADR-020 decision 42).
type remoteBox struct {
	installBox
	imageErr   error
	releaseKey []byte
	runtimes   bool
	mu         sync.Mutex
	images     []launch.ImageRequest
	suites     []launch.SuiteRequest
}

func (b *remoteBox) ReadManifest(ctx context.Context, q launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	sum, ds, err := b.packBox.ReadManifest(ctx, q)
	f, _ := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml"))
	if m := regexp.MustCompile(`(?m)^id: (\S+)$`).FindSubmatch(f); m != nil {
		sum.ID = string(m[1])
	}
	return sum, ds, err
}

func (*remoteBox) ParseConfig(context.Context, []byte, bool) (any, error) {
	return nil, launch.ErrNotCarried
}

func (*remoteBox) Shipped(context.Context) (map[string][]byte, error) {
	return map[string][]byte{"profiles/dev/profile.yaml": []byte("bundles: [aiops-core]\n"), "profiles/ops/profile.yaml": []byte("bundles: [aiops-core]\n"),
		"profiles/cli/profile.yaml": []byte("bundles: [aiops-core, aiops-cli]\n")}, nil
}

func (b *remoteBox) Release(ctx context.Context, against string) (launch.Release, error) {
	r, err := b.packBox.Release(ctx, against)
	r.Key = b.releaseKey
	return r, err
}

func (b *remoteBox) Gate(ctx context.Context, q launch.GateRequest) (launch.Verdict, error) {
	v, err := b.packBox.Gate(ctx, q)
	if b.runtimes && q.Entry == "plugin install" && !strings.Contains(string(q.Attestation), `"runtimes":["remote"]`) {
		v.Clauses = append(v.Clauses, launch.Clause{Check: 10, Outcome: launch.OutcomeDeny, Reason: "the statement names no runtime remote"})
	}
	return v, err
}

func newRemoteBox() *remoteBox {
	echoers := launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"}}}}
	return &remoteBox{installBox: installBox{&packBox{sum: remoteSummary(), suite: &echoers}}}
}

func (b *remoteBox) Image(_ context.Context, q launch.ImageRequest) (launch.ImageLayout, error) {
	b.mu.Lock()
	b.images = append(b.images, q)
	b.mu.Unlock()
	if b.imageErr != nil {
		return launch.ImageLayout{}, b.imageErr
	}
	return testImage(q.Out, q.Dir)
}

func (b *remoteBox) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	b.mu.Lock()
	b.suites = append(b.suites, q)
	b.mu.Unlock()
	return b.packBox.Suite(ctx, q)
}

// testImage writes into the layout dir the image of the plugin directory plugin, one image
// manifest with a config and one layer that names the directory, and returns it.
func testImage(dir, plugin string) (launch.ImageLayout, error) {
	blobs := filepath.Join(dir, "blobs", "sha256")
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		return launch.ImageLayout{}, err
	}
	put := func(mediaType string, b []byte) ocispec.Descriptor {
		d := content.NewDescriptorFromBytes(mediaType, b)
		_ = os.WriteFile(filepath.Join(blobs, d.Digest.Encoded()), b, 0o644)
		return d
	}
	m := ocispec.Manifest{MediaType: ocispec.MediaTypeImageManifest, Config: put(ocispec.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`)),
		Layers: []ocispec.Descriptor{put(ocispec.MediaTypeImageLayerGzip, []byte("the layer of "+plugin))}}
	m.SchemaVersion = 2
	raw, _ := json.Marshal(m)
	d := put(ocispec.MediaTypeImageManifest, raw)
	index, _ := json.Marshal(ocispec.Index{Versioned: m.Versioned, MediaType: ocispec.MediaTypeImageIndex, Manifests: []ocispec.Descriptor{d}})
	err := errors.Join(os.WriteFile(filepath.Join(dir, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644),
		os.WriteFile(filepath.Join(dir, "index.json"), index, 0o644))
	return launch.ImageLayout{Layout: dir, Digest: d.Digest.String(), Platform: "linux/amd64"}, err
}

// packRemote packs remotePlugin with l into a new layout and returns it.
func packRemote(t *testing.T, l Library) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := l.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, remotePlugin), Out: out}); err != nil {
		t.Fatalf("Pack of remote code: %v", err)
	}
	return out
}

// imageOfLayout returns the manifest of the image that index.json of the layout out names
// under image-<hex>, with its descriptor.
func imageOfLayout(t *testing.T, out string) (ocispec.Descriptor, ocispec.Manifest) {
	t.Helper()
	var index ocispec.Index
	b, err := os.ReadFile(filepath.Join(out, "index.json"))
	if err == nil {
		err = json.Unmarshal(b, &index)
	}
	for _, d := range index.Manifests {
		if d.Annotations[ocispec.AnnotationRefName] == "image-"+d.Digest.Encoded() {
			var m ocispec.Manifest
			raw, rerr := os.ReadFile(filepath.Join(out, "blobs", "sha256", d.Digest.Encoded()))
			if err = errors.Join(err, rerr, json.Unmarshal(raw, &m)); err == nil {
				return d, m
			}
		}
	}
	t.Fatalf("index.json of %s names no image under image-<hex>: %s, %v", out, b, err)
	return ocispec.Descriptor{}, ocispec.Manifest{}
}

// Pack of remote code builds its image through Image, from the plugin directory into a
// layout of its own, and writes after plugin.yaml and the bundle the layer image.json,
// exactly the media type, the digest and the size of the image manifest, with the
// annotation aiops.plugin.image.digest; the SBOM lists the image as the package and its
// config and layer as files; index.json names the image under image-<hex>, with its
// blobs in the layout; and the statement names the runtime remote, in which step 5 ran.
func TestPackOfRemoteCode(t *testing.T) {
	t.Run("pack", func(t *testing.T) {
		b := newRemoteBox()
		out := packRemote(t, Library{Box: b})
		desc, m, blob := layout(t, out)
		img, im := imageOfLayout(t, out)
		var types []string
		for _, l := range m.Layers {
			types = append(types, l.MediaType)
		}
		if want := []string{layerManifest, layerBundle, "application/vnd.aiops.plugin.image.v1+json", layerSBOM}; !slices.Equal(types, want) {
			t.Fatalf("the layers of remote code are %q; want %q", types, want)
		}
		l := m.Layers[2]
		want := fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":%d}`, img.Digest, img.Size)
		if got := string(blob(l)); got != want || l.Annotations["aiops.plugin.image.digest"] != img.Digest.String() || l.Annotations[ocispec.AnnotationTitle] != "image.json" {
			t.Errorf("image.json is %s with %v; want %s with the annotation of %s", got, l.Annotations, want, img.Digest)
		}
		for _, d := range append([]ocispec.Descriptor{im.Config}, im.Layers...) {
			blob(d)
		}
		var sbom struct {
			Packages []struct {
				Name, LicenseDeclared, LicenseConcluded, Comment string
				Checksums                                        []struct{ Algorithm, ChecksumValue string }
			}
			Files []struct {
				FileName, LicenseConcluded, Comment string
				Checksums                           []struct{ Algorithm, ChecksumValue string }
			}
		}
		if err := json.Unmarshal(blob(m.Layers[3]), &sbom); err != nil || len(sbom.Packages) != 1 || len(sbom.Files) != 2 {
			t.Fatalf("the SBOM of remote code: %+v, %v; want the image as its one package with two files", sbom, err)
		}
		p := sbom.Packages[0]
		if p.Name != "acme/echo-remote" || p.LicenseDeclared != "Apache-2.0" || p.LicenseConcluded != layers.NoAssertion || len(p.Checksums) != 1 ||
			"sha256:"+p.Checksums[0].ChecksumValue != img.Digest.String() || !strings.Contains(p.Comment, "publisher declares") {
			t.Errorf("the package of the SBOM is %+v; want the image by its digest under the declared licence", p)
		}
		for i, d := range append([]ocispec.Descriptor{im.Config}, im.Layers...) {
			if f := sbom.Files[i]; "sha256:"+f.Checksums[0].ChecksumValue != d.Digest.String() || f.LicenseConcluded != layers.NoAssertion || !strings.Contains(f.Comment, fmt.Sprintf("%d bytes", d.Size)) {
				t.Errorf("the SBOM lists %+v; want %s with its size %d", f, d.Digest, d.Size)
			}
		}
		if len(b.images) != 1 || b.images[0].Dir == "" || strings.HasPrefix(b.images[0].Out, b.images[0].Dir) {
			t.Errorf("Image was asked %+v; want one build of the plugin directory into a layout outside it", b.images)
		} else if _, err := os.Stat(b.images[0].Out); !os.IsNotExist(err) {
			t.Errorf("the layout of the build %s is left: %v", b.images[0].Out, err)
		}
		sts := layoutReferrers(t, out, desc, "application/vnd.in-toto+json")
		var st struct{ Predicate struct{ Runtimes []string } }
		if len(sts) != 1 || json.Unmarshal(blob(sts[0].Layers[0]), &st) != nil || !slices.Equal(st.Predicate.Runtimes, []string{"remote"}) {
			t.Errorf("the statement names the runtimes %q; want [remote]", st.Predicate.Runtimes)
		}
		if i := slices.IndexFunc(b.suites, func(q launch.SuiteRequest) bool { return len(q.Definitions) > 0 }); i < 0 || b.suites[i].Runtime != "remote" {
			t.Errorf("step 5 ran %+v; want the suites in the runtime remote", b.suites)
		}
	})
	t.Run("no Containerfile", func(t *testing.T) {
		files := map[string]string{"plugin.yaml": remotePlugin["plugin.yaml"], "bundle.yaml": remotePlugin["bundle.yaml"]}
		out := filepath.Join(t.TempDir(), "artifact")
		b := newRemoteBox()
		_, err := Library{Box: b}.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, files), Out: out})
		if _, serr := os.Stat(out); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "Containerfile") || len(b.images) != 0 || !os.IsNotExist(serr) {
			t.Errorf("Pack of remote code with no Containerfile: %v; want a refusal naming it, no build and no layout", err)
		}
	})
	t.Run("no runtime", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "artifact")
		b := newRemoteBox()
		b.imageErr = fmt.Errorf("%w: docker: exec: \"docker\": executable file not found in $PATH", launch.ErrNoRuntime)
		_, err := Library{Box: b}.Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, remotePlugin), Out: out})
		if _, serr := os.Stat(out); !errors.Is(err, launch.ErrNoRuntime) || !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "docker") || !os.IsNotExist(serr) {
			t.Errorf("Pack of remote code with no container runtime: %v; want a refusal that matches ErrNoRuntime and names what lacks, and no layout", err)
		}
	})
}

// Push sends the image manifest and its blobs, tagged image-<hex>, then the artifact,
// then its referrers, into one repository; inspect prints the image reference by digest
// from the annotation, the repository of the spec with the digest, or the digest alone
// for a local path, and fetches neither image.json nor the image.
func TestPushAndInspectOfRemoteCode(t *testing.T) {
	t.Run("push", func(t *testing.T) {
		l := Library{Box: newRemoteBox()}
		out := packRemote(t, l)
		img, _ := imageOfLayout(t, out)
		art, _, _ := layout(t, out)
		reg := ocitest.New(t, ocitest.Options{})
		p, err := l.Push(t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: reg.Host + "/echo-remote"})
		if err != nil || p.Spec != "oci://"+reg.Host+"/echo-remote@"+art.Digest.String() {
			t.Fatalf("Push = %+v, %v", p, err)
		}
		raw, _ := os.ReadFile(filepath.Join(out, "blobs", "sha256", img.Digest.Encoded()))
		if got, ok := reg.Fetch("echo-remote", "image-"+img.Digest.Encoded()); !ok || !bytes.Equal(got, raw) {
			t.Errorf("the registry holds under image-%s %d bytes; want the image manifest", img.Digest.Encoded(), len(got))
		}
		image, artifact, referrer := -1, -1, -1
		for i, r := range reg.Requests() {
			ref, ok := strings.CutPrefix(r, "PUT /v2/echo-remote/manifests/")
			switch {
			case !ok:
			case ref == img.Digest.String() || ref == "image-"+img.Digest.Encoded():
				image = cmpFirst(image, i)
			case ref == art.Digest.String() || ref == "0.1.0":
				artifact = cmpFirst(artifact, i)
			default:
				referrer = cmpFirst(referrer, i)
			}
		}
		if image < 0 || artifact < image || referrer < artifact {
			t.Errorf("the push put the image at %d, the artifact at %d and a referrer at %d of %q; want them in that order", image, artifact, referrer, reg.Requests())
		}
	})
	t.Run("inspect", func(t *testing.T) {
		l := Library{Box: newRemoteBox()}
		out := packRemote(t, l)
		img, _ := imageOfLayout(t, out)
		_, m, _ := layout(t, out)
		reg := ocitest.New(t, ocitest.Options{})
		p, err := l.Push(t.Context(), def.PushRequest{Caller: caller(), Out: out, Registry: reg.Host + "/echo-remote"})
		if err != nil {
			t.Fatal(err)
		}
		pushed := len(reg.Requests())
		in, err := l.Inspect(t.Context(), def.SpecRequest{Caller: caller(), Spec: p.Spec})
		if err != nil || in.Image != reg.Host+"/echo-remote@"+img.Digest.String() || !slices.Equal(in.Runtimes, []string{"remote"}) {
			t.Errorf("inspect %s = %+v, %v; want the image %s/echo-remote@%s", p.Spec, in, err, reg.Host, img.Digest)
		}
		for _, r := range reg.Requests()[pushed:] {
			if strings.Contains(r, img.Digest.Encoded()) || strings.Contains(r, m.Layers[2].Digest.Encoded()) {
				t.Errorf("inspect fetched %s, of the image or image.json", r)
			}
		}
		if in, err := l.Inspect(t.Context(), def.SpecRequest{Caller: caller(), Spec: out}); err != nil || in.Image != img.Digest.String() {
			t.Errorf("inspect of the layout %s = %+v, %v; want the digest %s alone", out, in, err, img.Digest)
		}
	})
}

func cmpFirst(have, i int) int {
	if have >= 0 {
		return have
	}
	return i
}

// plugin gate --against reads a local path of remote code as it reads any other
// (ADR-047 decision 42).
func TestGateOfRemoteCodeOnALocalPath(t *testing.T) {
	t.Run("gate on a local path", func(t *testing.T) {
		b := newRemoteBox()
		l := Library{Box: b}
		out := packRemote(t, l)
		against := filepath.Join(t.TempDir(), "distribution.yaml")
		if err := os.WriteFile(against, []byte("distVersion: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := l.Gate(t.Context(), def.GateRequest{Caller: caller(), Spec: out, Against: against})
		if q := b.gates[len(b.gates)-1]; err != nil || q.Entry != "plugin gate --against" || string(q.Manifest) != remoteManifest {
			t.Errorf("plugin gate --against on the layout of remote code: %v, the gate asked %+v", err, q)
		}
	})
}

// handRemote writes the layout of an artifact of acme/echo-remote whose plugin.yaml lists
// runtimes, with plugin.yaml, the bundle and the layers given, the statement that pack
// records naming its digest and those runtimes, signed with a new key that trust.yaml of
// home lists for acme/* and those runtimes: a layout that plugin pack would not write.
func handRemote(t *testing.T, l Library, home string, runtimes []string, layers ...blob) string {
	t.Helper()
	manifest := strings.Replace(remoteManifest, "runtimes: [remote]", "runtimes: ["+strings.Join(runtimes, ", ")+"]", 1)
	if !slices.Contains(runtimes, "remote") {
		manifest = strings.Replace(manifest, "entrypoint: ./echo-remote\n", "", 1)
	}
	layers = append([]blob{{layerManifest, []byte(manifest), title("plugin.yaml")}, {layerBundle, []byte(remotePlugin["bundle.yaml"]), title("bundle.yaml")}}, layers...)
	out := filepath.Join(t.TempDir(), "artifact")
	d, raw, err := manifestOf(artifactType, nil, nil, layers)
	if err == nil {
		err = writeLayout(t.Context(), out, d, raw, layers, "0.1.0", def.Statement("acme/echo-remote", "0.1.0", d.Digest.Encoded(), nil, nil, nil, runtimes...), nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	prefix := generate(t, t.TempDir(), "author")
	if _, err := l.AddTrust(t.Context(), def.TrustRequest{Caller: caller(), Home: home, KeyFile: prefix + ".pub", IDs: []string{"acme/*"}, Runtimes: runtimes}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Sign(t.Context(), def.SignRequest{Caller: caller(), Out: out, Key: prefix + ".key"}); err != nil {
		t.Fatal(err)
	}
	return out
}

// imageLayer is the layer image.json with body and the annotation aiops.plugin.image.digest
// set to annotation.
func imageLayer(body, annotation string) blob {
	return blob{"application/vnd.aiops.plugin.image.v1+json", []byte(body), map[string]string{ocispec.AnnotationTitle: "image.json", "aiops.plugin.image.digest": annotation}}
}

// Install refuses, before it writes anything, an artifact that lists remote and has no
// image layer, one that has the layer and does not list remote, a layer that is not the
// closed form of three members, and an annotation that differs from the layer (ADR-047
// decision 23).
func TestInstallHoldsTheImageLayerToItsForm(t *testing.T) {
	t.Parallel()
	d := "sha256:" + strings.Repeat("ab", 32)
	good := fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":1244}`, d)
	for _, c := range []struct {
		name     string
		runtimes []string
		layers   []blob
		want     string
	}{
		{"no image layer", []string{"remote"}, nil, "image.json"},
		{"an image layer of a pack", nil, []blob{imageLayer(good, d)}, "image.json"},
		{"a fourth member", []string{"remote"}, []blob{imageLayer(strings.Replace(good, `"size"`, `"urls":[],"size"`, 1), d)}, "image.json"},
		{"another media type", []string{"remote"}, []blob{imageLayer(strings.Replace(good, "image.manifest", "image.index", 1), d)}, "image.json"},
		{"another annotation", []string{"remote"}, []blob{imageLayer(good, "sha256:"+strings.Repeat("cd", 32))}, "aiops.plugin.image.digest"},
		{"a closing brace after the object", []string{"remote"}, []blob{imageLayer(good+"}", d)}, "image.json"},
		{"a closing bracket after the object", []string{"remote"}, []blob{imageLayer(good+"]]}", d)}, "image.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := Library{Box: newRemoteBox(), LockWait: time.Second}
			home := filepath.Join(t.TempDir(), "home")
			out := handRemote(t, l, home, c.runtimes, c.layers...)
			_, err := l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: out})
			if _, serr := os.Stat(filepath.Join(home, "bundles", "acme")); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), c.want) || !os.IsNotExist(serr) {
				t.Errorf("%s: %v; want a refusal naming %s, and nothing written", c.name, err, c.want)
			}
		})
	}
}

// The endpoint table of the home is one JSON object (ADR-047 decision 29), and the
// sidecars-static provider refuses trailing data after it: readTable refuses it too
// (s2b report §4 (bx) O9).
func TestReadTableRefusesTrailingData(t *testing.T) {
	for _, data := range []string{
		`{"tableVersion":1,"endpoints":[]} trailing`,
		`{"tableVersion":1,"endpoints":[]}{"tableVersion":1,"endpoints":[]}`,
	} {
		dir := t.TempDir()
		if err := errors.Join(os.MkdirAll(filepath.Join(dir, "remote"), 0o700), os.WriteFile(filepath.Join(dir, "remote", "sidecars.json"), []byte(data), 0o600)); err != nil {
			t.Fatal(err)
		}
		if _, err := readTable(Home{Dir: dir}); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "endpoint table") {
			t.Errorf("readTable of %q: %v; want ErrRefused naming the endpoint table", data, err)
		}
	}
}

// The endpoint table has the closed form that sidecars-static reads (ADR-047 decisions
// 29, 53, 55 and 62): one object with exactly tableVersion, which is 1, and endpoints,
// each an object with exactly name, which no other line has, address of <host>:<port>,
// and attempt of 32 lower-case hexadecimal digits (s2b report §4 (by) 1).
func TestReadTableClosedForm(t *testing.T) {
	dir := t.TempDir()
	if tb, err := readTable(Home{Dir: dir}); err != nil || tb.TableVersion != 1 || len(tb.Endpoints) != 0 {
		t.Errorf("readTable of an absent table = %+v, %v; want version 1 and no endpoints", tb, err)
	}
	const attempt = "0123456789abcdef0123456789abcdef"
	valid := `{"tableVersion":1,"endpoints":[{"name":"acme/echo-remote","address":"echo-remote:7443","attempt":"` + attempt + `"}]}`
	if err := errors.Join(os.MkdirAll(filepath.Join(dir, "remote"), 0o700), os.WriteFile(filepath.Join(dir, "remote", "sidecars.json"), []byte(valid), 0o600)); err != nil {
		t.Fatal(err)
	}
	if tb, err := readTable(Home{Dir: dir}); err != nil || len(tb.Endpoints) != 1 ||
		tb.Endpoints[0] != (line{Name: "acme/echo-remote", Address: "echo-remote:7443", Attempt: attempt}) {
		t.Errorf("readTable of a closed-form table = %+v, %v; want its line", tb, err)
	}
	for _, data := range []string{
		`null`,
		`[]`,
		`{}`,
		`{"tableVersion":1}`,
		`{"tableVersion":1,"endpoints":null}`,
		`{"tableVersion":1,"endpoints":{}}`,
		`{"tableVersion":1,"endpoints":[],"extra":1}`,
		`{"tableVersion":2,"endpoints":[]}`,
		`{"tableVersion":"1","endpoints":[]}`,
		`{"tableVersion":1,"tableVersion":1,"endpoints":[]}`,
		`{"TableVersion":1,"endpoints":[]}`,
		`{"tableVersion":1,"Endpoints":[]}`,
		`{"tableVersion":1,"endpoints":[]} trailing`,
		`{"tableVersion":1,"endpoints":[]} null`,
		`{"tableVersion":1,"endpoints":[null]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:1","attempt":"` + attempt + `","extra":1}]}`,
		`{"tableVersion":1,"endpoints":[{"Name":"a","address":"a:1","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"","address":"a:1","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:0","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:65536","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":":1","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"bad host:1","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:1","attempt":"0123456789ABCDEF0123456789abcdef"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:1","attempt":"0123"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:1","attempt":null}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:1","attempt":"` + attempt + `","attempt":"` + attempt + `"}]}`,
		`{"tableVersion":1,"endpoints":[{"name":"a","address":"a:1","attempt":"` + attempt + `"},{"name":"a","address":"a:2","attempt":"` + attempt + `"}]}`,
	} {
		dir := t.TempDir()
		if err := errors.Join(os.MkdirAll(filepath.Join(dir, "remote"), 0o700), os.WriteFile(filepath.Join(dir, "remote", "sidecars.json"), []byte(data), 0o600)); err != nil {
			t.Fatal(err)
		}
		if tb, err := readTable(Home{Dir: dir}); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "endpoint table") {
			t.Errorf("readTable of %q = %+v, %v; want ErrRefused naming the endpoint table", data, tb, err)
		}
	}
}

// The payloads that a suite reads go into the artifact of remote code too, so that plugin verify,
// which has no plugin directory, runs the suite on them (ADR-047 decision 1, its note of
// 2026-12-24; ADR-020 decision 34).
func TestPackOfRemoteCodeKeepsItsFixtures(t *testing.T) {
	files := maps.Clone(remotePlugin)
	files["fixtures/echoers/a.json"] = "{}\n"
	out := filepath.Join(t.TempDir(), "artifact")
	if _, err := (Library{Box: newRemoteBox()}).Pack(t.Context(), def.PackRequest{Caller: caller(), Dir: pluginDir(t, files), Out: out}); err != nil {
		t.Fatal(err)
	}
	_, m, blob := layout(t, out)
	i := slices.IndexFunc(m.Layers, func(d ocispec.Descriptor) bool { return d.MediaType == layerFixtures })
	if i < 0 {
		t.Fatalf("the artifact of remote code with fixtures has no layer of them: %+v", m.Layers)
	}
	got := map[string]string{}
	if err := layers.Untar(blob(m.Layers[i]), func(name string, b []byte) error { got[name] = string(b); return nil }); err != nil || len(got) != 1 || got["echoers/a.json"] != "{}\n" {
		t.Errorf("the layer holds %q, %v", got, err)
	}
}
