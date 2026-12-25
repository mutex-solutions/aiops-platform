// SPDX-License-Identifier: Apache-2.0

package fleet_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{fleet.Key}})
}

func document(t *testing.T, name string, priority int, matchers ...string) fleettemplates.Document {
	t.Helper()
	b, err := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "features": map[string]any{},
		"metadata": map[string]any{"name": name, "priority": priority, "matchers": matchers}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := fleettemplates.ParseDocument(b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The matchers of a document are those of the alert routes: anchored, all of them, and an
// attribute that an agent does not have is the empty string.
func TestSelects(t *testing.T) {
	attrs := map[string]string{"env": "prod", "host.arch": "amd64", "a b": `x"y`}
	for matcher, want := range map[string]bool{`env="prod"`: true, ` env = prod `: true, `env!=prod`: false, `env=~"pr.*"`: true, `env=~"pr"`: false,
		`env!~"st.*"`: true, `env!~"pro|prod"`: false, `ring=""`: true, `ring!=""`: false, `ring=~".*"`: true, `"a b"="x\"y"`: true, `host.arch=arm64`: false} {
		if got := fleet.Selects(document(t, "d", 0, matcher), attrs); got != want {
			t.Errorf("Selects(%s) = %t, want %t", matcher, got, want)
		}
	}
	if !fleet.Selects(document(t, "d", 0), nil) || fleet.Selects(document(t, "d", 0, "env=prod", "ring=canary"), attrs) {
		t.Error("no matcher is every agent, and each matcher has to hold")
	}
}

// The input of a composition has the selected revisions, the highest priority first and then by
// name. The tier, the system and the architecture are what the agent reports, never what the
// server gives it.
func TestInputOf(t *testing.T) {
	published := []fleet.Revision{{Pipeline: "b", Number: 2, Document: document(t, "b", 5)}, {Pipeline: "c", Number: 1, Document: document(t, "c", 9, "ring=canary")},
		{Pipeline: "a", Number: 7, Document: document(t, "a", 5, "env=prod")}, {Pipeline: "off", Number: 1, Document: document(t, "off", 50), Disabled: true},
		{Pipeline: "z", Number: 3, Document: document(t, "z", 90, "env=dev")}}
	local := map[string]string{"collector.os": "linux", "collector.version": "v1.21.3", "host.arch": "amd64", "host.kernel": "6.8.0", "host.btf": "true", "host.cgroup": "v2", "env": "dev"}
	in := fleet.InputOf(published, local, map[string]string{"env": "prod", "ring": "canary", "host.arch": "arm64", "collector.os": "windows"}, "set")
	var got []string
	for _, p := range in.Pipelines {
		got = append(got, p.Revision)
	}
	if !slices.Equal(got, []string{"c@1", "a@7", "b@2"}) {
		t.Errorf("the revisions %q", got)
	}
	if in.Tier != fleettemplates.TierA || in.OS != "linux" || in.Arch != "amd64" || in.AgentMinor != "1.21" || in.Composer != "set" {
		t.Errorf("the input %+v", in)
	}
	for version, want := range map[string]string{"1.21.3": "1.21", "v2.0.0-rc.1": "2.0", "": "", "devel": "devel", "1": "1"} {
		if got := fleet.InputOf(nil, map[string]string{"collector.version": version}, nil, "").AgentMinor; got != want {
			t.Errorf("the minor of %q is %q, want %q", version, got, want)
		}
	}
}

func TestEnrolFactsAreChecked(t *testing.T) {
	host := func(change func(*fleet.EnrolFacts)) fleet.EnrolFacts {
		f := fleet.EnrolFacts{Kind: fleet.Host, Hostname: "web-1", MachineID: "m", Attributes: map[string]string{"env": "prod"}}
		change(&f)
		return f
	}
	for name, tc := range map[string]struct {
		facts fleet.EnrolFacts
		good  bool
	}{
		"a host":               {host(func(*fleet.EnrolFacts) {}), true},
		"no name":              {host(func(f *fleet.EnrolFacts) { f.Hostname, f.MachineID = "", "" }), true}, // an emptied image is enrolled, and matches nothing
		"a cluster":            {fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "prod", PodCount: 9}, true},
		"a cluster of no name": {fleet.EnrolFacts{Kind: fleet.Cluster}, false},
		"no kind":              {host(func(f *fleet.EnrolFacts) { f.Kind = "" }), false},
		"pods below zero":      {fleet.EnrolFacts{Kind: fleet.Cluster, ClusterName: "prod", PodCount: -1}, false},
		"a control character":  {host(func(f *fleet.EnrolFacts) { f.Hostname = "a\nb" }), false},
		"no UTF-8":             {host(func(f *fleet.EnrolFacts) { f.Kernel = "\xff" }), false},
		"too long":             {host(func(f *fleet.EnrolFacts) { f.MachineID = strings.Repeat("m", fleet.MaxText+1) }), false},
		"a fact of the host":   {host(func(f *fleet.EnrolFacts) { f.Attributes = map[string]string{"host.arch": "arm64"} }), false},
		"a fact of the agent":  {host(func(f *fleet.EnrolFacts) { f.Attributes = map[string]string{"collector.os": "linux"} }), false},
		"an unnamed attribute": {host(func(f *fleet.EnrolFacts) { f.Attributes = map[string]string{"": "x"} }), false},
	} {
		if err := tc.facts.Check(); (err == nil) != tc.good || err != nil && !errors.Is(err, fleet.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What an agent reports is never refused for its form: it is cut to what a store takes.
func TestReported(t *testing.T) {
	many := map[string]string{"": "no name", "a\x00b": "x\x00y\xff", "long": strings.Repeat("é", fleet.MaxText)}
	for i := range 2 * fleet.MaxAttributes {
		many["zz"+strings.Repeat("i", i)] = "v"
	}
	got := fleet.Reported(many)
	if len(got) != fleet.MaxAttributes || got["ab"] != "xy" || len(got["long"]) > fleet.MaxText || !strings.HasPrefix(many["long"], got["long"]) || got["long"] == "" {
		t.Errorf("Reported gives %d attributes, %q and %d bytes", len(got), got["ab"], len(got["long"]))
	}
	if _, ok := got[""]; ok {
		t.Error("an attribute with no name is kept")
	}
	// The agent sends what its enrolment gave it beside its own facts.
	many = map[string]string{"collector.os": "linux", "host.arch": "amd64", "host.kernel": "6.8"}
	for i := range fleet.MaxAttributes {
		many[fmt.Sprintf("attr%02d", i)] = "v"
	}
	if got := fleet.Reported(many); len(got) != fleet.MaxAttributes || got["collector.os"] != "linux" || got["host.arch"] != "amd64" || got["host.kernel"] != "6.8" {
		t.Errorf("beside as many attributes as an enrolment takes, Reported gives %q", got)
	}
}
