// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The host runbook of the default pack asks for change evidence by the contract (ADR-025 decisions
// 18 to 21): evidence and source are labels and stand in the selector, the four others are metadata
// and stand behind it, with the values of the closed lists; it names every operation and has a query
// for each source and a section for each alert of a host. Each metric that it asks for is shipped.
func TestTheHostRunbook(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root, "dist/bundles/aiops-datasources/runbooks/host.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	record, err := os.ReadFile(filepath.Join(root, "docs/adr/ADR-025-identity-and-labels.md"))
	if err != nil {
		t.Fatal(err)
	}
	word := regexp.MustCompile("`([a-z-]+)`")
	list := func(s string) (out []string) {
		for _, m := range word.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return out
	}
	allowed := map[string][]string{"evidence": {"change"}, "outcome": {"succeeded", "failed"}}
	for _, m := range regexp.MustCompile("(?m)^    \\| `(package|privileged-command|unit)` \\| ([^|]+) \\|").FindAllStringSubmatch(string(record), -1) {
		allowed["source"] = append(allowed["source"], m[1])
		allowed["operation"] = append(allowed["operation"], list(m[2])...)
	}
	if len(allowed["source"]) != 3 || len(allowed["operation"]) != 12 {
		t.Fatalf("the record gives %v", allowed)
	}
	for _, values := range allowed {
		for _, v := range values {
			if !strings.Contains(text, "`"+v+"`") {
				t.Errorf("the runbook does not explain %s", v)
			}
		}
	}

	query := regexp.MustCompile("(?ms)^```(\\w+)\n(.*?)\n```$")
	logs := regexp.MustCompile(`^\{([^}]*)\}((?: (?:\|= "[^"]+"|\|~ "[^"]+"|\| \w+(?:=|!=|=~)"[^"]+"))*)$`)
	field := regexp.MustCompile(`(\w+)(?:=|!=|=~)"([^"]*)"`)
	asked := map[string]bool{}
	var metrics []string
	for _, m := range query.FindAllStringSubmatch(text, -1) {
		if m[1] == "promql" {
			metrics = append(metrics, m[2])
			continue
		}
		p := logs.FindStringSubmatch(m[2])
		if m[1] != "logql" || p == nil {
			t.Errorf("a block of %s: %s", m[1], m[2])
			continue
		}
		for part, names := range map[string][]string{p[1]: {"evidence", "source", "fleet_collector_id"}, p[2]: {"operation", "outcome", "actor", "target", "unit", "identifier", "level"}} {
			for _, f := range field.FindAllStringSubmatch(part, -1) {
				if !slices.Contains(names, f[1]) {
					t.Errorf("%s stands at the wrong place in %s", f[1], m[2])
				}
				asked[f[1]+"="+f[2]] = true
				for v := range strings.SplitSeq(f[2], "|") {
					if values := allowed[f[1]]; values != nil && !slices.Contains(values, v) {
						t.Errorf("%s has no value %s: %s", f[1], v, m[2])
					}
				}
			}
		}
		if !strings.Contains(p[1], `fleet_collector_id="HOST"`) {
			t.Errorf("a query of every host: %s", m[2])
		}
	}
	for _, source := range allowed["source"] {
		if !asked["source="+source] {
			t.Errorf("no query for the source %s", source)
		}
	}

	l := &linter{root: root}
	l.ids, err = readIDs(mustRead(t, data+"/ids.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for name, is := range l.ids {
		if is.entity == "host" && !strings.Contains(text, "### `"+name+"`\n") {
			t.Errorf("no section for the alert %s", name)
		}
	}
	ships := string(mustRead(t, data+"/series/host.txt"))
	var rules []string
	for i, q := range metrics {
		for _, name := range reads(rule{Expr: q}) {
			if !strings.Contains(ships, "\n"+name+"\n") {
				t.Errorf("no host ships %s: %s", name, q)
			}
		}
		expr, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, fmt.Sprintf("  - {record: \"q:%d\", expr: %s}\n", i, expr))
	}
	bin := os.Getenv("AIOPS_PROMTOOL")
	if bin == "" {
		return // make rule-lint has the checker read them too
	}
	file := filepath.Join(t.TempDir(), "queries.yaml")
	if err := os.WriteFile(file, []byte("groups:\n- name: queries\n  rules:\n"+strings.Join(rules, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "check", "rules", file).CombinedOutput(); err != nil {
		t.Errorf("a query for metrics does not parse: %v\n%s", err, out)
	}
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
