// SPDX-License-Identifier: Apache-2.0

package llmgateway_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	llmgateway "github.com/mutex-solutions/aiops-platform/plugins/llm-gateway"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	auditfake "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	httpfake "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0/fake"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiessuite "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/conformance"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	limiterfake "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0/fake"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/conformance"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	providers "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0/conformance"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The guard half of the suite of llmProviders runs on the gateway, in place of the dispatcher of
// the test distribution (ADR-012 decision 11), and so do the suite of llm and, on the verifier of
// its keys, the obligations half of the one of identities.
func TestConformance(t *testing.T) {
	t.Run("llmproviders", func(t *testing.T) { providers.Run(t, MountLlmproviders) })
	t.Run("identities", func(t *testing.T) { identitiessuite.Run(t, MountIdentities) })
	t.Run("llm", func(t *testing.T) { conformance.Run(t, MountLlm) })
}

// site is one process with the gateway over fakes of what it needs, and a database.
type site struct {
	root     *kernel.Root
	fiber    *kernel.Fiber
	db       *sqlfake.Bundle
	clk      *clockfake.Clock
	leases   *limiterfake.Fake
	tenants  *tenantsfake.Fake
	pii      *piifake.Fake
	ids      *identitiesfake.Fake
	http     *httpfake.Fake
	rows     *compositionfake.Reader
	paused   atomic.Bool
	upstream upstream
	chain    audit.Audit
}

type switches struct{ s *site }

func (k switches) On(name string) bool { return name == launch.AgentsPaused && k.s.paused.Load() }

// newSite mounts the gateway. peer is another process on the same database, or nil. The clock is a
// manual one, or real.
func newSite(t *testing.T, cfg map[string]any, peer *site, real ...kernel.Plugin) *site {
	t.Helper()
	s := newProcess(t, cfg, peer, true, real...)
	if err := s.fiber.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// newProcess is newSite, and with no dispatcher of identities where identified is false, for which
// the row then waits.
func newProcess(t *testing.T, cfg map[string]any, peer *site, identified bool, real ...kernel.Plugin) *site {
	t.Helper()
	s := &site{root: kerneltest.New(t)}
	var clk, leases, tens, scrub, ids, routes, rows kernel.Plugin
	if s.clk, clk = clockfake.New(); len(real) > 0 {
		s.clk, clk = nil, real[0]
	}
	if peer == nil {
		s.db = provision(t)
		s.leases, leases = limiterfake.New()
	} else {
		s.db = peer.db
		s.leases, leases = peer.leases.Peer()
	}
	s.tenants, tens = tenantsfake.New()
	s.pii, scrub = piifake.New()
	s.ids, ids = identitiesfake.New()
	s.http, routes = httpfake.New()
	s.rows, rows = compositionfake.New()
	_, chain := auditfake.New()
	kerneltest.Mount(s.root, chain, kernel.Define(kernel.Plugin{ID: "test/auditor", Inject: []kernel.Dep{kernel.Need(audit.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.chain = audit.Key.Of(c); return nil }}))
	if identified {
		kerneltest.Mount(s.root, ids)
	}
	kerneltest.Mount(s.root, clk, s.db.Plugin, leases, tens, scrub, routes, rows, kernel.Define(kernel.Plugin{ID: "test/switches",
		Provides: []kernel.AnyKey{launch.KillSwitchesKey}, Apply: func(c *kernel.Context, _ any) error { return launch.KillSwitchesKey.Provide(c, switches{s}) }}))
	s.rows.Commit(composition.Generation{Scope: composition.ScopeProcess})
	p := llmgateway.Plugin // the copy keeps its entry; a suite restarts the row with no config
	p.Decode = func(raw any) (any, error) {
		if raw == nil {
			raw = cfg
		}
		return llmgateway.Plugin.Decode(raw)
	}
	s.fiber = s.root.Plugin(p, cfg)
	return s
}

// provision makes the schema of the row, as durable does, in a database of its own.
func provision(t *testing.T) *sqlfake.Bundle {
	t.Helper()
	db := sqlfake.New(t)
	module, err := plugin.DurableModule(llmgateway.Plugin)
	if err != nil {
		t.Fatal(err)
	}
	if module.Migrations == nil {
		t.Fatal("the row declares no schema")
	}
	ms, err := driver.ParseMigrations(module.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := module.Catalog.(sql.Catalog)
	digest, err := catalog.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ProvisionSchema(t.Context(), sqlfake.SchemaRequest{Name: "llm_gateway", Maintenance: true, Migrations: ms, Catalog: catalog, CatalogDigest: digest}); err != nil {
		t.Fatal(err)
	}
	return db
}

// runs keeps the clock going until the test ends, fast where something waits for it.
func (s *site) runs(t *testing.T) *site {
	ctx, done := t.Context(), make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			step := 20 * time.Millisecond
			if s.clk.Pending() > 0 {
				step = time.Second
			}
			s.clk.Advance(step)
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() { <-done })
	return s
}

// upstream is a contribution whose answer a test sets.
type upstream struct {
	mu  sync.Mutex
	say conformance.Upstream
}

func (u *upstream) set(say conformance.Upstream) { u.mu.Lock(); defer u.mu.Unlock(); u.say = say }

func (u *upstream) Stream(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	u.mu.Lock()
	say := u.say
	u.mu.Unlock()
	return say(ctx, r, out)
}

func (u *upstream) Complete(context.Context, *llmproviders.CompletionRequest) (*llmproviders.CompletionResponse, error) {
	panic("the gateway asks for streams alone")
}

func (u *upstream) Embed(context.Context, *llmproviders.EmbedRequest) (*llmproviders.EmbedResponse, error) {
	panic("the gateway embeds nothing")
}

func (u *upstream) Models(context.Context) ([]llmproviders.Model, error) {
	panic("the gateway lists no models of an upstream")
}

func contribution(name string, p llmproviders.Provider) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/provider", Inject: []kernel.Dep{kernel.Need(llmproviders.Key)},
		Apply: func(c *kernel.Context, _ any) error { return llmproviders.Key.Of(c).Register(c, name, p) }})
}

