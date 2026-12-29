// SPDX-License-Identifier: Apache-2.0

package failurematrix

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	rogueagent "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-agent"
)

// The cells of S8a run the test binary with the runtime of the agents on the real stores
// (test/agentrun/agentsite), and fail without them, since a cell is never skipped. The harness that a
// pillar selects and that is not ACTIVE is aiops-test/harness-rogue, a process of its own that a cell
// stops, and in the tree of a tenant aiops-test/harness-toy.

// cold is how long a run of these cells waits for a selected harness.
const cold = 2 * time.Second

// rogueRow is the row "fault" of the expects of these cells.
const rogueRow = "harness-rogue:row"

// agents is the site of one cell.
type agents struct {
	*agentsite.Site
	model    *agentsite.Model
	instance *harness.Instance // the process of harness-rogue, which at has before each start
	at       func(*harness.Instance) error
	problems []string
}

func (s *agents) bad(format string, a ...any) {
	s.problems = append(s.problems, fmt.Sprintf(format, a...))
}

// newAgents makes the site, whose pillar incident selects the harness of name.
func newAgents(t *testing.T, name string, o agentsite.Options, at func(*harness.Instance) error) *agents {
	s := &agents{model: agentsite.NewModel(t), at: at}
	model, insert := agentsite.Scripted(s.model)
	o.Model, o.Inserts = model, insert+agentsite.Probe+o.Inserts
	o.Pillar = agentsite.Pillar("        harness: " + name + "\n")
	o.Rows += fmt.Sprintf("- {id: agent-runs, config: {cold: %s}}\n", cold)
	if name == "harness-rogue" {
		o.Artifacts = []string{"aiops-test/harness-rogue"}
		o.Install = func(home string) (err error) {
			s.instance, err = harness.Remote(t, home, "agents", "harness-rogue", []byte("- insert:\n    - {id: row, plugin: aiops-test/harness-rogue, roles: [api, worker], enabled: false}\n"),
				`{"harnesses": {"version": "0.1", "suite": 1}, "llm": {"version": "0.1"}, "tools": {"version": "0.1"}}`)
			if err == nil && s.at != nil {
				err = s.at(s.instance)
			}
			return err
		}
	}
	s.model.Answer(func(*http.Request, *llmproviders.CompletionRequest) llmproviders.Message {
		return llmproviders.Message{Text: "the default harness"}
	})
	s.Site = agentsite.New(t, o)
	return s
}

func (s *agents) operators() {
	for _, tenant := range s.Tenants {
		s.Bind(tenant, "ann", "operator")
	}
}

// ran holds a run to one that name answered, in the place of instead.
func (s *agents) ran(what string, r *agentsite.Run, name, instead string) {
	if r.Result.StoppedBy != harnesses.Done || r.Result.Harness != name || r.Result.Instead != instead {
		s.bad("%s: the run = %d %+v, want one of %s in the place of %q: %.300s", what, r.Code, r.Result, name, instead, r.Body)
	}
}

// held checks e on the process, whose row "fault" is harness-rogue:row.
func (s *agents) held(e boot.Expect, got harness.Snapshot) result {
	e.States = slices.Clone(e.States)
	for i := range e.States {
		e.States[i].Row = rogueRow
	}
	s.problems = append(s.problems, checkRunning(e, plan{}, got)...)
	return result{s.problems, got.Output}
}

const (
	rogueOn = "- {id: \"" + rogueRow + "\", enabled: true}\n"
	// departing is a config with which the row cannot start: nothing is built for the departure.
	departing = "- {id: \"" + rogueRow + "\", enabled: true, config: {departures: [native-reads]}}\n"
)

func runAgents(t *testing.T, key, col string, e boot.Expect) result {
	if os.Getenv("AIOPS_TEST_DSN") == "" || os.Getenv("AIOPS_TEST_S3") == "" {
		return result{problems: []string{"AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: the runtime of the agents runs on the real stores"}}
	}
	switch key + " " + col {
	case "selected " + colOpt:
		return selectedAtBoot(t, e)
	case "selected " + colLive:
		return selectedLive(t, e)
	case "selected " + colRun:
		return selectedLater(t, e)
	case "selected " + colTen:
		return selectedInATree(t, e)
	case "worker " + colRun:
		return workerKilled(t, e, "default")
	case "worker " + colTen:
		return workerKilled(t, e, "acme", "globex")
	case "revoked " + colLive:
		return revoked(t, e)
	}
	return result{problems: []string{"the harness has no procedure for this cell of S8a"}}
}

