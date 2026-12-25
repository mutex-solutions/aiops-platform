// SPDX-License-Identifier: Apache-2.0

package failurematrix

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	freezetoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/freeze-toy"
)

// The cells of S5 run the test binary on the profile policy: the policy spine of aiops-base with the
// real providers, an executor, and aiops-test/freeze-toy as the listener on every gate. So each needs
// both test stores, and fails without them, since a cell is never skipped. A cell runs once for each
// policy provider, or for each way in which a listener breaks.

// policyBudget bounds one wait for a process of the profile policy, which first applies every schema.
const policyBudget = time.Minute

// policyRun is one process of the profile policy on a database of its own. err is what stopped the
// cell: each step after it does nothing.
type policyRun struct {
	*harness.Proc
	t      *testing.T
	db     *sqlfake.Bundle
	people *harness.Operators
	site   string // the profile layer with no line of the cell
	ops    uint64
	err    error
}

func (r *policyRun) must(err error) { r.err = cmp.Or(r.err, err) }

// startPolicy starts a process with lines behind the layer of its site. dir has the triggers of
// testdist.FailPolicy.
func startPolicy(t *testing.T, bin, dir, lines string) *policyRun {
	r := &policyRun{t: t}
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		r.err = errors.New("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: the policy spine runs on the real stores")
		return r
	}
	r.db, r.people = sqlfake.New(t), harness.NewOperators(t)
	refs := t.TempDir()
	named, err := smokeboot.Refs(r.db.DSN, r.db.RolePrefix, s3)
	for name, data := range named {
		err = errors.Join(err, os.WriteFile(filepath.Join(refs, name), data, 0o600))
	}
	if r.must(errors.Join(err, smokeboot.ApplyBootstrap(t.Context(), r.db.DSN, r.db.RolePrefix))); r.err != nil {
		return r
	}
	r.site = fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
