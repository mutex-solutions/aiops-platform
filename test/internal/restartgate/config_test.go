// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfigIsTheScaleOfTheDecision(t *testing.T) {
	c, err := FromEnv(env(nil))
	want := Config{Cycles: 10, Rate: 100, RecoveryIDs: 1000, Before: 15 * time.Second, After: 45 * time.Second,
		Hold: 200 * time.Millisecond, OpTimeout: 5 * time.Second, Recovery: 5 * time.Second, Complete: 30 * time.Second}
	if err != nil || c != want || !c.Acceptance() || c.Arrivals() != 6000 || c.Interval() != 10*time.Millisecond {
		t.Fatalf("the defaults are %+v, %v, want the scale of ADR-064 decision 40", c, err)
	}
	c, err = FromEnv(env(map[string]string{"AIOPS_RESTART_PROVIDER": "kv-postgres", "AIOPS_RESTART_CYCLES": "30"}))
	if c.Drain = 10 * time.Second; err != nil || c.Provider != "kv-postgres" || c.Cycles != 30 || !c.Acceptance() {
		t.Fatalf("the full run: %+v, %v", c, err)
	}
}

func TestConfigRefusesALargerRunAndALooserLimit(t *testing.T) {
	for _, bad := range []map[string]string{
		{"CYCLES": "31"}, {"CYCLES": "0"}, {"CYCLES": "x"}, {"RATE": "101"}, {"RECOVERY_IDS": "1001"},
		{"BEFORE": "16s"}, {"AFTER": "46s"}, {"BEFORE": "15"}, {"HOLD": "201ms"}, {"OP_TIMEOUT": "6s"}, {"RECOVERY": "5001ms"},
		{"COMPLETE": "31s"}, {"COMPLETE": "0s"}, {"HOLD": "-1ms"},
		{"BEFORE": "100ms"},            // shorter than the hold
		{"AFTER": "14s"},               // 5 s of recovery and 10 s of new ids do not fit
		{"RATE": "20", "AFTER": "45s"}, // 1,000 ids at 20 a second take 50 s
	} {
		named := map[string]string{}
		for k, v := range bad {
			named["AIOPS_RESTART_"+k] = v
		}
		if c, err := FromEnv(env(named)); err == nil {
			t.Errorf("%v gives %+v, want a refusal", bad, c)
		}
	}
}

func TestAReducedRunIsNoAcceptance(t *testing.T) {
	short := map[string]string{"AIOPS_RESTART_BEFORE": "5s", "AIOPS_RESTART_AFTER": "15s", "AIOPS_RESTART_CYCLES": "1"} // the run of infra-suites
	if c, err := FromEnv(env(short)); err != nil || c.Acceptance() || c.Arrivals() != 2000 {
		t.Fatalf("the short run: %+v, %v", c, err)
	}
	for name, value := range map[string]string{"CYCLES": "9", "RATE": "99", "RECOVERY_IDS": "999", "BEFORE": "14s", "AFTER": "44s", "HOLD": "100ms",
		"OP_TIMEOUT": "4s", "RECOVERY": "4s", "COMPLETE": "29s"} {
		if c, err := FromEnv(env(map[string]string{"AIOPS_RESTART_" + name: value})); err != nil || c.Acceptance() {
			t.Errorf("with %s=%s: acceptance %t, %v", name, value, c.Acceptance(), err)
		}
	}
}
