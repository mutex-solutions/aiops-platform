// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"archive/zip"
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/modsrc"
)

const secondVersion = "v0.0.0-rc.2"

// Start from the six archives the release actually served. This neither
// edits a checkout nor copies local caches into the test (G5-D6). Compare
// the second set of archives with the first, allowing only the module pins
// and the one literal list in Majors to change.
func secondServing(t *testing.T, x *exitenv.Exit) {
	t.Helper()
	const root = "github.com/mutex-solutions/aiops-platform"
	src := filepath.Join(x.Root, "second-source")
	modules := []string{"", "/sdk", "/sdk/kernel", "/sdk/testkit", "/sdk/remote", "/sdk/remotehost"}
	for _, sub := range modules {
		for name, b := range servedFiles(t, x.Proxy, root+sub, version) {
			if sub == "/sdk/remote" && name == "remote.go" {
				const major = `func Majors() []uint32 { return []uint32{0} }`
				if bytes.Count(b, []byte(major)) != 1 {
					t.Fatal("expected one list of protocol majors")
				}
				b = bytes.Replace(b, []byte(major), []byte(strings.Replace(major, "{0}", "{7}", 1)), 1)
			}
			exitenv.Write(t, filepath.Join(src, sub, name), string(b))
		}
	}
	if err := builder.Serve(src, secondVersion, x.Proxy); err != nil {
		t.Fatal(err)
	}
	modsrc.List(t, filepath.Join(x.Proxy, root))
	changed := 0
	for _, sub := range modules {
		old := servedFiles(t, x.Proxy, root+sub, version)
		next := servedFiles(t, x.Proxy, root+sub, secondVersion)
		if len(old) != len(next) || len(old["go.mod"]) == 0 {
			t.Fatalf("the served files of %s differ: %d and %d", root+sub, len(old), len(next))
		}
		for name, b := range old {
			switch {
			case name == "go.mod":
				b = bytes.ReplaceAll(b, []byte(" "+version), []byte(" "+secondVersion))
			case sub == "/sdk/remote" && name == "remote.go":
				b = bytes.Replace(b, []byte("return []uint32{0}"), []byte("return []uint32{7}"), 1)
				changed++
			}
			if got, ok := next[name]; !ok || !bytes.Equal(got, b) {
				t.Fatalf("unexpected change in %s/%s", root+sub, name)
			}
		}
	}
	if changed != 1 {
		t.Fatal("the second serving did not change the protocol major")
	}
}

func servedFiles(t *testing.T, dir, module, v string) map[string][]byte {
	t.Helper()
	z, err := zip.OpenReader(filepath.Join(dir, module, "@v", v+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	files := make(map[string][]byte)
	for _, f := range z.File {
		name, ok := strings.CutPrefix(f.Name, module+"@"+v+"/")
		if _, exists := files[name]; !ok || !filepath.IsLocal(name) || exists || !f.Mode().IsRegular() {
			t.Fatalf("invalid module entry %q", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[name], err = io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}
