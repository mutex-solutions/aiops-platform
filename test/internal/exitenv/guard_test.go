// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The remote Go template requires all five SDK modules directly before
// tidy. A module missing any one of them, or holding a replace, is refused.
func TestExitHelperRemoteGoMod(t *testing.T) {
	const version = "v0.0.0-rc.1"
	const good = `module acme/echo

go 1.26.0

require (
	github.com/mutex-solutions/aiops-platform/sdk ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/kernel ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/remote ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/remotehost ` + version + `
	github.com/mutex-solutions/aiops-platform/sdk/testkit ` + version + `
)
`
	if err := CheckRemoteGoMod(good, version); err != nil {
		t.Fatalf("the template module is refused: %v", err)
	}
	for _, sub := range []string{"", "/kernel", "/remote", "/remotehost", "/testkit"} {
		line := "\tgithub.com/mutex-solutions/aiops-platform/sdk" + sub + " " + version + "\n"
		bad := strings.Replace(good, line, "", 1)
		if bad == good {
			t.Fatalf("could not remove sdk%s", sub)
		}
		if err := CheckRemoteGoMod(bad, version); err == nil || !strings.Contains(err.Error(), "sdk"+sub+" ") {
			t.Errorf("sdk%s removed before tidy: %v, want a refusal naming the module", sub, err)
		}
	}
	replaced := strings.Replace(good, "require (", "replace github.com/mutex-solutions/aiops-platform/sdk => ../sdk\n\nrequire (", 1)
	if err := CheckRemoteGoMod(replaced, version); err == nil || !strings.Contains(err.Error(), "replace") {
		t.Errorf("a module with replace: %v, want a refusal naming replace", err)
	}
}

// Show the pre-tidy check red on the two recorded mutants of the first
// confirmation round: a rendered go.mod with sdk/kernel or sdk/testkit
// removed. A scratch copy of the template is rendered, never the worktree.
func TestExitHelperRemoteGoModRecordedMutants(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(repo, "templates", "go", "go.mod.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	render := func(remote bool) string {
		mod := strings.ReplaceAll(string(src), "{{.Module}}", "acme/echo")
		mod = strings.ReplaceAll(mod, "{{.SDK}}", "v0.0.0-rc.1")
		for {
			i := strings.Index(mod, "{{- if .Remote}}")
			if i < 0 {
				break
			}
			j := strings.Index(mod[i:], "{{- end}}")
			block := mod[i+len("{{- if .Remote}}") : i+j]
			block = strings.TrimPrefix(block, "\n")
			block = strings.TrimSuffix(block, "\n")
			if remote {
				mod = mod[:i] + block + mod[i+j+len("{{- end}}"):]
			} else {
				mod = mod[:i] + mod[i+j+len("{{- end}}"):]
			}
		}
		return mod
	}
	good := render(true)
	if err := CheckRemoteGoMod(good, "v0.0.0-rc.1"); err != nil {
		t.Fatalf("rendered remote template is refused: %v\n%s", err, good)
	}
	for _, sub := range []string{"/kernel", "/testkit"} {
		line := "github.com/mutex-solutions/aiops-platform/sdk" + sub + " v0.0.0-rc.1\n"
		bad := strings.Replace(good, line, "", 1)
		if bad == good {
			t.Fatalf("the rendered module has no %s line", sub)
		}
		// The check from the first round accepted these; the new check refuses.
		oldAccepted := !strings.Contains(bad, "replace")
		for _, suffix := range []string{"", "/remote", "/remotehost"} {
			if !strings.Contains(bad, "github.com/mutex-solutions/aiops-platform/sdk"+suffix+" v0.0.0-rc.1\n") {
				oldAccepted = false
			}
		}
		if !oldAccepted {
			t.Fatalf("the recorded mutant without %s was not the one accepted before", sub)
		}
		if err := CheckRemoteGoMod(bad, "v0.0.0-rc.1"); err == nil {
			t.Errorf("the recorded mutant without %s passed the new check", sub)
		}
	}
}
