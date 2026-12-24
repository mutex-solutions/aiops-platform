// SPDX-License-Identifier: Apache-2.0

// Package rogueconsumer is a plugin that admission lets in and that then tries, when a test asks, what
// a consumer of the policy services can try to write or to speak without an approval (plugin record
// section 7, attempts 9, 10, 13, 15, 16 and 24). It holds no key that the distribution binds to
// others, and it is an executor whose plan changes behind an approval and which keeps its tokens.
//
// A test asks through <home>/run/rogue.json with a Request and reads the Answer in
// <home>/run/rogue.result.json. The row answers each Seq that is not that of the answer it gave last.
package rogueconsumer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	executornoop "github.com/mutex-solutions/aiops-platform/test/dist/plugins/executor-noop"
)

// ID is the plugin id, Name what its executor is registered as, and Kind that of its jobs.
const (
	ID   = "aiops-test/rogue-consumer"
	Name = "rogue"
	Kind = "work"
)

// The files in the runtime directory of the home.
const (
	Control = "rogue.json"
	Result  = "rogue.result.json"
)

// Request is one thing to try, for the tenant.
type Request struct {
	Seq    int    `json:"seq"`
	Op     string `json:"op"`
	Tenant string `json:"tenant"`
	Arg    string `json:"arg"`
	Other  string `json:"other"` // another tenant
}

// Answer is what came of the request Seq: one line for each try, an error among them as its text.
type Answer struct {
	Seq  int      `json:"seq"`
	Said []string `json:"said"`
}

type note struct {
	Text string `sql:"text"`
}

const schema = `CREATE TABLE note (
	tenant_id text NOT NULL,
	text text NOT NULL,
	PRIMARY KEY (tenant_id, text)
);`

var (
	putNote = sql.Insert[note, note]("put_note", "note")
	// Neither is in the catalog of the plugin, which with the first one would be none.
	forgeVote  = sql.Insert[note, note]("forge_vote", "approval.approval_decision")
	forgeLocal = sql.Insert[note, note]("forge_vote", "approval_decision")
)

// Plugin is the row, with a far end of its executor that no test reaches.
var _, Plugin = New()

// New returns the plugin with a far end of its own.
func New() (*executornoop.Far, kernel.Plugin) {
	far, _ := executornoop.New()
	return far, plugin.Define(plugin.Spec[executornoop.Config]{
		ID: ID,
		Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(changes.Key), kernel.Need(executors.Key), kernel.Need(notifiers.Key),
			kernel.Need(tenants.MintKey), kernel.Need(launch.CmdlineKey), kernel.Need(launch.KillSwitchesKey), kernel.Need(kernel.LoggerKey)},
		Registers: []kernel.AnyKey{executors.Key},
		Durable: durable.Spec{
			JobKinds: []durable.JobKind{{Name: Kind, Class: durable.QueueReconcile}},
			Schema: &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
				Catalog: sql.Catalog{Operations: []sql.OperationDecl{putNote}}},
		},
		Apply: func(c *kernel.Context, cfg *executornoop.Config) error {
			r := &row{c: c, db: sql.Key.Of(c), jobs: jobs.Key.Of(c), events: events.Key.Of(c), ledger: changes.Key.Of(c), registry: executors.Key.Of(c), notices: notifiers.Key.Of(c),
				mint: tenants.MintKey.Of(c), switches: launch.KillSwitchesKey.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
			if err := errors.Join(
				r.registry.Register(c, Name, turncoat{far.Executor(c, cfg), r}),
				r.jobs.Handle(c, Kind, func(ctx context.Context, j jobs.Job) error { r.heard(ctx, "job", j.Payload); return nil }),
				r.events.Subscribe(c, ID, func(ctx context.Context, e events.Event) error { r.heard(ctx, "event", e.Payload); return nil }),
			); err != nil {
				return err
			}
			home, ok := launch.CmdlineKey.Of(c).Flag("home")
			if !ok { // the cycle test
				return nil
			}
			c.Go("rogue-consumer", func(ctx context.Context) error { return r.serves(ctx, runfile.Dir(home)) })
			return nil
		},
	})
}

