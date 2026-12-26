// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// ADR-044, the addition of 2026-12-25 on the release job: a person starts it for a tag, and nothing else does. The
// job that builds and signs runs without a confirmation, may write nothing and names no way to publish. The one
// that publishes runs on the words of the owner alone, with the files of a run that prepared them. No job that
// has the key runs on a runner of a variable.
func TestTheReleaseJobPublishesOnTheOwnersWordAlone(t *testing.T) {
	const file = "../../.github/workflows/release.yml"
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		On map[string]struct {
			Inputs map[string]struct{ Default string }
		}
		Permissions map[string]string
		Jobs        map[string]struct {
			If, Environment string
			RunsOn          string `yaml:"runs-on"`
			Permissions     map[string]string
			Steps           []struct {
				Uses, Run string
				With      map[string]string
			}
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
	if len(w.Permissions) != 1 || w.Permissions["contents"] != "read" || len(w.Jobs) != 2 {
		t.Errorf("the workflow may %v by default, with %d jobs", w.Permissions, len(w.Jobs))
	}
	if got := w.Jobs["prepare"]; got.If != "${{ inputs.confirmation == '' }}" || got.Permissions != nil {
		t.Errorf("the job prepare runs if %q and may %v", got.If, got.Permissions)
	}
	if got := w.Jobs["publish"]; got.If != "${{ inputs.confirmation == format('publish {0} to {1}', inputs.tag, inputs.images) }}" {
		t.Errorf("the job publish runs if %q", got.If)
	}
	publishes := regexp.MustCompile(`release-publish|publish\.sh|gh release|docker push|release push|twine|cosign sign |npm publish`)
	for name, j := range w.Jobs {
		if j.RunsOn != "ubuntu-24.04" || j.Environment != "release" {
			t.Errorf("the job %s runs on %q in the environment %q", name, j.RunsOn, j.Environment)
		}
		for _, s := range j.Steps {
			if s.Uses != "" && !regexp.MustCompile(`^actions/[a-z-]+@[0-9a-f]{40}$`).MatchString(s.Uses) {
				t.Errorf("the job %s uses %s, which no commit pins", name, s.Uses)
			}
			if name == "prepare" && publishes.MatchString(s.Run) {
				t.Errorf("the job prepare runs %q", s.Run)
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
	// No other workflow calls the scripts or has the environment.
	all, err := os.ReadDir("../../.github/workflows")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		text, err := os.ReadFile("../../.github/workflows/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if f.Name() != "release.yml" && slices.ContainsFunc([]string{"release-prepare", "release-publish", "RELEASE_KEY", "environment: release"}, func(s string) bool { return strings.Contains(string(text), s) }) {
			t.Errorf("%s does a part of a release", f.Name())
		}
	}
}
