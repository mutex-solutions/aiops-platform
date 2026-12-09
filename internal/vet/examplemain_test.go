// SPDX-License-Identifier: Apache-2.0

package vet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// Only the main package of a remote example, at examples/<x>/cmd/<name>/ where
// examples/<x>/plugin.yaml lists remote and its entrypoint is ./<name>, imports
// sdk/remotehost: neither a main of an in-process example nor a main deeper under cmd/
// does (07 §1.1, its note of 2026-12-01; G3-D15).
func TestOnlyTheRemoteExampleMainImportsTheHost(t *testing.T) {
	expectfail.Run(t, "every main under examples/<x>/cmd/ imports sdk/remotehost: round 1 of group 3 fixes it", func(t testing.TB) {
		root := t.TempDir()
		main := "package main\n\nimport _ \"" + modPath + "/sdk/remotehost\"\n\nfunc main() {}\n"
		for p, text := range map[string]string{
			"examples/inproc/plugin.yaml":          "id: example/inproc\nruntimes: [inproc]\n",
			"examples/inproc/cmd/anything/main.go": main,
			"examples/rem/plugin.yaml":             "id: example/rem\nruntimes: [remote]\nentrypoint: ./rem\n",
			"examples/rem/cmd/rem/main.go":         main,
			"examples/rem/cmd/rem/deep/er/main.go": main,
			"examples/rem/cmd/other/main.go":       main,
		} {
			f := filepath.Join(root, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		bad, err := boundary(root, []string{"examples"}, nil)
		got := strings.Join(bad, "\n")
		for _, p := range []string{"examples/inproc/cmd/anything/main.go", "examples/rem/cmd/rem/deep/er/main.go", "examples/rem/cmd/other/main.go"} {
			if !strings.Contains(got, p+":3: imports "+modPath+"/sdk/remotehost") {
				t.Errorf("%s imports sdk/remotehost unrefused: %v\n%s", p, err, got)
			}
		}
		if strings.Contains(got, "examples/rem/cmd/rem/main.go:3: imports") {
			t.Errorf("the main of the remote example is refused sdk/remotehost:\n%s", got)
		}
	})
}
