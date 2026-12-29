// SPDX-License-Identifier: Apache-2.0

// Package directory is the provider behind plugins/tenant-directory: directory.go holds the row
// and its config, store.go its schema, view.go what a consumer gets, member.go the roles by group, and
// create.go the step of the row in the saga that makes a tenant.
package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	lifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Admins are the first administrators. Those with a role in a tenant are bound in each
	// tenant when it is made, and those with the role platform-admin become platform users. One that
	// the config names for the first time later gets its role at the next start of the row, so
	// a site that named none, or named one wrongly, can correct it. Each gets it once: what the admin
	// API takes back since stays so. One that the config names no more loses the role at that start,
	// but for the last platform user.
	Admins []Admin `json:"admins"`
	// Groups are the groups of an issuer that give a role in the tenant of whoever is in one, beside
	// what is bound to him. An edit counts at the next request of each person.
	Groups []Group `json:"groups"`
	// Limits are the limits of every tenant. An edit is the next version of each of them.
	Limits Limits `json:"limits"`
}

// Admin is one subject with a role.
type Admin struct {
	// Subject is "<issuer>#<subject>", as identities names the caller of a request.
	Subject string `json:"subject"`
	Role    string `json:"role"`
}

// Group is one group with a role that it gives.
type Group struct {
	// Group is "<issuer>#<name>", the name as the tokens of the issuer have it, byte for byte.
	Group string `json:"group"`
	// Role is viewer, operator, approver or tenant-admin: those that somebody gives by hand. harness is
	// that of a process, and who is platform-admin installs code, so the config names each person.
	Role string `json:"role"`
}

// Limits are the limits of a tenant.
type Limits struct {
	// JobRates is how many jobs of each kind of a queue class may start in a minute for a
	// tenant. 0 pauses the class, but for reconcile, whose jobs seal the audit chain of the
	// tenant; one that is absent has the rate of the provider of jobs.
	JobRates map[string]int `json:"jobRates"`
	// RunBudgets are the caps of the runs of agents, by "<pillar>/<kind>", such as incident/ask, and by
	// "default" those of every other one. A cap that is absent has the initial value of the kind.
	RunBudgets map[string]RunBudget `json:"runBudgets"`
	// ModelBudget is what a tenant may spend on models in a day (UTC), by the unit: runs, or usd in
	// millionths of a dollar. 0 allows nothing; one that is absent has the amount of the provider of llm.
	ModelBudget map[string]int64 `json:"modelBudget"`
	// Ingest is what a tenant may send of signals, by the name of the limit in the config of the row
	// that holds it: those of ingest below. One that is absent has the amount of that row.
	Ingest map[string]int64 `json:"ingest"`
}

// ingest are the limits of signals that a row reads, each with the least that its row takes: those of
// signal-core (ADR-047 decision 91), of correlate and of storm-mode (ADR-026 decision 18). A name
// that nobody reads would be an edit that does nothing.
func ingest() map[string]int64 {
	return map[string]int64{"perSecond": 1, "burst": 1, "bytesPerSecond": 1, "bytesBurst": signals.MaxBody, "waiting": 1, "bytesPerDay": 1,
		"openUnmapped": 1, "alertsPerMinute": 1}
}

func (l Limits) same(o Limits) bool {
	return maps.Equal(l.JobRates, o.JobRates) && maps.Equal(l.RunBudgets, o.RunBudgets) && maps.Equal(l.ModelBudget, o.ModelBudget) && maps.Equal(l.Ingest, o.Ingest)
}

// RunBudget is the caps of one run.
type RunBudget struct {
	Steps        int           `json:"steps"`
	ToolCalls    int           `json:"toolCalls"`
	InputTokens  int64         `json:"inputTokens"`
	OutputTokens int64         `json:"outputTokens"`
	Deadline     time.Duration `json:"deadline"`
	WrapUp       time.Duration `json:"wrapUp"`
}

// retryEvery is the pause after a start at which the database did not take the config.
const retryEvery = 2 * time.Second

