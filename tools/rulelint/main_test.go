// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const root = "../.."

// The rule files of the repository hold to ADR-026.
func TestTheRulesOfTheRepository(t *testing.T) {
	found, err := lint(root, nil)
	if err != nil || len(found) > 0 {
		t.Fatalf("%v\n%s", err, strings.Join(found, "\n"))
	}
}

// The pinned checker parses each expression and runs each case, unmodified (ADR-026 decision 8).
// make rule-lint fetches it and sets AIOPS_PROMTOOL; there no case may skip.
func TestThePinnedCheckerRunsTheCases(t *testing.T) {
	bin := os.Getenv("AIOPS_PROMTOOL")
	if bin == "" {
		t.Skip("AIOPS_PROMTOOL is unset; make rule-lint sets it to the pinned checker")
	}
	var out bytes.Buffer
	if err := run(root, bin, "", false, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// It sees a label that an alert has beside those of its entity, one that it lacks, and an
	// expression that does not parse.
	for name, edit := range map[string][2]string{
		"another label":     {"max by (cluster, node) (\n            kube_node", "max by (cluster, node, instance) (\n            kube_node"},
		"a label too few":   {"max by (cluster, node) (\n            kube_node", "max by (cluster) (\n            kube_node"},
		"no expression":     {"max by (cluster, node) (\n            kube_node", "max by (cluster, node) ((\n            kube_node"},
		"another threshold": {"< 0.10\n", "< 0.01\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := tree(t)
			replace(t, dir, rulesDir+"/host-basics.yaml", edit[0], edit[1])
			if err := stamp(dir); err != nil {
				t.Fatal(err)
			}
			if err := run(dir, bin, "", false, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "promtool") {
				t.Errorf("run = %v, want an error of the checker", err)
			}
		})
	}
}

// tree is a copy of what the lint reads.
func tree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{rulesDir, "contrib/pack-host-disk/content/rules", data + "/cases", data + "/series"} {
		if err := os.CopyFS(filepath.Join(dir, d), os.DirFS(filepath.Join(root, d))); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{data + "/ids.txt", register, "NOTICE"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, f), b, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func replace(t *testing.T, dir, file, old, with string) {
	t.Helper()
	p := filepath.Join(dir, file)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s holds no %q", file, old)
	}
	if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(b), old, with)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Each check finds what it is for: one edit of the files, with their digests written again, gives a
