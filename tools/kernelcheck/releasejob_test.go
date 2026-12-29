// SPDX-License-Identifier: Apache-2.0

package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// ADR-044, the addition of 2026-12-25 on the release job: a person starts it for a tag, and nothing else does. The
// job that builds and signs runs without a confirmation, may write nothing and names no way to publish. The one
// that publishes runs on the words of the owner alone, with the files of a run that prepared them. No job that
// has the key runs on a runner of a variable. Behind them announce has one right, no secret and no file of the
// repository, and one step alone has the master key of the update check (ADR-069 decisions 14 and 17).
func TestTheReleaseJobPublishesOnTheOwnersWordAlone(t *testing.T) {
	const file = "../../.github/workflows/release.yml"
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	type step struct {
		Uses, Run string
		With, Env map[string]string
	}
	var w struct {
		On map[string]struct {
			Inputs map[string]struct{ Default string }
		}
		Permissions map[string]string
		Jobs        map[string]struct {
			If, Environment, Needs string
			RunsOn                 string `yaml:"runs-on"`
			ContinueOnError        bool   `yaml:"continue-on-error"`
			Permissions            map[string]string
			Steps                  []step
		}
	}
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.On) != 1 || w.On["workflow_dispatch"].Inputs == nil {
		t.Errorf("%s is started by %v, want workflow_dispatch alone", file, w.On)
	}
	if in, ok := w.On["workflow_dispatch"].Inputs["confirmation"]; !ok || in.Default != "" {
		t.Errorf("the confirmation is given by default: %+v", in)
	}
	if len(w.Permissions) != 1 || w.Permissions["contents"] != "read" || len(w.Jobs) != 3 {
		t.Errorf("the workflow may %v by default, with %d jobs", w.Permissions, len(w.Jobs))
	}
	if got := w.Jobs["prepare"]; got.If != "${{ inputs.confirmation == '' }}" || got.Permissions != nil {
		t.Errorf("the job prepare runs if %q and may %v", got.If, got.Permissions)
	}
	if got := w.Jobs["publish"]; got.If != "${{ inputs.confirmation == format('publish {0} to {1}', inputs.tag, inputs.images) }}" {
		t.Errorf("the job publish runs if %q", got.If)
	}
	if got := w.Jobs["announce"]; !got.ContinueOnError || got.Needs != "publish" || got.If != "${{ !contains(inputs.tag, '-rc') }}" || got.Environment != "" || !maps.Equal(got.Permissions, map[string]string{"actions": "write"}) ||
		len(got.Steps) != 1 || got.Steps[0].Uses != "" || !strings.HasPrefix(got.Steps[0].Run, "gh workflow run publish-update.yml --ref main ") || !strings.Contains(got.Steps[0].Run, "||\n  echo \"::warning::") {
		t.Errorf("the job announce does more than to start publish-update.yml behind a stable release: %+v", got)
	}
	// The step with the master key runs the one script on the tag, which is of main by then, and nothing of the build ran before it.
	const master = "UPDATE_CHECK_MASTER"
	i := slices.IndexFunc(w.Jobs["prepare"].Steps, func(s step) bool { return s.Env[master] != "" })
	if i < 1 || strings.Count(string(b), "secrets."+master) != 1 || !strings.HasPrefix(w.Jobs["prepare"].Steps[i-1].Run, "git merge-base --is-ancestor HEAD origin/main") ||
		!strings.Contains(w.Jobs["prepare"].Steps[i].Run, `python3 -I scripts/release/update_check_key.py derive "$TAG" `) {
		t.Errorf("the master key of the update check is not in one step alone, right behind the check of the tag: the step %d", i)
	}
	publishes := regexp.MustCompile(`release-publish|publish\.sh|gh release|docker push|release push|push-packs|plugin push|twine|cosign sign |npm publish`)
	for name, j := range w.Jobs {
		if j.RunsOn != "ubuntu-24.04" || name != "announce" && j.Environment != "release" {
			t.Errorf("the job %s runs on %q in the environment %q", name, j.RunsOn, j.Environment)
		}
		for _, s := range j.Steps {
			if s.Uses != "" && !regexp.MustCompile(`^actions/[a-z-]+@[0-9a-f]{40}$`).MatchString(s.Uses) {
				t.Errorf("the job %s uses %s, which no commit pins", name, s.Uses)
			}
			if name == "prepare" && publishes.MatchString(s.Run) {
				t.Errorf("the job prepare runs %q", s.Run)
			}
			if name == "publish" && (s.Env["RELEASE_KEY"] != "" || strings.Contains(s.Run, "plugin sign") || strings.Contains(s.Run, "release-publish") && s.Env["AIOPS_KEY_PASSWORD"] != "") {
				t.Error("the job publish signs or passes the password on to publication")
			}
			if strings.Contains(s.Run, "${{") {
				t.Errorf("the job %s puts an expression into a shell line: %q", name, s.Run)
			}
		}
	}
	// What prepare runs publishes nothing either, and publish.sh begins with the words of the owner.
	prepare, err := os.ReadFile("../../scripts/release/prepare.sh")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(prepare)) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") && publishes.MatchString(line) {
			t.Errorf("prepare.sh runs %q", line)
		}
	}
	publish, err := os.ReadFile("../../scripts/release/publish.sh")
	if err != nil {
		t.Fatal(err)
	}
	checks, _, ok := strings.Cut(string(publish), "go run ./tools/release push-packs ")
	if !ok || !strings.Contains(checks, `"$4" = "publish $version to $repository"`) || !strings.Contains(checks, "verify-blob") || !strings.Contains(checks, "sha256sum --quiet -c SHA256SUMS") {
		t.Error("publish.sh must confirm the release and check the signed files before it pushes packs")
	}
	// No other workflow runs the release; ADR-067 lets Plugin index sign its document in that environment.
	all, err := os.ReadDir("../../.github/workflows")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		text, err := os.ReadFile("../../.github/workflows/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		forbidden := []string{"release-prepare", "release-publish", master}
		if f.Name() != "plugin-index.yml" {
			forbidden = append(forbidden, "RELEASE_KEY", "environment: release")
		}
		if f.Name() != "release.yml" && slices.ContainsFunc(forbidden, func(s string) bool { return strings.Contains(string(text), s) }) {
			t.Errorf("%s does a part of a release", f.Name())
		}
	}
}