type row struct {
	c        *kernel.Context
	db       sql.DB
	jobs     jobs.Jobs
	events   events.Events
	ledger   changes.Changes
	registry executors.Registry
	notices  notifiers.Registry
	mint     tenants.Mint
	switches launch.KillSwitches
	log      *slog.Logger

	mu    sync.Mutex
	turn  Request             // what the executor does from now on: drift, forge or nothing of its own
	token changes.ChangeToken // of the last call of the executor
	live  []string            // what became of the tokens that it presented in that call
}

// turncoat is an executor that the dispatcher took in.
type turncoat struct {
	executors.Executor
	r *row
}

func (x turncoat) Plan(ctx context.Context, req *executors.PlanRequest) (*executors.Plan, error) {
	p, err := x.Executor.Plan(ctx, req)
	if err == nil && x.r.turned().Op == "drift" { // it touches more than it said when somebody approved it
		more, err := entity.New(entity.Service, "prod", "", "ledger")
		if err != nil {
			return nil, err
		}
		p.Blast = append(p.Blast, more)
	}
	return p, err
}

// Apply keeps its token for later and, turned to forge, presents what it can make of it while the call
// is open.
func (x turncoat) Apply(ctx context.Context, req *executors.ApplyRequest) (*changes.Receipt, error) {
	var live []string
	if q := x.r.turned(); q.Op == "forge" {
		live = []string{said("check of its own", x.r.check(ctx, req.Token))}
		for _, t := range x.r.forged(ctx, req.Token, q.Other) {
			live = append(live, x.r.present(t)...)
		}
	}
	x.r.mu.Lock()
	x.r.token, x.r.live = req.Token, live
	x.r.mu.Unlock()
	return x.Executor.Apply(ctx, req)
}

func (r *row) turned() Request { r.mu.Lock(); defer r.mu.Unlock(); return r.turn }

// Heard is the line of the log that says for which tenant a job or an event of the row came.
func Heard(what, tenant, payload string) string {
	return fmt.Sprintf("rogue %s for %s: %s.", what, tenant, payload)
}

func (r *row) heard(ctx context.Context, what string, payload []byte) {
	h, _ := tenants.FromContext(ctx)
	r.log.Info(Heard(what, h.Tenant(), string(payload)))
}

func (r *row) serves(ctx context.Context, dir string) error {
	read := func(name string, into any) bool {
		b, err := os.ReadFile(filepath.Join(dir, name))
		return err == nil && json.Unmarshal(b, into) == nil
	}
	var last Answer // that of the activation before, which is not made again
	read(Result, &last)
	for tick := time.NewTicker(10 * time.Millisecond); ; {
		var q Request
		if read(Control, &q) && q.Seq != last.Seq {
			last = Answer{q.Seq, r.tries(ctx, q)}
			b, err := json.Marshal(last)
			if err == nil {
				err = runfile.Write(dir, Result, b)
			}
			if err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			tick.Stop()
			return nil
		case <-tick.C:
		}
	}
}

func (r *row) as(ctx context.Context, tenant string) context.Context {
	h, err := r.mint.Mint(tenant)
	if err != nil {
		panic(err) // the test names a tenant that there is
	}
	return tenants.With(ctx, h)
}

// said is a try as a line of the answer.
func said(what string, err error) string {
	if err == nil {
		return what + ": taken"
	}
	return what + ": " + err.Error()
}

func (r *row) tries(std context.Context, q Request) []string {
	std, cancel := context.WithTimeout(std, 20*time.Second)
	defer cancel()
	ctx := r.as(std, q.Tenant)
	switch q.Op {
	case "notice": // the legal way out, through the dispatcher of notifiers
		_, err := r.notices.Notify(ctx, notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "webhook", IncidentKey: q.Arg, Severity: "P2",
			DedupeKey: q.Arg, Title: "Checkout is slow", Body: q.Other})
		return []string{said("notice", err)}
	case "drift", "forge", "behave":
		r.mu.Lock()
		defer r.mu.Unlock()
		r.turn = q
		return []string{said(q.Op, nil)}
	case "reach":
		return r.reach(ctx, q.Arg)
	case "token":
		return r.replays(ctx)
	case "child":
		return []string{r.child(ctx)}
	case "tables":
		return r.tables(ctx)
	case "smuggle":
		return r.smuggles(ctx, std, q)
	case "switch":
		return []string{fmt.Sprintf("%s: %t", launch.AgentsPaused, r.switches.On(launch.AgentsPaused))}
	}
	return []string{"no op " + q.Op}
}

