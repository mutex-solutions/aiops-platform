// SPDX-License-Identifier: Apache-2.0

// Package core is the dispatcher of notifications (ADR-066 decision 13). This file has the way
// of a notification to its notifier, and window.go what holds a notice back.
package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenanttrees "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/guard"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Digest is how long the window of an incident on a target is open: the first notice leaves at
	// once, and what comes after it leaves as one message at the end.
	Digest time.Duration `json:"digest" default:"2m"`
	Pace   Pace          `json:"pace"`
	Guard  Guard         `json:"guard"`
}

// Pace is what one target takes for one tenant.
type Pace struct {
	// PerSecond is how many notices leave in a second.
	PerSecond int `json:"perSecond" default:"1"`
}

// Guard bounds the calls of a notifier for each row and tenant. The pages of a row have a cap and
// a breaker of their own, so that notices which fail withhold no page.
type Guard struct {
	// Deadline bounds one call. It is above the timeouts of the notifiers of aiops-base, which
	// say more of what went wrong.
	Deadline time.Duration `json:"deadline" default:"35s"`
	// InFlight is how many calls run at once.
	InFlight int `json:"inFlight" default:"8"`
	// BreakAfter is how many failures in a row open the breaker, which lets a trial through once
	// each Rest.
	BreakAfter int           `json:"breakAfter" default:"5"`
	Rest       time.Duration `json:"rest" default:"15s"`
}

// Validate refuses a config that would hold a notice back for ever.
func Validate(cfg *Config) error {
	switch {
	case cfg.Digest < time.Second:
		return errors.New("digest must be at least 1s")
	case cfg.Pace.PerSecond < 1 || cfg.Pace.PerSecond > 1000:
		return errors.New("pace.perSecond must be from 1 to 1000")
	case cfg.Guard.Deadline <= 0 || cfg.Guard.Rest <= 0 || cfg.Guard.InFlight < 1 || cfg.Guard.BreakAfter < 1:
		return errors.New("deadline, inFlight, breakAfter and rest of guard must be positive")
	}
	return nil
}

const (
	kindDigest = "digest" // the end of a window
	kindLater  = "later"  // a notice that a listener delayed

	sent    = "notification.sent" // each a topic and an action
	dropped = "notification.dropped"

	remember  = 7 * 24 * time.Hour  // how long a delivery is known, and a notice that cannot be delivered kept
	thread    = 30 * 24 * time.Hour // how long the first message of an incident takes replies, from the last one on
	gateTime  = time.Second         // ADR-066 decision 7
	brief     = 2 * time.Second     // how long a page waits for kv
	late      = 10 * time.Second    // for the record of what has happened, when the caller has left
	patience  = 5 * time.Second     // for a place in the pace, beyond which a job waits
	attempts  = 10_000              // of a job, which snoozes: only a process that is killed uses one
	maxDigest = 30_000              // bytes of the body, about what a chat service takes
)

// The one table. Its row of a target is the lock on the windows and the pace of that target, whose
// state is in kv: kv has no lock of its own, and two workers must not both send the first message
// (03-c3-kernel.md section 8.2).
const schema = `CREATE TABLE target_turn (
	tenant_id text NOT NULL,
	target text NOT NULL,
	taken_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, target)
);`

type turn struct {
	Target  string    `sql:"target"`
	TakenAt time.Time `sql:"taken_at"`
}

var takeTurn = sql.Upsert[turn, struct{}]("take_turn", "target_turn", []string{"target"})

// Durable is what the row owns.
func Durable() durable.Spec {
	return durable.Spec{KV: true,
		JobKinds: []durable.JobKind{{Name: kindDigest, Class: durable.QueueNotify}, {Name: kindLater, Class: durable.QueueNotify}},
		Schema: &durable.Schema{Version: 1, Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
			Catalog: sql.Catalog{Operations: []sql.OperationDecl{takeTurn}}}}
}

// target is one registration.
type target struct {
	notifiers.Notifier
	can      notifiers.Capabilities
	receives []notifiers.Class
}

func (t target) takes(ctx context.Context, class notifiers.Class) error {
	switch {
	case !slices.Contains(t.receives, class) || !notifiers.Reaches(ctx, t.Notifier, class):
		return notifiers.ErrNotReceived
	case class == notifiers.Page && !t.can.Direct:
		return notifiers.ErrNotDirect
	}
	return nil
}

