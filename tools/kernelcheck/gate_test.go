// SPDX-License-Identifier: Apache-2.0

package main

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The branch rules require one check, "CI passed", the job gate: it needs every other job and runs whatever
// became of them. A job is left out by its tier alone, which it waits for, and scripts/ci/changes.py names the jobs
// of each tier; hygiene waits for nothing. A label other than full-ci starts no job at all, and since a skipped job
// counts as passed, the gate has another name then.
func TestTheGate(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var ci struct {
		Jobs map[string]struct {
			Name, If    string
			Needs       any
			Permissions map[string]string
		}
	}
	if err := yaml.Unmarshal(b, &ci); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../scripts/ci/changes.py")
	if err != nil {
		t.Fatal(err)
	}
	jobs := func(name string) []string {
		t.Helper()
		set := regexp.MustCompile(`(?m)^` + name + ` = \{(.*)\}$`).FindSubmatch(script)
		if set == nil {
			t.Fatalf("changes.py has no %s", name)
		}
		var names []string
		for _, m := range regexp.MustCompile(`"([a-z0-9-]+)"`).FindAllSubmatch(set[1], -1) {
			names = append(names, string(m[1]))
		}
		slices.Sort(names)
		return names
	}
	const relevant, tier = "github.event.action != 'labeled' || github.event.label.name == 'full-ci'", "needs.changes.outputs.tier"
	var always, chart, quick, needed []string
	gate := ci.Jobs["gate"]
	list, _ := gate.Needs.([]any)
	for _, n := range list {
		s, _ := n.(string)
		needed = append(needed, s)
	}
	slices.Sort(needed)
	all := slices.DeleteFunc(slices.Sorted(maps.Keys(ci.Jobs)), func(n string) bool { return n == "gate" })
	if gate.Name != "${{ ("+relevant+") && 'CI passed' || 'Unrelated label' }}" ||
		gate.If != "${{ always() && ("+relevant+") }}" || !slices.Equal(needed, all) {
		t.Errorf("the gate %q runs if %q and needs %q; want every job: %q", gate.Name, gate.If, needed, all)
	}
	for _, name := range all {
		job := ci.Jobs[name]
		if name != "changes" && job.Permissions["actions"] != "" {
			t.Errorf("the job %s has the permission actions, which changes alone needs", name)
		}
		if name == "changes" || name == "hygiene" {
			if job.Needs != nil || job.If != relevant {
				t.Errorf("the job %s needs %v and runs if %q", name, job.Needs, job.If)
			}
			continue
		}
		first := job.Needs
		parents, _ := first.([]any)
		if len(parents) > 0 {
			first = parents[0]
		}
		switch {
		case first != "changes":
			t.Errorf("the job %s does not wait for changes first: %v", name, job.Needs)
		case job.If == tier+" == 'full'":
			// Only full runs this job.
		case len(parents) > 1:
			t.Errorf("the job %s of a smaller tier needs %v, not just changes", name, job.Needs)
		case job.If == tier+" != 'verified'":
			always = append(always, name)
		case job.If == tier+" == 'full' || endsWith("+tier+", 'chart')":
			chart = append(chart, name)
		case job.If == tier+" == 'full' || startsWith("+tier+", 'quick')":
			quick = append(quick, name)
		default:
			t.Errorf("the job %s runs if %q", name, job.If)
		}
	}
	always = slices.Sorted(slices.Values(append(always, "hygiene")))
	for name, got := range map[string][]string{"ALWAYS": always, "CHART_JOBS": chart, "QUICK_JOBS": quick} {
		if want := jobs(name); !slices.Equal(got, want) {
			t.Errorf("ci.yml runs %q as %s, changes.py names %q", got, name, want)
		}
	}
}
