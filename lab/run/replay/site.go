// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/clock"
	contentrow "github.com/mutex-solutions/aiops-platform/plugins/content"
	contextpack "github.com/mutex-solutions/aiops-platform/plugins/context-pack"
	harnessnative "github.com/mutex-solutions/aiops-platform/plugins/harness-native"
	llmproviderreplay "github.com/mutex-solutions/aiops-platform/plugins/llm-provider-replay"
	loopbudget "github.com/mutex-solutions/aiops-platform/plugins/loop-budget"
	loopcompaction "github.com/mutex-solutions/aiops-platform/plugins/loop-compaction"
	looprepeatguard "github.com/mutex-solutions/aiops-platform/plugins/loop-repeat-guard"
	looptoolfailures "github.com/mutex-solutions/aiops-platform/plugins/loop-tool-failures"
	rcacontract "github.com/mutex-solutions/aiops-platform/plugins/rca-contract"
	tenanthandle "github.com/mutex-solutions/aiops-platform/plugins/tenant-handle"
	toolchangelookup "github.com/mutex-solutions/aiops-platform/plugins/tool-change-lookup"
	toolkubernetesread "github.com/mutex-solutions/aiops-platform/plugins/tool-kubernetes-read"
	toollogsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-logs-query"
	toolmetricsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-metrics-query"
	toolrunbookfetch "github.com/mutex-solutions/aiops-platform/plugins/tool-runbook-fetch"
	tooltracesquery "github.com/mutex-solutions/aiops-platform/plugins/tool-traces-query"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The pillar of every transcript, the rows that its group names as the builder of the first message and
// the checker of the answer, and the name of the row of llm-provider-replay.
const (
	pillar  = "incident"
	builder = "context-pack"
	checker = "rca-contract"
	tape    = "replay"
)

var everybody = []kernel.Audience{kernel.Unscoped}

// deadline bounds the start and the end of a row, and window what the kernel keeps for a reader, of
// which there is none here.
const (
	deadline = 30 * time.Second
	window   = 64
)

// site is one process with the loop of the product and its four rows as they ship, and the two rows
// around it, context-pack and rca-contract, over the incident of the transcript; content with the texts of
// the bundles, and the tools of the pillar but the one that needs a provider of who is on call; the replay in the
// place of a model, and this package in the place of the stores and of the dispatchers: the transcript
// says what the stores answered, and the dispatchers of the product keep their rows in a database, which
// tier V0 does without. A run is that of harnesses.Play, as every dispatcher plays one.
type site struct {
	root *kernel.Root
	act  *kernel.Context // of the dispatchers

	tools *bench
	texts content.Content
	as    tenants.Handle

	first kernel.WaterfallDispatcher[*harnesses.First, []harnesses.Block]
	judge kernel.WaterfallDispatcher[*harnesses.Check, *harnesses.Checked]

	mu        sync.Mutex
	harness   harnesses.Harness
	providers map[string]llmproviders.Provider
}

