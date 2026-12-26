// SPDX-License-Identifier: Apache-2.0

package failurematrix

// The harness: it runs every cell of matrix.yaml whose since is S1, S2b, S3 or S5 on the built
// test binary (test/dist/cmd/aiops-test), once for each fault the cell names, and
// asserts the cell's expect (ADR-059 decision 3: S1 passes every cell marked S1 and may
// skip none; a cell of a later step is "not yet" and is never a pass. ADR-063 decision
// 20: from S2b the harness runs every cell whose step is S1 or S2b). The cells of S2b
// run unmarked against the stub remote plugins of test/remotewire/cmd.
//
// HOW A COLUMN ENTERS THE PROCESS (08-profiles-roadmap-adrs.md section 1.6). Each
// scenario is a profile ("smoke", or a variant of it), layer 4 patch files from
// test/dist/patches, a fresh home and the short limits of harness.Limits.
//
//	| Column               | Procedure                                                       |
//	|----------------------|-----------------------------------------------------------------|
//	| Optional row at boot | the fault is an optional row (id "fault", with a row "dependant" |
//	|                      | that injects what it provides) in a --patch file; or, for a      |
//	|                      | layer failure, a missing --patch file. Run until it exits or     |
//	|                      | the launcher says it is running. A fault that is an installed    |
//	|                      | artifact is in the home before boot (installFault), and a patch  |
//	|                      | enables the row "fault" that its bundle inserted disabled, which |
//	|                      | mounts under the artifact's group as "<fault>:fault".            |
//	| Required at boot     | the same with "required: true" on the row; for a layer failure   |
//	|                      | a profile that names a bundle that does not exist.               |
//	| Live recomposition   | the process boots healthy with a live layer file as the last     |
//	|                      | --patch; the test writes the fault into that file and submits    |
//	|                      | one generation through test-submit (the control file); the       |
//	|                      | verdict is read from the state file of test-state. A fault that  |
//	|                      | is a failure after the generation passed (a tracked goroutine, a |
//	|                      | give-up) has a trigger: the test creates run/fault.go once the   |
//	|                      | generation has passed, as in the next column. A fault that fails |
//	|                      | the verdict is rolled back, and the cell says so.                |
//	| While running        | the process boots with the fault latent in a row; once it is     |
//	|                      | running the test creates run/fault.go, the trigger of the fault  |
//	|                      | plugin (a provider fails, a goroutine panics). A fault that is   |
//	|                      | an unload (a disposer or a drain that passes its deadline) is    |
//	|                      | made by a live generation that disables the row: no other event  |
//	|                      | unloads a running fiber without a failure. Where the outcome has |
//	|                      | the provider come back, the test then removes run/fault.go, and  |
//	|                      | the next retry of the provider succeeds.                         |
//	| Tenant tree          | not yet: S4b (the column has no cell of S1)                      |
//
// WHAT IS ASSERTED. exit "running": the launcher's status says phase running, never
// that the process exited, and then the readiness latch, the fiber state of each named
// row (the state file of test-state) and the diagnostic hold in one snapshot, within a
// deadline. exit "nonzero": the process exits, with a code that the scenario fixes
// when boot/run.go does (3 for a required set that is not met, 1 for a refusal, 4 for a
// leak, 5 for a give-up), the diagnostic is in its output, the states are those the
// required-set audit printed (the process is gone, so the state file only says
// DISPOSED), and readiness is not claimed by a final status. A launcher that
// crashed on a Go panic leaves no final status; a dead process is not ready. An outcome
// that one process cannot show whole is run twice, the second time with an expect of
// the harness: an infrastructure provider that fails while running waits an hour for
// its retry in the first run, and in the second, with the short backoff of the smoke
// bundle, restart-policy retries it until it gives up and the process exits with 5.
//
// THE DIAGNOSTIC is a substring of what the process printed (stdout and stderr, which
// hold the log) and, for a live recomposition, of the verdict of reload that test-state
// writes: "reload op <id>: <status> at <stage>: <error>; <row>=<outcome> ...". Reload
// logs nothing itself.
//
// "fault", "dependant" and "required" are row ids of the patch files of test/dist. A
// fault of the remote protocol (plan.remote) is instead a stub main of
// test/remotewire/cmd that harness.Remote installs and starts as the test's own process
// (installRemote); the expect's row "fault" mounts under the stub's group as
// "<fault>:fault".

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

// deviation is a known failure: why in one line, and the text that the failure must
// show among its problems, so that a cell that fails for another reason is not hidden
// by its entry.
type deviation struct{ reason, problem string }

// knownDeviations are the S1 cells whose real behaviour contradicts the outcome the
// table documents. The cell id is "<row>.<column>/<fault>" (row and column are the
// one-based positions in the table, "/<fault>" is left out for a cell with one fault
// "none"). It is empty: the owner decided the twelve cells that were listed here on
// 2026-11-20 (ADR-059 decisions 12 to 15) and each now does what the table says. An entry
// makes the suite report the cell as a deviation and fail; a cell that is listed and
// passes is an error: remove the entry.
var knownDeviations = map[string]deviation{}

// selected says whether the harness runs the cells of a step: S1, S2b, S3 and S5 (ADR-063
// decision 20; ADR-064 decision 40; ADR-066, P21), S3, and S8a (agents_test.go). MATRIX_STEP holds a run to the cells of the one step it
// names: the test job runs the cells of S2b (ADR-063 decision 37), and the s1-suites job every cell.
func selected(since string) bool {
	only := os.Getenv("MATRIX_STEP")
	return (since == "S1" || since == "S2b" || since == "S3" || since == "S5" || since == "S8a") && (only == "" || only == since)
}

// expectedToFail marks the runs of the harness that are expected to fail (ADR-063
// decision 29), by the id of the run and with the reason. Such a run fails and
// does not fail the suite, which reports and counts it; once it passes, the suite fails
// until its mark is removed. make check lists the marks (kernelcheck expectfail).
var expectedToFail = expectfail.Set{}

// cellBudget bounds the run of one (cell, fault).
const cellBudget = 30 * time.Second

// Column kinds.
const (
	colOpt  = "Optional row at boot"
	colReq  = "Required at boot"
	colLive = "Live recomposition"
	colRun  = "While running"
	colTen  = "Tenant tree"
)

var colIdx = map[string]int{colOpt: 1, colReq: 2, colLive: 3, colRun: 4, colTen: 5}

// rowsOf returns the failures of the table in its order, and the one-based position of
// each.
func rowsOf(cells []boot.Cell) ([]string, map[string]int) {
	var order []string
	idx := map[string]int{}
	for _, c := range cells {
		if _, ok := idx[c.Failure]; !ok {
			order = append(order, c.Failure)
			idx[c.Failure] = len(order)
		}
	}
	return order, idx
}

// runID is the id of the run of a cell with one of its faults: "<row>.<column>", the
// one-based positions in the table, and "/<fault>" for a fault that is not "none".
func runID(rowIdx map[string]int, c boot.Cell, fault string) string {
	id := fmt.Sprintf("%d.%d", rowIdx[c.Failure], colIdx[c.Column])
	if fault != "none" {
		id += "/" + fault
	}
	return id
}

