// SPDX-License-Identifier: Apache-2.0

// Package agentsite is a site of the runtime of the agents for the suites that drive the built test
// binary (test/agentrun, test/policy-bypass/agents and test/failure-matrix): the rows of aiops-base with
// the real providers on PostgreSQL and an object store, the default connector pack, the pillar incident
// and people whom an issuer vouches for. The model and the telemetry stores are what a test gives it. The
// profile is written here, in the home of each process, since its rows are chosen by the case; the
// shipped profile runs in release_test.go of test/agentrun.
package agentsite

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// Budget bounds every wait for a process, the first of which applies every schema.
const Budget = time.Minute

const (
	profile = "agents"
	layer   = "profiles/" + profile + "/aiops.patch.yml"
)

// Pillar is what the group row of the pillar incident says. More are the lines behind these, at the
// same depth.
func Pillar(more string) string {
	return `
        persona: You answer questions about one site. You read, and you change nothing.
        operatingRules: Read before you answer, and cite the id of each result that you rely on.
        kinds: {ask: {}}
` + more
}

// Probe is a row whose tool, tool-probe, says its text again and reads no store.
const Probe = "    - {id: tools-probe, plugin: aiops-test/tools-probe, roles: [api, worker], config: {pillars: [incident]}}\n"

// Options is how the processes of a site are composed.
type Options struct {
	// Tenants are made by the saga of the first boot, the tenant default where there is none.
	Tenants []string
	// Model is the entry of the gateway, in YAML: the name of a provider and the id of a model there.
	Model string
	// Surface turns the HTTP surface of the gateway on.
	Surface bool
	// Pillar is the config of the group pillar-incident, Pillar("") where it is empty.
	Pillar string
	// Rows are the lines of the layer behind those of the site, and Inserts more rows.
	Rows, Inserts string
	// Refs are more files of the references.
	Refs map[string]string
	// Env and Install are those of harness.Options, and Artifacts the ids of the installed plugins
	// that Install brings.
	Env       []string
	Install   func(home string) error
	Artifacts []string
}

// Site is one database with the roles of a site, its people and its references.
type Site struct {
	testing.TB
	Options
	DB     *sqlfake.Bundle
	People *harness.Operators
	refs   string
	base   string // the layer
}

// Scripted is the Model of Options whose requests m answers, and the row that reaches it.
func Scripted(m *Model) (model, insert string) {
	return "provider: openai-compatible, model: scripted", fmt.Sprintf("    - {id: model, plugin: aiops/llm-provider-openai-compatible, roles: [api, worker], config: {baseURL: %q}}\n", m.URL)
}

// New makes the site. A test that has no stores skips.
func New(tb testing.TB, o Options) *Site {
	tb.Helper()
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		tb.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: a site of the agents runs on the real stores")
	}
	if len(o.Tenants) == 0 {
		o.Tenants = []string{"default"}
	}
	if o.Pillar == "" {
		o.Pillar = Pillar("")
	}
	s := &Site{TB: tb, Options: o, DB: sqlfake.New(tb), People: harness.NewOperators(tb), refs: tb.TempDir()}
	s.must(smokeboot.ApplyBootstrap(tb.Context(), s.DB.DSN, s.DB.RolePrefix))
	files, err := smokeboot.Refs(s.DB.DSN, s.DB.RolePrefix, s3)
	s.must(err)
	for name, text := range o.Refs {
		files[name] = []byte(text)
	}
	for name, data := range files {
		s.must(os.WriteFile(filepath.Join(s.refs, name), data, 0o600))
	}
	s.base = fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: tenant-lifecycle, config: {tenants: [%[2]s]}}
- {id: metrics-query-http, config: {endpoint: "${file:metrics-query-url}"}}
- {id: logs-query-http, config: {endpoint: "${file:logs-query-url}"}}
- {id: tool-traces-query, config: {endpoint: "${file:traces-query-url}", pillars: [incident]}}
- id: llm-gateway
  config:
    models: [{alias: default, %[3]s, price: {inputPerMillion: "0", cachedInputPerMillion: "0", outputPerMillion: "0"}, contextTokens: 32768, outputTokens: 4096}]
    surface: {enabled: %[4]t}
