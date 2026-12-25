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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	auditchain "github.com/mutex-solutions/aiops-platform/plugins/audit-chain"
	eventsoutbox "github.com/mutex-solutions/aiops-platform/plugins/events-outbox"
	jobsqueue "github.com/mutex-solutions/aiops-platform/plugins/jobs-queue"
	kvpostgres "github.com/mutex-solutions/aiops-platform/plugins/kv-postgres"
	"github.com/mutex-solutions/aiops-platform/plugins/notifications"
	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// noticeStateful are the rows with a schema on the way of a notice, beside secrets.
var noticeStateful = []kernel.Plugin{kvpostgres.Plugin, jobsqueue.Plugin, eventsoutbox.Plugin, auditchain.Plugin, notifications.Plugin}

// noticeProcess is one process with the dispatcher over the real rows of sql, kv, jobs, events,
// audit, secrets and pii. The tenants, the composition and the clock are fakes, and the clock runs
// with the real one. A replica has the clock of its site: where one process is an hour ahead, the
// others wait that long for their place in the pace of a target.
type noticeProcess struct {
	*secretsSite
	clk   *clockfake.Clock
	ticks kernel.Plugin // provides clk
	fiber *kernel.Fiber
}

// newNoticeSite makes the database with every schema, and the first process of the site.
func newNoticeSite(t *testing.T, digest string) *noticeProcess {
	t.Helper()
	return newNoticeProcess(t, &noticeProcess{secretsSite: newSecretsSite(t, noticeStateful...)}, digest)
}

func (p *noticeProcess) replica(t *testing.T, digest string) *noticeProcess {
	t.Helper()
	s := p.peer(t, kekKey('k'))
	comp, rows := compositionfake.New()
	comp.Commit(composition.Generation{Scope: composition.ScopeProcess})
	kerneltest.Mount(s.root, rows)
	return newNoticeProcess(t, &noticeProcess{secretsSite: s, clk: p.clk, ticks: p.ticks}, digest)
}

func newNoticeProcess(t *testing.T, p *noticeProcess, digest string) *noticeProcess {
	t.Helper()
	s := p.secretsSite
	if p.clk == nil {
		p.clk, p.ticks = clockfake.NewAt(time.Now())
		done := make(chan struct{})
		go func() {
			defer close(done)
			for last := time.Now(); t.Context().Err() == nil; time.Sleep(time.Millisecond) {
				now := time.Now()
				p.clk.Advance(now.Sub(last))
				last = now
			}
		}()
		t.Cleanup(func() { <-done })
	}
	kerneltest.Mount(s.root, p.ticks)
	s.launcher.ModulesFn = func() (linked []launch.ModuleInfo) { // whose kinds jobs-queue works
		for _, p := range noticeStateful {
			linked = append(linked, moduleOf(t, p))
		}
		return linked
	}
	// The row of secrets waits for the real chain.
	if err := errors.Join(s.chain.Dispose(t.Context()), s.chain.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		plugin kernel.Plugin
		cfg    map[string]any
	}{{kvpostgres.Plugin, nil}, {jobsqueue.Plugin, nil}, {eventsoutbox.Plugin, nil}, {auditchain.Plugin, map[string]any{"sealEvery": never}}, {piipseudonym.Plugin, nil},
		{notifications.Plugin, map[string]any{"digest": digest, "pace": map[string]any{"perSecond": int64(1000)}, "guard": map[string]any{"deadline": "5s", "rest": "50ms"}}}} {
		p.fiber = s.mount(row.plugin, row.cfg, moduleOf(t, row.plugin))
	}
	return p
}

// elapse ends each window and each delay of a site whose intervals no test waits for: the clock of
// the row goes on, and the jobs that wait run now, each once.
func (p *noticeProcess) elapse(t *testing.T, digest time.Duration) {
	t.Helper()
	p.clk.Advance(digest)
	const mine = `kind LIKE 'notifications.%' AND state IN ('available', 'scheduled', 'retryable')`
	rows, err := p.admin.Query(t.Context(), `UPDATE `+jobsTable+` SET state = 'available', scheduled_at = now() - interval '1 second' WHERE `+mine+` RETURNING id`)
	if err != nil {
		t.Fatal(err)
	}
	var due []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		due = append(due, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	p.until("the end of the jobs that were due", func() bool {
		var busy int
		if err := p.admin.QueryRow(t.Context(), `SELECT count(*) FROM `+jobsTable+` WHERE id = ANY($1) AND state IN ('available', 'running')`, due).Scan(&busy); err != nil {
			t.Fatal(err)
		}
		return busy == 0
	})
}

// noticeSink is a notifier that keeps what it is sent, each key once for a tenant.
type noticeSink struct {
	mu  sync.Mutex
	got []notifiers.Notification
}

func (*noticeSink) Capabilities() notifiers.Capabilities {
	return notifiers.Capabilities{Threads: true, Direct: true}
}

func (k *noticeSink) Send(_ context.Context, n notifiers.Notification) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.got = append(k.got, n)
	return "m-" + n.DedupeKey, nil
}