// failure rows by the start of their text in the table.
var rowKeys = []struct{ key, prefix string }{
	{"files", "Profile, bundle or"},
	{"unknown", "Plugin id not in"},
	{"gate", "Gate or signature"},
	{"config", "Config fails"},
	{"static", "Static graph error"},
	{"apply", "`Apply` errors"},
	{"noprov", "An injected service"},
	{"infra", "An infrastructure provider"},
	{"policy", "A policy provider"},
	{"listener", "A gate listener"},
	{"broken", "A hook listener"},
	{"tracked", "A tracked goroutine"},
	{"untracked", "An untracked goroutine"},
	{"leak", "A process-scope drain"},
	{"giveup", "`restart-policy` gives up"},
	{"remote", "Remote unreachable"},
	{"disposer", "A tenant-scope disposer"},
	{"kerndb", "`kernel-db` unreachable"},
	{"revoked", "A remote instance is disabled"},
	{"selected", "The harness a pillar"},
	{"worker", "The worker runs out"},
}

func rowKey(failure string) string {
	for _, r := range rowKeys {
		if strings.HasPrefix(failure, r.prefix) {
			return r.key
		}
	}
	return ""
}

// plan is how one (row, column, fault) is run.
type plan struct {
	profile string   // default smoke
	base    []string // patch files of test/dist/patches at boot
	missing bool     // add a --patch file that does not exist
	live    string   // a live generation: the patch file whose content is written to the live layer
	trigger bool     // once running (and, with live, once the generation passed), create run/fault.go
	code    int      // the exit code that boot/run.go fixes for this exit; 0: any non-zero
	env     []string // extra environment variables of the process, NAME=value
	// refsFile: a file of that name in a fresh --refs-dir, written before boot and removed
	// before the live generation is submitted, so a ${file:} reference to it resolves at
	// boot and no longer in the generation.
	refsFile string
	// rolledBack: the live generation's failed verdict must leave the tree as it was,
	// "the composer rolls the scope back" ("Rolled back").
	rolledBack bool
	// rejected: the live generation must be rejected at admission with nothing touched,
	// "Rejected; the row keeps its instance" (ADR-059 decision 16): the process boots to a
	// settled tree first, and every row and every kernel fiber is then as it was.
	rejected bool
	// heal: once the cell's expect holds, resume the instance or remove run/fault.go,
	// so the fault recovers at its next retry; the fault and every row of the
	// expect must then be ACTIVE again
	// ("they return with the provider").
	heal bool
	// label: the label that the kernel's record of the leak must name ("Logged with its
	// label"): the effect or tracked goroutine of the fault that is still open, which
	// boot's log handler prints as label=<label>.
	label string
	// then are more runs of the cell, each with an expect of its own, for the parts of the
	// outcome that the first run cannot show in the same process.
	then []variant
	// install: the fault plugin that the fresh home holds as an installed artifact
	// (installFault).
	install string
	// remote: the fault is a stub main of test/remotewire/cmd, which installRemote
	// installs and starts through harness.Remote; the expect's row "fault" mounts as
	// "<remote>:fault".
	remote string
	// stop: the moment at which the remote instance is stopped with SIGSTOP: "boot"
	// (before the process starts) or "trigger" (with the trigger); "" does not stop it.
	stop string
	// calls: keep asking the caller for another round, each with a new message.
	calls bool
	// fallback: a round answers the echoers fallback for the fault's echoer while the
	// breaker is open.
	fallback bool
	// steady: rows whose kernel fibers must keep their ids across the fault.
	steady []string
	// outage: once the process is healthy the test takes its database away, before the live
	// generation when there is one, and begun is that fault (runKernelDB).
	outage bool
	begun  *outage
}

// row is the row of the state file and the expect that id names: for an installed or
// remote fault, the expect's "fault" is the row that boot mounts under the artifact's
// group, "<fault>:fault".
func (p plan) row(id string) string {
	if id == "fault" && (p.remote != "" || p.install != "") {
		return cmp.Or(p.remote, p.install) + ":fault"
	}
	return id
}

// leakLabel is the label of the open work of each leak fault (test/dist/plugins/<fault>).
var leakLabel = map[string]string{"leaky-goroutine": "leaky", "slow-dispose": "slow-dispose"}

type variant struct {
	name string
	plan
	expect boot.Expect
}

// rejectedLive is a run of the live column whose generation is rejected with nothing
// touched, with the diagnostic that says why.
func rejectedLive(name, diagnostic string, base []string, live string, env ...string) variant {
	return variant{name, plan{base: base, live: live, env: env, rejected: true},
		boot.Expect{Exit: "running", Ready: "true", Diagnostic: diagnostic}}
}

// withRefsFile is v with the --refs-dir file name of plan.refsFile.
func withRefsFile(name string, v variant) variant {
	v.refsFile = name
	return v
}

// liveBase is what the live layer file holds at boot: a valid layer that changes nothing.
const liveBase = "- {id: extra, enabled: false}\n"