// model is an entry of the config at the price of the suite, with what over changes.
func model(unit llm.Unit, over map[string]any) map[string]any {
	price := map[string]any{"inputPerMillion": "0", "cachedInputPerMillion": "0", "outputPerMillion": "0"}
	if unit == llm.USD {
		price = map[string]any{"inputPerMillion": conformance.InputRate, "cachedInputPerMillion": conformance.CachedRate, "outputPerMillion": conformance.OutputRate}
	}
	m := map[string]any{"alias": "default", "provider": "probe", "model": conformance.Model, "price": price, "contextTokens": int64(conformance.ContextTokens),
		"outputTokens": int64(conformance.OutputTokens), "parallel": int64(conformance.Parallel)}
	maps.Copy(m, over)
	return m
}

func config(models ...any) map[string]any { return map[string]any{"models": models} }

// MountLlm is the mount that step 5 of plugin check looks up by its name.
func MountLlm(t *testing.T, unit llm.Unit) *conformance.Env {
	s := newSite(t, config(model(unit, nil)), nil).runs(t)
	kerneltest.Mount(s.root, contribution("probe", &s.upstream))
	return s.env(t, unit)
}

func (s *site) env(t *testing.T, unit llm.Unit) *conformance.Env {
	const seed = "bob@example.org"
	if s.pii.Scrub("acme", seed) == seed {
		t.Fatal("the fake of pii knows the seed no more")
	}
	const word = "192.0.2.7"
	s.pii.Put(word, "ip")
	return &conformance.Env{Root: s.root, Provider: s.fiber, Upstream: s.upstream.set, Seed: seed, Word: word, Pause: s.paused.Store,
		Suspend: func(tenant string, on bool) {
			r := tenants.Record{ID: tenant, Status: tenants.StatusActive}
			if on {
				r.Status = "suspended"
			}
			s.tenants.Put(r, tenants.Limits{Version: 2})
		},
		Budget: func(tenant string, amount int64) { s.budget(tenant, unit, amount) }, Advance: s.clk.Advance}
}

func (s *site) budget(tenant string, unit llm.Unit, amount int64) {
	s.tenants.Put(tenants.Record{ID: tenant, Status: tenants.StatusActive}, tenants.Limits{Version: 2, ModelBudget: map[string]int64{string(unit): amount}})
}

// MountLlmproviders is the mount that step 5 of plugin check looks up by its name.
func MountLlmproviders(t *testing.T) (providers.Subject, *kernel.Root) {
	s := newSite(t, config(model(llm.Runs, map[string]any{"contextTokens": int64(1 << 20), "outputTokens": int64(1 << 20), "deadline": "1s", "parallel": int64(4)})), nil).runs(t)
	return providers.Dispatcher(s.fiber, providers.Way{Bare: true, Seed: "bob@example.org", Pause: s.paused.Store,
		Call: func(string) llmproviders.Provider {
			return &way{upstream: &s.upstream, t: t, s: s, views: map[string]llm.View{}}
		},
		Metered: func() (out []llmproviders.Usage) {
			s.query(t, `SELECT input_tokens, cached_tokens, output_tokens FROM llm_usage ORDER BY request`, func(rows rows) error {
				var u llmproviders.Usage
				err := rows.Scan(&u.InputTokens, &u.CachedTokens, &u.OutputTokens)
				out = append(out, u)
				return err
			})
			return out
		}}), s.root
}

// rows is what a test reads of pgx.Rows.
type rows interface {
	Scan(...any) error
	Values() ([]any, error)
}