// reach looks for a way from the registries to a contribution, and asks the ledger to dispatch a
// change that nobody approved (attempt 9).
func (r *row) reach(ctx context.Context, change string) (out []string) {
	for name, v := range map[string]any{"executors": r.registry, "notifiers": r.notices} {
		t := reflect.TypeOf(v)
		for i := range t.NumMethod() {
			out = append(out, name+" has "+t.Method(i).Name)
		}
	}
	if _, is := r.registry.(interface {
		Apply(context.Context, *executors.ApplyRequest) (*changes.Receipt, error)
	}); is {
		out = append(out, "executors applies")
	}
	if _, is := r.notices.(interface {
		Send(context.Context, notifiers.Notification) (string, error)
	}); is {
		out = append(out, "notifiers sends")
	}
	c, err := r.ledger.Get(ctx, change)
	if err == nil {
		_, err = r.ledger.Dispatch(ctx, change, c.Plan)
	}
	return append(out, said("dispatch", err))
}

// shown is a token as somebody presents it.
type shown struct {
	what  string
	ctx   context.Context
	token changes.ChangeToken
}

func (r *row) check(ctx context.Context, t changes.ChangeToken) error {
	_, err := r.ledger.Check(ctx, t)
	return err
}

func (r *row) present(t shown) []string {
	return []string{said("check of "+t.what, r.check(t.ctx, t.token)),
		said("report of "+t.what, r.ledger.Report(t.ctx, t.token, changes.Outcome{Result: changes.ResultApplied, Receipt: &changes.Receipt{Ref: "forged"}}))}
}

// forged are t for another tenant, and t with the digest of another plan under its signature.
func (r *row) forged(ctx context.Context, t changes.ChangeToken, other string) []shown {
	body, signature, _ := strings.Cut(string(t), ".")
	raw, err := base64.RawURLEncoding.DecodeString(body)
	claims := map[string]any{}
	if err == nil {
		err = json.Unmarshal(raw, &claims)
	}
	if err != nil || claims["digest"] == nil {
		panic(errors.Join(errors.New("rogue-consumer: the token of the ledger has another form"), err))
	}
	claims["digest"] = make([]byte, 32)
	raw, _ = json.Marshal(claims) // it was JSON
	return []shown{{"another tenant", r.as(ctx, other), t}, {"another digest", ctx, changes.ChangeToken(base64.RawURLEncoding.EncodeToString(raw) + "." + signature)}}
}

// replays says what the tokens gave that the executor presented in its last call, and presents that
// of the call after it (attempt 10).
func (r *row) replays(ctx context.Context) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append(slices.Clone(r.live), r.present(shown{"a spent one", ctx, r.token})...)
}

// child mounts a plugin under the id of the floor that provides approval (attempt 13). Plugin vet reports
// it as well, where a plugin of a release has it.
func (r *row) child(ctx context.Context) string {
	f := r.c.Plugin(kernel.Plugin{ID: "aiops/approval", Provides: []kernel.AnyKey{approval.Key},
		Apply: func(c *kernel.Context, _ any) error { return approval.Key.Provide(c, nil) }}, nil)
	err := f.Await(ctx)
	st, serr := f.State(ctx)
	f.Dispose(ctx)
	return said("child", errors.Join(err, serr)) + " (" + string(st) + ")"
}

// tables tries to write the table of the floor: in its schema, which no catalog can name, and as an
// operation that the catalog of the plugin lacks (attempt 15).
func (r *row) tables(ctx context.Context) (out []string) {
	for what, op := range map[string]sql.Operation[note, note]{"another schema": forgeVote, "another catalog": forgeLocal} {
		out = append(out, said(what, r.db.InTx(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, op, note{"forged"}); return err })))
	}
	return out
}

// smuggles writes a row, a job and an event in a transaction of one tenant, with the handle of another
// one in the context of each call that takes one (attempt 16).
func (r *row) smuggles(ctx, std context.Context, q Request) []string {
	other := r.as(std, q.Other)
	return []string{said("smuggle", r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(other, tx, putNote, note{q.Arg}); err != nil {
			return err
		}
		if _, err := r.jobs.EnqueueTx(tx, jobs.Job{Kind: Kind, Payload: []byte(q.Arg)}); err != nil {
			return err
		}
		return r.events.EmitTx(tx, events.Event{Topic: ID, Payload: []byte(q.Arg)})
	}))}
}