// planFor returns the scenario for a cell and one of its faults, and false when this
// harness has none (the test then fails: no cell of S1 or S2b may be skipped). The rows
// "remote" and "disposer" are the stub remote plugins: installRemote installs the one
// that harness.Remote starts, and every cell boots with stub-remote.rows.yml, which
// holds sidecars-static (smoke does not), the dispatcher and the caller.
func planFor(row, col, fault string) (plan, bool) {
	opt, req := fault+".optional", fault+".required"
	switch row {
	case "files":
		switch col {
		case colOpt:
			return plan{missing: true, code: boot.ExitRefused}, true
		case colReq:
			return plan{profile: "smoke-missing-bundle", code: boot.ExitRefused}, true
		case colLive:
			return plan{live: "layer-malformed.yml"}, true
		}
	case "unknown":
		return byColumn(col, plan{base: []string{"unknown-plugin.optional.yml"}},
			plan{base: []string{"unknown-plugin.required.yml"}, code: boot.ExitRefused},
			plan{live: "unknown-plugin.optional.yml"}, plan{}), true
	case "gate":
		if fault != "rogue-provider" { // an installed artifact, whose row under its group a patch enables
			return byColumn(col, plan{install: fault, base: []string{opt + ".yml"}},
				plan{install: fault, base: []string{req + ".yml"}, code: boot.ExitRefused},
				plan{install: fault, live: opt + ".yml"}, plan{}), true
		}
		return byColumn(col, plan{base: []string{"rogue-provider.optional.yml"}},
			plan{base: []string{"rogue-provider.required.yml"}, code: boot.ExitRefused},
			plan{live: "rogue-provider.optional.yml"}, plan{}), true
	case "config":
		// Live: the generation is rejected with nothing touched whether it changes, creates
		// or enables the row, whether the config fails Decode or holds a reference that does
		// not resolve, for the child of a group it replaces, and for any reference while
		// config-refs is not ACTIVE (ADR-059 decision 16). Disabling config-refs is a valid
		// profile while no required row holds a reference (decision 18) and, by decision
		// 24, while no active provider of a required key in the root realm holds one.
		return byColumn(col, plan{base: []string{"bad-config.optional.yml"}},
			plan{base: []string{"bad-config.required.yml"}, code: boot.ExitRequired},
			plan{base: []string{"bad-config.ok.yml"}, live: "bad-config.change.yml", rejected: true, then: []variant{
				rejectedLive("a created row whose config fails Decode", "invalid config", nil, "bad-config.optional.yml"),
				rejectedLive("an enabled row whose config fails Decode", "invalid config", []string{"bad-config.disabled.yml"}, "fault-enabled.yml"),
				rejectedLive("a created row with a reference that does not resolve", "does not resolve", nil, "refs-unresolved.optional.yml"),
				rejectedLive("an enabled row with a reference that does not resolve", "does not resolve", []string{"refs-unresolved.disabled.yml"}, "fault-enabled.yml"),
				rejectedLive("a row given a first reference that does not resolve", "does not resolve", []string{"refs-literal.yml"}, "refs-unresolved.change.yml"),
				// The child's config does not change: only the replacement of its group
				// makes the generation check its reference, which no longer resolves.
				withRefsFile("note", rejectedLive("the child of a replaced group with a reference that does not resolve", "does not resolve",
					[]string{"refs-group.yml"}, "refs-unresolved.group.yml")),
				rejectedLive("a created row with a reference while config-refs is disabled", "rejected", []string{"refs-disabled.yml"}, "refs-env.optional.yml", "AIOPS_REF_NOTE=from-env"),
				// The raw reference decodes and its resolved value does not: only a check of
				// the resolved config refuses it.
				rejectedLive("a created row whose resolved reference fails Decode", "invalid config", nil, "bad-config.refs.optional.yml", "AIOPS_REF_NOTE=refused"),
				rejectedLive("a created row with a reference in the generation that disables config-refs", "config-refs changes in this generation",
					nil, "refs-env.refs-disabled.yml", "AIOPS_REF_NOTE=from-env"),
			}}, plan{}), true
	case "static":
		return byColumn(col, plan{base: []string{"rogue-provider.isolate.yml"}, code: boot.ExitRefused},
			plan{base: []string{"rogue-provider.isolate.required.yml"}, code: boot.ExitRefused},
			plan{live: "rogue-provider.isolate.yml"}, plan{}), true
	case "apply":
		return byColumn(col, plan{base: []string{opt + ".yml"}},
			plan{base: []string{req + ".yml"}, code: boot.ExitRequired},
			plan{live: opt + ".yml", rolledBack: true}, plan{}), true
	case "noprov":
		return byColumn(col, plan{base: []string{"no-provider.optional.yml"}},
			plan{base: []string{"no-provider.required.yml"}, code: boot.ExitRefused},
			plan{live: "no-provider.optional.yml"},
			plan{base: []string{"fail-apply.trigger.optional.yml", "restart-policy.patient.yml"}, trigger: true, heal: true}), true
	case "infra":
		// restart-policy lists toy.fault among its infrastructure keys. The live generation
		// has a slow row, so reload judges it after restart-policy could have retried the
		// fault to its limit; restart-policy holds its retries and its give-up while the
		// operation is in flight (ADR-059 decision 19), so the process is not replaced.
		// While running, the first run sees the fault wait for its retry; the second, with
		// the short backoff, sees restart-policy give up and the process replaced.
		slow, fast := "restart-policy.infra.slow.yml", "restart-policy.infra.yml"
		trig := "fail-apply.trigger.required.yml"
		return byColumn(col, plan{},
			plan{base: []string{slow, "fail-apply.required.yml"}, code: boot.ExitRequired},
			plan{base: []string{fast}, live: "fail-apply.required.slow-row.yml", rolledBack: true},
			plan{base: []string{slow, trig}, trigger: true, then: []variant{{"the give-up",
				plan{base: []string{fast, trig}, trigger: true, code: boot.ExitGaveUp},
				boot.Expect{Exit: "nonzero", Ready: "false", Diagnostic: "infrastructure=true"}}}}), true
	case "tracked":
		return byColumn(col, plan{base: []string{"panic-apply-tracked.optional.yml"}},
			plan{base: []string{"panic-apply-tracked.required.yml"}, code: boot.ExitRequired},
			plan{base: []string{"restart-policy.slow.yml"}, live: "panic-apply-tracked.trigger.required.yml", trigger: true},
			plan{base: []string{"panic-apply-tracked.trigger.required.yml", "restart-policy.slow.yml"}, trigger: true}), true
	case "untracked":
		return byColumn(col, plan{base: []string{"panic-apply-untracked.optional.yml"}, code: 2},
			plan{base: []string{"panic-apply-untracked.required.yml"}, code: 2},
			plan{live: "panic-apply-untracked.optional.yml", code: 2},
			plan{base: []string{"panic-apply-untracked.trigger.optional.yml"}, trigger: true, code: 2}), true
	case "leak":
		p := byColumn(col, plan{base: []string{fault + ".fail-apply.optional.yml"}, code: boot.ExitLeak},
			plan{base: []string{fault + ".fail-apply.required.yml"}, code: boot.ExitRequired},
			plan{live: fault + ".fail-apply.optional.yml", code: boot.ExitLeak},
			plan{base: []string{opt + ".yml"}, live: "fault-disabled.yml", code: boot.ExitLeak})
		p.label = leakLabel[fault]
		return p, true
	case "giveup":
		return byColumn(col, plan{base: []string{"fail-apply.optional.yml"}},
			plan{base: []string{"fail-apply.required.yml"}, code: boot.ExitRequired},
			plan{live: "fail-apply.trigger.required.yml", trigger: true},
			plan{base: []string{"fail-apply.trigger.required.yml"}, trigger: true}), true
	case "remote":
		reconnect := variant{"reconnect",
			plan{remote: fault, base: []string{"stub-remote.rows.yml", fault + ".optional.yml"}, stop: "boot", heal: true},
			boot.Expect{Exit: "running", Ready: "true", States: []boot.StateExpect{{Row: "fault", State: "PENDING"}}, Diagnostic: "handshake"}}
		return byColumn(col,
			// 11.1: the stub is stopped before boot, so the row waits for the handshake;
			// the reconnect variant continues it and the row is ACTIVE again.
			plan{remote: fault, base: []string{"stub-remote.rows.yml", fault + ".optional.yml"}, stop: "boot", then: []variant{reconnect}},
			// 11.2: the row is required, so boot exits 3 with the required-set audit.
			plan{remote: fault, base: []string{"stub-remote.rows.yml", fault + ".required.yml"}, stop: "boot", code: boot.ExitRequired},
			// 11.3: the stopped row is enabled by the live generation; the handshake
			// fails, the verdict is rolled back and the row is disabled again.
			plan{remote: fault, base: []string{"stub-remote.rows.yml"}, stop: "boot", live: fault + ".optional.yml", rolledBack: true},
			// 11.4: the row is ACTIVE first; the trigger stops it, so the breaker opens,
			// the calls fall back and the row unloads after its budget.
			plan{remote: fault, base: []string{"stub-remote.rows.yml", fault + ".optional.yml"}, stop: "trigger", trigger: true,
				calls: true, fallback: true, steady: []string{"dispatch", "caller"}}), true
	case "disposer":
		// 20.3: the remote disposer outlasts Deactivate, not the kernel's
		// dispose deadline. The rest of the process stays up.
		return plan{remote: fault, base: []string{"stub-remote.rows.yml", fault + ".optional.yml"}, live: fault + ".disabled.yml",
			steady: []string{"dispatch", "caller"}}, col == colLive
	case "kerndb":
		// The database is a real one behind a relay (kernel_db_test.go). 22.1 and 22.2:
		// sql-postgres is ACTIVE without it and the consumer, whose schema the database has
		// not said to be applied, is PENDING; the required audit then stops the boot, and
		// the output names the database. 22.3 and 22.4: the relay closes under the traffic
		// of the consumer, in 22.3 before a generation is applied (ADR-064 decision 8).
		base := []string{"kerndb.optional.yml"}
		return byColumn(col, plan{base: base},
			plan{base: []string{"kerndb.required.yml"}, code: boot.ExitRequired},
			plan{base: base, live: "kerndb.live.yml", outage: true}, plan{base: base, outage: true}), col != colTen
	case "policy", "listener", "broken": // the cells of S5, which runPolicy runs (policy_test.go)
		return plan{}, col != colTen
	case "revoked", "selected", "worker": // the cells of S8a, which runAgents runs (agents_test.go)
		return plan{}, true
	}
	return plan{}, false
}

