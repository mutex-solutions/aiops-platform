// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	configrefs "github.com/mutex-solutions/aiops-platform/plugins/config-refs"
	"github.com/mutex-solutions/aiops-platform/plugins/durable"
	verifiers "github.com/mutex-solutions/aiops-platform/plugins/identity"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	"github.com/mutex-solutions/aiops-platform/plugins/limiter"
	llmgateway "github.com/mutex-solutions/aiops-platform/plugins/llm-gateway"
	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	"github.com/mutex-solutions/aiops-platform/plugins/secrets"
	sqlplatform "github.com/mutex-solutions/aiops-platform/plugins/sql-platform"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/conformance"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// llmStateful are the rows with a schema on the way to a model: durable expands each through
// sql-platform.
var llmStateful = []kernel.Plugin{secrets.Plugin, limiter.Plugin, llmgateway.Plugin}

// llmProcess is one process with the gateway over the real rows of sql, limiter, secrets, pii and
// identities. The tenants, the composition and the listeners are fakes, and the model is the test's.
type llmProcess struct {
	*pgSite
	fiber   *kernel.Fiber
	tenants *tenantsfake.Fake
	c       *kernel.Context
	g       llm.Gateway
	says    atomic.Pointer[conformance.Upstream]
}

func (p *llmProcess) upstream(do conformance.Upstream) { p.says.Store(&do) }

// llmModel is the model of the test, which the gateway asks for streams alone.
type llmModel struct {
	llmproviders.Provider
	p *llmProcess
}

func (m llmModel) Stream(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	return (*m.p.says.Load())(ctx, r, out)
}

func (p *llmProcess) budget(tenant string, unit llm.Unit, amount int64) {
	p.tenants.Put(tenants.Record{ID: tenant, Status: tenants.StatusActive}, tenants.Limits{Version: 2, ModelBudget: map[string]int64{string(unit): amount}})
}

// newLLMSite makes the database with every schema, and the first process of the site. provider is
// the name of the one that serves the model, where it is not the model of the test.
func newLLMSite(t *testing.T, unit llm.Unit, clk kernel.Plugin, provider ...string) *llmProcess {
	t.Helper()
	s := openSite(t)
	comp, compPlugin := compositionfake.New()
	_, tens := tenantsfake.New()
	kerneltest.Mount(s.root, compPlugin, tens)
	mounted, rows := map[string]launch.MountedModule{}, []composition.Row{}
	for _, p := range llmStateful { // durable expands a schema before its row mounts, so a row of its own entry stands for it
		info := moduleOf(t, p)
		s.mount(kernel.Define(kernel.Plugin{ID: "aiops-test/row", Apply: func(c *kernel.Context, _ any) error {
			e, _ := kernel.EntryOf(c)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.modules[e], mounted[info.ID] = info, launch.MountedModule{Entry: e}
			return nil
		}}), nil, launch.ModuleInfo{ID: "aiops-test/row"})
		rows = append(rows, composition.Row{ID: info.ID, Plugin: info.ID, State: kernel.Pending})
	}
	s.launcher.MountedFn = func() map[string]launch.MountedModule { return mounted }
	s.launcher.SchemasFn = func(e kernel.Entry, origin string) (launch.Schema, bool) {
		info, ok := s.launcher.TableFn(e, origin)
		return launch.Schema{Migrations: info.Durable.Migrations, Migrator: info.Durable.Migrator}, ok
	}
	comp.Mount(composition.ScopeProcess, rows)
	if err := ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	dsn := func(principal string) string { return loginDSN(t, s.db.DSN, s.db.RolePrefix, principal) }
	s.mount(sqlplatform.Plugin, map[string]any{"platformDsn": dsn(driver.PrincipalPlatformLogin), "migrationDsn": dsn(driver.PrincipalMigrationLogin),
		"roleAdminDsn": dsn(driver.PrincipalRoleAdmin), "rolePrefix": s.db.RolePrefix}, moduleOf(t, sqlplatform.Plugin))
	s.mount(durable.NewWithMemory(durable.NewMemory()), map[string]any{"rolePrefix": s.db.RolePrefix}, moduleOf(t, durable.Plugin))
	p := newLLMProcess(t, s.db, unit, clk, provider...)
	p.admin = s.admin
	return p
}

