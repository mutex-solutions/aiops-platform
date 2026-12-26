// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mutex-solutions/aiops-platform/plugins/chat"
	piipseudonym "github.com/mutex-solutions/aiops-platform/plugins/pii-pseudonym"
	"github.com/mutex-solutions/aiops-platform/plugins/router"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// chatProcess is one process with chat over the real rows of agent-runs, pii, jobs and kv, and a chat
// service in memory, which it shares with the other processes of its site.
type chatProcess struct {
	*runProcess
	out chatsurfaces.EnvelopeSink
}

// chatService is a chat service with one installation for each tenant, "of-<tenant>", in which everybody
// is known by the name of the account and may ask.
type chatService struct {
	mu    sync.Mutex
	posts []string // the tenant, the look and the text
	ended []string // the tenant, the key and the outcome of each line
	state chatsurfaces.State
}

func (v *chatService) add(ctx context.Context, to *[]string, what ...any) {
	h, _ := tenants.FromContext(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	*to = append(*to, h.Tenant()+" "+strings.TrimSpace(fmt.Sprintln(what...)))
}

func (v *chatService) said() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.Join(v.posts, "; ")
}

func (v *chatService) lines() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.Join(v.ended, "; ")
}

// chatSurface is the surface of a process on the service.
type chatSurface struct {
	*chatService
	serves chan chatsurfaces.EnvelopeSink
}

func (s chatSurface) Serve(ctx context.Context, out chatsurfaces.EnvelopeSink) error {
	s.serves <- out
	<-ctx.Done()
	return ctx.Err()
}

func (chatSurface) ResolveTenant(_ context.Context, in *chatsurfaces.InboundEnvelope, _ chatsurfaces.As) (string, error) {
	return strings.TrimPrefix(in.At.Installation, "of-"), nil
}

func (s chatSurface) Post(ctx context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	s.add(ctx, &s.posts, m.Look, m.Text)
	return &chatsurfaces.MessageRef{At: m.At, ID: m.Key}, nil
}

func (chatSurface) UpdateMessage(context.Context, *chatsurfaces.MessageRef, *chatsurfaces.OutboundMessage) error {
	return nil
}

func (chatSurface) Session(context.Context, chatsurfaces.Place, string) (*chatsurfaces.Session, error) {
	return &chatsurfaces.Session{}, nil
}

func (s chatSurface) SetSession(_ context.Context, _ chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = t.State
	return nil
}

func (s chatSurface) Record(ctx context.Context, i *chatsurfaces.Interaction) error {
	s.add(ctx, &s.ended, i.Key, i.Outcome)
	return nil
}

// chatPeople verifies the sender of an envelope.
type chatPeople struct{ reg chatsurfaces.Registry }

func (p chatPeople) Mine(ctx context.Context, _ *http.Request) bool {
	_, ok := p.reg.Sender(ctx)
	return ok
}

func (p chatPeople) Verify(ctx context.Context, _ *http.Request) (identities.Claim, error) {
	s, _ := p.reg.Sender(ctx)
	h, _ := tenants.FromContext(ctx)
	return identities.Claim{Tenant: h.Tenant(), Issuer: identitiesfake.Issuer, Subject: s.Person.ID}, nil
}

func newChatProcess(t *testing.T, p *runProcess, v *chatService) *chatProcess {
	t.Helper()
	_, ids := identitiesfake.New()
	kerneltest.Mount(p.root, ids)
	for _, tenant := range []string{"acme", "globex"} {
		p.world.Tenants.Bind(tenant, identitiesfake.Issuer+"#alice", tenants.Operator)
	}
	p.mount(piipseudonym.Plugin, nil, moduleOf(t, piipseudonym.Plugin))
	p.mount(router.Plugin, nil, moduleOf(t, router.Plugin))
	p.mount(chat.Plugin, nil, moduleOf(t, chat.Plugin))
	serves := make(chan chatsurfaces.EnvelopeSink, 1)
	kerneltest.Mount(p.root, kernel.Define(kernel.Plugin{ID: "aiops-test/chat-service", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key), kernel.Need(identities.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			reg := chatsurfaces.Key.Of(c)
			return errors.Join(reg.Register(c, "service", chatsurfaces.Options{}, chatSurface{v, serves}), identities.Key.Of(c).Register(c, "people", chatPeople{reg}))
		}}))
	return &chatProcess{runProcess: p, out: <-serves}
}

func chatEnvelope(tenant, key string, kind chatsurfaces.Kind, text string) *chatsurfaces.InboundEnvelope {
	return &chatsurfaces.InboundEnvelope{Key: key, Kind: kind, At: chatsurfaces.Place{Installation: "of-" + tenant, Channel: "c"}, Person: chatsurfaces.Person{ID: "alice"}, Text: text}
}