func byColumn(col string, opt, req, live, run plan) plan {
	switch col {
	case colOpt:
		return opt
	case colReq:
		return req
	case colLive:
		return live
	}
	return run
}

// result of one run.
type result struct {
	problems []string // empty: the cell passed
	output   string
}

var stateLine = regexp.MustCompile(`"([a-z:-]+)" is ([A-Z]+)`)

// reloadText renders the last operation of reload as the diagnostic corpus.
func reloadText(s harness.Snapshot) string {
	op := s.State.Reload
	if op == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "reload op %d: %s at %s: %s;", op.ID, op.Status, op.Stage, op.Error)
	for _, v := range op.Verdict {
		fmt.Fprintf(&b, " %s=%s(%s %s)", v.ID, v.Outcome, v.State, v.Detail)
	}
	for _, d := range op.Denied {
		fmt.Fprintf(&b, " denied=%s", d)
	}
	return b.String()
}

// check returns what in s does not match e, for a process that is running.
func checkRunning(e boot.Expect, p plan, s harness.Snapshot) []string {
	var bad []string
	wantReady := e.Ready == "true"
	switch {
	case s.Exited:
		return []string{fmt.Sprintf("the process exited with %d, expect: running", s.Code)}
	case !s.Running():
		bad = append(bad, "the launcher is not in phase running")
	case s.Status.Ready != wantReady:
		bad = append(bad, fmt.Sprintf("ready is %v, expect %v", s.Status.Ready, wantReady))
	}
	if p.live != "" && !s.OpDone(1) {
		bad = append(bad, "the live generation has no verdict yet")
	}
	for _, st := range e.States {
		id := p.row(st.Row)
		if got := s.RowState(id); got != st.State {
			bad = append(bad, fmt.Sprintf("row %s is %q, expect %s", id, got, st.State))
		}
	}
	if !strings.Contains(s.Output+"\n"+reloadText(s), e.Diagnostic) {
		bad = append(bad, fmt.Sprintf("the diagnostic %q is not in the output or the verdict", e.Diagnostic))
	}
	return bad
}

// checkExited returns what does not match e, for a process that exited.
func checkExited(e boot.Expect, p plan, s harness.Snapshot) []string {
	var bad []string
	switch {
	case !s.Exited:
		return []string{"the process did not exit, expect: nonzero"}
	case s.Code == 0:
		bad = append(bad, "the process exited with 0, expect non-zero")
	case p.code != 0 && s.Code != p.code:
		bad = append(bad, fmt.Sprintf("the process exited with %d, boot/run.go fixes %d here", s.Code, p.code))
	}
	if s.HaveStatus && s.Status.Phase == "stopped" && s.Status.Ready {
		bad = append(bad, "the final status says ready")
	}
	if !strings.Contains(s.Output+"\n"+reloadText(s), e.Diagnostic) {
		bad = append(bad, fmt.Sprintf("the diagnostic %q is not in the output", e.Diagnostic))
	}
	if p.label != "" && !strings.Contains(s.Output, "label="+p.label) {
		bad = append(bad, fmt.Sprintf("no record of the leak names its label %q", p.label))
	}
	seen := map[string]string{}
	for _, m := range stateLine.FindAllStringSubmatch(s.Output, -1) {
		seen[m[1]] = m[2]
	}
	for _, st := range e.States {
		id := p.row(st.Row)
		if !slices.Contains(strings.Split(st.State, "|"), seen[id]) {
			bad = append(bad, fmt.Sprintf("the required-set audit says row %s is %q, expect %s", id, seen[id], st.State))
		}
	}
	return bad
}

// rolledBackProblems says whether the live generation was rolled back and the tree is what
// it was before it: reload says "rolled back" with a rollback that did not fail, numbered
// after the failed generation, and the rows that generation created are gone. A remote
// row that generation enabled is disabled again, as it was before.
func rolledBackProblems(p plan, s harness.Snapshot) []string {
	op := s.State.Reload
	if op == nil || op.Status != "rolled back" || op.Rollback == nil {
		return []string{"expected the failed verdict to be rolled back, but the operation is not"}
	}
	var bad []string
	if op.Rollback.Error != "" || op.Rollback.Generation != op.Generation+1 {
		bad = append(bad, fmt.Sprintf("the rollback is %+v, want no error and generation %d", *op.Rollback, op.Generation+1))
	}
	if p.remote != "" {
		id := p.row("fault")
		if r, ok := s.Row(id); !ok || r.Mount != "disabled" {
			bad = append(bad, fmt.Sprintf("not rolled back: want %s disabled again, got %+v", id, r))
		}
		if !slices.ContainsFunc(op.Verdict, func(v teststate.Verdict) bool {
			return v.ID == id && v.Outcome == "fail" && v.State == "PENDING"
		}) {
			bad = append(bad, "the verdict did not fail the pending remote row: "+reloadText(s))
		}
	}
	for _, r := range s.State.Rows {
		if (r.ID == "fault" || r.ID == "dependant" || r.ID == "slow") && r.Mount != "unknown" {
			bad = append(bad, fmt.Sprintf("not rolled back: row %s of the failed generation is still in the tree (%s %s)", r.ID, r.Mount, r.State))
		}
	}
	return bad
}

// settled says whether every mounted row is ACTIVE and the loader's rows are the kernel's
// fibers: a tree that changes no more by itself.
func settled(s harness.Snapshot) bool {
	for _, r := range s.State.Rows {
		if r.Mount == "mounted" && r.State != "ACTIVE" {
			return false
		}
	}
	return len(s.TreeProblems()) == 0
}

// rejectedProblems says whether the live generation was rejected with nothing touched:
// reload rejected it at admit, applied nothing and rolled nothing back, and every row and
// every kernel fiber is what it was in before, the settled tree it was submitted to.
func rejectedProblems(before, s harness.Snapshot) []string {
	op := s.State.Reload
	if op == nil || op.Status != "rejected" || op.Stage != "admit" || len(op.Applied) > 0 || op.Rollback != nil {
		var applied map[string][]string
		if op != nil {
			applied = op.Applied
		}
		return []string{fmt.Sprintf("expected a rejection at admit with nothing applied (ADR-059 decision 16): %s applied=%v", reloadText(s), applied)}
	}
	var bad []string
	if !slices.Equal(before.State.Rows, s.State.Rows) {
		bad = append(bad, fmt.Sprintf("the rows changed: %+v, then %+v", before.State.Rows, s.State.Rows))
	}
	byID := func(a, b teststate.Fiber) int { return cmp.Compare(a.ID, b.ID) }
	was, now := slices.SortedFunc(slices.Values(before.Kernel), byID), slices.SortedFunc(slices.Values(s.Kernel), byID)
	if !slices.Equal(was, now) {
		bad = append(bad, fmt.Sprintf("the kernel's fibers changed: %v, then %v", was, now))
	}
	return bad
}

// activeFiber returns the kernel id of the one active fiber of the plugin
// that row runs. In the remote cells each steady row runs a distinct plugin.
func activeFiber(s harness.Snapshot, row string) uint64 {
	r, ok := s.Row(row)
	if !ok || r.State != "ACTIVE" {
		return 0
	}
	var id uint64
	for _, f := range s.Kernel {
		if f.Plugin == r.Plugin {
			if id != 0 || f.State != "ACTIVE" {
				return 0
			}
			id = f.ID
		}
	}
	return id
}