// newLLMProcess mounts what a process of the site runs, on a root of its own.
func newLLMProcess(t testing.TB, db *sqlfake.Bundle, unit llm.Unit, clk kernel.Plugin, provider ...string) *llmProcess {
	t.Helper()
	p := &llmProcess{pgSite: &pgSite{TB: t, db: db, root: kerneltest.New(t), modules: map[kernel.Entry]launch.ModuleInfo{}}}
	var lp, tens kernel.Plugin
	p.launcher, lp = launchfake.New()
	p.launcher.Switches = map[string]bool{}
	p.launcher.AvailabilityRecheckFn = func(k kernel.AnyKey) error { return p.root.Notify(context.Background(), k) }
	p.launcher.TableFn = func(e kernel.Entry, _ string) (launch.ModuleInfo, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if _, ok := p.modules[e]; !ok {
			p.modules[e] = p.mounting
		}
		return p.modules[e], true
	}
	p.tenants, tens = tenantsfake.New()
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	_, routes := httpfake.New()
	_, chain := auditfake.New()
	kerneltest.Mount(p.root, lp, clk, tens, rows, routes, chain)
	rates := map[string]any{"inputPerMillion": "0", "cachedInputPerMillion": "0", "outputPerMillion": "0"}
	if unit == llm.USD {
		rates = map[string]any{"inputPerMillion": conformance.InputRate, "cachedInputPerMillion": conformance.CachedRate, "outputPerMillion": conformance.OutputRate}
	}
	for _, row := range []struct {
		plugin kernel.Plugin
		cfg    any
	}{
		{configrefs.Plugin, map[string]any{"maxFileBytes": int64(64)}},
		{keklocalfile.Plugin, map[string]any{"key": kekKey('k')}},
		{sqlpostgres.Plugin, map[string]any{"dsn": loginDSN(t, db.DSN, db.RolePrefix, driver.PrincipalRuntimeLogin), "rolePrefix": db.RolePrefix}},
		{secrets.Plugin, nil}, {piipseudonym.Plugin, nil}, {limiter.Plugin, map[string]any{"term": llmTerm.String()}}, {verifiers.Plugin, nil},
		{llmgateway.Plugin, map[string]any{"surface": map[string]any{"enabled": true}, "models": []any{map[string]any{"alias": "default", "provider": append(provider, "probe")[0], "model": conformance.Model,
			"price": rates, "contextTokens": int64(conformance.ContextTokens), "outputTokens": int64(conformance.OutputTokens), "parallel": int64(conformance.Parallel)}}}},
	} {
		p.fiber = p.mount(row.plugin, row.cfg, moduleOf(t, row.plugin))
	}
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/model", Inject: []kernel.Dep{kernel.Need(llmproviders.Key), kernel.Need(llm.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			p.c, p.g = c, llm.Key.Of(c)
			return llmproviders.Key.Of(c).Register(c, "probe", llmModel{p: p})
		}}))
	return p
}

// llmTerm is how long a lease of the limiter outlives its process.
const llmTerm = 3 * time.Second

// TestLLMGatewaySuiteOnDSN is the suite of llm on the real chain. The clock goes a hundred times
// as fast as the real one, since the row waits before it asks an overloaded model again.
func TestLLMGatewaySuiteOnDSN(t *testing.T) {
	needDSN(t)
	BesideOthers(t)
	conformance.Run(t, func(t *testing.T, unit llm.Unit) *conformance.Env {
		clk, cp := clockfake.New()
		ctx, done := t.Context(), make(chan struct{})
		go func() {
			defer close(done)
			for ctx.Err() == nil {
				clk.Advance(100 * time.Millisecond)
				time.Sleep(time.Millisecond)
			}
		}()
		t.Cleanup(func() { <-done })
		p := newLLMSite(t, unit, cp)
		return &conformance.Env{Root: p.root, Provider: p.fiber, Upstream: p.upstream, Seed: "bob@example.org", Word: "192.0.2.7",
			Pause: func(on bool) { p.launcher.Switches[launch.AgentsPaused] = on },
			Suspend: func(tenant string, on bool) {
				r := tenants.Record{ID: tenant, Status: tenants.StatusActive}
				if on {
					r.Status = "suspended"
				}
				p.tenants.Put(r, tenants.Limits{Version: 2})
			},
			Budget: func(tenant string, amount int64) { p.budget(tenant, unit, amount) }, Advance: clk.Advance}
	})
}