// selectedAtBoot: the harness is PENDING, as its process does not answer, and in another boot FAILED. The
// process is ready both times and lists the row with its state, and a question gets its answer.
func selectedAtBoot(t *testing.T, e boot.Expect) result {
	s := newAgents(t, "harness-rogue", agentsite.Options{}, func(i *harness.Instance) error { return i.Stop() })
	p := s.Start("", rogueOn)
	p.Ready("ask-api", "harness-native", rogueRow+"=PENDING")
	got := p.Snap()
	s.operators()
	s.ran("beside a harness that is PENDING", p.Ask("default", "ann", "are you there?"), "harness-native", "harness-rogue")
	got.Output = p.Output() // the run, not the boot, gives the diagnostic of the fallback
	res := s.held(e, got)
	if err := s.instance.Continue(); err != nil {
		s.bad("%v", err)
	}
	p.Ready(rogueRow)
	s.ran("once the harness came", p.Ask("default", "ann", "are you there?"), "harness-rogue", "")
	p.Stopped()

	s.at = nil
	failed := s.Start("", departing)
	failed.Ready("ask-api", "harness-native", rogueRow+"=FAILED")
	s.ran("beside a harness that is FAILED", failed.Ask("default", "ann", "are you there?"), "harness-native", "harness-rogue")
	failed.Stopped()
	return result{s.problems, res.output + failed.Output()}
}

// selectedLive: a generation that changes the row of the harness, or that enables it, and with which it
// does not start fails and is rolled back. One that leaves the row alone passes while the harness is away.
func selectedLive(t *testing.T, e boot.Expect) result {
	s := newAgents(t, "harness-rogue", agentsite.Options{}, nil)
	p := s.Start("", "")
	p.Ready("ask-api", "harness-native")
	s.operators()
	fails := func(what, layer string) {
		if op := p.Apply(layer); op.Status != "rolled back" || op.Rollback == nil || op.Rollback.Error != "" {
			s.bad("a generation that %s the row = %s", what, reloadText(p.Snap()))
		}
	}
	fails("enables", departing)
	if op := p.Apply(rogueOn); op.Status != "passed" {
		s.bad("the row that starts = %s", reloadText(p.Snap()))
	}
	p.Ready(rogueRow)
	fails("changes", departing)
	res := s.held(e, p.Snap())
	p.Ready(rogueRow)
	s.ran("after the rollback", p.Ask("default", "ann", "are you there?"), "harness-rogue", "")
	if err := s.instance.Stop(); err != nil {
		s.bad("%v", err)
	}
	p.Wait("the harness is away", func(got harness.Snapshot) bool { return agentsite.State(got, rogueRow) != "ACTIVE" })
	if op := p.Apply(rogueOn + "- {id: loop-budget, config: {noticeAt: 70}}\n"); op.Status != "passed" {
		s.bad("a generation that leaves the row alone = %s", reloadText(p.Snap()))
	}
	if err := s.instance.Continue(); err != nil {
		s.bad("%v", err)
	}
	p.Ready(rogueRow)
	p.Stopped()
	return result{s.problems, res.output}
}

// selectedLater: the process of the harness stops while the platform runs. A run waits inside the cold
// budget and goes to the default harness then, and whoever reads the run sees both names. A harness that
// comes back inside the budget gets the run that waits for it.
func selectedLater(t *testing.T, e boot.Expect) result {
	s := newAgents(t, "harness-rogue", agentsite.Options{}, nil)
	p := s.Start("", rogueOn)
	p.Ready("ask-api", "harness-native", rogueRow)
	s.operators()
	s.ran("with the harness", p.Ask("default", "ann", "are you there?"), "harness-rogue", "")
	away := func() {
		if err := s.instance.Stop(); err != nil {
			s.bad("%v", err)
		}
		p.Wait("the harness is away", func(got harness.Snapshot) bool { return agentsite.State(got, rogueRow) != "ACTIVE" })
	}
	away()
	began := time.Now()
	r := p.Ask("default", "ann", "are you there?")
	if took := time.Since(began); took < cold {
		s.bad("the run waited %s for the harness, and the cold budget is %s", took, cold)
	}
	s.ran("without the harness", r, "harness-native", "harness-rogue")
	if again := p.Again("default", "ann", r.ID); again.Result.Instead != "harness-rogue" || again.Result.Harness != "harness-native" {
		s.bad("the run again does not name both: %+v", again.Result)
	}
	res := s.held(e, p.Snap())
	if err := s.instance.Continue(); err != nil {
		s.bad("%v", err)
	}
	p.Ready(rogueRow)
	s.ran("with the harness again", p.Ask("default", "ann", "are you there?"), "harness-rogue", "")
	p.Stopped()
	return result{s.problems, res.output}
}

