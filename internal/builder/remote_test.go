// SPDX-License-Identifier: Apache-2.0

package builder

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The test file of suites/runtime-remote.test is written from the signed manifest that
// the run is judged against (ADR-044 decisions 32 and 42; G3-D41): of each served major
// marked contrib the obligations half of its suite and the fake of its registry, at the
// served revision; of each marked callback its key, the hooks marked remote at each stage
// and its fake; the fakes of sidecars and launch for the fixed needs of the proxy fiber,
// and no fake of the handshake entry. The test distribution serves the callback probe and
// the release none; a served major whose package the manifest does not name gives no file.
// The builder refuses the runner, which holds the Unix dial, in the graph of every server
// it builds, of a release and of a site (decision 32, the fence).
func TestRemoteSuiteTest(t *testing.T) {
	read := func(t testing.TB, p string) boot.Distribution {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		d, err := boot.ReadDistribution(p, b)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	marks := expectfail.Set{
		"the test distribution serves two registries and probe": "lane B3: the text of suites/runtime-remote.test is not written",
		"the release serves no callback":                        "lane B3: the text of suites/runtime-remote.test is not written",
		"a served major with no package of its own":             "lane B3: the text of suites/runtime-remote.test is not written",
		"the server links the runner":                           "lane B3: the builder does not refuse internal/remotesuite in the graph of a server",
	}
	for _, tc := range []struct {
		name string
		body func(t testing.TB)
	}{
		{"the test distribution serves two registries and probe", func(t testing.TB) {
			d := read(t, "test/dist/distribution.yaml")
			src, err := RemoteSuiteTest(d)
			for _, want := range []string{rootModule + "/internal/remotesuite", rootModule + "/sdk/def/launch/v0/fake", rootModule + "/sdk/def/sidecars/v0/fake",
				rootModule + "/sdk/def/echoers/v0/conformance", rootModule + "/sdk/def/echoers/v0/fake", rootModule + "/sdk/def/stampers/v0/conformance",
				fmt.Sprintf(`{Name: "echoers", Revision: %d,`, d.Serves.Definitions["echoers"][0].Suite), fmt.Sprintf(`{Name: "stampers", Revision: %d,`, d.Serves.Definitions["stampers"][0].Suite),
				rootModule + "/test/dist/def/probe/v0/fake", `{Definition: "probe", Need: kernel.Need(d2.Key), Want: kernel.Want(d2.Key)`,
				`d2.Seen.Use("early"), d2.Seen.Use("late"), d2.Signed.Use("default")`, "func TestActivation(t *testing.T)", "func TestSuites(t *testing.T)"} {
				if err != nil || !strings.Contains(string(src), want) {
					t.Errorf("the test file of test/dist holds no %q (%v):\n%s", want, err, src)
				}
			}
			if strings.Contains(string(src), "HandshakeFn = func") || strings.Contains(string(src), "boot") {
				t.Errorf("the test file provides the handshake entry:\n%s", src)
			}
		}},
		{"the release serves no callback", func(t testing.TB) {
			src, err := RemoteSuiteTest(read(t, "dist/distribution.yaml"))
			if err != nil || !strings.Contains(string(src), `{Name: "echoers"`) || strings.Contains(string(src), "Definition:") {
				t.Errorf("the test file of the release (%v):\n%s", err, src)
			}
		}},
		{"a served major with no package of its own", func(t testing.TB) {
			d := read(t, "dist/distribution.yaml")
			d.Packages = nil
			if _, err := RemoteSuiteTest(d); err == nil || !strings.Contains(err.Error(), "the served major echoers@0.2 is marked contrib, and the manifest names no package that ends in /def/echoers/v0") {
				t.Errorf("a served major with no package: %v", err)
			}
		}},
		{"the server links the runner", func(t testing.TB) {
			p := Package{ImportPath: rootModule + "/internal/remotesuite", Module: Module{Path: rootModule, Version: "v0.3.0"}}
			if err := fakes([]Package{p}); err == nil || !strings.Contains(err.Error(), "the server links "+p.ImportPath+", the runner of the binary that drives a remote process") {
				t.Errorf("the runner in the server graph: %v", err)
			}
		}},
	} {
		marks.Run(t, tc.name, tc.body)
	}
}
