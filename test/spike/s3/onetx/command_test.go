// SPDX-License-Identifier: Apache-2.0

// Package onetx measures the transaction that ADR-045 allows: a plugin's state change with
// its job, its event, its kv entry and an audit row, on the real providers (ADR-064
// decision 25). README.md has the command and what its files say.
package onetx

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// measureS3 runs this binary as the command of README.md does.
func measureS3(t testing.TB, args ...string) (out string, err error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.v", "-test.run=^TestMeasureS3$", "-test.timeout=5m"}, args...)...)
	raw, err := cmd.CombinedOutput()
	return string(raw), err
}

// TestMeasureCommandOnDSN runs the command as a rehearsal of a few seconds, reads its three
// files, and asks for the same run as evidence, which it is not.
func TestMeasureCommandOnDSN(t *testing.T) {
	if strings.TrimSpace(os.Getenv("AIOPS_TEST_DSN")) == "" {
		t.Skip("AIOPS_TEST_DSN is unset; set it to run this case on PostgreSQL")
	}
	dir := filepath.Join(t.TempDir(), "results")
	small := []string{"-repetitions", "2", "-warmup", "500ms", "-window", "1s", "-rate", "40", "-out", dir}
	if out, err := measureS3(t, small...); err == nil || !strings.Contains(out, "this run would be no evidence: ") {
		t.Fatalf("a short run without -rehearsal: %v\n%s", err, out)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the refused run wrote results")
	}
	rehearsal, err := measureS3(t, append(small, "-rehearsal")...)
	if err != nil {
		t.Fatalf("the rehearsal: %v\n%s", err, rehearsal)
	}
	read := func(name string, raw []byte, v any) {
		t.Helper()
		var err error
		if raw == nil {
			raw, err = os.ReadFile(filepath.Join(dir, name))
		}
		if err == nil {
			err = json.Unmarshal(raw, v)
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var record struct {
		Settings struct{ Rehearsal bool }
		Database map[string]string
		Refusals []string `json:"why_this_is_no_evidence"`
	}
	if read("record.json", nil, &record); !record.Settings.Rehearsal || record.Database["fsync"] == "" || len(record.Refusals) == 0 {
		t.Errorf("record.json: %+v", record)
	}
	lines, err := os.ReadFile(filepath.Join(dir, "runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var arms []string
	for line := range strings.Lines(string(lines)) {
		var run struct {
			Arm       string
			Scheduled int
			Outcomes  map[string]struct{ N int }
			WarmUp    map[string]int `json:"warm_up"`
			Ledger    map[string]int
		}
		read("runs.jsonl", []byte(line), &run)
		arms = append(arms, run.Arm)
		// 60 ids of the load and the two that open a run, all of them whole.
		if run.Scheduled != 40 || run.Outcomes["committed"].N != 40 || run.WarmUp["committed"] != 20 || run.Ledger["whole"] != 62 || run.Ledger["partial_commits"] != 0 || run.Ledger["committed_ids_missing"] != 0 {
			t.Errorf("a run: %+v", run)
		}
	}
	if t.Failed() { // the command says why an arrival did not commit
		t.Logf("the rehearsal:\n%s", rehearsal)
	}
	if got := strings.Join(arms, " "); got != "protected cost-control cost-control protected" {
		t.Errorf("the arms ran as %q, want them to alternate", got)
	}
	var summary struct {
		Verdict     string
		ProbesHeld  map[string]int `json:"probes_held"`
		Protected   struct{ Runs int }
		CostControl struct{ Runs int } `json:"cost_control"`
	}
	read("summary.json", nil, &summary)
	if summary.Verdict != "rehearsal" || summary.Protected.Runs != 2 || summary.CostControl.Runs != 2 {
		t.Errorf("summary.json: %+v", summary)
	}
	for _, probe := range []string{"cross_scope_read", "cross_scope_write", "unauthorised_schema_write", "leaked_setting"} {
		if summary.ProbesHeld[probe] < 2 {
			t.Errorf("the probe %s held %d times in two runs", probe, summary.ProbesHeld[probe])
		}
	}
	// The files of a run stay: they may be evidence.
	if out, err := measureS3(t, append(small, "-rehearsal")...); err == nil {
		t.Errorf("a second run into the same directory was taken:\n%s", out)
	}
}
