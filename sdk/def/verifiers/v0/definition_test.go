// SPDX-License-Identifier: Apache-2.0

package verifiers_test

import (
	"testing"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	verifiers "github.com/mutex-solutions/aiops-platform/sdk/def/verifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{verifiers.Key}})
}

func TestJudge(t *testing.T) {
	cond := func(f verifiers.Finding) verifiers.Answer {
		return verifiers.Answer{Question: verifiers.Condition, Finding: f}
	}
	write := func(f verifiers.Finding) verifiers.Answer {
		return verifiers.Answer{Question: verifiers.Write, Finding: f}
	}
	gone, stays, blind := cond(verifiers.Cleared), cond(verifiers.NotYet), cond(verifiers.Unreadable)
	written, missing, dark := write(verifiers.Written), write(verifiers.NotWritten), write(verifiers.Unreadable)
	for _, c := range []struct {
		round  []verifiers.Answer
		early  changes.Verdict // the verdict in a round before the last
		last   changes.Verdict
		reason string
	}{
		{[]verifiers.Answer{gone}, changes.VerdictCleared, changes.VerdictCleared, ""},
		{[]verifiers.Answer{gone, missing}, changes.VerdictCleared, changes.VerdictCleared, ""},
		{[]verifiers.Answer{gone, stays, written}, "", changes.VerdictStillPresent, ""},
		{[]verifiers.Answer{gone, blind}, changes.VerdictCleared, changes.VerdictCleared, ""},
		{[]verifiers.Answer{stays, written}, "", changes.VerdictStillPresent, ""},
		{[]verifiers.Answer{stays, blind, written}, "", changes.VerdictStillPresent, ""},
		{[]verifiers.Answer{stays, missing}, "", changes.VerdictFailed, ""},
		{[]verifiers.Answer{stays, written, missing, dark}, "", changes.VerdictFailed, ""},
		{[]verifiers.Answer{stays, written, dark}, "", changes.VerdictUncertain, changes.Unreadable},
		{[]verifiers.Answer{stays}, "", changes.VerdictUncertain, changes.Unreadable},
		{nil, "", changes.VerdictUncertain, changes.Unreadable},
		{[]verifiers.Answer{written}, "", changes.VerdictUncertain, changes.NoData},
		{[]verifiers.Answer{written, blind}, "", changes.VerdictUncertain, changes.NoData},
	} {
		if v, reason, ok := verifiers.Judge(c.round, false); v != c.early || reason != "" || ok != (c.early != "") {
			t.Errorf("Judge(%v) before the last round = %q, %q, %v; want %q", c.round, v, reason, ok, c.early)
		}
		if v, reason, ok := verifiers.Judge(c.round, true); v != c.last || reason != c.reason || !ok {
			t.Errorf("Judge(%v) = %q, %q, %v; want %q, %q", c.round, v, reason, ok, c.last, c.reason)
		}
	}
}

func TestAdmits(t *testing.T) {
	for q, want := range map[verifiers.Question]string{verifiers.Condition: "cleared not_yet unreadable", verifiers.Write: "written not_written unreadable", "": ""} {
		got := ""
		for _, f := range []verifiers.Finding{verifiers.Cleared, verifiers.NotYet, verifiers.Written, verifiers.NotWritten, verifiers.Unreadable, ""} {
			if q.Admits(f) {
				got += " " + string(f)
			}
		}
		if got != "" && got[1:] != want || got == "" && want != "" {
			t.Errorf("the answers to %q are%s, want %s", q, got, want)
		}
	}
}