// ADR-069 decision 17: publish-update.yml is started by hand or by the release job, on main alone, and reads the release
// page and has an identity token, and no secret. It takes a plain version whose release is out and no prerelease.
func TestOnlyAReleaseThatIsOutIsAnnounced(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/publish-update.yml")
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		On          map[string]any
		Permissions map[string]string
		Jobs        map[string]struct {
			If          string
			Permissions map[string]string
			Env         map[string]string
			Steps       []struct{ Uses, Run string }
		}
	}
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	j := w.Jobs["publish"]
	if len(w.On) != 1 || w.On["workflow_dispatch"] == nil || w.Permissions == nil || len(w.Permissions) != 0 || len(w.Jobs) != 1 || j.If != "${{ github.ref == 'refs/heads/main' }}" ||
		!maps.Equal(j.Permissions, map[string]string{"contents": "read", "id-token": "write"}) || strings.Contains(string(b), "secrets.") {
		t.Errorf("publish-update.yml is started by %v and may %v, and its job runs if %q and may %v", w.On, w.Permissions, j.If, j.Permissions)
	}
	if j.Env["SERVICE"] != "https://updates.mutex.solutions/v1/aiops-platform" || len(j.Steps) != 2 {
		t.Fatalf("publish-update.yml speaks to %q in %d steps", j.Env["SERVICE"], len(j.Steps))
	}
	for _, s := range j.Steps {
		if s.Uses != "" || strings.Contains(s.Run, "${{") {
			t.Errorf("a step uses %q or puts an expression into a shell line: %q", s.Uses, s.Run)
		}
	}
	// The first step, with a gh that says what the release page is.
	dir := t.TempDir()
	write(t, dir, "gh", "#!/bin/sh\n[ -n \"$STATE\" ] && echo \"$STATE\"\n")
	if err := os.Chmod(filepath.Join(dir, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	const out = "v0.1.1 draft=false prerelease=false"
	for _, c := range []struct {
		version, state string
		passes         bool
	}{{"0.1.1", out, true}, {"v0.1.1", out, false}, {"0.1.1-rc.1", out, false}, {"0.01.1", out, false}, {"", out, false}, {"0.1.1", "", false},
		{"0.1.1", "v0.1.1 draft=true prerelease=false", false}, {"0.1.1", "v0.1.1 draft=false prerelease=true", false}, {"0.1.2", out, false}} {
		cmd := exec.Command("bash", "-eo", "pipefail", "-c", j.Steps[0].Run)
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "VERSION="+c.version, "STATE="+c.state, "GITHUB_REPOSITORY=x/y")
		if said, err := cmd.CombinedOutput(); (err == nil) != c.passes {
			t.Errorf("the version %q with the release page %q: %v, want passes %t\n%s", c.version, c.state, err, c.passes, said)
		}
	}
}