// selectedInATree: the copy of a harness of tenant scope in the tree of acme fails. The run of acme goes to
// the default harness, and that of globex to its own. A copy that has never started may hold any name of
// the registry, that of the default harness too (sdk/def/tenants, Table.Lookup): the run of its tenant is
// told to wait then, and that of the other one goes on as before.
func selectedInATree(t *testing.T, e boot.Expect) result {
	dir := t.TempDir()
	row := func(config string) string { return "- {id: harness-toy, config: {" + config + "}}\n" }
	s := newAgents(t, "harness-toy", agentsite.Options{Tenants: []string{"acme", "globex"},
		Inserts: "    - {id: harness-toy, plugin: aiops-test/harness-toy, roles: [api, worker]}\n"}, nil)
	p := s.Start("", row(fmt.Sprintf("fail: %q", dir)))
	p.Ready("ask-api", "harness-native", "@acme/harness-toy", "@globex/harness-toy")
	s.operators()
	for _, tenant := range s.Tenants {
		s.ran("of "+tenant, p.Ask(tenant, "ann", "are you there?"), "harness-toy", "")
	}
	if err := os.WriteFile(filepath.Join(dir, "acme"), nil, 0o600); err != nil {
		s.bad("%v", err)
	}
	p.Wait("the copy of acme fails", func(got harness.Snapshot) bool {
		return strings.Contains(got.Output, `the harness does not run for the tenant \"acme\"`)
	})
	s.ran("of the tenant whose harness failed", p.Ask("acme", "ann", "are you there?"), "harness-native", "harness-toy")
	s.ran("of the other tenant", p.Ask("globex", "ann", "are you there?"), "harness-toy", "")
	res := s.held(e, p.Snap())
	p.Stopped()

	never := s.Start("", row("failFor: acme"))
	never.Ready("ask-api", "harness-native", "@globex/harness-toy")
	if r := never.Ask("acme", "ann", "are you there?"); r.Code != http.StatusServiceUnavailable {
		s.bad("of the tenant whose harness never started: %d %s", r.Code, r.Body)
	}
	s.ran("beside a harness that never started", never.Ask("globex", "ann", "are you there?"), "harness-toy", "")
	never.Stopped()
	return result{s.problems, res.output + never.Output()}
}

// workerKilled: the worker is killed, as for its memory, while each of the tenants has a run on it whose
// tool has answered. Another worker takes the place of it, and each run starts again and is answered,
// while the process of the api role follows it for the person who asked.
func workerKilled(t *testing.T, e boot.Expect, tenants ...string) result {
	s := newAgents(t, "harness-native", agentsite.Options{Tenants: tenants}, nil)
	var dead atomic.Bool
	waits := make(chan struct{}, 2*len(tenants))
	s.model.Answer(func(r *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
		last := q.Messages[len(q.Messages)-1]
		switch {
		case last.Role != llmproviders.Tool:
			return agentsite.Call("tool-probe", `{"text":"read again"}`)
		case !dead.Load():
			waits <- struct{}{}
			<-r.Context().Done()
		}
		return llmproviders.Message{Text: last.Text}
	})
	worker := s.Start("worker", "")
	worker.Ready("harness-native", "tools-probe")
	api := s.Start("api", "")
	api.Has("ask-api", "tools-probe")
	s.operators()
	type end struct {
		tenant string
		run    *agentsite.Run
	}
	ends := make(chan end, len(tenants))
	for _, tenant := range tenants {
		go func() { ends <- end{tenant, api.Ask(tenant, "ann", "what do you read?")} }()
	}
	for range tenants {
		select {
		case <-waits:
		case <-time.After(agentsite.Budget):
			return result{[]string{"a run did not come to its second request"}, worker.Output() + api.Output()}
		}
	}
	worker.Kill()
	dead.Store(true)
	killed := e
	killed.Diagnostic = "" // a process that is killed says nothing: what it leaves is given back by another one
	s.problems = append(s.problems, checkExited(killed, plan{}, worker.Snap())...)
	next := s.Start("worker", "")
	next.Has("harness-native", "tools-probe")
	for range tenants {
		select {
		case got := <-ends:
			s.ran("of "+got.tenant, got.run, "harness-native", "")
			first := slices.IndexFunc(got.run.Steps, func(w harnesses.Written) bool { return w.Attempt == 2 })
			if got.run.Text() != "[r1]\n"+got.tenant+" says: read again" || first < 1 || got.run.Steps[0].Attempt != 1 {
				s.bad("the run of %s is answered with %q, and its second attempt begins at the step %d", got.tenant, got.run.Text(), first+1)
			}
		case <-time.After(4 * time.Minute): // the jobs of a process that is gone go on after about 90 s
			return result{append(s.problems, "a run did not start again within four minutes"), next.Output() + api.Output()}
		}
	}
	if got := s.Column("SELECT concat_ws(' ', tenant_id, state, stopped_by, attempt) FROM agent_runs.run ORDER BY tenant_id"); !slices.Equal(got, func() (want []string) {
		for _, tenant := range tenants {
			want = append(want, tenant+" ended done 2")
		}
		return want
	}()) {
		s.bad("the runs are %q", got)
	}
	api.Stopped()
	next.Stopped()
	all := next.Output() + api.Output()
	if !strings.Contains(all, e.Diagnostic) {
		s.bad("the diagnostic %q is not in the output", e.Diagnostic)
	}
	return result{s.problems, all}
}

