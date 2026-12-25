// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The journal of a node takes the rules and the stages of the host template, change evidence among
// them. The packaged chart sets the label source on every line after the rules, so the source of the
// evidence passes under another name and comes back, and what Helm would expand it only prints.
func TestTheChangeEvidenceOfANode(t *testing.T) {
	const host = "declare \"fleet_host_logs\" {\n" +
		"loki.relabel \"journal\" {\n\tforward_to = []\n\n\trule {\n\t\tsource_labels = [\"target\"]\n\t\ttarget_label  = \"source\"\n\t\treplacement   = \"unit\"\n\t}\n}\n\n" +
		"loki.process \"journal\" {\n\tforward_to = [loki.relabel.identity.receiver]\n\n\tstage.template {\n\t\tsource   = \"outcome\"\n\t\ttemplate = \"{{ if .refused }}failed{{ end }}\"\n\t}\n}\n}\n"
	in := Input{Host: host, Tier: "C", Edge: "https://edge.example.com", Cluster: "prod",
		Features: map[string]operations.AgentFeature{hostLogs: {Block: map[string]any{"enabled": true, "journal": true, "files": []any{"/var/log/app/*.log"}}, On: true}}}
	logs := in.nodeLogs()
	if got, want := logs["extraDiscoveryRules"], "rule {\n  source_labels = [\"target\"]\n  target_label  = \"evidence_source\"\n  replacement   = \"unit\"\n}\n"; got != want {
		t.Errorf("the rules are\n%s\nwant\n%s", got, want)
	}
	stages := logs["extraLogProcessingStages"].(string)
	for _, want := range []string{"node = sys.env(\"HOSTNAME\")", "values = { source = \"evidence_source\" }", "template = \"{{`{{`}} if .refused }}failed{{`{{`}} end }}\""} {
		if !strings.Contains(stages, want) {
			t.Errorf("the stages lack %s:\n%s", want, stages)
		}
	}
	if strings.Contains(stages, "forward_to") || strings.Contains(stages, "\t") {
		t.Errorf("the stages are\n%s", stages)
	}
	_, left, err := Values(in)
	if err != nil || len(left) != 1 || !strings.Contains(left[0], "hostLogs.files") {
		t.Errorf("what the cluster does not get is %q, %v", left, err)
	}
	// Without the journal the stages of the host leave the change evidence alone (04 A11).
	in.Features[hostLogs].Block["journal"] = false
	if got := in.nodeLogs(); got["enabled"] != true || got["extraLogProcessingStages"] != stages {
		t.Errorf("with no journal the node logs are %v", got)
	}
	in.Features[hostLogs] = operations.AgentFeature{Block: in.Features[hostLogs].Block}
	if got := in.nodeLogs(); got["enabled"] != false || len(got) != 2 {
		t.Errorf("with no hostLogs the node logs are %v", got)
	}
}