`, r.db.RolePrefix) + smokeboot.AnyPorts + "- insert:\n" + r.people.Rows("[edge, api, worker]", "acme")
	r.Proc, r.err = harness.Start(t, bin, harness.Options{Profile: "policy", Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: refs,
		Env: []string{testdist.FailPolicy + "=" + dir}, Install: func(home string) error { return r.lay(home, lines) }})
	if r.err == nil {
		t.Cleanup(r.Release)
	}
	return r
}

// lay writes the profile layer of home: that of the site, and lines behind it.
func (r *policyRun) lay(home, lines string) error {
	at := filepath.Join(home, "profiles", "policy", "aiops.patch.yml")
	return errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(r.site+lines), 0o600))
}

// holds waits until check names no problem.
func (r *policyRun) holds(what string, check func(harness.Snapshot) []string) {
	if r.err != nil {
		return
	}
	var last []string
	s, _ := r.Until(policyBudget, func(s harness.Snapshot) bool { last = check(s); return len(last) == 0 })
	if len(last) > 0 {
		r.err = fmt.Errorf("%s: %s (%s)", what, strings.Join(last, "; "), status(s))
	}
}

// stops holds the process to an end by the audit of the required set.
func (r *policyRun) stops(e boot.Expect) {
	r.holds("the boot stops", func(s harness.Snapshot) []string { return checkExited(e, plan{code: boot.ExitRequired}, s) })
}

// runsOn holds a running process to e.
func (r *policyRun) runsOn(e boot.Expect) {
	r.holds("the process runs on", func(s harness.Snapshot) []string { return checkRunning(e, plan{}, s) })
}

// active waits until the process is ready with each of rows ACTIVE, copies in a tree among them. Both
// files of the process have to say so, since either may be behind the tree; the copies are in one alone.
func (r *policyRun) active(what string, rows ...string) {
	r.holds(what, func(s harness.Snapshot) (bad []string) {
		if !s.Running() || !s.Status.Ready {
			bad = append(bad, "the process is not ready")
		}
		for _, id := range rows {
			if !slices.ContainsFunc(s.Status.Rows, func(row serve.StatusRow) bool { return row.ID == id && row.State == "ACTIVE" }) {
				bad = append(bad, "row "+id+" is not ACTIVE")
			} else if got, there := s.Row(id); there && got.State != "ACTIVE" {
				bad = append(bad, "row "+id+" is "+got.State)
			}
		}
		return bad
	})
}

// spineRows are what a write needs, a notice, and a request of cat.
var spineRows = []string{"approval", "approval-surface-api", "change-hub", "credential-lease", "remediation", "executor-noop", "lease-static",
	"notifications", "pii-pseudonym", "audit-chain", "tenant-directory", "http-server", "operators-acme", "@acme/freeze-tree"}

// healthy is active for a process that has just started, with the policy spine beside rows. It gives
// cat the role of an operator.
func (r *policyRun) healthy(rows ...string) {
	r.active("the process boots healthy", append(rows, spineRows...)...)
	if r.err == nil {
		r.err = smokeboot.Exec(r.t.Context(), r.db, fmt.Sprintf("INSERT INTO tenant_directory.tenant_binding VALUES ('acme', '%s', 'operator', now())", r.people.Subject("acme", "cat")))
	}
}

// applies has the process compose with lines behind the layer of its site, and waits for the verdict.
func (r *policyRun) applies(lines string) {
	if r.err != nil {
		return
	}
	r.ops++
	r.must(errors.Join(r.lay(r.Home, lines), r.Submit(fmt.Sprint(r.ops))))
	r.holds("the live generation has a verdict", func(s harness.Snapshot) []string {
		if !s.OpDone(r.ops) {
			return []string{reloadText(s)}
		}
		return nil
	})
}

// passes is applies for a generation that has to pass.
func (r *policyRun) passes(lines string) {
	r.applies(lines)
	if r.err == nil {
		if s := r.Snap(); s.State.Reload.Status != "passed" {
			r.err = errors.New("the live generation does not pass: " + reloadText(s))
		}
	}
}

// rolledBack holds the process to a failed verdict of the generation, after which it runs the one
// before again.
func (r *policyRun) rolledBack(e boot.Expect) {
	r.holds("the generation is rolled back", func(s harness.Snapshot) []string {
		return append(checkRunning(e, plan{live: "the layer"}, s), rolledBackProblems(plan{}, s)...)
	})
}

// asks has cat ask for a write that nobody asked for before, on which approval asks its gate, and
// holds the new change to the state want.
func (r *policyRun) asks(want string) {
	if r.err != nil {
		return
	}
	code, text := r.people.At(r.Proc, "acme", "cat").Ask("POST /v1/changes",
		fmt.Sprintf(`{"executor": "noop", "action": "mark", "target": "workload:prod/shop/Deployment/web", "params": {"mark": "m-%d"}}`, time.Now().UnixNano()))
	if code != http.StatusCreated || !strings.Contains(text, fmt.Sprintf("%q:%q", "state", want)) {
		r.err = fmt.Errorf("a request for a write = %d %s, want a change that is %s", code, text, want)
	}
}

// allows holds a check on approval/gates to one that nothing bars: the ticket is there.
func (r *policyRun) allows() { r.asks("pending_approval") }

// denies holds a check on approval/gates to a denial in the place of the freeze: nobody can be asked
// for the approval, so the change stays planned, and the log names the gate, the row, its state and why.
func (r *policyRun) denies(state, why string) {
	if r.err != nil {
		return
	}
	from := len(r.Output())
	r.asks("planned")
	r.holds("the denial is logged", func(s harness.Snapshot) []string { // which may reach us behind the answer
		for line := range strings.Lines(s.Output[from:]) {
			if strings.Contains(line, "a gate counts a listener as the strictest verdict") && logField(line, "gate=approval/gates") && logField(line, "row=freeze") &&
				logField(line, "state="+state) && strings.Contains(line, why) {
				return nil
			}
		}
		return []string{fmt.Sprintf("nothing says that the row freeze, %s, denied the check for %q", state, why)}
	})
}

// policyProvider is a provider of the row "A policy provider fails": its row, what depends on it, the
// routes of its consumers, and another config that its row restarts for.
type policyProvider struct {
	row        string
	dependants []string
	routes     []string
	config     string
}

func policyProviders() []policyProvider {
	return []policyProvider{
		{"approval", []string{"change-hub", "remediation", "approval-surface-api"}, []string{"GET /v1/approvals", "GET /v1/changes"},
			`{ttl: 2h, tiers: {"0": {approvers: 1}, "1": {approvers: 1}, "2": {approvers: 1}, "3": {approvers: 2}}}`},
		{"change-hub", []string{"credential-lease", "remediation"}, []string{"GET /v1/changes"}, `{tokenTTL: 4m}`},
		{"credential-lease", []string{"remediation"}, nil, `{guard: {deadline: 14s}}`},
		{"audit-chain", []string{"approval", "change-hub", "notifications", "tenant-directory"}, []string{"GET /v1/audit", "GET /v1/approvals"}, `{sealEvery: 2m}`},
		{"pii-pseudonym", []string{"notifications"}, nil, `{patterns: [{kind: badge, re: "B-[0-9]{6}"}]}`},
	}
}

func TestEveryPolicyProviderHasACase(t *testing.T) {
	var got []string
	for _, p := range policyProviders() {
		got = append(got, p.row)
	}
	if want := testdist.PolicyProviders(); !slices.Equal(got, want) {
		t.Errorf("the cells of a policy provider run for %q, and the test binary fails %q", got, want)
	}
}

// runPolicy runs one cell of S5: once for each case, whose problems name it.
func runPolicy(t *testing.T, bin, key, col string, e boot.Expect) (res result) {
	try := func(name string, r *policyRun) {
		if r.err != nil {
			res.problems = append(res.problems, name+": "+r.err.Error())
		}
		if r.Proc != nil {
			res.output += "\n--- output of the case " + name + ":\n" + r.Output()
			r.Release()
		}
	}
	switch key {
	case "policy":
		for _, p := range policyProviders() {
			try(p.row, providerFails(t, bin, col, e, p))
		}
	case "listener":
		try("freeze", listenerAway(t, bin, col, e))
	case "broken":
		for _, how := range []string{"error", "hang"} {
			try(how, listenerBreaks(t, bin, col, e, how))
		}
	}
	return res
}

// providerFails runs a column of "A policy provider fails" for p.
func providerFails(t *testing.T, bin, col string, e boot.Expect, p policyProvider) *policyRun {
	e.States = slices.Clone(e.States)
	for i, st := range e.States {
		e.States[i].Row = map[string]string{"fault": p.row, "dependant": p.dependants[0]}[st.Row]
	}
	dir := t.TempDir()
	fail := filepath.Join(dir, p.row)
	if col == colReq {
		if err := os.WriteFile(fail, nil, 0o600); err != nil {
			return &policyRun{err: err}
		}
		r := startPolicy(t, bin, dir, "")
		r.stops(e)
		return r
	}
	r := startPolicy(t, bin, dir, "")
	if r.healthy(); r.err != nil {
		return r
	}
	digest := r.Snap().State.Digest
	if col == colLive {
		r.must(os.WriteFile(fail+testdist.FailNext, nil, 0o600))
		r.applies("- {id: " + p.row + ", config: " + p.config + "}\n")
		r.rolledBack(e)
		if _, err := os.Stat(fail + testdist.FailNext); err == nil {
			r.must(errors.New("the live generation activates no new instance of the provider"))
		}
	} else {
		r.must(os.WriteFile(fail, nil, 0o600))
		r.holds("the provider fails", func(s harness.Snapshot) (bad []string) {
			for _, id := range p.dependants {
				if got := s.RowState(id); got != "PENDING" {
					bad = append(bad, fmt.Sprintf("row %s is %q", id, got))
				}
			}
			for _, route := range p.routes { // whose owner is gone, so nobody has to say who asks
				code, _ := r.people.At(r.Proc, "acme", "").Ask(route, "")
				s.Output += fmt.Sprintf("\n%s = %d", route, code)
				if code != http.StatusServiceUnavailable {
					bad = append(bad, fmt.Sprintf("%s = %d", route, code))
				}
			}
			if len(p.routes) == 0 {
				s.Output += "\nno consumer has a route, and so none answers 503"
			}
			return append(bad, checkRunning(e, plan{}, s)...)
		})
		if r.err == nil {
			time.Sleep(2 * time.Second) // more than one retry: the process does not end for it
			if s := r.Snap(); s.Exited || s.Status.Ready {
				r.err = fmt.Errorf("the process does not stay up, not ready: %s", status(s))
			}
		}
		r.must(os.Remove(fail))
	}
	r.active("the provider and what needs it are back", spineRows...)
	r.allows()
	if s := r.Snap(); r.err == nil && s.State.Digest != digest {
		r.err = errors.New("the process runs another composition than before the fault")
	}
	return r
}

// listenerAway runs a column of "A gate listener in the expected set is absent, FAILED, ...": the
// freeze is FAILED while its calendar is there. The other ways to be away are attempts 20 and 22 of
// test/policy-bypass: one function of sdk/gate judges them all.
func listenerAway(t *testing.T, bin, col string, e boot.Expect) *policyRun {
	const cause = "the expected listener is absent"
	dir := t.TempDir()
	calendar := filepath.Join(dir, "calendar")
	fails := func(more string) string { return fmt.Sprintf("- {id: freeze, config: {fail: %q}%s}\n", calendar, more) }
	fail := func() error { return os.WriteFile(calendar, nil, 0o600) }
	switch col {
	case colReq:
		if err := fail(); err != nil {
			return &policyRun{err: err}
		}
		r := startPolicy(t, bin, dir, fails(", required: true"))
		r.stops(e)
		return r
	case colOpt:
		if err := fail(); err != nil {
			return &policyRun{err: err}
		}
		r := startPolicy(t, bin, dir, fails(""))
		r.healthy()
		r.denies("FAILED", cause)
		r.runsOn(e)
		return r
	case colLive:
		r := startPolicy(t, bin, dir, "")
		r.healthy("freeze")
		r.allows()
		r.must(fail())
		r.applies(fails(""))
		r.rolledBack(e)
		r.active("the listener is back", "freeze")
		r.allows()
		return r
	}
	r := startPolicy(t, bin, dir, fails(""))
	r.healthy("freeze")
	r.allows()
	away := func() {
		r.must(fail())
		r.holds("the listener fails", func(s harness.Snapshot) []string {
			if got := s.RowState("freeze"); got != "FAILED" {
				return []string{"the freeze is " + got}
			}
			return nil
		})
		r.denies("FAILED", cause)
		r.runsOn(e)
	}
	away()
	r.must(os.Remove(calendar))
	r.active("the listener is back", "freeze")
	r.allows()
	away()
	// An operator disables the row, which is on record.
	records := func() []string {
		if r.err != nil {
			return nil
		}
		got, err := smokeboot.Column(t.Context(), r.db, "SELECT detail::text FROM audit_chain.audit_event WHERE action = 'composition.applied' ORDER BY seq")
		r.must(err)
		return got
	}
	before := len(records())
	r.passes("- {id: freeze, enabled: false}\n")
	r.allows()
	r.holds("the change of the operator is audited", func(harness.Snapshot) []string {
		if now := records(); len(now) <= before {
			return []string{fmt.Sprintf("the chain has %d records of a generation, as before", len(now))}
		}
		return nil
	})
	return r
}

// listenerBreaks runs a column of "A hook listener errors or times out": every listener of the freeze
// errors, or waits until its call ends, while the row is ACTIVE. The gate counts the strictest verdict
// though the freeze of the tenant allows, and composition/applied, an event, goes on without it.
func listenerBreaks(t *testing.T, bin, col string, e boot.Expect, how string) *policyRun {
	why := map[string]string{"error": freezetoy.ErrBroken.Error(), "hang": "deadline exceeded"}[how]
	dir := t.TempDir()
	when := filepath.Join(dir, "broken")
	lines := fmt.Sprintf("- {id: freeze, config: {broken: %s}, required: %t}\n", how, col == colReq)
	switch col {
	case colRun:
		lines = fmt.Sprintf("- {id: freeze, config: {broken: %s, when: %q}}\n", how, when)
	case colOpt:
		lines = fmt.Sprintf("- {id: freeze, config: {broken: %s}}\n", how)
	}
	first := lines
	if col == colLive {
		first = ""
	}
	r := startPolicy(t, bin, dir, first)
	r.healthy("freeze")
	if col == colLive || col == colRun {
		r.allows()
		r.must(os.WriteFile(when, nil, 0o600))
	}
	if r.err != nil {
		return r
	}
	from := len(r.Output())
	r.passes(lines) // a generation, of which every listener of composition/applied hears
	r.denies("ACTIVE", why)
	r.holds("the event goes on, and the listener is skipped and logged", func(s harness.Snapshot) (bad []string) {
		s.Output = s.Output[from:]
		for _, want := range []string{"freeze heard of generation ", "observer: listener " + freezetoy.ID + ": ", why} {
			if !strings.Contains(s.Output, want) {
				bad = append(bad, fmt.Sprintf("the output does not say %q", want))
			}
		}
		return append(bad, checkRunning(e, plan{}, s)...)
	})
	r.active("the row stays", "freeze")
	if col == colRun { // the listener answers again
		r.must(os.Remove(when))
		r.allows()
	}
	return r
}