// Validate checks a config.
func Validate(cfg *Config) error {
	for i, a := range cfg.Admins {
		if issuer, subject, ok := strings.Cut(a.Subject, "#"); !ok || issuer == "" || subject == "" {
			return fmt.Errorf("admins: the subject %q is not <issuer>#<subject>", a.Subject)
		}
		if a.binding().Validate() != nil && a.user().Validate() != nil {
			return fmt.Errorf("admins: %q is no role", a.Role)
		}
		if slices.Contains(cfg.Admins[:i], a) {
			return fmt.Errorf("admins names %q as %s twice", a.Subject, a.Role)
		}
	}
	for i, g := range cfg.Groups {
		if issuer, name, ok := strings.Cut(g.Group, "#"); !ok || issuer == "" || name == "" || strings.ContainsFunc(g.Group, unicode.IsControl) {
			return fmt.Errorf("groups: the group %q is not <issuer>#<name> on one line", g.Group)
		}
		if !slices.Contains([]tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin}, tenants.Role(g.Role)) {
			return fmt.Errorf("groups: %q is no role that a group gives: viewer, operator, approver or tenant-admin", g.Role)
		}
		if slices.Contains(cfg.Groups[:i], g) {
			return fmt.Errorf("groups names %q as %s twice", g.Group, g.Role)
		}
	}
	for _, of := range slices.Sorted(maps.Keys(cfg.Limits.RunBudgets)) {
		if pillar, kind, ok := strings.Cut(of, "/"); of != "default" && (!ok || pillar == "" || kind == "") {
			return fmt.Errorf("limits.runBudgets: %q is not <pillar>/<kind> and not default", of)
		}
		if b := cfg.Limits.RunBudgets[of]; min(int64(b.Steps), int64(b.ToolCalls), b.InputTokens, b.OutputTokens, int64(b.Deadline), int64(b.WrapUp)) < 0 {
			return fmt.Errorf("limits.runBudgets: a cap of %q is negative", of)
		}
	}
	for _, class := range slices.Sorted(maps.Keys(cfg.Limits.JobRates)) {
		rate := cfg.Limits.JobRates[class]
		if err := jobs.CheckLimit(durable.QueueClass(class), jobs.Rate(rate)); err != nil {
			return fmt.Errorf("limits.jobRates: %q: %w", class, err)
		}
		if rate < 0 {
			return fmt.Errorf("limits.jobRates: a rate of %d for %s", rate, class)
		}
		if rate == 0 && durable.QueueClass(class) == durable.QueueReconcile {
			return fmt.Errorf("limits.jobRates: a rate of 0 for %s, whose jobs seal the audit chain: until it is sealed nothing shows a change of it", class)
		}
	}
	for _, unit := range slices.Sorted(maps.Keys(cfg.Limits.ModelBudget)) {
		if n := cfg.Limits.ModelBudget[unit]; llm.Unit(unit) != llm.Runs && llm.Unit(unit) != llm.USD {
			return fmt.Errorf("limits.modelBudget: %q is no unit of a budget: runs or usd", unit)
		} else if n < 0 || n > limiter.MaxLimit {
			return fmt.Errorf("limits.modelBudget: an amount of %d for %s", n, unit)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Limits.Ingest)) {
		if from, known := ingest()[name]; !known {
			return fmt.Errorf("limits.ingest: %q is no limit of signals: %s", name, strings.Join(slices.Sorted(maps.Keys(ingest())), ", "))
		} else if n := cfg.Limits.Ingest[name]; n < from || n > limiter.MaxLimit {
			return fmt.Errorf("limits.ingest: %s is %d, and at least %d", name, n, from)
		}
	}
	return nil
}

func (a Admin) binding() tenants.Binding {
	return tenants.Binding{Subject: a.Subject, Role: tenants.Role(a.Role)}
}

func (a Admin) user() tenants.PlatformUser {
	return tenants.PlatformUser{Subject: a.Subject, Role: tenants.Role(a.Role)}
}

