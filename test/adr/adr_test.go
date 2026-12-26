// SPDX-License-Identifier: Apache-2.0

// Package adr holds the records of docs/adr that a roadmap step is due against the index of
// 08-profiles-roadmap-adrs.md section 3.1 and that of 00-decisions.md section 9.
package adr

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const root = "../.."

// The marks of 00 section 8.1, and the two sentences that go with one (08 section 5.2, T3).
const statement = "The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates."

var marks = regexp.MustCompile(`(?i)\b(grafana|loki|tempo|mimir|pyroscope|logql|traceql|alloy|beyla)\b`)

// The records that S8b is due (08 section 2.2, "ADRs and owner answers due").
var dueS8b = []string{"003", "004", "005", "018", "019", "021", "026", "055"}

func read(t testing.TB, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// record returns the text of the one file of ADR-n.
func record(t testing.TB, n string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "docs/adr", "ADR-"+n+"-*.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("ADR-%s: %d files, want one (%v)", n, len(files), err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheRecordsDueAtS8bAreDecided(t *testing.T) {
	index := map[string]string{
		"08": read(t, "docs/architecture/08-profiles-roadmap-adrs.md"),
		"00": read(t, "docs/architecture/00-decisions.md"),
	}
	status := regexp.MustCompile(`(?m)^- Status: \*\*.*\baccepted 2026-`)
	for _, n := range dueS8b {
		text := record(t, n)
		for _, want := range []string{"# ADR-" + n + ": ", "\n## Context\n", "\n## Decision", "\n## Consequences\n"} {
			if !strings.Contains(text, want) {
				t.Errorf("ADR-%s holds no %q", n, want)
			}
		}
		if !status.MatchString(text) {
			t.Errorf("the status of ADR-%s does not say accepted", n)
		}
		if marks.MatchString(text) && !strings.Contains(text, statement) {
			t.Errorf("ADR-%s names a mark without the statement of 08 section 5.2", n)
		}
		for doc, all := range index {
			row := regexp.MustCompile(`(?m)^\| ADR-` + n + ` \|.*$`).FindString(all)
			if !strings.Contains(strings.ToLower(row), "accepted 2026-12-23") {
				t.Errorf("the row of ADR-%s in %s does not say that it is accepted", n, doc)
			}
		}
	}
}

// While the lawyer's answer on licence record Q3 is missing, 0.1.0 ships providers only (W11).
func TestOnCallShipsProvidersOnly(t *testing.T) {
	if text := record(t, "055"); !strings.Contains(text, "providers only") {
		t.Error("ADR-055 does not say providers only")
	}
	if _, err := os.Stat(filepath.Join(root, "plugins/on-call-provider-builtin")); err == nil {
		t.Error("plugins/on-call-provider-builtin exists before the answer on Q3")
	}
	profiles, err := filepath.Glob(filepath.Join(root, "dist/profiles/*/profile.yaml"))
	if err != nil || len(profiles) == 0 {
		t.Fatalf("no profile found (%v)", err)
	}
	for _, p := range profiles {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "aiops-oncall") {
			t.Errorf("%s lists an on-call bundle", p)
		}
	}
	// Whoever writes a profile or the acceptance scripts reads them in the architecture.
	docs, err := filepath.Glob(filepath.Join(root, "docs/architecture/*.md"))
	if err != nil || len(docs) == 0 {
		t.Fatalf("no architecture found (%v)", err)
	}
	listed := regexp.MustCompile("(?m)^bundles: .*aiops-oncall.*$|^.*(?:compose|composes) `aiops-oncall`.*$|^\\| `aiops-oncall`.*$")
	for _, d := range docs {
		data, err := os.ReadFile(d)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range listed.FindAllString(string(data), -1) {
			if !strings.Contains(line, "ADR-055") {
				t.Errorf("%s has an on-call bundle in a profile and does not say that 0.1.0 has none: %.120s", filepath.Base(d), line)
			}
		}
	}
}

// The plugin for an on-call engine and its bundle have generic ids, since the mark of the engine is not
// cleared (00-decisions.md section 8.1), and the files of the set name them so. The dated notes of 00 keep
// what was decided at their time.
func TestTheArchitectureNamesTheOnCallPluginAsItIsBuilt(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(root, "docs/architecture", "0[1-9]-*.md"))
	if err != nil || len(files) != 9 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	built := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		built += strings.Count(string(data), "on-call-provider-external") + strings.Count(string(data), "aiops-oncall-external")
		for _, old := range []string{"on-call-provider-goalert", "aiops-oncall-goalert"} {
			if strings.Contains(string(data), old) {
				t.Errorf("%s has the id %s", f, old)
			}
		}
	}
	for _, id := range []string{"plugins/on-call-provider-external", "dist/bundles/aiops-oncall-external"} {
		if _, err := os.Stat(filepath.Join(root, id)); err != nil || built == 0 {
			t.Errorf("%s is not built, or not named: %v", id, err)
		}
	}
}