func (k *noticeSink) sent() []notifiers.Notification {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.got)
}

// registers mounts a notifier in p under the name a, and returns the registry.
func (p *noticeProcess) registers(k notifiers.Notifier) (reg notifiers.Registry) {
	p.Helper()
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/notifier", Inject: []kernel.Dep{kernel.Need(notifiers.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			reg = notifiers.Key.Of(c)
			return reg.Register(c, "a", notifiers.Options{Receives: notifiers.Classes()}, k)
		}}))
	return reg
}

func noticeOf(incident, key, text string) notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "a", IncidentKey: incident, Severity: "P2", DedupeKey: key, Title: "title of " + key + ".", Body: text}
}

// TestNotificationsSuiteOnDSN is the guard half of the suite of notifiers on the row, over the
// real rows of all that it injects.
func TestNotificationsSuiteOnDSN(t *testing.T) {
	if inOwnProcess(t) { // for the listeners of the gate
		return
	}
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		p := newNoticeSite(t, "1h")
		return conformance.Dispatcher(p.fiber, conformance.Site{Tenants: p.directory, Elapse: func(t *testing.T) { p.elapse(t, time.Hour) }}), p.root
	})
}

// TestNotificationsTwoWorkersOnDSN: two processes get the notices of three incidents at once. Each
// incident has one first message, and one digest with every other notice in it once, and nothing
// that the row stored of them holds an identifier. Behind the windows only what was delivered is kept.
func TestNotificationsTwoWorkersOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	const incidents, notices = 3, 8
	one := newNoticeSite(t, "1h")
	two := one.replica(t, "1h")
	k := &noticeSink{}
	regs := []notifiers.Registry{one.registers(k), two.registers(k)}
	acme := tenantsfake.As(t.Context(), "acme")
	var seeds string
	for seed := range piifake.Seeds() {
		seeds += " Bearer " + seed + ","
	}
	var wg sync.WaitGroup
	for i := range incidents {
		for j := range notices {
			for _, reg := range regs { // each notice reaches both, as a job that two workers hold
				wg.Go(func() {
					n := noticeOf(fmt.Sprintf("host:ext/%d/bob@example.org", i), fmt.Sprintf("bob@example.org/%d/%d", i, j), seeds)
					if _, err := reg.Notify(acme, n); err != nil {
						t.Errorf("Notify of %d of incident %d: %v", j, i, err)
					}
				})
			}
		}
	}
	wg.Wait()
	first := map[string]string{}
	for _, n := range k.sent() {
		first[n.IncidentKey] = n.DedupeKey
	}
	// The one that opens a window may be sent by both, under one key, which its notifier takes once.
	if len(first) != incidents || len(k.sent()) != incidents {
		t.Fatalf("%d messages of %d incidents are out, want one of each of %d", len(k.sent()), len(first), incidents)
	}
	one.stored(t)
	one.elapse(t, time.Hour)
	got := k.sent()[incidents:]
	if len(got) != incidents {
		t.Fatalf("%d messages at the end of the windows, want one digest of each of %d incidents: %+v", len(got), incidents, got)
	}
	for _, n := range got {
		if n.ReplyTo != "m-"+first[n.IncidentKey] || !strings.HasPrefix(n.Title, fmt.Sprint(notices-1, " ")) || strings.Count(n.Body, "title of ") != notices-1 {
			t.Errorf("a digest is %q under %q with %d notices, want %d under %q", n.Title, n.ReplyTo, strings.Count(n.Body, "title of "), notices-1, "m-"+first[n.IncidentKey])
		}
	}
	one.elapse(t, time.Hour)
	var windows, folds, records int
	if err := errors.Join(
		one.admin.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE key LIKE 'window/%'), count(*) FILTER (WHERE key LIKE 'fold/%') FROM kv_postgres.entries WHERE scope = $1`, notifications.ID).Scan(&windows, &folds),
		one.admin.QueryRow(t.Context(), `SELECT count(*) FROM audit_chain.audit_event WHERE action = 'notification.sent'`).Scan(&records)); err != nil {
		t.Fatal(err)
	}
	if windows != 0 || folds != 0 || records != 2*incidents || len(k.sent()) != 2*incidents {
		t.Errorf("behind an end with nothing folded %d windows and %d notices are left, with %d records of %d messages; want none, none and %d of each", windows, folds, records, len(k.sent()), 2*incidents)
	}
	one.stored(t)
}

// TestNotificationsPeerEndsWindowOnDSN: a process ends a window behind one that its peer ended, whose
// place in the pace of the target it finds: the digest leaves then, and not an interval later.
func TestNotificationsPeerEndsWindowOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	one := newNoticeSite(t, "1h")
	k := &noticeSink{}
	reg := one.registers(k)
	notify := func(incident string) {
		for _, key := range []string{"first", "later"} {
			if _, err := reg.Notify(tenantsfake.As(t.Context(), "acme"), noticeOf(incident, incident+"/"+key, "")); err != nil {
				t.Fatal(err)
			}
		}
	}
	notify("i-1")
	one.elapse(t, time.Hour)
	notify("i-2")
	one.replica(t, "1h").registers(k)
	if err := errors.Join(one.fiber.Dispose(t.Context()), one.fiber.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	one.elapse(t, time.Hour)
	var keys []string
	for _, n := range k.sent() {
		keys = append(keys, n.DedupeKey)
	}
	if want := []string{"i-1/first", "i-1/later", "i-2/first", "i-2/later"}; !slices.Equal(keys, want) {
		t.Errorf("the messages are %q, want %q", keys, want)
	}
}

// stored fails the test for an identifier in what the row wrote through any provider.
func (p *noticeProcess) stored(t *testing.T) {
	t.Helper()
	for what, query := range map[string]string{
		"kv":     `SELECT key || ' ' || convert_from(value, 'UTF8') FROM kv_postgres.entries WHERE scope = '` + notifications.ID + `'`,
		"jobs":   `SELECT args::text || ' ' || coalesce(convert_from(decode(args->>'payload', 'base64'), 'UTF8'), '') FROM ` + jobsTable + ` WHERE kind LIKE 'notifications.%'`,
		"events": `SELECT topic || ' ' || convert_from(payload, 'UTF8') FROM events_outbox.outbox WHERE topic LIKE 'notification.%'`,
		"audit":  `SELECT e::text FROM audit_chain.audit_event e WHERE action LIKE 'notification.%'`,
	} {
		rows, err := Column(t.Context(), p.db, query)
		if err != nil || len(rows) == 0 {
			t.Errorf("%s has %d rows, %v", what, len(rows), err)
		}
		for _, row := range rows {
			for seed := range piifake.Seeds() {
				if strings.Contains(row, seed) {
					t.Errorf("%s keeps the identifier %q: %s", what, seed, row)
				}
			}
		}
	}
}

// noticeHolderEnv names, in the process that TestNotificationsCrashOnDSN starts and kills, the
// database and the role prefix.
const noticeHolderEnv = "AIOPS_NOTICE_HOLDER"

// hangs is a notifier whose far end gives no answer.
type hangs struct{}

func (hangs) Capabilities() notifiers.Capabilities { return notifiers.Capabilities{Threads: true} }

func (hangs) Send(ctx context.Context, _ notifiers.Notification) (string, error) {
	_, _ = os.Stdout.WriteString("sending\n")
	<-ctx.Done()
	return "", ctx.Err()
}

// TestNotificationsCrashOnDSN kills a process while it sends the first notice of an incident. The
// job of the caller comes again in another process, and the notice leaves at the end of the window
// that the first call opened, once and with what came meanwhile.
func TestNotificationsCrashOnDSN(t *testing.T) {
	acme := tenantsfake.As(t.Context(), "acme")
	opens := noticeOf("i-1", "opens", "")
	if at := os.Getenv(noticeHolderEnv); at != "" {
		prefix, dsn, _ := strings.Cut(at, " ")
		dead := &noticeProcess{secretsSite: &secretsSite{pgSite: &pgSite{TB: t, db: &sqlfake.Bundle{DSN: dsn, RolePrefix: prefix}}}}
		reg := dead.replica(t, "1h").registers(hangs{})
		go func() { _, _ = reg.Notify(acme, opens) }()
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	if inOwnProcess(t) {
		return
	}
	s := newNoticeSite(t, "1h")
	holder := exec.Command(os.Args[0], "-test.run=^TestNotificationsCrashOnDSN$", "-test.count=1")
	holder.Env = append(os.Environ(), noticeHolderEnv+"="+s.db.RolePrefix+" "+s.db.DSN)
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
	if kerr := errors.Join(holder.Process.Kill(), err); kerr != nil || line != "sending\n" {
		t.Fatalf("the process that is to be killed says %q, %v", line, kerr)
	}
	_ = holder.Wait()
	k := &noticeSink{}
	reg := s.registers(k)
	for _, n := range []notifiers.Notification{opens, noticeOf("i-1", "later", "")} {
		if id, err := reg.Notify(acme, n); id != "" || err != nil {
			t.Fatalf("Notify of %q in the window of a killed process = %q, %v; want it folded", n.DedupeKey, id, err)
		}
	}
	for range 2 {
		s.elapse(t, time.Hour)
	}
	got := k.sent()
	if len(got) != 1 || strings.Count(got[0].Body, "title of opens.") != 1 || strings.Count(got[0].Body, "title of later.") != 1 {
		t.Errorf("after the window the messages are %+v, want one with both notices", got)
	}
}