- insert:
    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}, roles: [api, worker]}
    - {id: store, plugin: aiops-test/toy-provider, roles: [api, worker]}
    - {id: state, plugin: aiops-test/test-state, roles: [api, worker]}
    - {id: submit, plugin: aiops-test/test-submit, roles: [api, worker]}
    - id: pillar-incident
      plugin: core:group
      roles: [api, worker]
      group: []
      config:%[5]s%[6]s%[7]s`, s.DB.RolePrefix, strings.Join(o.Tenants, ", "), o.Model, o.Surface, o.Pillar, s.People.Rows("[edge, api, worker]", o.Tenants...), o.Inserts) + smokeboot.AnyPorts + o.Rows
	return s
}

// Repo is the root of the checkout.
func Repo() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

func (s *Site) must(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

// Proc is one process of a site.
type Proc struct {
	*harness.Proc
	s   *Site
	ops uint64
}

// Start starts a process with the roles of role, all of them for "", with more behind the layer and env
// beside the environment of the site.
func (s *Site) Start(role, more string, env ...string) *Proc {
	s.Helper()
	p := &Proc{s: s}
	var err error
	p.Proc, err = harness.Start(s, harness.Binary(s.TB), harness.Options{Profile: profile, Role: role, Context: s.Context(), Limits: harness.ReleaseLimits, RefsDir: s.refs, Env: append(slices.Clone(s.Env), env...),
		Install: func(home string) error {
			if s.Install != nil {
				if err := s.Install(home); err != nil {
					return err
				}
			}
			bundles := append([]string{"aiops-core", "aiops-base", "aiops-datasources", "aiops-selfhost"}, s.Artifacts...)
			return errors.Join(put(home, "profiles/"+profile+"/profile.yaml", "bundles: ["+strings.Join(bundles, ", ")+"]\n"), put(home, layer, s.base+more))
		}})
	s.must(err)
	s.Cleanup(func() {
		if s.Failed() {
			s.Logf("the output of a process:\n%s", p.Output())
		}
		p.Release()
	})
	return p
}

func put(home, name, text string) error {
	p := filepath.Join(home, filepath.FromSlash(name))
	return errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o600))
}

// State is that of a row, "" for none: as test-state wrote it, or for a copy in the tree of a tenant as the
// status of the process has it, which may be behind the tree.
func State(got harness.Snapshot, id string) string {
	if r, ok := got.Row(id); ok {
		return r.State
	}
	for _, r := range got.Status.Rows {
		if r.ID == id {
			return r.State
		}
	}
	return ""
}

// runtimeRows are those that the run of an agent needs.
var runtimeRows = []string{"agent-runs", "llm-gateway", "tools", "tool-metrics-query", "tool-logs-query", "pillar-incident"}

// Ready waits until the process is ready and Has the rows.
func (p *Proc) Ready(more ...string) {
	p.s.Helper()
	p.Wait("ready", func(got harness.Snapshot) bool { return got.Running() && got.Status.Ready })
	p.Has(more...)
}

// Has waits until the tenants of the site are active and the process has the rows of a run and each of
// more, in the state behind its "=" and ACTIVE where it has none. Of two processes on one database one is
// not ready, since that needs composer (ADR-065 decision 9), and works all the same.
func (p *Proc) Has(more ...string) {
	p.s.Helper()
	p.Wait("the rows "+strings.Join(more, ", "), func(got harness.Snapshot) bool {
		return got.Running() && !slices.ContainsFunc(append(more, runtimeRows...), func(row string) bool {
			id, want, ok := strings.Cut(row, "=")
			if !ok {
				want = "ACTIVE"
			}
			return State(got, id) != want
		})
	})
	want := slices.Sorted(slices.Values(p.s.Tenants)) // which the saga of the first boot makes
	var got []string
	for end := time.Now().Add(Budget); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if got = p.s.Column("SELECT tenant_id FROM tenant_directory.tenant WHERE status = 'active' ORDER BY tenant_id"); slices.Equal(got, want) {
			return
		}
	}
	p.s.Fatalf("not in %s: the tenants %q are active: %q are", Budget, want, got)
}

// Wait waits until ok holds.
func (p *Proc) Wait(what string, ok func(harness.Snapshot) bool) harness.Snapshot {
	p.s.Helper()
	got, held := p.Until(Budget, ok)
	if !held {
		p.s.Fatalf("not in %s: %s: status %+v, the last operation %+v", Budget, what, got.Status, got.State.Reload)
	}
	return got
}

// Apply has the running process compose with more behind the layer, and returns the operation once it
// is final.
func (p *Proc) Apply(more string) *teststate.Op {
	p.s.Helper()
	p.Submits(more)
	return p.Wait("the generation is final", func(got harness.Snapshot) bool { return got.OpDone(p.ops) }).State.Reload
}

// Submits is Apply for whoever does not wait for the end.
func (p *Proc) Submits(more string) {
	p.s.Helper()
	p.ops++
	p.s.must(errors.Join(put(p.Home, layer, p.s.base+more), p.Submit(fmt.Sprint(p.ops))))
}

// Stopped ends the process, which has to end well.
func (p *Proc) Stopped() {
	p.s.Helper()
	if code := p.Stop(30 * time.Second); code != 0 {
		p.s.Errorf("the process ends with %d", code)
	}
}

// Bind gives a person a role in a tenant.
func (s *Site) Bind(tenant, name, role string) {
	s.Helper()
	s.must(smokeboot.Exec(s.Context(), s.DB, fmt.Sprintf("INSERT INTO tenant_directory.tenant_binding VALUES ('%s', '%s', '%s', now())", tenant, s.People.Subject(tenant, name), role)))
}

// Column is the one column of query, as text.
func (s *Site) Column(query string) []string {
	s.Helper()
	got, err := smokeboot.Column(s.Context(), s.DB, query)
	s.must(err)
	return got
}

// Run is a question as its route answered it.
type Run struct {
	ID     string
	Steps  []harnesses.Written
	Result harnesses.Result // of a run that ended
	Code   int
	Body   string // the whole answer
}

// Results are what the tools answered, in their order.
func (r *Run) Results() (out []*harnesses.ToolResult) {
	for _, w := range r.Steps {
		if w.ToolResult != nil {
			out = append(out, w.ToolResult)
		}
	}
	return out
}

// Text is the answer of the run, "" for none.
func (r *Run) Text() string {
	if r.Result.Answer == nil {
		return ""
	}
	return r.Result.Answer.Text
}

// Ask has a person ask the agent of the pillar incident a question on the route of ask-api, and returns
// once the run has ended. AskOf asks that of another pillar.
func (p *Proc) Ask(tenant, name, question string) *Run {
	p.s.Helper()
	return p.AskOf("incident", tenant, name, question)
}

func (p *Proc) AskOf(pillar, tenant, name, question string) *Run {
	p.s.Helper()
	body, err := json.Marshal(map[string]string{"question": question, "pillar": pillar})
	p.s.must(err)
	// The tenant is there before its rows are, as after a start: a question gets 503 until then.
	for end := time.Now().Add(Budget); ; time.Sleep(50 * time.Millisecond) {
		code, said := p.s.People.At(p.Proc, tenant, name).Ask("POST /v1/ask", string(body))
		if code != 503 || !strings.Contains(said, "the rows of the tenant start") || time.Now().After(end) {
			return p.read(code, said)
		}
	}
}

// Again shows a person a run again.
func (p *Proc) Again(tenant, name, run string) *Run {
	p.s.Helper()
	return p.read(p.s.People.At(p.Proc, tenant, name).Ask("GET /v1/ask/"+run, ""))
}

// read reads the events of ask-api.
func (p *Proc) read(code int, body string) *Run {
	p.s.Helper()
	r := &Run{Code: code, Body: body}
	if code != 200 {
		return r
	}
	for event := range strings.SplitSeq(body, "\n\n") {
		kind, data, ok := strings.Cut(strings.TrimPrefix(event, "event: "), "\ndata: ")
		if !ok { // a sign of life
			continue
		}
		var err error
		switch kind {
		case "run":
			var is struct{ Run string }
			err = json.Unmarshal([]byte(data), &is)
			r.ID = is.Run
		case "step":
			var w harnesses.Written
			err = json.Unmarshal([]byte(data), &w)
			r.Steps = append(r.Steps, w)
		case "end":
			err = json.Unmarshal([]byte(data), &r.Result)
		}
		if err != nil {
			p.s.Fatalf("the event %q: %v", event, err)
		}
	}
	return r
}