func llmRun(id string) llm.Run {
	return llm.Run{ID: id, Pillar: "incident", Kind: "ask", Lowest: llm.Fast, Highest: llm.Deep,
		Caps: llm.Caps{Steps: 1 << 20, InputTokens: 1 << 40, OutputTokens: 1 << 40, Deadline: time.Hour}}
}

func (p *llmProcess) opened(id string) llm.View {
	p.Helper()
	v, err := p.g.Open(p.c, tenantsfake.As(p.Context(), "acme"), llmRun(id))
	if err != nil {
		p.Fatalf("Open of %s: %v", id, err)
	}
	return v
}

func (p *llmProcess) stream(v llm.View, r *llm.Request) error {
	return v.Stream(tenantsfake.As(p.Context(), "acme"), llm.Fast, r, &llmproviders.Collector{})
}

func llmAsk(text string, tools bool) *llm.Request {
	r := &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: text}}}
	if tools {
		r.Tools = []llmproviders.ToolSpec{{Name: "logs", Params: []byte(`{"type":"object"}`)}}
	}
	return r
}

// llmDay returns what the limiter has charged to the day of acme, and what the rows of its model
// calls say that they cost, with how many of these are in flight.
func (p *llmProcess) llmDay() (held, cost int64, flying int) {
	p.Helper()
	ctx := p.Context()
	if err := p.admin.QueryRow(ctx, `SELECT coalesce(sum(held), 0) FROM limiter.tenant_lease WHERE tenant_id = 'acme' AND name LIKE 'llm-gateway/usd/%'`).Scan(&held); err != nil {
		p.Fatal(err)
	}
	if err := p.admin.QueryRow(ctx, `SELECT coalesce(sum(cost_micro_usd), 0), count(*) FILTER (WHERE ended = 'in flight') FROM llm_gateway.llm_usage WHERE tenant_id = 'acme'`).Scan(&cost, &flying); err != nil {
		p.Fatal(err)
	}
	return held, cost, flying
}

// TestLLMGatewayBudgetOnDSN: two processes of a site spend one day of one tenant at once, and it is
// never passed, whatever each of them held at the time. Every run ends with an answer.
func TestLLMGatewayBudgetOnDSN(t *testing.T) {
	needDSN(t)
	BesideOthers(t)
	one := newLLMSite(t, llm.USD, clock.Plugin)
	two := newLLMProcess(t, one.db, llm.USD, clock.Plugin)
	two.admin = one.admin
	for _, table := range []string{"llm_usage", "llm_budget", "llm_virtual_key"} {
		var secured, forced bool
		if err := one.admin.QueryRow(t.Context(), "SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = $1::regclass", "llm_gateway."+table).Scan(&secured, &forced); err != nil || !secured || !forced {
			t.Errorf("row-level security of %s is %t, forced %t, %v", table, secured, forced, err)
		}
	}
	const amount = 4*conformance.LastRequest + 9000
	used := llmproviders.Usage{InputTokens: 700, CachedTokens: 100, OutputTokens: 60}
	var views []llm.View
	for i, p := range []*llmProcess{one, one, two, two} {
		p.budget("acme", llm.USD, amount)
		p.upstream(func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
			return out.Send(&llmproviders.Chunk{Text: "because", Model: r.Model, Finish: llmproviders.FinishStop, Usage: &used})
		})
		views = append(views, p.opened(fmt.Sprint("r-", i)))
	}
	at := func(i int) *llmProcess { return []*llmProcess{one, one, two, two}[i] }
	var wg sync.WaitGroup
	for i, v := range views {
		for range 2 {
			wg.Go(func() {
				var err error
				for err == nil {
					err = at(i).stream(v, llmAsk(strings.Repeat("why ", 150), true))
				}
				if b := (*llm.Budget)(nil); !errors.As(err, &b) {
					t.Errorf("a request once the day is spent = %v, want *Budget", err)
				}
			})
		}
	}
	wg.Wait()
	for i, v := range views {
		wg.Go(func() {
			if err := at(i).stream(v, llmAsk("answer now", false)); err != nil {
				t.Errorf("the last request of the run %d = %v, want it served", i, err)
			}
			if _, err := v.Close(tenantsfake.As(t.Context(), "acme")); err != nil {
				t.Errorf("Close of the run %d = %v", i, err)
			}
		})
	}
	wg.Wait()
	held, cost, flying := one.llmDay()
	if held != cost || cost > amount || cost < amount/2 || flying != 0 {
		t.Errorf("the day of %d is charged with %d, and its calls cost %d with %d in flight; want one sum within the day", amount, held, cost, flying)
	}
}

