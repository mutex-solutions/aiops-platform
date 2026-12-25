// SPDX-License-Identifier: Apache-2.0

package index

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// skeleton is where the repository of an index starts.
const skeleton = "../../templates/index"

// workflow is what the test reads of a workflow.
type workflow struct {
	On   any
	Jobs map[string]struct {
		Steps []struct {
			Name, Uses, Run string
			Env             map[string]string
		}
	}
}

// The skeleton of an index repository, copied as its README says into a repository of Git and run
// step by step with the shell of the workflows, is an index: a pull request is checked, a merge
// publishes a signed document, the next one follows it, and a site finds and installs what it
// lists (ADR-067 decision 15; 08-profiles-roadmap-adrs.md section 2.5).
func TestTheSkeletonRunsAnIndex(t *testing.T) {
	t.Parallel()
	m := newMarket(t)
	same, changed := m.manifests()
	git := realGit(t)
	bin := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "aiopsctl"), []byte(fmt.Sprintf("#!/bin/sh\n%s=1 AIOPS_HOME=%q exec %q \"$@\"\n", asCtl, m.home, exe)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	env := func(extra ...string) []string {
		return append([]string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + bin, "TMPDIR=" + os.TempDir(), "GIT_CONFIG_NOSYSTEM=1"}, extra...)
	}
	sh := func(dir, script string, extra ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", script)
		cmd.Dir, cmd.Env = dir, env(extra...)
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	must := func(dir, script string) string {
		t.Helper()
		b, err := sh(dir, script)
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, b)
		}
		return b
	}
	must(m.work, "git init --quiet --bare origin.git && git -C origin.git symbolic-ref HEAD refs/heads/main && git clone --quiet origin.git clone 2>&1 && git -C clone checkout --quiet -b main 2>&1 || true")
	clone := m.path("clone")
	if err := os.CopyFS(clone, os.DirFS(skeleton)); err != nil {
		t.Fatal(err)
	}
	must(clone, `for f in .github/workflows/*.tmpl; do mv "$f" "${f%.tmpl}"; done`)
	m.write(map[string]string{"clone/index.pub": m.read("index.pub"), "clone/releases/0.1.0/dist.yaml": m.read(same)})
	commit := func(message string) {
		t.Helper()
		must(clone, "git add -A && git -c user.name=author -c user.email=author@example.com commit --quiet -m '"+message+"' && git push --quiet origin HEAD:main 2>&1")
	}
	// run runs the one job of a workflow in a fresh checkout, and stops at the step that fails.
	run := func(name string) (string, error) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(clone, ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		var w workflow
		if err := yaml.Unmarshal(b, &w); err != nil || len(w.Jobs) != 1 || w.On == nil {
			t.Fatalf("%s: %v, %d jobs", name, err, len(w.Jobs))
		}
		dir, temp := t.TempDir(), t.TempDir()
		must(dir, "git clone --quiet '"+m.path("origin.git")+"' checkout")
		if name == "check.yml" { // the checkout of a pull request is what it would merge
			if err := os.CopyFS(filepath.Join(dir, "pr"), os.DirFS(clone)); err != nil {
				t.Fatal(err)
			}
			must(dir, "mv checkout/.git pr/.git.new && rm -rf checkout pr/.git && mv pr/.git.new pr/.git && mv pr checkout")
		}
		said := ""
		for _, j := range w.Jobs {
			for _, s := range j.Steps {
				vars := []string{"RUNNER_TEMP=" + temp}
				for k, v := range s.Env {
					v = strings.ReplaceAll(v, "${{ secrets.INDEX_KEY }}", m.read("index.key"))
					vars = append(vars, k+"="+strings.ReplaceAll(v, "${{ secrets.INDEX_KEY_PASSWORD }}", "test"))
				}
				if strings.Contains(s.Run, "${{") {
					t.Errorf("%s: the step %q writes an expression into its script", name, s.Name)
				}
				b, err := sh(filepath.Join(dir, "checkout"), s.Run, vars...)
				if said += b; err != nil {
					return said, fmt.Errorf("the step %q: %w", s.Name, err)
				}
			}
			if len(j.Steps) == 0 || !strings.HasPrefix(j.Steps[0].Uses, "actions/checkout@") {
				t.Errorf("%s does not begin with a checkout", name)
			}
		}
		return said, nil
	}
	list := func(e entry) {
		t.Helper()
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		m.write(map[string]string{"clone/" + file(e): string(b)})
	}

	good := m.list(pack())
	bad := dup(good)
	version(bad)["license"] = "MIT"
	list(bad)
	if said, err := run("check.yml"); err == nil || !strings.Contains(said, "plugins/acme/connector-x.yaml: manifest: ") {
		t.Errorf("check.yml on an entry that is refused: %v\n%s", err, said)
	}
	list(good)
	if said, err := run("check.yml"); err != nil {
		t.Fatalf("check.yml: %v\n%s", err, said)
	}
	commit("list acme/connector-x")
	if said, err := run("release.yml"); err != nil {
		t.Fatalf("release.yml: %v\n%s", err, said)
	}
	// The next release of the platform, whose maintainer adds its manifest.
	m.write(map[string]string{"clone/releases/0.2.0/dist.yaml": m.read(changed)})
	if said, err := run("check.yml"); err != nil {
		t.Fatalf("check.yml of a pull request that adds a release: %v\n%s", err, said)
	}
	commit("add the release 0.2.0")
	if said, err := run("release.yml"); err != nil {
		t.Fatalf("release.yml after a release: %v\n%s", err, said)
	}
	if log := must(m.work, "git -C origin.git log --format=%s published"); strings.Count(log, "\n") != 2 {
		t.Errorf("the branch published holds %q; want one commit for each document", log)
	}

	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, err := exec.Command(git, "-C", m.path("origin.git"), "show", "published:"+strings.TrimPrefix(q.URL.Path, "/")).Output()
		if err != nil {
			http.NotFound(w, q)
			return
		}
		_, _ = w.Write(b)
	}))
	defer served.Close()
	name := settingsOf(t, clone)
	m.do(0, "index", "add", name, served.URL+"/index.json", "--key", "index.pub", "--ids", "acme/*")
	if r := m.do(0, "index", "verify", served.URL+"/index.json", "--key", "index.pub"); !strings.Contains(r.out, "serial 2") {
		t.Errorf("index verify: %q; want serial 2", r.out)
	}
	if r := m.do(0, "plugin", "search", "x"); !strings.Contains(r.out, "acme/connector-x@0.1.0") || !strings.Contains(r.out, "0.2.0 incompatible") {
		t.Errorf("plugin search: %q", r.out)
	}
	// Another check of a pull request follows what is published.
	wiped := m.path("clone/" + file(good))
	if err := os.Remove(wiped); err != nil {
		t.Fatal(err)
	}
	m.write(map[string]string{"clone/" + file(entry{"id": "acme/none"}): "{}\n"})
	if said, err := run("check.yml"); err == nil || !strings.Contains(said, "plugins/acme/none.yaml: schema: ") {
		t.Errorf("check.yml on an empty entry: %v\n%s", err, said)
	}
}

// settingsOf is the name that index.yaml of the repository states.
func settingsOf(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "index.yaml"))
	var set struct{ Name string }
	if err == nil {
		err = yaml.Unmarshal(b, &set)
	}
	if err != nil || set.Name == "" {
		t.Fatalf("index.yaml of the skeleton: %q, %v", cmp.Or(set.Name, "no name"), err)
	}
	return set.Name
}
