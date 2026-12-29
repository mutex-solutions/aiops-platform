// SPDX-License-Identifier: Apache-2.0

package main

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// ADR-064, the note of 2026-12-25 on the test release: one job builds it for a commit and hands
// on its file and, apart from it, its digest. The jobs that need a release take both, and no
// other job waits.
func TestWhoTakesTheTestRelease(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	type step struct {
		ID, Uses, Run string
		Env, With     map[string]string
	}
	var ci struct {
		Jobs map[string]struct {
			Needs   any
			Outputs map[string]string
			Steps   []step
		}
	}
	if err := yaml.Unmarshal(b, &ci); err != nil {
		t.Fatal(err)
	}
	pinned := func(uses, action string) bool {
		return regexp.MustCompile(`^actions/` + action + `@[0-9a-f]{40}$`).MatchString(uses)
	}

	made := ci.Jobs["test-release"]
	var built, handed bool
	for _, s := range made.Steps {
		built = built || s.ID == "build" && strings.HasPrefix(s.Run, "make test-release\n") && strings.Contains(s.Run, `sha256sum "${RUNNER_TEMP}/aiops-runtime/test-release.tar"`) && strings.Contains(s.Run, `>> "$GITHUB_OUTPUT"`)
		handed = handed || built && pinned(s.Uses, "upload-artifact") && s.With["name"] == "test-release" && s.With["if-no-files-found"] == "error" &&
			s.With["path"] == "${{ runner.temp }}/aiops-runtime/test-release.tar"
	}
	if !built || !handed || made.Outputs["sha256"] != "${{ steps.build.outputs.sha256 }}" || made.Needs != "changes" {
		t.Errorf("the job test-release does not build the release, hand on its file and give its digest: %+v", made)
	}

	takes := map[string]string{"s2a-exit": "make s2a-exit ", "s2a-exit-local": "make s2a-exit ", "s2b-exit": "make s2b-exit", "s3-exit": "make s3-exit-steps",
		"s3-exit-restart": "make s3-exit-restart ", "remote-runtime": "make remote-runtime", "systemd-units": "make systemd-units", "legs-b-to-f": "make acceptance "}
	for _, name := range slices.Sorted(maps.Keys(ci.Jobs)) {
		job, target := ci.Jobs[name], takes[name]
		// The jobs that a tier leaves out wait for changes, which TestTheGate holds; that is no wait for a release.
		waits := job.Needs
		if list, ok := waits.([]any); ok && len(list) == 2 && list[0] == "changes" {
			waits = list[1]
		} else if waits == "changes" {
			waits = nil
		}
		if target == "" {
			if waits != nil && name != "gate" {
				t.Errorf("the job %s waits for %v and takes no release", name, job.Needs)
			}
			continue
		}
		var fetched, given bool
		for _, s := range job.Steps {
			fetched = fetched || pinned(s.Uses, "download-artifact") && s.With["name"] == "test-release" && s.With["path"] == "${{ runner.temp }}/test-release"
			given = given || fetched && strings.HasPrefix(s.Run+" ", target) && s.Env["AIOPS_TEST_RELEASE"] == "${{ runner.temp }}/test-release/test-release.tar" &&
				s.Env["AIOPS_TEST_RELEASE_SHA256"] == "${{ needs.test-release.outputs.sha256 }}"
		}
		if waits != "test-release" || !fetched || !given {
			t.Errorf("the job %s does not take the release of the job test-release: needs %v, fetched %t, given to %q %t", name, job.Needs, fetched, target, given)
		}
	}
}