// timedSnapshot is a snapshot together with the time it was observed.
type timedSnapshot struct {
	harness.Snapshot
	at time.Time
}

// unmountWatch follows one fiber's observations. Each observation carries the
// time its snapshot was read; the watch reads no wall clock, so its timing is
// the time the caller observed each sample (G5-D41).
type unmountWatch struct {
	id         uint64
	deadline   time.Duration
	lastActive time.Time
	haveActive bool
}

// newUnmountWatch starts the watch for fiber id from before, the last snapshot
// observed before the live generation. Its observation time is the seed, so
// the later submission of the generation never moves it.
func newUnmountWatch(id uint64, deadline time.Duration, before timedSnapshot) *unmountWatch {
	w := &unmountWatch{id: id, deadline: deadline}
	w.observe(before)
	return w
}

// observe folds one observed snapshot into w, returning whether the fiber is
// absent or its dispose deadline passed since the last ACTIVE observation, and
// the time elapsed from that observation.
func (w *unmountWatch) observe(s timedSnapshot) (done bool, elapsed time.Duration) {
	i := slices.IndexFunc(s.Kernel, func(f teststate.Fiber) bool { return f.ID == w.id })
	if i >= 0 && s.Kernel[i].State == "ACTIVE" {
		w.lastActive = s.at
		w.haveActive = true
	}
	if !w.haveActive {
		return false, 0
	}
	elapsed = s.at.Sub(w.lastActive)
	return i < 0 || elapsed >= w.deadline, elapsed
}

// Check the observed unmount as well as the kernel's own deadline verdict.
// Use the last ACTIVE sample and the first absence, even if no poll saw
// UNLOADING. The archived verdict also catches overruns between samples.
func checkUnmount(proc *harness.Proc, id uint64, before timedSnapshot, left func() time.Duration) error {
	limits, err := boot.ParseLimits("limits.yaml", []byte(harness.Limits))
	if err != nil {
		return err
	}
	if id == 0 {
		return fmt.Errorf("no unique active fiber before disable")
	}
	w := newUnmountWatch(id, limits.DisposeDeadline, before)
	if !w.haveActive {
		return fmt.Errorf("fiber %d is not ACTIVE in the last observation before disable", id)
	}
	var elapsed time.Duration
	s, ok := proc.Until(left(), func(s harness.Snapshot) bool {
		if !s.HaveKernel || s.Exited {
			return false
		}
		var done bool
		done, elapsed = w.observe(timedSnapshot{Snapshot: s, at: time.Now()})
		return done
	})
	if !ok {
		return fmt.Errorf("no unmount of fiber %d before exit or cell timeout: %s", id, status(s))
	}
	if elapsed >= limits.DisposeDeadline {
		return fmt.Errorf("fiber %d: %s since last ACTIVE, want unmounted within %s", id, elapsed, limits.DisposeDeadline)
	}
	return nil
}

// logResolution is the millisecond resolution of slog's text timestamps. A
// lower bound on a duration measured from two such timestamps allows this
// one millisecond and no more (G5-D4).
const logResolution = time.Millisecond

var logTimeField = regexp.MustCompile(`^time=(\S+) `)

