// SPDX-License-Identifier: Apache-2.0

package loadersmoke

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/serve"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	plugininventory "github.com/mutex-solutions/aiops-platform/sdk/def/plugininventory/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	inventoryprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/inventory-probe"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// inventoryRows adds the inventory and its consumer to the smoke profile, with a row that
// fails its Apply, for which restart-policy gives up at once, one that waits for the key of
// its own inject, and a group that waits with its child.
const inventoryRows = `- {id: restart-policy, config: {maxFailures: 1, window: 1m, backoffMin: 20ms, backoffMax: 100ms, factor: 2, infrastructure: [toy.store]}}
- insert:
    - {id: plugin-inventory, plugin: aiops/plugin-inventory, roles: [api]}
    - {id: inventory-probe, plugin: aiops-test/inventory-probe, roles: [api], config: {health: degraded, inspect: broken}}
    - {id: broken, plugin: aiops-test/fail-apply, roles: [api], config: {message: broken on purpose}}
    - {id: waits, plugin: aiops-test/toy-consumer, roles: [api], inject: [toy.fault]}
    - {id: held, plugin: core:group, roles: [api], inject: [toy.fault], config: [{id: child, plugin: aiops-test/toy-consumer, roles: [api]}]}
`

// inventory polls the file of the probe until ok holds, within a bound.
func (p *process) inventory(ok func(inventoryprobe.State) bool) inventoryprobe.State {
	p.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var s inventoryprobe.State
		if p.read(inventoryprobe.File, &s) && ok(s) {
			return s
		}
		if time.Now().After(end) {
			p.t.Fatalf("timed out; last state %+v; stderr:\n%s", s, p.stderr.String())
		}
	}
}

// status polls the status file until ok holds, within a bound.
func (p *process) status(ok func(serve.Status) bool) serve.Status {
	p.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var s serve.Status // a new one, since a field that the file omits keeps its value
		if p.read(serve.StatusFile, &s) && ok(s) {
			return s
		}
		if time.Now().After(end) {
			p.t.Fatalf("status %+v; stderr:\n%s", s, p.stderr.String())
		}
	}
}

func inventoryRow(s inventoryprobe.State, id string) plugininventory.Row {
	i := slices.IndexFunc(s.Rows, func(r plugininventory.Row) bool { return r.ID == id })
	if i < 0 {
		return plugininventory.Row{}
	}
	return s.Rows[i]
}

// The inventory and run/status.json, which the launcher computes from its static graph and the
// kernel, say the same of each row on the built binary: its state and what it waits for. The
// inventory also says why the FAILED row failed, what the child of a waiting group waits for
// and how the rows are, and follows a generation (03-c3-kernel.md:70).
func TestInventoryAgreesWithStatusFile(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the test binary")
	}
	dir := t.TempDir()
	rows, live := filepath.Join(dir, "inventory.yml"), filepath.Join(dir, "live.yml")
	for at, body := range map[string]string{rows: inventoryRows, live: "- {id: extra, enabled: false}\n"} {
		if err := os.WriteFile(at, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := start(t, build(t), nil, rows, live)
	p.waitState(func(s teststate.State) bool { return s.Ready })
	agree := func(when string, st serve.Status, s inventoryprobe.State) {
		t.Helper()
		if s.Error != "" {
			t.Errorf("%s: the inventory answered %s", when, s.Error)
		}
		listed := 0
		for _, want := range st.Rows {
			if want.ID == "loader" { // the launcher mounts it, and it is no row of the composition
				continue
			}
			listed++
			got := inventoryRow(s, want.ID)
			if string(got.State) != want.State || !slices.Equal(got.WaitsFor, want.WaitsFor) {
				t.Errorf("%s: row %s is %q and waits for %q; the status file says %q and %q", when, want.ID, got.State, got.WaitsFor, want.State, want.WaitsFor)
			}
			if got.Scope != composition.ScopeProcess || (got.Runtime == plugininventory.RuntimeInproc) == strings.HasPrefix(got.Plugin, "core:") || got.Signer != "" ||
				(got.Version == "") == (got.Runtime != "") {
				t.Errorf("%s: row %+v; want process scope, a runtime and a version for a plugin alone, and no signer", when, got)
			}
			if active := got.State == kernel.Active; active != (got.Activations > 0) || active && (got.Fiber == 0 || got.Reason != "") {
				t.Errorf("%s: row %s has the fiber %d, %d activations and the reason %q", when, got.ID, got.Fiber, got.Activations, got.Reason)
			}
		}
		if listed != len(s.Rows) || listed < 10 {
			t.Errorf("%s: the status file has %d rows and the inventory %d", when, listed, len(s.Rows))
		}
	}
	// The status is of the settled tree, so the read is too. The probes of a row are bound by a
	// child of its fiber, after the row is ACTIVE.
	settled := func(s inventoryprobe.State) bool {
		return inventoryRow(s, "broken").State == kernel.Failed && inventoryRow(s, "inventory-probe").Health != "" && !slices.ContainsFunc(s.Rows, func(r plugininventory.Row) bool {
			return r.State == kernel.Loading || r.State == kernel.Unloading
		})
	}
	s := p.inventory(settled)
	agree("at boot", p.status(func(st serve.Status) bool { return st.Phase == "running" }), s)
	for id, want := range map[string]struct {
		state         kernel.State
		waits, reason string
		health        health.Status
	}{
		"broken":           {state: kernel.Failed, reason: "broken on purpose"},
		"waits":            {state: kernel.Pending, waits: "toy.fault"},
		"held":             {state: kernel.Pending, waits: "toy.fault"},
		"held:child":       {state: kernel.Pending, reason: "its group held is PENDING"},
		"inventory-probe":  {state: kernel.Active, health: health.Degraded},
		"plugin-inventory": {state: kernel.Active},
	} {
		got := inventoryRow(s, id)
		if got.State != want.state || strings.Join(got.WaitsFor, " ") != want.waits || got.Health != want.health ||
			!strings.Contains(got.Reason, want.reason) || want.reason == "" && got.Reason != "" {
			t.Errorf("row %+v; want %+v", got, want)
		}
	}
	if s.NotFound || s.Inspected.ID != "broken" || s.Inspected.Reason != inventoryRow(s, "broken").Reason {
		t.Errorf("Inspect answered %+v, not found %v", s.Inspected, s.NotFound)
	}
	if e := inventoryRow(s, "clock").Effects; len(e) == 0 {
		t.Error("the clock row has no effect")
	}

	// A generation gives the waiting rows their provider in place of the broken row: the result
	// is read from the inventory.
	const provider = "- insert:\n    - {id: fault, plugin: aiops-test/fail-apply, roles: [api], config: {failTimes: 0, trigger: never}}\n"
	if op := p.generation(live, 1, "- {id: broken, enabled: false}\n"+provider); op.Status != "passed" {
		t.Fatalf("operation %+v", op)
	}
	s = p.inventory(func(s inventoryprobe.State) bool {
		return s.NotFound && inventoryRow(s, "waits").State == kernel.Active && inventoryRow(s, "held:child").State == kernel.Active
	})
	agree("after the generation", p.status(func(st serve.Status) bool {
		return slices.ContainsFunc(st.Rows, func(r serve.StatusRow) bool { return r.ID == "fault" })
	}), s)
	p.stop()
}