// finding with this text.
func TestEachCheckFinds(t *testing.T) {
	const hosts, workloads, cases, ids = rulesDir + "/host-basics.yaml", rulesDir + "/kubernetes-workload.yaml", data + "/cases/host-basics.yaml", data + "/ids.txt"
	for _, c := range []struct{ name, file, old, with, want string }{
		{"a file that is no YAML", hosts, "groups:\n", "groups: [\n", "host-basics.yaml: yaml"},
		{"a field that no rule has", hosts, "        for: 10m\n", "        for: 10m\n        team: x\n", "field team not found"},
		{"another group", hosts, "- name: host-basics", "- name: hosts", "a file holds one group, of its name"},
		{"no time to hold", hosts, "        for: 10m\n", "", "a time that it holds for"},
		{"an id twice", hosts, "rule_id: node-memory", "rule_id: host-memory", "NodeMemory: its rule_id host-memory or its name is there twice"},
		{"a name twice", hosts, "alert: NodeMemory", "alert: HostMemory", "HostMemory: its rule_id node-memory or its name is there twice"},
		{"an id that is not listed", hosts, "rule_id: node-memory", "rule_id: node-ram", `its rule_id "node-ram" is not in ids.txt`},
		{"a listed id with no rule", hosts, "rule_id: node-memory", "rule_id: node-ram", "ids.txt: node-memory has a rule: false, retired: false"},
		{"a retired id with a rule", ids, "node      down", "node      down retired", "ids.txt: node-down has a rule: true, retired: true"},
		{"a pack of another name", hosts, "rule_pack: host-basics", "rule_pack: hosts", "want map[rule_id:host-down rule_pack:host-basics"},
		{"no signal_type", hosts, "          signal_type: faulty\n", "", `its signal_type "" is none of`},
		{"a signal_type of our own", hosts, "signal_type: faulty", "signal_type: broken", `its signal_type "broken" is none of`},
		{"a signal_type that was shipped as another", hosts, "signal_type: faulty", "signal_type: failing", "its signal_type is failing and was shipped as faulty"},
		{"the severity of another type", hosts, "severity: critical", "severity: warning", "HostDown: its labels are"},
		{"one more label", hosts, "          severity: critical\n", "          severity: critical\n          team: x\n", "NodeDown: its labels are"},
		{"no source", hosts, "          source: ours\n", "", "HostDown: its annotations are [description rule_digest summary]"},
		{"another annotation", hosts, "          source: ours\n", "          source: ours\n          runbook_url: x\n", "HostDown: its annotations are"},
		{"a link", hosts, "The cluster itself reports it", "See https://example.org for it", "its annotation description is empty or has a link"},
		{"a source of no form", hosts, "source: ours", "source: the internet", `its source "the internet" is neither`},
		{"a source that says no change", hosts, "NodeMemoryHighUtilization, changed", "NodeMemoryHighUtilization", "is neither"},
		{"a source that the register lacks", hosts, "source: node-mixin v1.12.1", "source: other-mixin v1.12.1", "its source other-mixin v1.12.1 Apache-2.0 is no entry of the register"},
		{"another version of a source", hosts, "source: node-mixin v1.12.1", "source: node-mixin v1.9.0", "its source node-mixin v1.9.0 Apache-2.0 is no entry of the register"},
		{"a source under another licence", hosts, "v1.12.1 Apache-2.0", "v1.12.1 MIT", "its source node-mixin v1.12.1 MIT is no entry of the register"},
		{"a source that the register refuses", register, "verdict: ok-with-conditions", "verdict: refused", "the register has the verdict refused for its source node-mixin"},
		{"a head without the source", hosts, "from rules of node-mixin v1.12.1", "from other rules", "the head of the file does not say that it starts from node-mixin v1.12.1"},
		{"no text in NOTICE", "NOTICE", "node-mixin v1.12.1", "a mixin", "NOTICE holds no text of node-mixin v1.12.1"},
		{"a series that no host ships", hosts, "abs(node_timex_offset_seconds{fleet", "abs(node_ntp_offset_seconds{fleet", "HostClockDrift: it reads node_ntp_offset_seconds, which series/host.txt does not hold"},
		{"a series that no cluster ships", workloads, "kube_deployment_spec_replicas", "kube_deployment_status_replicas_ready", "it reads kube_deployment_status_replicas_ready, which series/cluster.txt does not hold"},
		{"one that only a text reads", hosts, "last_over_time(node_uname_info", "last_over_time(node_host_info", "it reads node_host_info"},
		{"a selector by the name", hosts, "alloy_build_info{", `{__name__="alloy_build_info", `, "it reads __name__"},
		{"cases of another file", cases, "rules/host-basics.yaml", "rules/kubernetes-workload.yaml", "cases/host-basics.yaml: it runs"},
		{"a case with one more label", cases, "- exp_labels: {cluster: prod, node: node-1,", "- exp_labels: {cluster: prod, node: node-1, instance: node-1,", "NodeDown has the labels [cluster instance node rule_id"},
		{"a case without a label of the entity", cases, "- exp_labels: {cluster: prod, node: node-1,", "- exp_labels: {node: node-1,", "NodeDown has the labels [node rule_id"},
		{"no case that fires", cases, "alertname: HostMemory\n", "alertname: NodeMemory\n", "cases: no case fires HostMemory"},
		{"no quiet case", cases, "alertname: HostMemory, exp_alerts: []", "alertname: NodeMemory, exp_alerts: []", "cases: none keeps HostMemory quiet"},
	} {
		dir := tree(t)
		replace(t, dir, c.file, c.old, c.with)
		if err := stamp(dir); err != nil {
			t.Fatal(err)
		}
		found, err := lint(dir, nil)
		if text := strings.Join(found, "\n"); err != nil || !strings.Contains(text, c.want) {
			t.Errorf("%s gives %v:\n%s\nwant %q", c.name, err, text, c.want)
		}
	}
}

// No alert of a host is one of the collectors of a cluster, which have the client id of their cluster
// as fleet_collector_id on the series of themselves (ADR-005 decision 12): a rule of a host that reads
// such a series leaves them out by a label that the chart gives to them alone.
func TestNoRuleOfAHostReadsACollectorOfACluster(t *testing.T) {
	values := string(mustRead(t, "agent/chart/aiops-agent/values.yaml"))
	_, self, _ := strings.Cut(values, `prometheus.relabel "aiops_agent" {`)
	self, _, _ = strings.Cut(self, "includeDestinations")
	given := regexp.MustCompile(`target_label = "([a-z_]+)"`).FindAllStringSubmatch(self, -1)
	if len(given) != 4 || !strings.Contains(self, `target_label = "collector"`) {
		t.Fatalf("the chart gives the series of a collector the labels %q", given)
	}
	n := 0
	for _, file := range []string{rulesDir + "/host-basics.yaml", "dist/bundles/aiops-datasources/runbooks/host.md"} {
		for _, m := range regexp.MustCompile(`alloy_[a-z_]+\{(fleet_collector_id!=[^}]*)\}`).FindAllStringSubmatch(string(mustRead(t, file)), -1) {
			if n++; !strings.Contains(m[1], `collector=""`) || strings.Count(m[1], "=") != 2 {
				t.Errorf("%s reads the collectors of a cluster too: %s", file, m[0])
			}
		}
	}
	if n < 4 {
		t.Errorf("%d selectors are read", n)
	}
}