func newSite(ctx context.Context, t *transcript, cassette string) (*site, error) {
	kept := &stores{metrics: t.Metrics, logs: t.Logs}
	s := &site{providers: map[string]llmproviders.Provider{}, tools: &bench{stores: kept, held: map[string]served{}}}
	dispatch := kernel.Define(kernel.Plugin{ID: "lab/replay", Provides: []kernel.AnyKey{harnesses.Key, llmproviders.Key, incidents.Key, signals.Key, changes.Key,
		tools.Key, metricsquery.Key, logsquery.Key, launch.CatalogKey, tenants.Key, dialer.Key, secrets.Key},
		Apply: func(c *kernel.Context, _ any) error {
			s.act, s.first, s.judge = c, harnesses.FirstMessage.Bind(c), harnesses.RunAnswer.Bind(c)
			return errors.Join(harnesses.Key.Provide(c, harnessOf{s: s}), llmproviders.Key.Provide(c, providersOf{s: s}), incidents.Key.Provide(c, incidentOf{t: t}),
				signals.Key.Provide(c, alertsOf{t: t}), changes.Key.Provide(c, changesOf{t: t}), tools.Key.Provide(c, tools.Registry(s.tools)),
				metricsquery.Key.Provide(c, metricsquery.Querier(metricsOf{s: kept})), logsquery.Key.Provide(c, logsquery.Querier(logsOf{s: kept})),
				launch.CatalogKey.Provide(c, launch.Catalog(carriedOf{all: t.pillar.carried})), tenants.Key.Provide(c, tenants.Tenants(oneTenant{})),
				dialer.Key.Provide(c, dialer.Dialer(struct{ dialer.Dialer }{})), secrets.Key.Provide(c, secrets.Secrets(struct{ secrets.Secrets }{})))
		}})
	reader := kernel.Define(kernel.Plugin{ID: "lab/reader", Inject: []kernel.Dep{kernel.Need(content.Key), kernel.Need(tenants.MintKey)}, Apply: func(c *kernel.Context, _ any) (err error) {
		s.texts = content.Key.Of(c)
		s.as, err = tenants.MintKey.Of(c).Mint("lab")
		return err
	}})
	root, err := kernel.New(kernel.Config{LoadDeadline: deadline, DrainDeadline: deadline, DisposeDeadline: deadline, ArchiveLimit: window, EventWindow: window,
		ObserverQueue: window, OwnerInbox: window, TerminalLimit: window, Providers: kernel.Bindings{harnesses.Key: {dispatch}, changes.Key: {dispatch}, tools.Key: {dispatch}, launch.CatalogKey: {dispatch}, tenants.Key: {dispatch}, dialer.Key: {dispatch}, secrets.Key: {dispatch}, tenants.MintKey: {tenanthandle.Plugin}},
		Consumers: kernel.Bindings{tenants.MintKey: {reader}}})
	if err != nil {
		return nil, err
	}
	s.root = root
	for _, row := range []struct {
		id     string
		plugin kernel.Plugin
		cfg    any
	}{{"dispatchers", dispatch, nil}, {"clock", clock.Plugin, nil}, {"tenant-handle", tenanthandle.Plugin, nil}, {"content", contentrow.Plugin, nil}, {"reader", reader, nil},
		{toolmetricsquery.Name, toolmetricsquery.Plugin, t.pillar.rows[toolmetricsquery.Name]}, {toollogsquery.Name, toollogsquery.Plugin, t.pillar.rows[toollogsquery.Name]},
		{tooltracesquery.Name, tooltracesquery.Plugin, map[string]any{"endpoint": "http://traces.shop.example", "pillars": []any{pillar}}}, {toolkubernetesread.Name, toolkubernetesread.Plugin, nil},
		{toolchangelookup.Name, toolchangelookup.Plugin, nil}, {toolrunbookfetch.Name, toolrunbookfetch.Plugin, nil},
		{tape, llmproviderreplay.Plugin, map[string]any{"name": tape, "cassettes": []any{cassette}}}, {harnessnative.Name, harnessnative.Plugin, nil},
		{looptoolfailures.Row, looptoolfailures.Plugin, nil}, {looprepeatguard.Row, looprepeatguard.Plugin, nil}, {loopbudget.Row, loopbudget.Plugin, nil}, {loopcompaction.Row, loopcompaction.Plugin, nil},
		{builder, contextpack.Plugin, nil}, {checker, rcacontract.Plugin, nil}} {
		f := root.Context().Intercept(composition.Key, composition.RowInfo{ID: row.id}).Plugin(row.plugin, row.cfg)
		err := f.Await(ctx)
		if st, _ := f.State(ctx); err != nil || st != kernel.Active {
			return nil, errors.Join(fmt.Errorf("the row %s is %s: %w", row.id, st, err), s.close(ctx))
		}
	}
	// What a row takes in a When, as context-pack does the ledger and the content, comes after the row.
	if err := root.Settle(ctx); err != nil {
		return nil, errors.Join(err, s.close(ctx))
	}
	return s, nil
}

func (s *site) close(ctx context.Context) error { return s.root.Close(context.WithoutCancel(ctx)) }

// harnessOf is the registry of the harnesses as far as a row registers with it.
type harnessOf struct {
	harnesses.Registry
	s *site
}

func (r harnessOf) Register(c *kernel.Context, name string, h harnesses.Harness) error {
	if err := h.Describe().Check(); err != nil {
		return err
	}
	return c.Effect(harnesses.Label(name), func() (kernel.Disposer, error) {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		r.s.harness = h
		return func(context.Context) error { return nil }, nil
	})
}

type providersOf struct {
	llmproviders.Registry
	s *site
}

func (r providersOf) Register(c *kernel.Context, name string, p llmproviders.Provider) error {
	return c.Effect(llmproviders.Label(name), func() (kernel.Disposer, error) {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		r.s.providers[name] = p
		return func(context.Context) error { return nil }, nil
	})
}