// logTimestamp reads the timestamp with which slog wrote a log line.
func logTimestamp(line string) (time.Time, error) {
	m := logTimeField.FindStringSubmatch(line)
	if m == nil {
		return time.Time{}, fmt.Errorf("log line has no timestamp: %q", strings.TrimSpace(line))
	}
	at, err := time.Parse(time.RFC3339Nano, m[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("log timestamp %q: %w", m[1], err)
	}
	return at, nil
}

// logField matches a complete field in the fixed log format of the test distribution.
func logField(line, field string) bool {
	return slices.Contains(strings.Fields(line), field)
}

func lossLineFor(line, instance string) bool {
	return strings.Contains(line, `msg="the session with a remote instance was lost:`) && logField(line, "plugin="+instance)
}

func reportLineFor(line, instance string) bool {
	return strings.Contains(line, `msg="sidecars-static: a report holds the instance as not ready"`) && logField(line, "instance="+instance)
}

func reconnectLineFor(line, instance string) bool {
	return strings.Contains(line, `msg="the handshake with a remote instance got no answer:`) &&
		logField(line, "plugin="+instance) && logField(line, "step=reconnect")
}

// checkReconnectEnd follows the log of the stopped remote instance for the
// same instance id through three observations in order: the loss of a session,
// the sidecars report that holds it as not ready, and the proxy's
// step=reconnect line after that report. The configured budget, not a budget
// value the log line itself carries, must have passed from the loss to the
// report, allowing one millisecond for slog's timestamp truncation. A later
// loss starts the budget again (G5-D4; ADR-041 decision 18).
func checkReconnectEnd(out, instance string, budget time.Duration) error {
	const (
		wantLoss = iota
		wantReport
		wantReconnect
	)
	state := wantLoss
	var lossAt, reportAt time.Time
	for line := range strings.Lines(out) {
		switch {
		case lossLineFor(line, instance):
			at, err := logTimestamp(line)
			if err != nil {
				return fmt.Errorf("the loss line: %w", err)
			}
			lossAt, state = at, wantReport
		case state == wantReport && reportLineFor(line, instance):
			at, err := logTimestamp(line)
			if err != nil {
				return fmt.Errorf("the report line: %w", err)
			}
			if elapsed := at.Sub(lossAt); elapsed < budget-logResolution {
				return fmt.Errorf("the reconnect report came %v after the loss at %s, want the configured budget %v (log resolution %v) before it",
					elapsed, logTime(lossAt), budget, logResolution)
			}
			reportAt, state = at, wantReconnect
		case state == wantReconnect && reconnectLineFor(line, instance):
			at, err := logTimestamp(line)
			if err != nil {
				return fmt.Errorf("the step=reconnect line: %w", err)
			}
			if at.Before(reportAt) {
				return fmt.Errorf("the step=reconnect line at %s precedes its report at %s", logTime(at), logTime(reportAt))
			}
			return nil
		}
	}
	switch state {
	case wantLoss:
		return fmt.Errorf("no loss and report at the end of the reconnect budget")
	case wantReport:
		return fmt.Errorf("no report after the loss at %s for %s", logTime(lossAt), instance)
	default:
		return fmt.Errorf("no step=reconnect line after the report at %s for %s", logTime(reportAt), instance)
	}
}

const reconnectInstance = "aiops-test/stub-remote-hang"

// logTime formats a fixed observation time in the millisecond form of slog.
func logTime(t time.Time) string {
	return t.Format("2006-01-02T15:04:05.000Z07:00")
}

func lossLine(at time.Time, loggedBudget string) string {
	return fmt.Sprintf(`time=%s level=WARN msg="the session with a remote instance was lost: its calls fail at once with UNAVAILABLE behind the dispatcher's breaker while the proxy dials again within the reconnect budget" plugin=aiops-test/stub-remote-hang endpoint=stub-remote-hang.invalid:7443 budget=%s error="kernelside: the session was lost: no Pong within 1s"
`, logTime(at), loggedBudget)
}

func reportLine(at time.Time) string {
	return fmt.Sprintf(`time=%s level=INFO msg="sidecars-static: a report holds the instance as not ready" plugin=aiops/sidecars-static instance=aiops-test/stub-remote-hang attempt=1
`, logTime(at))
}

func reconnectLine(at time.Time) string {
	return fmt.Sprintf(`time=%s level=WARN msg="the handshake with a remote instance got no answer: reported to sidecars, the row waits for the next offer of its endpoint" plugin=aiops-test/stub-remote-hang step=reconnect endpoint=stub-remote-hang.invalid:7443 attempt=1 reason="the instance of aiops-test/stub-remote-hang did not answer"
`, logTime(at))
}

// reconnectLog builds the process output of a lost session, a sidecars report
// and the proxy line of step=reconnect at fixed observation times.
func reconnectLog(loss, report, reconnect time.Time, loggedBudget string) string {
	return lossLine(loss, loggedBudget) + reportLine(report) + reconnectLine(reconnect)
}

// The harness must hold the sidecars report to the configured reconnect
// budget measured from the loss, not only to the presence of the log strings
// and not to a shorter budget the log line itself claims. The observation
// times are fixed, so the case uses no wall clock.
func TestReconnectBudgetBeforeReport(t *testing.T) {
	loss := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	budget := testdist.ReconnectBudget
	good := reconnectLog(loss, loss.Add(budget+2*time.Millisecond), loss.Add(budget+2*time.Millisecond), "5s")
	if err := checkReconnectEnd(good, reconnectInstance, budget); err != nil {
		t.Fatalf("a report after the configured budget is refused: %v", err)
	}
	// The log line's budget claim does not lower the configured budget.
	longClaim := reconnectLog(loss, loss.Add(budget+2*time.Millisecond), loss.Add(budget+2*time.Millisecond), "3s")
	if err := checkReconnectEnd(longClaim, reconnectInstance, budget); err != nil {
		t.Fatalf("a report after the configured budget with a shorter log claim is refused: %v", err)
	}
	// The lower bound allows the one millisecond that slog's timestamp
	// truncation can remove, and no more.
	edge := reconnectLog(loss, loss.Add(budget-logResolution), loss.Add(budget-logResolution), "5s")
	if err := checkReconnectEnd(edge, reconnectInstance, budget); err != nil {
		t.Fatalf("a report one log tick before the configured budget is refused: %v", err)
	}
	for _, tc := range []struct {
		name string
		out  string
	}{
		{"a report 4s after the loss", reconnectLog(loss, loss.Add(4*time.Second), loss.Add(4*time.Second), "5s")},
		{"a 4s report with a 3s log budget claim", reconnectLog(loss, loss.Add(4*time.Second), loss.Add(4*time.Second), "3s")},
		{"a report 2ms before the configured budget", reconnectLog(loss, loss.Add(budget-2*time.Millisecond), loss.Add(budget-2*time.Millisecond), "5s")},
		{"the report before the loss", reportLine(loss.Add(budget)) + reconnectLine(loss.Add(budget)) + lossLine(loss, "5s")},
		{"a report for another instance", strings.Replace(good, "instance="+reconnectInstance, "instance=aiops-test/other", 1)},
		{"a loss for another instance", strings.Replace(good, "plugin="+reconnectInstance, "plugin=aiops-test/other", 1)},
		{"a later loss starts a new budget", lossLine(loss, "5s") + lossLine(loss.Add(3*time.Second), "5s") + reportLine(loss.Add(5*time.Second)) + reconnectLine(loss.Add(5*time.Second))},
		{"a report without step=reconnect", lossLine(loss, "5s") + reportLine(loss.Add(5*time.Second))},
		{"a reconnect line before its report", lossLine(loss, "5s") + reconnectLine(loss.Add(5*time.Second)) + reportLine(loss.Add(5*time.Second))},
		{"a reconnect line stamped before its report", lossLine(loss, "5s") + reportLine(loss.Add(5*time.Second)) + reconnectLine(loss.Add(5*time.Second-time.Millisecond))},
		{"a loss without a timestamp", strings.Replace(lossLine(loss, "5s"), "time=", "no-time=", 1) + reportLine(loss.Add(5*time.Second)) + reconnectLine(loss.Add(5*time.Second))},
	} {
		if err := checkReconnectEnd(tc.out, reconnectInstance, budget); err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}
}

// The seeding of checkUnmount must be the actual time the last ACTIVE sample
// was observed, not the later time the live generation was submitted: a delay
// between the observation and the submission must not hide a disposal past the
// deadline. The observation times are fixed, so the case uses no wall clock.
func TestUnmountSeedsFromLastActiveObservation(t *testing.T) {
	observed := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	before := timedSnapshot{Snapshot: harness.Snapshot{HaveKernel: true, Kernel: []teststate.Fiber{{ID: 7, Plugin: "acme/fault", State: "ACTIVE"}}}, at: observed}
	absent := timedSnapshot{Snapshot: harness.Snapshot{HaveKernel: true}, at: observed.Add(1200 * time.Millisecond)}
	deadline := time.Second
	w := newUnmountWatch(7, deadline, before)
	gone, elapsed := w.observe(absent)
	if !gone || elapsed != absent.at.Sub(observed) {
		t.Fatalf("fiber 7 absent %v after its last ACTIVE observation: gone=%v elapsed=%v, want gone at the dispose deadline %v", absent.at.Sub(observed), gone, elapsed, deadline)
	}
}

// Controlled observations: an ACTIVE sample resets the clock to the time that
// sample was observed, and the deadline is measured from the last such sample.
func TestUnmountWatchUsesObservationTimes(t *testing.T) {
	observed := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	deadline := time.Second
	before := timedSnapshot{Snapshot: harness.Snapshot{HaveKernel: true, Kernel: []teststate.Fiber{{ID: 7, Plugin: "acme/fault", State: "ACTIVE"}}}, at: observed}
	w := newUnmountWatch(7, deadline, before)
	active := timedSnapshot{Snapshot: harness.Snapshot{HaveKernel: true, Kernel: []teststate.Fiber{{ID: 7, Plugin: "acme/fault", State: "ACTIVE"}, {ID: 8, Plugin: "other", State: "ACTIVE"}}}, at: observed.Add(300 * time.Millisecond)}
	gone, elapsed := w.observe(active)
	if gone || elapsed != 0 {
		t.Fatalf("an ACTIVE sample at 300 ms: gone=%v elapsed=%v, want the clock reset at that sample", gone, elapsed)
	}
	gone, elapsed = w.observe(timedSnapshot{Snapshot: harness.Snapshot{HaveKernel: true}, at: observed.Add(1299 * time.Millisecond)})
	if !gone || elapsed != 999*time.Millisecond {
		t.Fatalf("absent at 1299 ms: gone=%v elapsed=%v, want the watch to stop on absence at 999 ms", gone, elapsed)
	}
	gone, elapsed = w.observe(timedSnapshot{Snapshot: harness.Snapshot{HaveKernel: true}, at: observed.Add(1300 * time.Millisecond)})
	if !gone || elapsed != deadline {
		t.Fatalf("absent at 1300 ms: gone=%v elapsed=%v, want done at the deadline %v", gone, elapsed, deadline)
	}
}

// fallbackRound drives example-caller until the dispatcher answers the
// message itself without an error, after its breaker opened. A new control
// file must not overtake the reply: match the digest of each distinct round.
func fallbackRound(proc *harness.Proc, left func() time.Duration) error {
	path := filepath.Join(proc.RunDir(), caller.Control)
	for n := 1; ; n++ {
		msg := fmt.Sprintf("round %d", n)
		if err := os.WriteFile(path+".tmp", []byte(msg), 0o644); err != nil {
			return err
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			return err
		}
		want := fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
		var reply caller.Reply
		s, ok := proc.Until(left(), func(s harness.Snapshot) bool {
			var out caller.Outcome
			if !proc.ReadJSON(caller.Result, &out) || out.Request != want {
				return false
			}
			reply = out.Echoers["fault"]
			return true
		})
		if !ok || left() <= time.Millisecond {
			return fmt.Errorf("no fallback for the stopped instance by %s: %+v", msg, reply)
		}
		if strings.Contains(s.Output, "the breaker of a row opened") && reply.Error == "" && reply.Reply == msg {
			return nil
		}
	}
}

func runScenario(t *testing.T, bin string, e boot.Expect, p plan) result {
	opts := harness.Options{Profile: p.profile, Env: p.env}
	var instance *harness.Instance
	if p.remote != "" {
		opts.Install = func(home string) error {
			var err error
			instance, err = installRemote(t, home, p.remote)
			if err == nil && p.stop == "boot" {
				err = instance.Stop()
			}
			return err
		}
	}
	if p.install != "" {
		opts.Install = func(home string) error { return installFault(home, p.install) }
	}
	var livePath string
	for _, f := range p.base {
		opts.Patches = append(opts.Patches, harness.PatchFile(f))
	}
	if p.missing {
		opts.Patches = append(opts.Patches, filepath.Join(os.TempDir(), "aiops-matrix-no-such-patch.yml"))
	}
	var dir string
	if p.live != "" {
		d, err := os.MkdirTemp("", "aiops-matrix-live-")
		if err != nil {
			return result{problems: []string{err.Error()}}
		}
		dir = d
		defer os.RemoveAll(dir)
		livePath = filepath.Join(dir, "live.yml")
		if err := os.WriteFile(livePath, []byte(liveBase), 0o644); err != nil {
			return result{problems: []string{err.Error()}}
		}
		opts.Patches = append(opts.Patches, livePath)
	}
	var refsFile string
	if p.refsFile != "" {
		d, err := os.MkdirTemp("", "aiops-matrix-refs-")
		if err != nil {
			return result{problems: []string{err.Error()}}
		}
		defer os.RemoveAll(d)
		opts.RefsDir, refsFile = d, filepath.Join(d, p.refsFile)
		if err := os.WriteFile(refsFile, []byte("from-file"), 0o600); err != nil {
			return result{problems: []string{err.Error()}}
		}
	}
	proc, err := harness.Start(t, bin, opts)
	if err != nil {
		return result{problems: []string{err.Error()}}
	}
	defer proc.Release()
	fail := func(format string, a ...any) result {
		return result{problems: []string{fmt.Sprintf(format, a...)}, output: proc.Output()}
	}
	deadline := time.Now().Add(cellBudget)
	left := func() time.Duration { return max(time.Until(deadline), time.Millisecond) }

	needsBoot := p.live != "" || p.trigger || p.outage
	var before timedSnapshot
	if needsBoot {
		// The process must be running healthy before the live generation or the
		// trigger. A boot that fails here is a failed cell, not a pass.
		s, ok := proc.Until(left(), func(s harness.Snapshot) bool {
			if p.remote != "" {
				if !settled(s) || !s.Status.Ready {
					return false
				}
				r, found := s.Row(p.row("fault"))
				if !found || (p.rolledBack && r.Mount != "disabled") || (!p.rolledBack && r.State != "ACTIVE") {
					return false
				}
			}
			if !(s.Running() && s.State.Ready && (!p.rejected || settled(s))) || p.outage && !whole(s) {
				return false
			}
			before = timedSnapshot{Snapshot: s, at: time.Now()}
			return true
		})
		if !ok {
			return result{problems: []string{"the process did not boot healthy before the fault: " + status(s)}, output: s.Output}
		}
	}
	if p.outage {
		p.begun.begin(proc, before.Snapshot)
	}
	if p.live != "" {
		if refsFile != "" {
			if err := os.Remove(refsFile); err != nil {
				return fail("%v", err)
			}
		}
		body, err := os.ReadFile(harness.PatchFile(p.live))
		if err != nil {
			return fail("%v", err)
		}
		if err := os.WriteFile(livePath, body, 0o644); err != nil {
			return fail("%v", err)
		}
		if err := proc.Submit("1"); err != nil {
			return fail("%v", err)
		}
		if p.remote != "" && !p.rolledBack {
			if err := checkUnmount(proc, activeFiber(before.Snapshot, p.row("fault")), before, left); err != nil {
				return fail("%v", err)
			}
		}
		if p.trigger {
			// A fault that fails after the generation passed: the trigger comes once the
			// verdict is in, and the verdict must be pass.
			s, ok := proc.Until(left(), func(s harness.Snapshot) bool { return s.OpDone(1) })
			if !ok || s.State.Reload.Status != "passed" {
				return result{problems: []string{"the live generation did not pass before the trigger: " + reloadText(s)}, output: s.Output}
			}
		}
	}
	if p.stop == "trigger" {
		if err := instance.Stop(); err != nil {
			return fail("%v", err)
		}
	} else if p.trigger {
		if err := proc.Touch("fault.go"); err != nil {
			return fail("%v", err)
		}
	}
	if p.calls && p.fallback {
		if err := fallbackRound(proc, left); err != nil {
			return fail("%v", err)
		}
	}

	var last []string
	var snap harness.Snapshot
	if e.Exit == "running" {
		snap, _ = proc.Until(left(), func(s harness.Snapshot) bool {
			last = checkRunning(e, p, s)
			if len(last) == 0 && p.rolledBack {
				last = rolledBackProblems(p, s)
			}
			if p.rejected { // also when the diagnostic is missing: what reload did says why
				last = append(last, rejectedProblems(before.Snapshot, s)...)
			}
			if p.stop == "trigger" {
				if err := checkReconnectEnd(s.Output, "aiops-test/"+p.remote, testdist.ReconnectBudget); err != nil {
					last = append(last, err.Error())
				}
			}
			if p.remote != "" && p.live != "" && !p.rolledBack {
				// 20.3: the kernel measures disposal, not the time to notice
				// the submission, compose, admit and plan the generation.
				row := p.row("fault")
				id := activeFiber(before.Snapshot, row)
				r, found := s.Row(row)
				var disposed map[uint64]bool
				read := proc.ReadJSON(teststate.DisposedFile, &disposed)
				leaked, recorded := disposed[id]
				switch {
				case !s.OpDone(1) || s.State.Reload.Status != "passed" || !found || r.Mount != "disabled":
					last = append(last, "the live generation did not disable the remote row: "+reloadText(s))
				case id == 0 || !read || !recorded:
					last = append(last, fmt.Sprintf("no disposal of the active fiber %d of %s", id, row))
				case leaked:
					last = append(last, fmt.Sprintf("fiber %d of %s passed its drain or dispose deadline", id, row))
				case !s.State.Ready:
					last = append(last, "the readiness latch is down after disposal")
				case !strings.Contains(s.Output, "the remote session closed at the Deactivate deadline"):
					last = append(last, "the proxy did not report the Deactivate deadline")
				}
			}
			if p.outage {
				last = append(last, p.begun.problems(proc, s)...)
				if p.live != "" && (!s.OpDone(1) || s.State.Reload.Status != "passed") {
					last = append(last, "the generation did not pass while the database is gone: "+reloadText(s))
				}
			}
			for _, row := range p.steady {
				if was, now := activeFiber(before.Snapshot, row), activeFiber(s, row); was == 0 || now != was {
					last = append(last, fmt.Sprintf("the active fiber of %s changed from %d to %d", row, was, now))
				}
			}
			if len(last) == 0 && (p.live != "" || p.remote != "") { // the loader's rows are the kernel's fibers
				last = s.TreeProblems()
			}
			return len(last) == 0
		})
		if p.heal && len(last) == 0 {
			change := "run/fault.go was removed"
			if p.remote != "" {
				change = "the instance continued"
				if err := instance.Continue(); err != nil {
					return fail("%v", err)
				}
			} else if err := os.Remove(filepath.Join(proc.RunDir(), "fault.go")); err != nil {
				return fail("%v", err)
			}
			healed := e
			healed.States = []boot.StateExpect{{Row: "fault", State: "ACTIVE"}}
			for _, st := range e.States {
				healed.States = append(healed.States, boot.StateExpect{Row: st.Row, State: "ACTIVE"})
			}
			snap, _ = proc.Until(left(), func(s harness.Snapshot) bool {
				last = checkRunning(healed, p, s)
				return len(last) == 0
			})
			for i := range last {
				last[i] = "once " + change + ": " + last[i]
			}
		}
	} else {
		snap, _ = proc.Until(left(), func(s harness.Snapshot) bool {
			last = checkExited(e, p, s)
			return s.Exited && len(last) == 0
		})
		if !snap.Exited {
			last = append(last, "the process did not exit within the budget")
		}
	}
	out := snap.Output + "\n" + reloadText(snap)
	if why := faultDenial[p.install]; !strings.Contains(out, why) {
		last = append(last, fmt.Sprintf("the denial does not say %q: the artifact carries another defect", why))
	}
	return result{problems: last, output: out}
}

func status(s harness.Snapshot) string {
	return fmt.Sprintf("exited=%v code=%d status=%+v ready=%v", s.Exited, s.Code, s.Status, s.State.Ready)
}

// cellRun is the outcome of one cell, over its faults.
type cellRun struct {
	id        string
	mark      string // pass, FAIL, expected to fail, not yet, n/a
	deviation bool
}

func TestFailureMatrix(t *testing.T) {
	if testing.Short() {
		t.Log(harness.SkipMessage)
		t.Skip(harness.SkipMessage)
	}
	data, err := os.ReadFile(matrixPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := boot.ParseMatrix(matrixPath, data)
	if err != nil {
		t.Fatal(err)
	}
	bin := harness.Binary(t)
	workers := min(runtime.GOMAXPROCS(0), 4)
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	active := map[string]bool{}
	runs := make([]cellRun, len(m.Cells))
	rowOrder, rowIdx := rowsOf(m.Cells)

	t.Run("cells", func(t *testing.T) {
		for i, c := range m.Cells {
			id := fmt.Sprintf("%d.%d", rowIdx[c.Failure], colIdx[c.Column])
			run := cellRun{id: id}
			switch {
			case c.Since == boot.NotApplicable:
				run.mark = "n/a"
				runs[i] = run
				continue
			case !selected(c.Since):
				run.mark = "not yet (" + c.Since + ")"
				runs[i] = run
				continue
			}
			key := rowKey(c.Failure)
			for _, fault := range c.Fault {
				cid := runID(rowIdx, c, fault)
				name := fmt.Sprintf("%s_%s_%s", strings.ReplaceAll(cid, "/", "_"), key, strings.ReplaceAll(c.Column, " ", "_"))
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					sem <- struct{}{}
					defer func() { <-sem }()
					p, ok := planFor(key, c.Column, fault)
					var res result
					if !ok {
						res = result{problems: []string{"the harness has no procedure for this cell: a cell of S1, S2b, S3, S5 or S8a may not be skipped"}}
					} else if c.Since == "S5" {
						res = runPolicy(t, bin, key, c.Column, c.Expect)
					} else if c.Since == "S8a" {
						res = runAgents(t, key, c.Column, c.Expect)
					} else if key == "kerndb" {
						res = runKernelDB(t, bin, c.Expect, p)
					} else {
						res = runScenario(t, bin, c.Expect, p)
						for _, v := range p.then {
							r := runScenario(t, bin, v.expect, v.plan)
							for _, pr := range r.problems {
								res.problems = append(res.problems, v.name+": "+pr)
							}
							if len(r.problems) > 0 {
								res.output += "\n--- output of the run " + v.name + ":\n" + r.output
							}
						}
					}
					dv, known := knownDeviations[cid]
					if known && len(res.problems) > 0 && !strings.Contains(strings.Join(res.problems, "\n"), dv.problem) {
						known = false // it fails, but not in the way that the entry says
					}
					mu.Lock()
					defer mu.Unlock()
					r := &runs[i]
					r.id = id
					_, marked := expectedToFail[cid]
					expectedToFail.Run(t, cid, func(t testing.TB) {
						switch {
						case len(res.problems) == 0 && known:
							r.mark = "FAIL"
							t.Errorf("cell %s passes, but knownDeviations lists it (%s): remove the entry", cid, dv.reason)
						case len(res.problems) == 0:
							if r.mark == "" {
								r.mark = "pass"
							}
						case known:
							r.mark, r.deviation = "FAIL", true
							active[cid] = true
							t.Logf("KNOWN DEVIATION %s: %s\n%s\noutput:\n%s", cid, dv.reason, strings.Join(res.problems, "\n"), res.output)
						default:
							if r.mark = "FAIL"; marked {
								r.mark = "expected to fail"
							}
							t.Errorf("cell %s (%q, %s, fault %s) failed:\n  %s\noutput:\n%s", cid, c.Failure, c.Column, fault, strings.Join(res.problems, "\n  "), res.output)
						}
					})
					if os.Getenv("MATRIX_VERBOSE") != "" {
						t.Logf("cell %s output:\n%s", cid, res.output)
					}
				})
			}
		}
	})

	// Summary: the parallel subtests have all ended.
	var b strings.Builder
	counts := map[string]int{}
	cols := []string{colOpt, colReq, colLive, colRun, colTen}
	fmt.Fprintf(&b, "\nfailure matrix: %d rows x %d columns, %d cells\n", len(rowOrder), len(cols), len(m.Cells))
	fmt.Fprintf(&b, "%-4s %-60s", "row", "failure")
	for _, c := range cols {
		fmt.Fprintf(&b, " | %-16s", c)
	}
	b.WriteString("\n")
	for r, f := range rowOrder {
		short := strings.NewReplacer("`", "").Replace(f)
		if len(short) > 58 {
			short = short[:55] + "..."
		}
		fmt.Fprintf(&b, "%-4d %-60s", r+1, short)
		for _, col := range cols {
			mark := "?"
			for i, c := range m.Cells {
				if c.Failure == f && c.Column == col {
					mark = runs[i].mark
				}
			}
			label := mark
			if strings.HasPrefix(mark, "not yet") {
				counts["not yet"]++
			} else {
				counts[mark]++
			}
			fmt.Fprintf(&b, " | %-16s", label)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "cells: %d pass, %d FAIL, %d expected to fail, %d not yet, %d n/a\n",
		counts["pass"], counts["FAIL"], counts["expected to fail"], counts["not yet"], counts["n/a"])
	var ids []string
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		b.WriteString("known deviations from the documented outcomes (cell id: reason):\n")
		for _, id := range ids {
			fmt.Fprintf(&b, "  %s: %s\n", id, knownDeviations[id].reason)
		}
	}
	t.Log(b.String())
	if len(ids) > 0 {
		t.Errorf("%d known deviation(s) from the documented outcomes; the suite fails until they are fixed", len(ids))
	}
}