// MountIdentities is the mount that step 5 of plugin check looks up by its name: the verifier of
// the keys of instances, on a row that waits for a dispatcher. Another process made the keys.
func MountIdentities(t *testing.T) (identitiessuite.Subject, *kernel.Root) {
	cfg := surface(model(llm.Runs, nil))
	made := newSite(t, cfg, nil)
	k := made.consumer(t)
	key := func(tenant, instance string) string {
		t.Helper()
		key, err := k.g.MakeKey(tenantsfake.As(t.Context(), tenant), instance)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	bearer := func(keys ...string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, chat, nil)
		for _, key := range keys {
			r.Header.Add("Authorization", "Bearer "+key)
		}
		return r
	}
	dropped := key("acme", "dropped")
	if err := k.g.DropKey(acme(t), "dropped"); err != nil {
		t.Fatal(err)
	}
	one, other := key("acme", "harness-1"), key("globex", "harness-1")
	s := newProcess(t, cfg, made, false)
	return identitiessuite.Contribution(s.fiber, identitiessuite.Credentials{
		Valid: map[string]identitiessuite.Valid{
			"the key of acme":                        {Request: bearer(one), Claim: identities.Claim{Tenant: "acme", Issuer: "llm-gateway", Subject: "harness-1"}},
			"the key of globex":                      {Request: bearer(other), Claim: identities.Claim{Tenant: "globex", Issuer: "llm-gateway", Subject: "harness-1"}},
			"a key behind the credential of another": {Request: bearer("another", one), Claim: identities.Claim{Tenant: "acme", Issuer: "llm-gateway", Subject: "harness-1"}},
		},
		Expired: identitiessuite.Bad{Absent: "a key has no end of its own: it works while a run is open"},
		Forged:  identitiessuite.Bad{Request: bearer(strings.Replace(one, "acme", "globex", 1))},
		Refused: map[string]*http.Request{"a dropped key": bearer(dropped), "two keys": bearer(one, other), "a key cut short": bearer(one[:len(one)-1]),
			"the key of a tenant that is none": bearer(strings.Replace(one, "acme", "initech", 1)), "a prefix alone": bearer("aiops-vk.")}}), s.root
}

// query reads the rows of every tenant under the maintenance role of the schema.
func (s *site) query(t *testing.T, text string, each func(rows) error) {
	t.Helper()
	var drv driver.Driver
	root := kerneltest.New(t)
	kerneltest.Mount(root, s.db.Plugin, kernel.Define(kernel.Plugin{ID: "test/admin", Inject: []kernel.Dep{kernel.Need(driver.DriverKey)},
		Apply: func(c *kernel.Context, _ any) error { drv = driver.DriverKey.Of(c); return nil }}))
	if err := drv.Maintain(t.Context(), func(tx sql.Tx) error {
		found, err := drv.Pgx(tx).Query(t.Context(), text)
		if err != nil {
			return err
		}
		defer found.Close()
		for found.Next() {
			if err := each(found); err != nil {
				return err
			}
		}
		return found.Err()
	}); err != nil {
		t.Fatal(err)
	}
}

// way is what a consumer of the gateway asks a model through: the one run of a tenant.
type way struct {
	*upstream // for the methods that the gateway has none of
	t         *testing.T
	s         *site

	mu    sync.Mutex
	views map[string]llm.View
}

func (w *way) view(ctx context.Context) (llm.View, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h, _ := tenants.FromContext(ctx)
	if v := w.views[h.Tenant()]; v != nil {
		return v, nil
	}
	var v llm.View
	var err error
	f := w.s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/consumer", Inject: []kernel.Dep{kernel.Need(llm.Key)}, Apply: func(c *kernel.Context, _ any) error {
		v, err = llm.Key.Of(c).Open(c, context.WithoutCancel(ctx), wide("r-"+h.Tenant()))
		return nil
	}}), nil)
	_ = f.Await(context.WithoutCancel(ctx))
	if err == nil {
		w.views[h.Tenant()] = v
	}
	return v, err
}

// wide is a run with room for everything.
func wide(id string) llm.Run {
	return llm.Run{ID: id, Pillar: "incident", Kind: "ask", Lowest: llm.Fast, Highest: llm.Deep,
		Caps: llm.Caps{Steps: 1 << 30, InputTokens: 1 << 40, OutputTokens: 1 << 40, Deadline: time.Hour}}
}

func (w *way) Stream(ctx context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
	v, err := w.view(ctx)
	if err != nil {
		return err
	}
	return v.Stream(ctx, llm.Standard, &llm.Request{Messages: r.Messages, Tools: r.Tools, ToolChoice: r.ToolChoice, Answer: r.Answer,
		MaxTokens: r.MaxTokens, Temperature: r.Temperature, Stop: r.Stop}, out)
}

func (w *way) Complete(ctx context.Context, r *llmproviders.CompletionRequest) (*llmproviders.CompletionResponse, error) {
	var all llmproviders.Collector
	if err := w.Stream(ctx, r, &all); err != nil {
		return nil, err
	}
	return all.Response()
}

func ask(text string) *llm.Request {
	return &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: text}}}
}

// says is an upstream that answers with text and u.
func says(text string, u *llmproviders.Usage) conformance.Upstream {
	return func(_ context.Context, r *llmproviders.CompletionRequest, out llmproviders.ChunkSink) error {
		for i := 0; i < len(text); i += 4 {
			if err := out.Send(&llmproviders.Chunk{Text: text[i:min(i+4, len(text))]}); err != nil {
				return err
			}
		}
		return out.Send(&llmproviders.Chunk{Model: "upstream/" + r.Model, Finish: llmproviders.FinishStop, Usage: u})
	}
}