// chatJobs returns how many jobs of chat have not ended.
func (p *chatProcess) chatJobs(t *testing.T) (n int) {
	t.Helper()
	if err := p.admin.QueryRow(t.Context(), `SELECT count(*) FROM `+jobsTable+` WHERE kind LIKE 'chat.%' AND state NOT IN ('completed', 'cancelled', 'discarded')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// column is the one column of query, as text.
func (p *chatProcess) column(t *testing.T, query string, args ...any) (out []string) {
	t.Helper()
	rows, err := p.admin.Query(t.Context(), query, args...)
	if err == nil {
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// quick is a harness that lets each run answer at once.
func quick() heldHarness {
	h := heldHarness{make(chan struct{}, 1000), make(chan struct{})}
	close(h.release)
	return h
}

// TestChatTwoReplicasOnDSN: an envelope that comes to two processes many times is one run and one answer,
// also once it has run, and one key in two tenants is two envelopes. What leaves is scrubbed.
func TestChatTwoReplicasOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	v := &chatService{}
	one := newChatProcess(t, newRunProcess(t, newSecretsSite(t, runStateful...), "all"), v)
	two := newChatProcess(t, peerOf(t, one.runProcess, "all"), v)
	one.harness(t, quick())
	two.harness(t, quick())
	var all sync.WaitGroup
	for i := range 16 {
		for _, tenant := range []string{"acme", "globex"} {
			all.Go(func() {
				if err := []*chatProcess{one, two}[i%2].out.Send(t.Context(), chatEnvelope(tenant, "k1", chatsurfaces.Question, "why is 203.0.113.77 slow?")); err != nil {
					t.Errorf("Send = %v", err)
				}
			})
		}
	}
	all.Wait()
	idle := func() {
		t.Helper()
		one.until("the end of the jobs of chat", func() bool { return one.chatJobs(t) == 0 })
	}
	idle()
	for _, p := range []*chatProcess{one, two} { // it has run
		if err := p.out.Send(t.Context(), chatEnvelope("acme", "k1", chatsurfaces.Question, "why is 203.0.113.77 slow?")); err != nil {
			t.Fatal(err)
		}
	}
	idle()
	for _, tenant := range []string{"acme", "globex"} {
		if n := strings.Count(v.said(), tenant+" finding so far"); n != 1 {
			t.Errorf("%d findings are posted for %s, want one: %s", n, tenant, v.said())
		}
		if n := strings.Count(v.said(), tenant+" answer because"); n != 1 || !strings.Contains(v.lines(), tenant+" k1 answered") {
			t.Errorf("%d answers are posted for %s, want one: %s, with the lines %s", n, tenant, v.said(), v.lines())
		}
	}
	runs := one.column(t, `SELECT tenant_id || ' ' || kind || ' ' || trigger_ref || ' ' || actor FROM agent_runs.run ORDER BY 1`)
	if want := "[acme ask chat fake#alice globex ask chat fake#alice]"; fmt.Sprint(runs) != want {
		t.Errorf("the runs are %v, want %s", runs, want)
	}
}

// TestChatStopFromAnotherProcessOnDSN: the process that receives works nothing. The worker runs the
// question, and a stop that the first one takes ends that run.
func TestChatStopFromAnotherProcessOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	v := &chatService{}
	api := newChatProcess(t, newRunProcess(t, newSecretsSite(t, runStateful...), "api"), v)
	if err := api.out.Send(t.Context(), chatEnvelope("acme", "k1", chatsurfaces.Question, "why?")); err != nil || api.chatJobs(t) != 1 {
		t.Fatalf("Send on the api role = %v and %d jobs", err, api.chatJobs(t))
	}
	worker := newChatProcess(t, peerOf(t, api.runProcess, "worker"), v)
	held := heldHarness{make(chan struct{}), make(chan struct{})}
	worker.harness(t, held)
	select {
	case <-held.entered:
	case <-time.After(time.Minute):
		t.Fatal("the worker did not get the question")
	}
	if err := api.out.Send(t.Context(), chatEnvelope("acme", "k2", chatsurfaces.Stop, "")); err != nil {
		t.Fatal(err)
	}
	api.until("the end of both jobs", func() bool { return api.chatJobs(t) == 0 })
	if lines := v.lines(); !strings.Contains(lines, "acme k1 stopped") || !strings.Contains(lines, "acme k2 done") || strings.Contains(v.said(), "answer") || v.state != chatsurfaces.Active {
		t.Errorf("after the stop the lines are %q, the messages %q and the conversation %q", lines, v.said(), v.state)
	}
	if got := api.column(t, `SELECT stopped_by FROM agent_runs.run`); fmt.Sprint(got) != "[cancelled]" {
		t.Errorf("the run ended as %v, want cancelled", got)
	}
}

// TestChatOutageOnDSN: with the database away nothing is acknowledged, and what the service sends again
// runs once it is back.
func TestChatOutageOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	v := &chatService{}
	p := newChatProcess(t, newRunProcess(t, newSecretsSite(t, runStateful...), "all"), v)
	p.harness(t, quick())
	login, err := p.db.BootstrapRole(driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	role := pgx.Identifier{login}.Sanitize()
	p.pgSite.exec("ALTER ROLE " + role + " NOLOGIN")
	p.column(t, `SELECT pg_terminate_backend(pid, 5000)::text FROM pg_stat_activity WHERE datname = current_database() AND usename = $1`, login)
	start := time.Now()
	err = p.out.Send(t.Context(), chatEnvelope("acme", "k1", chatsurfaces.Question, "why?"))
	if took := time.Since(start); err == nil || errors.Is(err, chatsurfaces.ErrDropped) || took > chatsurfaces.AckWithin+500*time.Millisecond {
		t.Fatalf("Send with the database away = %v after %s; want an error that has the service send again, in time", err, took)
	}
	p.pgSite.exec("ALTER ROLE " + role + " LOGIN")
	p.until("Send with the database back", func() bool {
		return p.out.Send(t.Context(), chatEnvelope("acme", "k1", chatsurfaces.Question, "why?")) == nil
	})
	p.until("the answer", func() bool { return strings.Contains(v.lines(), "acme k1 answered") })
	if n := strings.Count(v.said(), "answer because"); n != 1 {
		t.Errorf("%d answers are posted: %s", n, v.said())
	}
}
