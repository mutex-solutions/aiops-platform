// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// The third-party provider of blob (testdata/blobfs), its row on the site, and the consumer of
// blob whose objects a swap waits for: a row that the operator inserts in the profile layer.
const (
	blobFSRow   = "blob-fs:blob-fs"
	consumer    = "keeper"
	consumerRow = "- insert:\n    - {id: " + consumer + ", plugin: " + scoped.ID + ", roles: [api], config: {name: " + consumer + "}}\n"
	object      = "aiops/default/" + scoped.ID + "/" + scoped.Name // the one that it keeps
)

// stepX2 replaces blob-s3 by the blob provider of a third party (ADR-064 decision 42). The
// author checks and publishes the module; the site builds, signs and runs a distribution with
// it, installs its artifact, and swaps the provider of blob in the running process. At the end
// the site is as it was: blob-s3 has the key again, and the kernel is that of the test release.
func (e *exit) stepX2(t *testing.T) {
	var sum string
	if !t.Run("author", func(t *testing.T) { sum = e.checks(t, blobFS) }) {
		return
	}
	s := e.site
	layer := exitenv.Read(t, s.layerFile())
	// The load stops while the kernel that runs it goes on: one that ends with its process can
	// leave an object, which nothing deletes, and blob-s3 is then never drained.
	quiet := strings.Replace(layer, loadOn, loadOff, 1)
	defer func() { // whatever the steps came to: X3, X6 and X7 run on this site
		t.Run("back", func(t *testing.T) { e.stage("X2, the way back"); s.leavesBlobFS(t, e, quiet, layer) })
	}()
	if !t.Run("consumer", func(t *testing.T) { s.layer(t, layer, quiet+consumerRow) }) {
		return
	}
	if t.Run("distribution", func(t *testing.T) {
		e.stage("X2, the distribution of the site")
		build := s.takesModule(t, e, blobFS, sum, fmt.Sprintf("  consumers: {moduleTable: [%[1]s], drained: [%[1]s]}\n", blobFS.plugin), true)
		log := s.log(t)
		for _, key := range []string{"moduleTable", "drained"} {
			if want := "bindings: the site adds consumers of " + key + ": " + blobFS.plugin + "\n"; !strings.Contains(log, want) {
				t.Errorf("the boot of the site prints no %q", want)
			}
		}
		s.installsModule(t, e, blobFS, build)
	}) {
		t.Run("swap", func(t *testing.T) { e.stage("X2, the swap"); s.swapsBlob(t) })
	}
}