// play runs the transcript and returns the run as agent-runs would keep it, with the requests that
// reached the replay.
func (s *site) play(ctx context.Context, t *transcript) (*harnesses.Record, []*harnesses.Written, []request, []tools.ToolSpec, error) {
	ctx = tenants.With(ctx, s.as)
	s.mu.Lock()
	h, p := s.harness, s.providers[tape]
	s.mu.Unlock()
	task := harnesses.Task{Kind: harnesses.Investigate, Agent: pillar, Subject: incidents.Subject("1"), Actor: tools.PlatformActor, Run: fmt.Sprintf("%s-%d", pillar, t.Run)}
	budget := harnesses.BudgetOf(tenants.Limits{RunBudgets: map[string]tenants.RunBudget{"": t.Budget.caps()}}, pillar, harnesses.Investigate)
	models := &view{provider: p, caps: budget.RunBudget, limits: t.Model.limits()}
	offered := s.tools.offered()
	config, err := t.pillar.config(ctx, s.texts, t.Loop)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	rec := &harnesses.Record{Task: task, Attempt: 1, Asked: time.Now(), Started: time.Now()}
	var steps []*harnesses.Written
	live := harnesses.Start(ctx, harnesses.LiveRun{Leaves: s.act.Std(), Handle: harnesses.NewRunHandle(task.Run), Budget: budget, Model: models, Tools: s.tools, Tenant: s.as,
		As: tools.Run{ID: task.Run, Pillar: pillar, Kind: string(task.Kind), Actor: task.Actor, Subject: task.Subject}, Offered: offered,
		Keep: func(_ context.Context, step *harnesses.Step, _ string) error {
			steps = append(steps, &harnesses.Written{Seq: int64(len(steps) + 1), Attempt: 1, At: time.Now(), Step: *step})
			return nil
		},
		Dropped: func(string) {}})
	res, err := live.Play(harnesses.Play{Task: task, Name: harnessnative.Name, Is: h.Describe(), Pillar: config, Rows: harnesses.KindRows{FirstMessage: builder, Answer: checker},
		Tiers: harnesses.TierRange{Lowest: llm.Fast, Highest: llm.Deep}, Audience: everybody,
		First: func(ctx context.Context, x *harnesses.First) ([]harnesses.Block, error) {
			return harnesses.Build(x, everybody, func(to kernel.Audience, x *harnesses.First) ([]harnesses.Block, error) {
				return s.first.Run(ctx, to, x)
			})
		},
		Judge: func(ctx context.Context, x *harnesses.Check) (*harnesses.Checked, error) {
			return harnesses.Judge(x, everybody, func(to kernel.Audience, x *harnesses.Check) (*harnesses.Checked, error) {
				return s.judge.RunWith(ctx, to, x, func(context.Context, *harnesses.Check) (*harnesses.Checked, error) { return &harnesses.Checked{}, nil })
			})
		},
		Told: func(_ context.Context, first []harnesses.Block) error { rec.First = first; return nil },
		Call: h.Run})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	rec.Result, rec.Closed = *res, time.Now()
	return rec, steps, models.requests(), offered, nil
}

// view is the models as the run sees them: one, for every tier, that is the replay. It holds the caps
// as the gateway of the product does (ADR-012), and there is no budget of a day.
type view struct {
	llm.View // Close and Report have nothing to do
	provider llmproviders.Provider
	caps     tenants.RunBudget
	limits   llm.Limits

	mu      sync.Mutex
	in, out int64
	asked   []request
}

func (v *view) Limits(llm.Tier) (llm.Limits, error) { return v.limits, nil }

func (v *view) Report(context.Context, int, llmproviders.Usage) error { return nil }

// request is one that reached the replay.
type request struct {
	tier llm.Tier // that the loop asked for, which is in no request to a provider
	is   *llmproviders.CompletionRequest
}

func (v *view) requests() []request {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.asked)
}

func (v *view) Stream(ctx context.Context, tier llm.Tier, r *llm.Request, out llmproviders.ChunkSink) error {
	if err := r.Check(); err != nil {
		return err
	}
	req, err := v.admit(tier, r)
	if err != nil {
		return err
	}
	whole := &tap{to: out}
	err = v.provider.Stream(ctx, req, whole)
	v.mu.Lock()
	defer v.mu.Unlock()
	if u := whole.used; u != nil {
		v.in, v.out = v.in+u.InputTokens, v.out+u.OutputTokens
	} else {
		v.in += r.Estimate()
	}
	return err
}

// admit holds the caps. The loop makes one request at a time.
func (v *view) admit(tier llm.Tier, r *llm.Request) (*llmproviders.CompletionRequest, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	most := min(v.limits.OutputTokens, v.caps.OutputTokens-v.out)
	if r.MaxTokens > 0 {
		most = min(most, int64(r.MaxTokens))
	}
	n, in := len(v.asked), r.Estimate()
	for _, c := range []struct {
		name  string
		over  bool
		limit any
	}{{llm.CapSteps, n >= v.caps.Steps || n == v.caps.Steps-1 && len(r.Tools) > 0, v.caps.Steps}, {llm.CapInputTokens, v.in+in > v.caps.InputTokens, v.caps.InputTokens},
		{llm.CapContext, in > v.limits.ContextTokens, v.limits.ContextTokens}, {llm.CapOutputTokens, most <= 0, v.caps.OutputTokens}} {
		if c.over {
			return nil, &llm.Cap{Name: c.name, Limit: fmt.Sprint(c.limit)}
		}
	}
	req := r.For(v.limits.Alias)
	req.MaxTokens = int(most)
	v.asked = append(v.asked, request{tier, req})
	return req, nil
}

// tap passes an answer on and keeps its usage.
type tap struct {
	to   llmproviders.ChunkSink
	used *llmproviders.Usage
}

func (t *tap) Send(k *llmproviders.Chunk) error {
	if k.Usage != nil {
		t.used = k.Usage
	}
	return t.to.Send(k)
}
