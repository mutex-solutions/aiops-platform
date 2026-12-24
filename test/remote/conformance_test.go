// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/mutex-solutions/aiops-platform/boot"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// Smoke installs what it pushed with a throwaway key, not the author's
// signed artifact. Keep its repository separate for each plugin.
func smoke(t *testing.T, x *exitenv.Exit, author *exitenv.Machine, registry, dir string, a artifact, definition string) {
	t.Helper()
	m := author.With()
	m.T = t
	repo := x.Reg + "/smoke/" + operations.Group(a.id)
	before := registryLog(t, registry)
	// The released image boots with aiops-base, on stores that smoke starts on the author's
	// runtime (ADR-064 decision 35).
	x.LoadStores(t, author)
	r := m.Must(dir, "aiopsctl", "plugin", "smoke", ".", "--against", x.Release, "--repository", repo)
	digest := smokeResult(t, r, repo, a.row())
	// Check the install's GET before the test itself fetches anything.
	checkRegistryReads(t, registry, before, []string{"/v2/smoke/" + operations.Group(a.id) + "/manifests/" + digest})
	out := filepath.Join(x.Root, "smoke", definition)
	retained(t, repo, digest, out)
	if got, _ := checkPacked(t, x, out, a.id, definition); got != digest {
		t.Fatalf("smoke of %s installed %s but left %s", a.id, digest, got)
	}
}

// Read back both graphs, including the signature and the signed
// statement. Resolving the artifact by digest alone does not establish
// that its image tag or any referenced blob survived smoke (ADR-061, 75).
func retained(t *testing.T, repo, digest, out string) {
	t.Helper()
	reg, err := remote.NewRepository(repo)
	if err != nil {
		t.Fatal(err)
	}
	reg.PlainHTTP = true
	dst, err := oci.New(out)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	art, err := oras.ExtendedCopy(ctx, reg, "0.1.0", dst, "0.1.0", oras.DefaultExtendedCopyOptions)
	if err != nil || art.Digest.String() != digest {
		t.Fatalf("smoke did not retain the artifact %s@%s: %v", repo, digest, err)
	}
	_, layers := exitenv.ArtifactOf(t, out)
	var image ocispec.Descriptor
	if err := json.Unmarshal(layers[imageLayer], &image); err != nil || image.Digest.Validate() != nil {
		t.Fatalf("smoke left no image descriptor: %v", err)
	}
	tag := "image-" + image.Digest.Encoded()
	if got, err := oras.Copy(ctx, reg, tag, dst, tag, oras.DefaultCopyOptions); err != nil || got.Digest != image.Digest {
		t.Fatalf("smoke did not retain the image under %s: %v", tag, err)
	}
}

func smokeResult(t *testing.T, r exitenv.Result, repo, row string) string {
	t.Helper()
	line := "the artifact of this run stays in " + repo + ": oci://" + repo + "@"
	refs := regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(line)+`(sha256:[0-9a-f]{64})$`).FindAllStringSubmatch(r.ErrOut, -1)
	if len(refs) != 1 || !slices.Contains(strings.Split(r.Out, "\n"), "row "+row+": ACTIVE") {
		t.Fatalf("smoke: expected the retained spec in %s and %s ACTIVE: %s%s", repo, row, r.Out, r.ErrOut)
	}
	return refs[0][1]
}

// Verify runs before start: an existing container or network of the unit
// would make the image and suite steps not-run (ADR-061 decision 54).
func verifyArtifacts(t *testing.T, x *exitenv.Exit, clean *exitenv.Machine, home string, arts []artifact) {
	m := clean.With()
	m.T = t
	dist, err := boot.ReadDistribution("distribution.yaml", x.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	before := exitenv.HomeAndDirs(t, home)
	for _, a := range arts {
		d, _ := exitenv.ArtifactOf(t, a.signed)
		st := exitenv.AttestationOf(t, a.signed, d)
		if len(st.Predicate.Definitions) != 1 || st.Subject != d.Digest.Encoded() || st.Name != a.id+"@0.1.0" {
			t.Fatalf("unexpected signed statement of %s: %+v", a.id, st)
		}
		for name := range st.Predicate.Definitions {
			served := dist.Serves.Definitions[name]
			i := slices.IndexFunc(served, func(v boot.ServedDefinition) bool { return v.Version == "0.2" })
			if i < 0 {
				t.Fatalf("no served %s 0.2", name)
			}
			r := m.Must("", "aiopsctl", "plugin", "verify", a.spec)
			verifyResult(t, r.Out, a, exitenv.KeyID(t, a.key), name, served[i].Suite)
		}
		if diff := exitenv.Changed(before, exitenv.HomeAndDirs(t, home)); len(diff) != 0 {
			t.Errorf("verify of %s changed %v", a.id, diff)
		}
	}
}

func verifyResult(t *testing.T, out string, a artifact, signer, definition string, suite int) {
	t.Helper()
	_, digest, _ := strings.Cut(a.spec, "@")
	_, image, _ := strings.Cut(a.image, "@")
	want := []string{
		"digest: " + digest,
		"signer: " + signer,
		"step signature: pass: signer " + signer,
		"step attestation: pass: names " + a.id + "@0.1.0 at " + digest,
		"step image: pass: the container runtime holds " + a.image + " under the pinned digest " + image,
		"step suites: pass: the handshake and the obligations against " + a.image + " in a runner container; the suites that ran, as the attestation names them: " +
			fmt.Sprintf("%s 0.2 at revision %d, obligations in [remote]", definition, suite),
	}
	if out != strings.Join(want, "\n")+"\n" {
		t.Errorf("verify of %s: got %q, want %q", a.id, out, want)
	}
}