// revoked: two rows of instances are disabled while each has a run. The key of the first opens nothing any
// more, and the call that it had made ends. The run on the second one ends with no answer. Both processes
// still run then: nobody has stopped the one, and this test is the other.
func revoked(t *testing.T, e boot.Expect) result {
	s := newAgents(t, "harness-rogue", agentsite.Options{Surface: true, Inserts: "    - {id: rogue-agent, plugin: aiops/example-rogue-agent, roles: [api, worker], config: {pillars: [incident]}}\n" +
		"    - id: pillar-outside\n      plugin: core:group\n      roles: [api, worker]\n      group: []\n      config:" + agentsite.Pillar("        tools: ["+rogueagent.Gateway+"]\n")}, nil)
	p := s.Start("", rogueOn)
	p.Ready("ask-api", "harness-native", "rogue-agent", rogueRow, "pillar-outside")
	s.operators()
	s.Bind("default", "ann", "tenant-admin") // opening the instance makes its binding
	held := make(chan struct{}, 1)
	s.model.Answer(func(r *http.Request, q *llmproviders.CompletionRequest) llmproviders.Message {
		switch last := q.Messages[len(q.Messages)-1]; {
		case last.Text == "from outside":
			held <- struct{}{}
			<-r.Context().Done()
		case last.Role != llmproviders.Tool:
			return agentsite.Call(rogueagent.Gateway, `{"operation":"open"}`)
		}
		return llmproviders.Message{Text: "open"}
	})
	if r := p.AskOf("outside", "default", "ann", "open"); r.Text() != "open" {
		return result{[]string{fmt.Sprintf("the run of the instance does not open: %+v", r.Result)}, p.Output()}
	}
	key, err := os.ReadFile(filepath.Join(p.RunDir(), rogueagent.KeyFile))
	if err != nil {
		return result{[]string{err.Error()}, p.Output()}
	}
	at, client, _ := harness.Internal(t, p.Home)
	call := func() (int, error) {
		r, err := http.NewRequest(http.MethodPost, at+"/v1/llm/chat/completions", strings.NewReader(`{"model":"fast","messages":[{"role":"user","content":"from outside"}]}`))
		if err != nil {
			return 0, err
		}
		r.Header.Set("Authorization", "Bearer "+string(key))
		res, err := client.Do(r)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		return res.StatusCode, err
	}
	type end struct {
		code int
		err  error
	}
	flight, stay := make(chan end, 1), make(chan *agentsite.Run, 1)
	go func() { code, err := call(); flight <- end{code, err} }()
	go func() { stay <- p.Ask("default", "ann", "stay") }()
	select {
	case <-held:
	case <-time.After(agentsite.Budget):
		return result{[]string{"the call of the instance does not reach the model"}, p.Output()}
	}
	for end := time.Now().Add(agentsite.Budget); !slices.Contains(s.Column("SELECT state FROM agent_runs.run"), "running") && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	if op := p.Apply("- {id: rogue-agent, enabled: false}\n- {id: \"" + rogueRow + "\", enabled: false}\n"); op.Status != "passed" {
		s.bad("the generation that disables both rows = %s", reloadText(p.Snap()))
	}
	select {
	case got := <-flight:
		if got.code == http.StatusOK && got.err == nil {
			s.bad("the call that was in flight was answered")
		}
	case <-time.After(agentsite.Budget):
		s.bad("the call that was in flight goes on")
	}
	if code, err := call(); code != http.StatusUnauthorized || err != nil {
		s.bad("a call with the key of a disabled instance = %d, %v; want 401", code, err)
	}
	if got := s.Column("SELECT instance FROM llm_gateway.llm_virtual_key"); len(got) != 0 {
		s.bad("the database has a key of %q", got)
	}
	select {
	case r := <-stay:
		if r.Text() != "" || r.Result.StoppedBy == harnesses.Done {
			s.bad("the run on the disabled instance = %+v", r.Result)
		}
	case <-time.After(agentsite.Budget):
		s.bad("the run on the disabled instance goes on")
	}
	if err := errors.Join(s.instance.Continue()); err != nil { // a signal that does nothing to a process that runs
		s.bad("the process of the instance was gone before its identity: %v", err)
	}
	res := s.held(e, p.Snap())
	p.Stopped()
	return result{s.problems, res.output}
}
