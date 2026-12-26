// SPDX-License-Identifier: Apache-2.0

package llm_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{llm.Key}, Signed: []string{"llm/request", "llm/route"},
		Hooks:   []deftest.Hook{deftest.Gate(llm.Requests), deftest.Waterfall(llm.Routes.Waterfall)},
		Provide: func(c *kernel.Context) error { return llm.Key.Provide(c, nil) }})
}

func TestARunIsCheckedBeforeItOpens(t *testing.T) {
	good := llm.Run{ID: "r-1", Pillar: "incident", Kind: "ask", Instance: "harness-1", Lowest: llm.Fast, Highest: llm.Deep,
		Caps: llm.Caps{Steps: 1, InputTokens: 1, OutputTokens: 1, Deadline: time.Second}}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*llm.Run){
		"no id":               func(r *llm.Run) { r.ID = "" },
		"no pillar":           func(r *llm.Run) { r.Pillar = "" },
		"no kind":             func(r *llm.Run) { r.Kind = "" },
		"no cap on steps":     func(r *llm.Run) { r.Caps.Steps = 0 },
		"no cap on input":     func(r *llm.Run) { r.Caps.InputTokens = 0 },
		"no cap on output":    func(r *llm.Run) { r.Caps.OutputTokens = -1 },
		"no deadline":         func(r *llm.Run) { r.Caps.Deadline = 0 },
		"a range upside down": func(r *llm.Run) { r.Lowest, r.Highest = llm.Deep, llm.Fast },
		"no lowest tier":      func(r *llm.Run) { r.Lowest = "" },
		"an unknown tier":     func(r *llm.Run) { r.Highest = "best" },
		"an instance with #":  func(r *llm.Run) { r.Instance = "a#b" },
	} {
		r := good
		change(&r)
		if err := r.Check(); !errors.Is(err, llm.ErrRun) {
			t.Errorf("%s: Check = %v, want ErrRun", name, err)
		}
	}
	if got := llm.Between(llm.Standard, llm.Deep); !slices.Equal(got, []llm.Tier{llm.Standard, llm.Deep}) {
		t.Errorf("Between(standard, deep) = %v", got)
	}
}

func TestABudgetSaysItsAmount(t *testing.T) {
	b := &llm.Budget{Unit: llm.USD, Amount: 20_000_000, Needed: 65_537, Resets: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	if got, want := b.Error(), "llm: the budget of the day, 20.000000 USD, does not cover 0.065537 USD; the next one starts at 2026-01-02T00:00:00Z"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if got := llm.Runs.Text(100); got != "100 runs" {
		t.Errorf("Text = %q", got)
	}
}