// The digest is that of the file without the digests in it: an edit asks for another, and writing
// it twice changes nothing.
func TestTheDigestIsOfTheFile(t *testing.T) {
	dir := tree(t)
	replace(t, dir, rulesDir+"/host-basics.yaml", "< 0.10\n", "< 0.09\n")
	if found, err := lint(dir, nil); err != nil || len(found) != 10 || !strings.Contains(found[0], "its rule_digest is not that of the file") {
		t.Errorf("an edit gives %v and %q", err, found)
	}
	read := func() (all []string) {
		for _, f := range []string{rulesDir + "/host-basics.yaml", data + "/cases/host-basics.yaml"} {
			b, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, string(b))
		}
		return all
	}
	var before []string
	for range 2 {
		if err := stamp(dir); err != nil {
			t.Fatal(err)
		}
		if now := read(); before != nil && !slices.Equal(now, before) {
			t.Error("a second run writes another digest")
		} else {
			before = now
		}
	}
	if found, err := lint(dir, nil); err != nil || len(found) > 0 {
		t.Errorf("after -write: %v and %q", err, found)
	}
}

// An id that was shipped stays in the list, with its entity and its signal_type; a rule goes by being
// retired, which is for good (ADR-026 decision 9).
func TestAnIDThatWasShippedStays(t *testing.T) {
	now, err := os.ReadFile(filepath.Join(root, data, "ids.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ old, with, want string }{
		"nothing changes":    {},
		"one more is there":  {old: "node-memory", with: "# node-memory"},
		"one is gone":        {old: "node-memory ", with: "node-swap ", want: "node-swap was shipped"},
		"another entity":     {old: "node      saturated", with: "workload  saturated", want: "node-filesystem-space was shipped as workload, saturated"},
		"another type":       {old: "host      faulty", with: "host      failing", want: "host-clock-drift was shipped as host, failing"},
		"back from the dead": {old: "node      down", with: "node      down retired", want: "node-down was shipped"},
	} {
		found, err := lint(root, []byte(strings.Replace(string(now), c.old, c.with, 9)))
		if text := strings.Join(found, "\n"); err != nil || (c.want == "") != (text == "") || !strings.Contains(text, c.want) {
			t.Errorf("%s gives %v and %q, want %q", name, err, text, c.want)
		}
	}
	for _, line := range []string{"a", "a host", "a host down gone", "a host down\na host down"} {
		if _, err := readIDs([]byte(line)); err == nil {
			t.Errorf("the list %q is taken", line)
		}
	}
}

func TestTheSeriesOfAnExpression(t *testing.T) {
	for expr, want := range map[string][]string{
		`max by (a, b) (x{l="y{z}"} > bool 1) and on (l) rate(z_total[5m] offset 1m)`:    {"x", "z_total"},
		"sum without (a) (a:b:c) * on (l) group_left (m) y # not z\nor vector(1)":        {"a:b:c", "y"},
		`label_replace(x, "node", "$1", "instance", "(.+)") == 1e3 unless inf < 0.5 * w`: {"w", "x"},
	} {
		if got := reads(rule{Expr: expr}); !slices.Equal(got, want) {
			t.Errorf("%s reads %v, want %v", expr, got, want)
		}
	}
}

// The rules are those of the table of ADR-026 decision 1: the ids, the entities, the types and the
// times that they hold for. The record changes first.
func TestTheRulesAreThoseOfTheRecord(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root, "docs/adr/ADR-026-rules.md"))
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ entity, signal, hold string }
	want := map[string]row{}
	ids := regexp.MustCompile("`([a-z-]+)`")
	for _, m := range regexp.MustCompile("(?m)^   \\| ((?:`[a-z-]+`(?:, )?)+) \\| (workload|host) \\| `(\\w+)` \\| .* \\| (\\d+) min \\|$").FindAllStringSubmatch(string(b), -1) {
		for _, name := range ids.FindAllStringSubmatch(m[1], -1) {
			entity := m[2]
			if strings.HasPrefix(name[1], "node-") {
				entity = "node" // a host condition is two rules, one for a node
			}
			want[name[1]] = row{entity, m[3], m[4] + "m"}
		}
	}
	list, err := os.ReadFile(filepath.Join(root, data, "ids.txt"))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := readIDs(list)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]row{}
	files, err := ruleFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var file ruleFile
		if err := yaml.Unmarshal(b, &file); err != nil {
			t.Fatal(err)
		}
		for _, g := range file.Groups {
			for _, r := range g.Rules {
				rid := r.Labels["rule_id"]
				got[rid] = row{listed[rid].entity, r.Labels["signal_type"], r.For}
			}
		}
	}
	if len(want) != 15 || !maps.Equal(got, want) {
		t.Errorf("the files hold %v,\nthe record %v", got, want)
	}
}
