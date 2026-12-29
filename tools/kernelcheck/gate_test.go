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
// became of them. A job runs for every pull request, with no condition, and scripts/ci/changes.py names it, or it
// waits for changes and is left out by its tier alone.
func TestTheGate(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var ci struct {
		Jobs map[string]struct {
			Name, If string
			Needs    any
		}
	}
	if err := yaml.Unmarshal(b, &ci); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../scripts/ci/changes.py")
	if err != nil {
		t.Fatal(err)
	}
	set := regexp.MustCompile(`(?m)^ALWAYS = \{(.*)\}$`).FindSubmatch(script)
	if set == nil {
		t.Fatal("changes.py has no ALWAYS")
	}
	var want, got, needed []string
	for _, m := range regexp.MustCompile(`"([a-z0-9-]+)"`).FindAllSubmatch(set[1], -1) {
		want = append(want, string(m[1]))
	}
	gate := ci.Jobs["gate"]
	list, _ := gate.Needs.([]any)
	for _, n := range list {
		s, _ := n.(string)
		needed = append(needed, s)
	}
	slices.Sort(needed)
	all := slices.DeleteFunc(slices.Sorted(maps.Keys(ci.Jobs)), func(n string) bool { return n == "gate" })
	if gate.Name != "CI passed" || gate.If != "${{ always() }}" || !slices.Equal(needed, all) {
		t.Errorf("the gate %q runs if %q and needs %q; want every job: %q", gate.Name, gate.If, needed, all)
	}
	for _, name := range all {
		job := ci.Jobs[name]
		if job.Needs == nil && job.If == "" {
			if name != "changes" {
				got = append(got, name)
			}
			continue
		}
		first := job.Needs
		if l, ok := first.([]any); ok && len(l) > 0 {
			first = l[0]
		}
		switch {
		case first != "changes":
			t.Errorf("the job %s does not wait for changes first: %v", name, job.Needs)
		case job.If != "needs.changes.outputs.tier == 'full'":
			t.Errorf("the job %s runs if %q", name, job.If)
		}
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("ci.yml runs %q for every pull request, changes.py names %q", got, want)
	}
}
