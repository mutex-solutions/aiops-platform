// SPDX-License-Identifier: Apache-2.0

// Package restartgate judges the restart of an infrastructure provider in place, under
// load (ADR-064 decision 40): the ledger of what the load did, the six bounds of each
// restart cycle with the check that work was in flight, and the leak accounting of
// docs/design/s0-spike-criteria.md section 10. It is the part of the S0 restart harness
// that needs no store and no process of its own; it starts nothing and restarts nothing.
//
// The load drives OpenLoop and records each operation in a Ledger. Of each cycle it cuts
// the operations and reconciles them with what the stores hold (Reconcile), reads the
// fibers from the record of the kernel (Fibers) and what the process owns (Process), and
// writes a Cycle. Evaluate judges the cycles.
package restartgate

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// HTTPServer is the provider whose operations are the requests to its route. At S3 the 401
// of the guard completes one, and so does the 503 of an owner that is not ACTIVE, while the
// owner is away; so bounds 3 and 4 read for it as "every request gets its answer within
// the operation timeout" (decision 40).
const HTTPServer = "http-server"

// FullCycles is the count of cycles of the full run (decision 40, scale). The default is
// the count of the exit job.
const FullCycles = 30

// Config is one run of the case for one provider.
type Config struct {
	Provider    string        `json:"provider"`    // the id of its row and the last part of its plugin id, "kv-postgres"
	Cycles      int           `json:"cycles"`      // restarts, one after another
	Rate        int           `json:"rate"`        // operations a second, open loop
	RecoveryIDs int           `json:"recoveryIDs"` // the new ids of bound 4
	Before      time.Duration `json:"before"`      // load before the restart request
	After       time.Duration `json:"after"`       // load after it
	Hold        time.Duration `json:"hold"`        // how long before the request the work in flight is opened
	OpTimeout   time.Duration `json:"opTimeout"`   // of one operation, from its scheduled moment, its retries included
	Recovery    time.Duration `json:"recovery"`    // the limit of bound 2
	Complete    time.Duration `json:"complete"`    // the limit of bound 3

	// Drain is the limit of bound 5, the drainDeadline of the limits file that the process
	// runs with. The caller sets it from that file: no variable names it, and with none
	// bound 5 fails.
	Drain time.Duration `json:"drain"`
}

// frozen is the scale of decision 40.
var frozen = Config{Cycles: 10, Rate: 100, RecoveryIDs: 1000, Before: 15 * time.Second, After: 45 * time.Second,
	Hold: 200 * time.Millisecond, OpTimeout: 5 * time.Second, Recovery: 5 * time.Second, Complete: 30 * time.Second}

// FromEnv reads a run from the variables AIOPS_RESTART_PROVIDER, _CYCLES, _RATE,
// _RECOVERY_IDS, _BEFORE, _AFTER, _HOLD, _OP_TIMEOUT, _RECOVERY and _COMPLETE. What is not
// set has the value of decision 40. A variable makes a run smaller or a limit tighter and
// never the reverse; Cycles alone goes up, to FullCycles.
func FromEnv(get func(string) string) (Config, error) {
	c := frozen
	c.Provider = get("AIOPS_RESTART_PROVIDER")
	for _, v := range []struct {
		name string
		dst  *int
		high int
	}{{"CYCLES", &c.Cycles, FullCycles}, {"RATE", &c.Rate, c.Rate}, {"RECOVERY_IDS", &c.RecoveryIDs, c.RecoveryIDs}} {
		text := get("AIOPS_RESTART_" + v.name)
		if text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > v.high {
			return Config{}, fmt.Errorf("AIOPS_RESTART_%s is a whole number from 1 to %d, got %q", v.name, v.high, text)
		}
		*v.dst = n
	}
	for _, v := range []struct {
		name string
		dst  *time.Duration
	}{{"BEFORE", &c.Before}, {"AFTER", &c.After}, {"HOLD", &c.Hold}, {"OP_TIMEOUT", &c.OpTimeout}, {"RECOVERY", &c.Recovery}, {"COMPLETE", &c.Complete}} {
		text := get("AIOPS_RESTART_" + v.name)
		if text == "" {
			continue
		}
		d, err := time.ParseDuration(text)
		if err != nil || d <= 0 || d > *v.dst {
			return Config{}, fmt.Errorf("AIOPS_RESTART_%s is a duration above zero and at most %s, got %q", v.name, *v.dst, text)
		}
		*v.dst = d
	}
	if c.Before < c.Hold {
		return Config{}, errors.New("AIOPS_RESTART_BEFORE is shorter than the hold: no work is in flight at the restart request")
	}
	if need := c.Recovery + time.Duration(c.RecoveryIDs)*c.Interval(); c.After < need {
		return Config{}, fmt.Errorf("AIOPS_RESTART_AFTER is %s, and the recovery and the new ids after it need %s", c.After, need)
	}
	return c, nil
}

// Interval is the time between two operations of the schedule.
func (c Config) Interval() time.Duration { return time.Second / time.Duration(c.Rate) }

// Arrivals is the count of the operations that the schedule holds in one cycle.
func (c Config) Arrivals() int { return int((c.Before + c.After) / c.Interval()) }

// Acceptance says that the run has the scale of decision 40, so that a pass is evidence for
// the exit. It is false for any value that is not that of the decision, more cycles apart.
func (c Config) Acceptance() bool {
	c.Provider, c.Drain, c.Cycles = "", 0, min(c.Cycles, frozen.Cycles)
	return c == frozen
}

func (c Config) routed() bool { return c.Provider == HTTPServer }
