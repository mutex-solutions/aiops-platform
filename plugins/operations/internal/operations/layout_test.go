// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// layoutImage writes the OCI image layout that dist build writes: one image tagged
// latest with its distribution manifest as a referrer (ADR-044 decision 1).
func layoutImage(t *testing.T, manifest []byte) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "image")
	ctx := context.Background()
	s, err := oci.NewWithContext(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	push := func(mediaType string, data []byte) ocispec.Descriptor {
		d := content.NewDescriptorFromBytes(mediaType, data)
		if err := s.Push(ctx, d, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		return d
	}
	layer, cfg := push(ocispec.MediaTypeImageLayer, []byte("the server")), push(ocispec.MediaTypeImageConfig, []byte(`{"architecture":"amd64","os":"linux"}`))
	img, err := oras.PackManifest(ctx, s, oras.PackManifestVersion1_1, "", oras.PackManifestOptions{Layers: []ocispec.Descriptor{layer}, ConfigDescriptor: &cfg})
	if err == nil {
		err = s.Tag(ctx, img, "latest")
	}
	if err == nil {
		_, err = oras.PackManifest(ctx, s, oras.PackManifestVersion1_1, def.DistributionType,
			oras.PackManifestOptions{Subject: &img, Layers: []ocispec.Descriptor{push(def.DistributionLayer, manifest)}})
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// dist sign and dist use take the OCI image layout that dist build writes as the image
// (ADR-044 decision 1; operations 0.3): sign writes the manifest's bundle and the
// image's signature into the layout as referrers, and use verifies both with a key of
// distributions and names the image by its path and digest in image.yaml. A path that
// is no layout is refused.
func TestDistSignAndUseOfALayout(t *testing.T) {
	t.Parallel()
	l := Library{LockWait: time.Second}
	home, prefix := siteHome(t, l, t.TempDir())
	dir := layoutImage(t, []byte("distVersion: 1\n"))
	w, err := l.SignDist(t.Context(), def.SignDistRequest{Caller: caller(), Image: dir, Key: prefix + ".key"})
	if err != nil || len(w.Paths) != 2 || !strings.HasPrefix(w.Paths[0], dir+"@sha256:") {
		t.Fatalf("SignDist = %v, %v", w, err)
	}
	ch, err := l.UseDist(t.Context(), def.UseRequest{Caller: caller(), Home: home, Image: dir})
	if err != nil || ch.Outcome != def.RestartRequired {
		t.Fatalf("UseDist = %+v, %v", ch, err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "image.yaml")); !strings.HasPrefix(string(b), "image: "+dir+"@sha256:") {
		t.Errorf("image.yaml %q", b)
	}
	if _, err := l.SignDist(t.Context(), def.SignDistRequest{Caller: caller(), Image: t.TempDir(), Key: prefix + ".key"}); err == nil || !strings.Contains(err.Error(), "not an OCI image layout") {
		t.Errorf("a directory that is no layout: %v", err)
	}
}

// composeHome is siteHome for a site that runs by a compose file, whose .env starts another image.
func composeHome(t *testing.T, l Library) (home, prefix, env string) {
	t.Helper()
	home, prefix = siteHome(t, l, t.TempDir())
	env = filepath.Join(t.TempDir(), ".env")
	for p, text := range map[string]string{env: startsOther, filepath.Join(home, composeEnv): env + "\n"} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, prefix, env
}

const startsOther = "A=1\nAIOPS_IMAGE=registry.example/other@sha256:00\nB=2\n"

// starts returns the image that image.yaml of the home names, "" for none, and what .env holds.
func starts(home, env string) (image, text string) {
	b, _ := os.ReadFile(filepath.Join(home, "image.yaml"))
	e, _ := os.ReadFile(env)
	return strings.TrimSpace(strings.TrimPrefix(string(b), "image: ")), string(e)
}

// No runtime starts the path of a layout (question Q27 of ADR-061), so dist use refuses one on a site that
// runs by a compose file, and the home and .env stay with the image that starts.
func TestDistUseOfALayoutOnAComposeSite(t *testing.T) {
	l := Library{LockWait: time.Second}
	home, prefix, env := composeHome(t, l)
	dir := layoutImage(t, []byte("distVersion: 1\n"))
	if _, err := l.SignDist(t.Context(), def.SignDistRequest{Caller: caller(), Image: dir, Key: prefix + ".key"}); err != nil {
		t.Fatal(err)
	}
	use := func() error {
		_, err := l.UseDist(t.Context(), def.UseRequest{Caller: caller(), Home: home, Image: dir})
		return err
	}
	if err := use(); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "registry") {
		t.Errorf("dist use of a layout = %v, want a refusal that says where the image has to be", err)
	}
	if image, text := starts(home, env); image != "" || text != startsOther {
		t.Errorf("the home names %q, and .env holds\n%s", image, text)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "verified", "*")); len(left) != 0 {
		t.Errorf("a refused dist use leaves %q", left)
	}
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	if err := use(); err != nil {
		t.Errorf("dist use of a layout where the compose file is gone = %v", err)
	}
}

// A .env that cannot be written restores the home. One that cannot be moved into its place once the home
// is kept is an error that has the line to write by hand, and never a silent image of before.
func TestDistUseThatCannotWriteTheComposeFile(t *testing.T) {
	l := Library{LockWait: time.Second}
	home, prefix, env := composeHome(t, l)
	reg := ocitest.New(t, ocitest.Options{})
	ref := reg.Host + "/site@" + distImage(reg, []byte("distVersion: 1\n")).Digest
	if _, err := l.SignDist(t.Context(), def.SignDistRequest{Caller: caller(), Image: ref, Key: prefix + ".key"}); err != nil {
		t.Fatal(err)
	}
	use := func(ctx context.Context) error {
		_, err := l.UseDist(ctx, def.UseRequest{Caller: caller(), Home: home, Image: ref})
		return err
	}
	in := filepath.Join(env+".new", "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	err := use(t.Context())
	if image, text := starts(home, env); err == nil || image != "" || text != startsOther {
		t.Errorf("with no room beside .env dist use gives %v, the home names %q, and .env holds\n%s", err, image, text)
	}
	if err := os.RemoveAll(env + ".new"); err != nil {
		t.Fatal(err)
	}
	err = use(during{t.Context(), func() error {
		if _, err := os.Stat(env + ".new"); err == nil { // it is written: nothing can take the place of .env from here
			return errors.Join(os.RemoveAll(env), os.MkdirAll(filepath.Join(env, "in"), 0o700))
		}
		return nil
	}})
	if image, _ := starts(home, env); err == nil || image != ref || !strings.Contains(err.Error(), "AIOPS_IMAGE="+ref) {
		t.Errorf("where .env cannot be replaced dist use gives %v, and the home names %q", err, image)
	}
}

// A dist use whose home is kept moves .env, though a part of the snapshot cannot be removed.
func TestDistUseWhoseSnapshotStays(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a directory of mode 0500")
	}
	l := Library{LockWait: time.Second}
	home, prefix, env := composeHome(t, l)
	reg := ocitest.New(t, ocitest.Options{})
	ref := reg.Host + "/site@" + distImage(reg, []byte("distVersion: 1\n")).Digest
	if _, err := l.SignDist(t.Context(), def.SignDistRequest{Caller: caller(), Image: ref, Key: prefix + ".key"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "image.yaml"), nil, 0o600); err != nil { // so the snapshot has a copy
		t.Fatal(err)
	}
	copies := filepath.Join(home, snapshotDir, "files")
	t.Cleanup(func() { _ = os.Chmod(copies, 0o700) })
	ch, err := l.UseDist(during{t.Context(), func() error {
		if _, err := os.Stat(env + ".new"); err == nil {
			return os.Chmod(copies, 0o500)
		}
		return nil
	}}, def.UseRequest{Caller: caller(), Home: home, Image: ref})
	moved := strings.Replace(startsOther, "registry.example/other@sha256:00", ref, 1)
	if image, text := starts(home, env); err != nil || image != ref || text != moved {
		t.Errorf("dist use gives %v, the home names %q, and .env holds\n%s", err, image, text)
	}
	if !slices.Contains(ch.Written, env) || !strings.Contains(strings.Join(ch.Notes, "\n"), copies) {
		t.Errorf("dist use answers %+v; want .env written, and a note of what stays", ch)
	}
}

// during is a context that calls do each time somebody asks whether it has ended, which it has once
// do returns an error.
type during struct {
	context.Context
	do func() error
}

func (d during) Err() error { return cmp.Or(d.do(), d.Context.Err()) }

// Wherever a dist use ends, .env and image.yaml name one image: a site that starts another one than
// verified/current is of may refuse the boot.
func TestDistUseThatIsInterrupted(t *testing.T) {
	t.Parallel()
	l := Library{LockWait: time.Second}
	home, prefix, env := composeHome(t, l)
	reg := ocitest.New(t, ocitest.Options{})
	img := distImage(reg, []byte("distVersion: 1\n"))
	ref := reg.Host + "/site@" + img.Digest
	if _, err := l.SignDist(t.Context(), def.SignDistRequest{Caller: caller(), Image: ref, Key: prefix + ".key"}); err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(startsOther, "registry.example/other@sha256:00", ref, 1)
	for name, over := range map[string]func() bool{
		"once the home is written": func() bool { image, _ := starts(home, env); return image != "" },
		"once .env is written":     func() bool { _, text := starts(home, env); return text != startsOther },
	} {
		for p, text := range map[string]string{env: startsOther, filepath.Join(home, "image.yaml"): ""} {
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		ctx := during{t.Context(), func() error {
			if over() {
				return context.Canceled
			}
			return nil
		}}
		_, err := l.UseDist(ctx, def.UseRequest{Caller: caller(), Home: home, Image: ref})
		if image, text := starts(home, env); (err != nil || image != ref || text != moved) && (err == nil || image != "" || text != startsOther) {
			t.Errorf("%s dist use gives %v, the home names %q, and .env holds\n%s", name, err, image, text)
		}
		if left, _ := filepath.Glob(env + ".*"); len(left) != 0 {
			t.Errorf("%s dist use leaves %q", name, left)
		}
	}
}
