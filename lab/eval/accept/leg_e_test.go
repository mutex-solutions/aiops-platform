// SPDX-License-Identifier: Apache-2.0

package accept_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/eval/accept"
)

func theCases(t *testing.T) *eval.Set {
	t.Helper()
	set, err := eval.Load(os.DirFS(filepath.Join("..", "..")))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// TestTheCaseSetOfLegE: the case set of the lab is one by which leg E can be accepted
// (docs/architecture/00-decisions.md section 7.1): at least 24 cases, 12 of a workload, 8 of a host and 4 with no
// fault, and one that is the case of leg A. This runs no case, and with no reading there is nothing to accept.
func TestTheCaseSetOfLegE(t *testing.T) {
	set, of, legA, echoed := theCases(t), map[string]int{}, 0, 0
	for _, c := range set.Cases {
		of[c.Target]++
		if slices.Contains(c.Tags, "leg-a") {
			legA++
		}
		if set.Truth[c.ID].Echoed() {
			echoed++
		}
	}
	if echoed != 19 { // ADR-027 decision 31 has the number, and the table of a reading says it
		t.Errorf("an answer that names what alerts is right in %d cases, want 19", echoed)
	}
	if of["workload"] < 12 || of["host"] < 8 || of["none"] < 4 || legA != 1 {
		t.Errorf("the set has the cases %v, and %d of leg A", of, legA)
	}
	if text, err := accept.LegE(set, nil); err == nil {
		t.Errorf("no reading at all is accepted:\n%s", text)
	}
	t.Logf("%d cases, case set %s: a reading is %d case-runs", len(set.Cases), set.Hash, 2*3*len(set.Cases))
}

// TestLegE is leg E on a reading that a maintainer made with aiopsctl eval on lab/run/live, whose directory
// AIOPS_ACCEPTANCE_READING names. It grades nothing again and sets no floor of accuracy.
func TestLegE(t *testing.T) {
	dir := os.Getenv("AIOPS_ACCEPTANCE_READING")
	if dir == "" {
		t.Skip("AIOPS_ACCEPTANCE_READING is unset: make leg-e-live sets it to the directory of a reading")
	}
	f, err := os.Open(filepath.Join(dir, "results.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := eval.Read[eval.Result](f)
	if err != nil {
		t.Fatal(err)
	}
	text, err := accept.LegE(theCases(t), rows)
	t.Log(text)
	if err != nil {
		t.Error(err)
	}
}
