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

type indexWorkflow struct {
	Name             string
	On               map[string]yaml.Node
	Permissions, Env map[string]string
	Concurrency      struct {
		Group            string
		CancelInProgress bool `yaml:"cancel-in-progress"`
	}
	Jobs map[string]struct {
		If, Needs, Environment    string
		RunsOn                    string `yaml:"runs-on"`
		Timeout                   int    `yaml:"timeout-minutes"`
		Permissions, Env, Outputs map[string]string
		Steps                     []indexWorkflowStep
	}
}

type indexWorkflowStep struct {
	Name, ID, Uses, Run string
	With, Env           map[string]string
}

// ADR-067 (2026-12-29): only the job after review gets the release key, and only to sign what was reviewed.
func TestPluginIndexSignsOnlyTheReviewedCandidate(t *testing.T) {
	t.Parallel()
	w, dispatch := readIndexWorkflow(t, "plugin-index.yml", "17 4 1,15 * *", 2)
	var d struct {
		Inputs map[string]struct {
			Description, Type string
			Default           *bool
		}
	}
	if err := dispatch.Decode(&d); err != nil {
		t.Fatal(err)
	}
	first := d.Inputs["first"]
	if len(d.Inputs) != 1 || first.Description != "The first publication: there is no branch plugin-index yet" || first.Type != "boolean" || first.Default == nil || *first.Default {
		t.Errorf("only an explicit first dispatch can start the branch: %+v", d.Inputs)
	}
	if w.Name != "Plugin index" || w.Concurrency.Group != "plugin-index" || !w.Concurrency.CancelInProgress {
		t.Errorf("the workflow %q must replace a candidate still waiting: %+v", w.Name, w.Concurrency)
	}
	if len(w.Jobs) != 3 {
		t.Fatalf("want compose, review and publish jobs, got %d jobs", len(w.Jobs))
	}
	for _, want := range []struct {
		name, needs, environment, contents string
	}{{"compose", "", "", "read"}, {"review", "compose", "", "read"}, {"publish", "review", "release", "write"}} {
		j := w.Jobs[want.name]
		if j.Needs != want.needs || j.Environment != want.environment || !maps.Equal(j.Permissions, map[string]string{"contents": want.contents}) {
			t.Errorf("%s needs %q, runs in %q and may %v", want.name, j.Needs, j.Environment, j.Permissions)
		}
		var checkouts []map[string]string
		for _, s := range j.Steps {
			if strings.HasPrefix(s.Uses, "actions/checkout@") {
				checkouts = append(checkouts, s.With)
			}
			var env map[string]string
			switch s.Name {
			case "tools", "push":
				env = map[string]string{"GH_TOKEN": "${{ github.token }}"}
			case "before":
				env = map[string]string{"FIRST": "${{ inputs.first }}"}
			case "sign":
				if want.name != "publish" {
					t.Errorf("%s may not sign", want.name)
				}
				env = map[string]string{
					"RELEASE_KEY":        "${{ secrets.RELEASE_KEY }}",
					"AIOPS_KEY_PASSWORD": "${{ secrets.RELEASE_KEY_PASSWORD }}",
					"REVIEWED_SHA256":    "${{ needs.review.outputs.sha256 }}",
				}
			}
			if !maps.Equal(s.Env, env) {
				t.Errorf("%s step %q does not isolate its credentials and inputs", want.name, s.Name)
			}
		}
		allowed := []map[string]string{{"path": "platform", "persist-credentials": "false"}}
		if want.name == "compose" {
			allowed = append(allowed, map[string]string{"path": "index", "repository": "mutex-solutions/aiops-plugin-index", "ref": "main", "persist-credentials": "false"})
		}
		if !slices.EqualFunc(checkouts, allowed, maps.Equal[map[string]string, map[string]string]) {
			t.Errorf("%s has unexpected checkout settings", want.name)
		}
	}
	// What compose uploaded is unpacked apart, and the files that a job needs are copied one by one by name.
	for job, copies := range map[string]string{
		"review":  `for f in index.json findings.txt commit; do cp "$RUNNER_TEMP/candidate/$f" "$RUNNER_TEMP/plugin-index/$f"; done`,
		"publish": `cp "$RUNNER_TEMP/candidate/index.json" "$RUNNER_TEMP/plugin-index/index.json"`,
	} {
		steps := w.Jobs[job].Steps
		i := slices.IndexFunc(steps, func(s indexWorkflowStep) bool { return strings.HasPrefix(s.Uses, "actions/download-artifact@") })
		if i < 0 || i+1 == len(steps) || steps[i].With["path"] != "${{ runner.temp }}/candidate" ||
			strings.TrimSpace(steps[i+1].Run) != "mkdir \"$RUNNER_TEMP/plugin-index\"\n"+copies {
			t.Errorf("%s must unpack the candidate apart from its work and copy its files by name", job)
		}
	}
	const script = `python3 -I platform/scripts/release/plugin_index.py `
	review := w.Jobs["review"]
	if step := namedIndexStep(t, review.Steps, "review"); step.ID != "review" || !strings.Contains(step.Run, script+`review "$RUNNER_TEMP/plugin-index" "$commit" >> "$GITHUB_STEP_SUMMARY"`) ||
		!maps.Equal(review.Outputs, map[string]string{"sha256": "${{ steps.review.outputs.sha256 }}"}) {
		t.Error("review must show the exact candidate and pass its hash to publish")
	}
	publish := w.Jobs["publish"]
	if step := namedIndexStep(t, publish.Steps, "sign"); strings.TrimSpace(step.Run) != script+`sign "$RUNNER_TEMP/plugin-index" "$REVIEWED_SHA256"` {
		t.Error("sign must run only the command that checks the reviewed hash and signs the candidate")
	}
}