// llmHolderEnv names, in the process that TestLLMGatewayCrashOnDSN starts and kills, the database
// and the role prefix.
const llmHolderEnv = "AIOPS_LLM_HOLDER"

// TestLLMGatewayCrashOnDSN kills a process in the middle of a model call. What the call may have
// cost at most stays charged, and its row says the same; what the run held for its last request is
// given back once the term of its lease ends.
func TestLLMGatewayCrashOnDSN(t *testing.T) {
	if at := os.Getenv(llmHolderEnv); at != "" {
		prefix, dsn, _ := strings.Cut(at, " ")
		p := newLLMProcess(t, &sqlfake.Bundle{DSN: dsn, RolePrefix: prefix}, llm.USD, clock.Plugin)
		p.upstream(func(ctx context.Context, _ *llmproviders.CompletionRequest, _ llmproviders.ChunkSink) error {
			_, _ = os.Stdout.WriteString("asked\n")
			<-ctx.Done()
			return ctx.Err()
		})
		v := p.opened("r-killed")
		go func() { _ = p.stream(v, llmAsk("why", true)) }()
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	needDSN(t)
	BesideOthers(t)
	s := newLLMSite(t, llm.USD, clock.Plugin)
	holder := exec.Command(os.Args[0], "-test.run=^TestLLMGatewayCrashOnDSN$", "-test.count=1")
	holder.Env = append(os.Environ(), llmHolderEnv+"="+s.db.RolePrefix+" "+s.db.DSN)
	holder.Stderr = os.Stderr
	stdin, err := holder.StdinPipe() // open while this process lives, so that the holder ends with it
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	held, cost, flying := s.llmDay()
	_ = holder.Process.Kill() // SIGKILL: no disposer runs
	_ = holder.Wait()
	if err != nil || strings.TrimSpace(line) != "asked" {
		t.Fatalf("the holder says %q, %v", line, err)
	}
	if held != conformance.LastRequest+cost || cost == 0 || flying != 1 {
		t.Errorf("while the call runs the day is charged with %d and the row says %d, %d in flight; want the last request beside it", held, cost, flying)
	}
	s.upstream(func(_ context.Context, _ *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		return out.Send(&llmproviders.Chunk{Finish: llmproviders.FinishStop, Usage: &llmproviders.Usage{}})
	})
	most := cost
	for end := time.Now().Add(llmTerm + 10*time.Second); held != most; time.Sleep(llmTerm / 10) {
		if time.Now().After(end) {
			t.Fatalf("the day is charged with %d after the term of a killed process, want the most that its call may have cost, %d", held, most)
		}
		if _, err := s.opened("r-next").Close(tenantsfake.As(t.Context(), "acme")); err != nil { // a lease that ended is found by the next one of its name
			t.Fatal(err)
		}
		held, _, _ = s.llmDay()
	}
}