// dispatcher is one activation of the row.
type dispatcher struct {
	digest, gap time.Duration
	act         *kernel.Context
	log         *slog.Logger
	pii         pii.PII
	kv          kv.KV
	db          sql.DB
	jobs        jobs.Jobs
	events      events.Events
	audit       audit.Audit
	clk         clock.Clock
	tenants     tenants.Tenants
	table       *tenants.Table[target]
	trees       func(context.Context) error // tenanttrees.Trees.Ensure
	gate        gate.Checker[notifiers.PreSendRequest, notifiers.SendVerdict]

	notices, pages *guard.Guard
	// In this process the calls for one message take turns, and so do those for one target, which
	// would each hold a connection while they wait for the lock.
	messages, targets notifiers.Turns
}

// Apply provides notifiers on c.
func Apply(c *kernel.Context, cfg *Config) error {
	dir, comp, log, clk := tenants.Key.Of(c), composition.Key.Of(c), kernel.LoggerKey.Of(c).For(c), clock.Key.Of(c)
	guarded := func(what string) *guard.Guard {
		return guard.New(guard.Limits{Deadline: cfg.Guard.Deadline, InFlight: cfg.Guard.InFlight, BreakAfter: cfg.Guard.BreakAfter, Rest: cfg.Guard.Rest},
			clk.Now, log.With("registry", notifiers.Key.Name(), "calls", what))
	}
	d := &dispatcher{digest: cfg.Digest, gap: time.Second / time.Duration(cfg.Pace.PerSecond), act: c, log: log, pii: pii.Key.Of(c), kv: kv.Key.Of(c),
		db: sql.Key.Of(c), jobs: jobs.Key.Of(c), events: events.Key.Of(c), audit: audit.Key.Of(c), clk: clk, tenants: dir,
		table: tenants.NewTable[target](c, notifiers.Key, dir, comp), trees: tenanttrees.Follow(c), gate: notifiers.PreSend.Bind(c, dir, comp),
		notices: guarded("notices"), pages: guarded("pages")}
	if err := d.jobs.Handle(c, kindDigest, d.end); err != nil {
		return err
	}
	if err := d.jobs.Handle(c, kindLater, d.again); err != nil {
		return err
	}
	return notifiers.Key.Provide(c, registry{d})
}

// registry is what the row serves: the methods of notifiers.Registry and no other.
type registry struct{ d *dispatcher }

func (r registry) Register(c *kernel.Context, name string, o notifiers.Options, n notifiers.Notifier) error {
	if err := o.Check(); err != nil {
		return err
	}
	if n == nil {
		return fmt.Errorf("%w: %q has no notifier", notifiers.ErrOptions, name)
	}
	t := target{n, n.Capabilities(), slices.Clone(o.Receives)}
	return c.Effect(notifiers.Label(name), func() (kernel.Disposer, error) { return r.d.table.Add(c, name, t) })
}

func (r registry) Inventory() []notifiers.Registration { return r.d.table.Inventory() }