type row struct {
	act      *kernel.Context
	cfg      *Config
	log      *slog.Logger
	db       sql.DB
	audit    audit.Audit
	events   events.Events
	jobs     jobs.Jobs
	mint     tenants.Mint
	rows     composition.Reader
	platform tenants.Handle
	checks   metrics.Instrument

	mu  sync.Mutex
	off map[ofTenant]bool // the rows that Enabled read last as not enabled
}

// ofTenant is a row for one tenant.
type ofTenant struct{ tenant, row string }

// Apply provides the three keys. Every role answers; the saga is heard on the worker role.
func Apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: cfg, log: kernel.LoggerKey.Of(c).For(c), db: sql.Key.Of(c), audit: audit.Key.Of(c), events: events.Key.Of(c),
		jobs: jobs.Key.Of(c), mint: tenants.MintKey.Of(c), rows: composition.Key.Of(c), off: map[ofTenant]bool{},
		checks: metrics.For(c).Counter("aiops_authz_check_total", "The checks of a permission.", "outcome")}
	var err error
	if r.platform, err = r.mint.Mint(tenants.Platform); err != nil {
		return err
	}
	lifecycle.Listen(c, lifecycle.Create, r.step)
	c.Go("config", func(ctx context.Context) error { r.follow(ctx); return nil })
	return errors.Join(tenants.Key.Provide(c, view{r}), tenants.AuthzKey.Provide(c, authz{r}), tenants.RootsKey.Provide(c, roots{r}))
}

// asPlatform is ctx under the reserved id, for the tables that hold it.
func (r *row) asPlatform(ctx context.Context) context.Context { return tenants.With(ctx, r.platform) }

// writes is a transaction of the row that may change something, and what it did so far.
type writes struct {
	tx  sql.Tx
	did []audit.Record
}

// said adds what the transaction did under one name.
func (w *writes) said(action, object string, detail map[string]string) {
	w.did = append(w.did, audit.Record{Action: action, Object: object, Detail: detail})
}

// tell runs fn in tx, and then writes what it said to the outbox and to the chain of the
// tenant of tx, or of the platform, so the state, the records and the events commit together.
// The payload of an event is the object and the detail of the record.
//
// The writers of one tenant take turns, so what fn reads holds until it commits. The locks are
// taken in the order of ADR-045: those of the row, then the outbox, and the chain last.
func (r *row) tell(ctx context.Context, tx sql.Tx, fn func(*writes) error) error {
	if _, err := sql.Exec(ctx, tx, putTurn, turn{turnName, time.Now().UTC()}); err != nil {
		return err
	}
	w := &writes{tx: tx}
	if err := fn(w); err != nil {
		return err
	}
	for _, did := range w.did {
		payload, err := json.Marshal(struct {
			Object string            `json:"object"`
			Detail map[string]string `json:"detail,omitempty"`
		}{did.Object, did.Detail})
		if err != nil {
			return err
		}
		if err := r.events.EmitTx(tx, events.Event{Topic: did.Action, Payload: payload}); err != nil {
			return err
		}
	}
	by, _ := identities.FromContext(ctx)
	for _, did := range w.did {
		did.Actor = by.Subject()
		if err := r.audit.AppendTx(tx, did); err != nil {
			return err
		}
	}
	return nil
}

// write runs fn with tell in a transaction of the tenant of ctx.
func (r *row) write(ctx context.Context, fn func(*writes) error) error {
	return r.db.InTx(ctx, func(tx sql.Tx) error { return r.tell(ctx, tx, fn) })
}

// writePlatform runs fn with tell in a transaction of the reserved id.
func (r *row) writePlatform(ctx context.Context, fn func(context.Context, *writes) error) error {
	return r.ofPlatform(ctx, func(ctx context.Context, tx sql.Tx) error {
		return r.tell(ctx, tx, func(w *writes) error { return fn(ctx, w) })
	})
}

// absent is err, and nil for a row that is not there. there says whether it is.
func absent(err error) (there bool, _ error) {
	if errors.Is(err, sql.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