func TestPluginIndexWatchMayOnlyReadAndReport(t *testing.T) {
	t.Parallel()
	w, dispatch := readIndexWorkflow(t, "plugin-index-watch.yml", "43 5 * * *", 0)
	var d map[string]any
	if err := dispatch.Decode(&d); err != nil || len(d) != 0 {
		t.Fatalf("watch dispatch must need no inputs: %v (%v)", d, err)
	}
	j := w.Jobs["watch"]
	if w.Name != "Plugin index expiry" || len(w.Jobs) != 1 || j.Needs != "" || j.Environment != "" || !maps.Equal(j.Permissions, map[string]string{"contents": "read", "actions": "read", "issues": "write"}) {
		t.Errorf("watch must have only the permissions to read and report: %v", j.Permissions)
	}
	if len(j.Steps) != 2 || !strings.HasPrefix(j.Steps[0].Uses, "actions/checkout@") ||
		!maps.Equal(j.Steps[0].With, map[string]string{"path": "platform", "persist-credentials": "false"}) || len(j.Steps[0].Env) != 0 {
		t.Fatal("watch must check out only this repository, with no credentials kept")
	}
	step := namedIndexStep(t, j.Steps, "watch")
	if !maps.Equal(step.Env, map[string]string{"GH_TOKEN": "${{ github.token }}"}) || !strings.Contains(step.Run, "python3 -I platform/scripts/release/plugin_index.py watch") {
		t.Error("watch may use only its own token and must check the served index")
	}
}

func readIndexWorkflow(t *testing.T, file, cron string, secrets int) (indexWorkflow, yaml.Node) {
	t.Helper()
	b, err := os.ReadFile("../../.github/workflows/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var w indexWorkflow
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	schedule, scheduled := w.On["schedule"]
	dispatch, manual := w.On["workflow_dispatch"]
	var days []struct{ Cron string }
	if len(w.On) != 2 || !manual || !scheduled || schedule.Decode(&days) != nil || len(days) != 1 || days[0].Cron != cron {
		t.Fatalf("%s must start only on schedule %q and workflow_dispatch", file, cron)
	}
	if w.Permissions == nil || len(w.Permissions) != 0 || len(w.Env) != 0 || strings.Count(string(b), "secrets.") != secrets {
		t.Errorf("%s must grant permissions and expose secrets only where needed", file)
	}
	pin := regexp.MustCompile(`^actions/[a-z-]+@[0-9a-f]{40}$`)
	for name, j := range w.Jobs {
		if j.If != "${{ github.ref == 'refs/heads/main' }}" || j.RunsOn != "ubuntu-24.04" || j.Timeout < 1 || len(j.Env) != 0 {
			t.Errorf("%s/%s must run only on main on a fixed runner with a timeout and no ambient inputs", file, name)
		}
		for _, s := range j.Steps {
			if strings.Contains(s.Run, "${{") || s.Uses != "" && !pin.MatchString(s.Uses) ||
				strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["persist-credentials"] != "false" {
				t.Errorf("%s/%s step %q interpolates a shell line, uses an unpinned action or keeps checkout credentials", file, name, s.Name)
			}
		}
	}
	return w, dispatch
}

func namedIndexStep(t *testing.T, steps []indexWorkflowStep, name string) indexWorkflowStep {
	t.Helper()
	i := slices.IndexFunc(steps, func(s indexWorkflowStep) bool { return s.Name == name })
	if i < 0 || slices.ContainsFunc(steps[i+1:], func(s indexWorkflowStep) bool { return s.Name == name }) {
		t.Fatalf("expected one step named %q", name)
	}
	return steps[i]
}

// A workflow of another branch can have the same name and another content, so the branch comes first in what the approver does.
func TestTheApproverOfTheIndexLooksAtTheBranchFirst(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../docs/plugin-index.md")
	if err != nil {
		t.Fatal(err)
	}
	_, steps, _ := strings.Cut(string(b), "## Publish it")
	branch, page, approve := strings.Index(steps, "has to be of the branch `main`"), strings.Index(steps, "read the page of the job **review**"), strings.Index(steps, "Approve the environment `release`")
	if branch < 0 || page < branch || approve < page {
		t.Errorf("the guide names the branch at %d, the page at %d and the approval at %d", branch, page, approve)
	}
}