// swapsBlob is the procedure of decision 30 for blob, with the one consumer that writes.
func (s *site) swapsBlob(t *testing.T) {
	exitenv.WaitState(t, s.home, func(st teststate.State) bool { return exitenv.Active(st, consumer) })
	says := func(msg, want string) {
		t.Helper()
		if r := s.calls(t, msg, consumer)[consumer]; r.Error != "" || r.Reply != want {
			t.Fatalf("the consumer answers %q with %+v, want %q", msg, r, want)
		}
	}
	holds := func(where string, objects map[string]string, want ...string) {
		t.Helper()
		if got := slices.Sorted(maps.Keys(objects)); !slices.Equal(got, want) {
			t.Fatalf("%s holds the objects %q, want %q", where, got, want)
		}
	}
	bucket := func() map[string]string {
		t.Helper()
		objects, err := s.Objects(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return objects
	}
	says("put v", consumer+": put v")
	holds("the bucket", bucket(), object)

	// The operator's patch: the files that he writes, and then plugin enable.
	dir := filepath.Join(runfile.Dir(s.home), "blob-fs") // run/ is what the kernel may write of the home
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exitenv.Write(t, s.layerFile(), exitenv.Read(t, s.layerFile())+fmt.Sprintf("- {id: blob-s3, enabled: false}\n- {id: %s, config: {dir: %q}}\n", blobFSRow, dir))
	exitenv.Write(t, filepath.Join(s.work, "enable.yml"), "- {id: "+blobFSRow+", enabled: true}\n")
	swap := "durable swap of blob: blob-s3 (aiops/blob-s3) -> " + blobFSRow + " (" + blobFS.plugin + "); Drained() is "
	renders := func(code int, want string) {
		t.Helper()
		if r := s.run(t, "profile", "render", "--profile", siteProfile, "--patch", "enable.yml"); r.Code != code || !strings.Contains(r.ErrOut, want) {
			t.Errorf("profile render of the patch: exit %d; want %d and %q in:\n%s", r.Code, code, want, r.ErrOut)
		}
	}
	renders(1, "error: "+swap+"false in the running process")
	files := func() map[string]string {
		return exitenv.Tree(t, []string{runfile.Dir(s.home), filepath.Join(s.home, "write.lock")}, s.home)
	}
	before, running := files(), exitenv.WaitState(t, s.home, func(st teststate.State) bool { return st.Ready && st.Reload != nil })
	s.refuses(t, `Drained() of "blob" is false for row "blob-s3" (aiops/blob-s3)`, "enable", blobFSRow)
	if changed := exitenv.Changed(before, files()); len(changed) != 0 {
		t.Errorf("the refused patch leaves the site files %q changed", changed)
	}
	st := exitenv.WaitState(t, s.home, func(st teststate.State) bool { // the file follows the answer
		return st.Ready && st.Reload != nil && st.Reload.ID > running.Reload.ID && st.Reload.Status == "rejected"
	})
	if st.Digest != running.Digest || st.Reload.Stage != "admit" || !exitenv.Active(st, "blob-s3") || exitenv.Active(st, blobFSRow) {
		t.Errorf("after the refusal the process runs the composition %s, want %s with blob-s3, and a refusal at admit: %+v, %+v", st.Digest, running.Digest, st.Reload, st.Rows)
	}
	says("get", scoped.Values{KV: "v", Blob: "v", Secret: "v"}.Reply(consumer, "get"))

	says("delete", consumer+": delete")
	holds("the bucket", bucket())
	renders(0, "warning: "+swap+"true in the running process")
	s.commits(t, "enable", blobFSRow)
	exitenv.WaitState(t, s.home, func(st teststate.State) bool {
		return st.Ready && exitenv.Active(st, blobFSRow) && exitenv.Active(st, consumer) && !exitenv.Active(st, "blob-s3")
	})
	s.same(t)

	says("put w", consumer+": put w")
	says("get", scoped.Values{KV: "w", Blob: "w", Secret: "w"}.Reply(consumer, "get"))
	holds("the bucket", bucket())
	holds("the directory of the third-party row", exitenv.Contents(t, dir), object)
	if got := exitenv.Read(t, filepath.Join(dir, filepath.FromSlash(object))); got != "w" {
		t.Errorf("the file of the object holds %q", got)
	}
	r := s.run(t, "profile", "render", "--profile", siteProfile, "--dump")
	lines := strings.Split(r.Out, "\n")
	for _, want := range []string{"key blob: " + blobFSRow, "row " + blobFSRow + " plugin=" + blobFS.plugin + " enabled=true"} {
		if r.Code != 0 || !slices.ContainsFunc(lines, func(l string) bool { return l == want || strings.HasPrefix(l, want+" ") }) {
			t.Errorf("profile render --dump: exit %d, with no line %q", r.Code, want)
		}
	}
}

// layerFile is the profile layer of the site.
func (s *site) layerFile() string {
	return filepath.Join(s.home, "profiles", siteProfile, "aiops.patch.yml")
}

// leavesBlobFS takes the site back to the test release and to the profile layer before: what
// the consumer keeps goes; a generation with the layer quiet, which has no load, takes blob-s3
// back, for which Drained() of the third-party provider has to be true; its plugin is removed;
// and on the kernel of the release the load goes on.
func (s *site) leavesBlobFS(t *testing.T, e *exit, quiet, before string) {
	layer := func(t *testing.T, want string) {
		t.Helper()
		if now := exitenv.Read(t, s.layerFile()); now != want {
			s.layer(t, now, want)
		}
	}
	t.Run("rows", func(t *testing.T) {
		st := exitenv.WaitState(t, s.home, func(st teststate.State) bool { return st.Ready })
		if exitenv.Active(st, consumer) {
			s.calls(t, "delete", consumer)
		}
		layer(t, quiet)
		exitenv.WaitState(t, s.home, func(st teststate.State) bool {
			return st.Ready && !exitenv.Active(st, blobFSRow) && !exitenv.Active(st, consumer) && exitenv.Active(st, "blob-s3")
		})
		if _, err := os.Stat(filepath.Join(s.home, "bundles", filepath.FromSlash(blobFS.plugin))); err == nil {
			s.commits(t, "remove", blobFS.plugin)
		}
	})
	if !strings.Contains(exitenv.Read(t, filepath.Join(s.home, "image.yaml")), e.ServerImage) {
		t.Run("release", func(t *testing.T) { s.takes(t, "") })
	}
	t.Run("load", func(t *testing.T) { layer(t, before) })
}

// The tests of the third-party provider of blob, its suite among them, pass on the SDK of this
// checkout, so that a change that breaks them is found without the exit, which runs them as
// their author does.
func TestThirdPartyBlobProvider(t *testing.T) { testsPass(t, blobFS) }