func (r registry) Targets(ctx context.Context, class notifiers.Class) (out []string, err error) {
	leave, ok := r.d.act.Enter()
	if !ok {
		return nil, fmt.Errorf("notifications after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if tenantOf(ctx) == "" {
		return nil, tenants.ErrNoTenant
	}
	if err := cmp.Or(ctx.Err(), r.d.trees(ctx)); err != nil { // the rows of a tree that is not there are not known
		return nil, err
	}
	away := r.d.table.Away(ctx) // before the names are read: a row that comes meanwhile is asked for once too often
	for _, e := range r.d.table.All(ctx) {
		if e.Value.takes(ctx, class) == nil {
			out = append(out, e.Name)
		}
	}
	if away != "" {
		err = fmt.Errorf("%w: %s", notifiers.ErrAway, away)
	}
	return out, err
}

func (r registry) Notify(ctx context.Context, n notifiers.Notification) (string, error) {
	d := r.d
	leave, ok := d.act.Enter()
	if !ok {
		return "", fmt.Errorf("notifications after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := n.Check(); err != nil {
		return "", err
	}
	e, err := d.find(ctx, n.Target, n.Class)
	if err != nil {
		return "", err
	}
	// What kv keeps is found under the marks of the keys as they were given. An incident has a
	// window on each target, and a notice of none has one of its own.
	m := held{Key: mark(n.Target, n.DedupeKey), Place: mark(n.IncidentKey), At: d.clk.Now()}
	if n.IncidentKey == "" {
		m.Place = m.Key
	}
	done, err := d.messages.Take(ctx, tenantOf(ctx)+"/"+m.Key)
	if err != nil {
		return "", err
	}
	defer done()
	if n.Class == notifiers.Page {
		return d.page(ctx, e, m, n)
	}
	if id, done, err := read[string](ctx, d.kv, m.sentAt()); err != nil || done {
		return id, err
	}
	if m.N, err = d.scrub(ctx, n); err != nil {
		return "", err
	}
	switch verdict, err := d.ask(ctx, m.N); {
	case err != nil:
		return "", err
	case verdict == notifiers.Allow:
		return d.notice(ctx, e, m)
	case verdict == notifiers.Delay:
		return "", d.later(ctx, m)
	}
	return "", nil
}

// find returns the registration that serves class under name for the tenant of ctx now.
func (d *dispatcher) find(ctx context.Context, name string, class notifiers.Class) (e tenants.Entry[target], err error) {
	if err = ctx.Err(); err == nil {
		err = d.trees(ctx)
	}
	if err == nil {
		e, err = d.table.Lookup(ctx, name)
	}
	if err == nil {
		err = e.Value.takes(ctx, class)
	}
	return e, err
}

// scrub returns a copy of n with the pseudonyms of the tenant in every text of it. The dedupe key
// is one: it is made of the key of the incident, and a notifier may pass it on. The recipient is
// where a page goes and stays as it is.
func (d *dispatcher) scrub(ctx context.Context, n notifiers.Notification) (notifiers.Notification, error) {
	n = n.Clone()
	parts := []*string{&n.Title, &n.Body, &n.IncidentKey, &n.DedupeKey}
	for i := range n.Fields {
		parts = append(parts, &n.Fields[i].Value)
	}
	for _, p := range parts {
		if *p == "" {
			continue
		}
		s, err := d.pii.Scrub(ctx, *p)
		if err != nil {
			return notifiers.Notification{}, err
		}
		*p = s
	}
	return n, nil
}

// page sends n now. What asks for a page is a job, which tries again after an error, and the
// notifier takes the key of a message that was sent before.
func (d *dispatcher) page(ctx context.Context, e tenants.Entry[target], m held, n notifiers.Notification) (string, error) {
	within, cancel := context.WithTimeout(ctx, brief)
	defer cancel()
	switch id, done, err := read[string](within, d.kv, m.sentAt()); {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil:
		d.log.Warn("a page is sent, though kv does not say whether it was", "tenant", tenantOf(ctx), "target", n.Target, "error", err)
	case done:
		return id, nil
	}
	n, err := d.scrub(ctx, n)
	if err != nil {
		return "", err
	}
	n.Update = false // it has no message to update
	id, err := d.call(ctx, d.pages, e, n)
	if err != nil {
		return "", err
	}
	if err := d.record(ctx, sent, n, map[string]string{"delivery": plain(id)}, d.db.InTx, func(_ context.Context, tx sql.Tx) error {
		return write(tx, d.kv, m.sentAt(), id, remember)
	}); err != nil {
		return "", err
	}
	return id, nil
}

// ask puts n to the gate. A drop is on record before the caller hears of it.
func (d *dispatcher) ask(ctx context.Context, n notifiers.Notification) (notifiers.SendVerdict, error) {
	audience, err := d.tenants.Audience(ctx)
	if err != nil {
		return "", err
	}
	within, cancel := context.WithTimeout(ctx, gateTime)
	defer cancel()
	answer := d.gate.Check(within, audience, notifiers.PreSendRequest{Target: n.Target, Severity: n.Severity, IncidentKey: n.IncidentKey})
	var by []string
	for _, v := range answer.Votes {
		if errors.Is(v.Err, gate.ErrNoGeneration) {
			return "", v.Err // the process still boots, and nobody was asked
		}
		if v.Verdict == notifiers.Drop {
			by = append(by, cmp.Or(v.Row, "a listener of no row"))
		}
	}
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case d.act.Std().Err() != nil:
		return "", kernel.ErrInactive
	case answer.Verdict == notifiers.Drop:
		err = d.drop(ctx, n, 1, strings.Join(by, " "))
	}
	return answer.Verdict, err
}

// send calls the notifier with n where it belongs among the messages of its incident, and writes
// that the notices of keys are delivered, together with what then writes.
func (d *dispatcher) send(ctx context.Context, e tenants.Entry[target], n notifiers.Notification, place string, keys []string, then func(context.Context, sql.Tx) error) (string, error) {
	under := "thread/" + n.Target + "/" + place
	first, _, err := read[string](ctx, d.kv, under)
	if err != nil {
		return "", err
	}
	n.Update, n.ReplyTo = n.Update && e.Value.can.Updates && first != "", ""
	if n.Update || e.Value.can.Threads {
		n.ReplyTo = first
	}
	id, err := d.call(ctx, d.notices, e, n)
	if err != nil {
		return "", err
	}
	said := map[string]string{"delivery": plain(id)}
	if len(keys) > 1 {
		said["notices"] = strconv.Itoa(len(keys))
	}
	locked := func(ctx context.Context, fn func(sql.Tx) error) error { return d.lock(ctx, n.Target, fn) }
	if err := d.record(ctx, sent, n, said, locked, func(ctx context.Context, tx sql.Tx) error {
		err := write(tx, d.kv, under, cmp.Or(first, id), thread)
		for _, key := range keys {
			err = cmp.Or(err, write(tx, d.kv, held{Key: key}.sentAt(), id, remember))
		}
		return cmp.Or(err, then(ctx, tx))
	}); err != nil {
		return "", err
	}
	return id, nil
}

// call makes the one call under g, with nothing that the notifier does not report.
func (d *dispatcher) call(ctx context.Context, g *guard.Guard, e tenants.Entry[target], n notifiers.Notification) (id string, err error) {
	if !e.Value.can.Actions {
		n.Actions = nil
	}
	var address error // of a row that is well: its breaker counts no failure
	held, stop := guard.While(ctx, e.Std, d.act.Std())
	defer stop()
	err = g.Do(held, tenantOf(ctx), cmp.Or(e.Row, e.Name), e.Enter, func(ctx context.Context) (err error) {
		if id, err = e.Value.Send(ctx, n.Clone()); errors.Is(err, notifiers.ErrAddress) {
			address, err = err, nil
		}
		return err
	}, "name", e.Name)
	if err = cmp.Or(err, address); err != nil {
		return "", err
	}
	return id, nil
}

// drop writes that n, which stands for so many notices, does not leave, and why: the rows that
// said so, or that it was too old.
func (d *dispatcher) drop(ctx context.Context, n notifiers.Notification, notices int, by string) error {
	return d.record(ctx, dropped, n, map[string]string{"by": by, "notices": strconv.Itoa(notices)}, d.db.InTx, nothing)
}

// record writes what happened to n to the audit chain and the outbox of the tenant, in one
// transaction with what more writes. It holds no text of n and no recipient. The end of the
// caller's context does not stop it: a message that is out has a record, or its sender an error
// and with it a reason to come again, under the same dedupe key.
func (d *dispatcher) record(ctx context.Context, action string, n notifiers.Notification, detail map[string]string, in func(context.Context, func(sql.Tx) error) error, more func(context.Context, sql.Tx) error) error {
	detail["class"], detail["kind"], detail["severity"] = string(n.Class), plain(n.Kind), plain(n.Severity)
	detail["message"] = mark(n.DedupeKey)
	if n.IncidentKey != "" {
		detail["incident"] = mark(n.IncidentKey)
	}
	payload, err := json.Marshal(struct {
		Object string            `json:"object"`
		Detail map[string]string `json:"detail"`
	}{n.Target, detail})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), late)
	defer cancel()
	if err := in(ctx, func(tx sql.Tx) error {
		if err := more(ctx, tx); err != nil {
			return err
		}
		// The event is first: that is the order of the two locks (ADR-045).
		if err := d.events.EmitTx(tx, events.Event{Topic: action, Payload: payload}); err != nil {
			return err
		}
		return d.audit.AppendTx(tx, audit.Record{Action: action, Object: n.Target, Detail: detail})
	}); err != nil {
		return fmt.Errorf("notifications: %s is not on record: %w", action, err)
	}
	return nil
}

// nothing is what a record has to write besides itself.
func nothing(context.Context, sql.Tx) error { return nil }

func tenantOf(ctx context.Context) string {
	h, _ := tenants.FromContext(ctx)
	return h.Tenant()
}

// mark is one value for each list of parts, and says none of them.
func mark(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// plain is s where it is a word or an id, and else its mark: a record takes no text that somebody
// else wrote, and the id of a message may be the address that it went to.
func plain(s string) string {
	const word = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._:/-"
	if len(s) <= 128 && !strings.ContainsFunc(s, func(r rune) bool { return !strings.ContainsRune(word, r) }) {
		return s
	}
	return mark(s)
}

// read returns the value of an entry, and false where there is none.
func read[T any](ctx context.Context, store kv.KV, key string) (v T, found bool, err error) {
	raw, found, err := store.Get(ctx, key)
	if err == nil && found {
		err = json.Unmarshal(raw, &v)
	}
	return v, found && err == nil, err
}

func write(tx sql.Tx, store kv.KV, key string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return store.SetTx(tx, key, raw, ttl)
}
