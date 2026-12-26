// SPDX-License-Identifier: Apache-2.0

package chat_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/chat"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	correlator "github.com/mutex-solutions/aiops-platform/sdk/def/correlator/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	piifake "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	routingfake "github.com/mutex-solutions/aiops-platform/sdk/def/routing/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

type httpRequest = http.Request

var errDown = errors.New("the far end is down")

func TestConfig(t *testing.T) {
	for want, cfg := range map[string]map[string]any{
		"pillar": {"pillar": ""}, "guard": {"guard": map[string]any{"inFlight": int64(0)}}, "deadline": {"guard": map[string]any{"deadline": "0s"}},
		"breakAfter": {"guard": map[string]any{"breakAfter": int64(0)}}, "rest": {"guard": map[string]any{"rest": "-1s"}},
	} {
		if _, err := chat.Plugin.Decode(cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want an error that names %s", cfg, err, want)
		}
	}
	raw, err := chat.Plugin.Decode(nil)
	if cfg, ok := raw.(*chat.Config); err != nil || !ok || cfg.Pillar != "incident" {
		t.Errorf("the config of a row that says nothing is %+v, %v", raw, err)
	}
}

// With no surface the row is ACTIVE and idle (06-c3-chatops-oncall.md section 1.1).
func TestIdleWithNoSurface(t *testing.T) {
	s := newSite(t, nil)
	if st, err := s.fiber.State(t.Context()); st != kernel.Active || err != nil {
		t.Errorf("the row is %s, %v", st, err)
	}
	if s.settles(time.Hour); len(s.jobs.Held()) != 0 || len(s.reg.Inventory()) != 0 {
		t.Errorf("the row has the jobs %+v", s.jobs.Held())
	}
}

// Without harnesses the row takes envelopes and runs commands, and the questions wait for it (ADR-051
// decision 5).
func TestQuestionsWaitForHarnesses(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	ran := v.command(chatsurfaces.Command{Verb: "status", Run: func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) { return nil, nil }})
	if err := errors.Join(s.harness.Dispose(t.Context()), s.harness.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	v.sends(question("alice", "k1", "why?"))
	v.sends(does(question("alice", "k2", ""), chatsurfaces.Typed, "status"))
	s.settles(time.Second)
	if st, _ := s.fiber.State(t.Context()); st != kernel.Active || ran() != 1 || s.waiting() != 1 {
		t.Fatalf("without harnesses the row is %s, the command ran %d times and %d jobs wait", st, ran(), s.waiting())
	}
	s.harnesses()
	if s.settles(time.Hour); len(s.agents.questions()) != 1 || v.line("k1").Outcome != chatsurfaces.Answered {
		t.Errorf("with harnesses again the questions are %+v and the line %+v", s.agents.questions(), v.line("k1"))
	}
}

// Findings are posted on the way, and the answer has what it cites, with every text scrubbed.
func TestAnAnswerWithItsFindings(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	seed := slices.Sorted(func(yield func(string) bool) {
		for k := range piifake.Seeds() {
			if !yield(k) {
				return
			}
		}
	})[1]
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	res := &harnesses.Result{Run: "run-12345678", StoppedBy: harnesses.Steps, Harness: "native", Instead: "other", Answer: &harnesses.Answer{Text: "The disk is full [r1], see [r9].", StoppedBy: harnesses.Steps}}
	steps := []*harnesses.Written{
		{Seq: 1, Step: harnesses.Step{Message: &harnesses.Message{Text: "I look at the disk of " + seed}}},
		{Seq: 2, Step: harnesses.Step{ToolResult: &harnesses.ToolResult{Result: "r1", Tool: "tool-metrics-query", Reference: &tools.Reference{Query: "avail\n== 0", From: at, To: at.Add(time.Hour), Link: "https://dash.example/1"}}}},
	}
	s.agents.Registry = scripted{Registry: s.agents.Registry, res: res, steps: steps}
	v.sends(question("alice", "k1", "why is "+seed+" slow?"))
	s.settles(time.Second)
	got := v.texts()
	if len(got) != 2 || !strings.HasPrefix(got[0], "finding [] I look at the disk of ") || !strings.HasPrefix(got[1], "answer [] The disk is full [r1]") {
		t.Fatalf("the messages are %q; want the finding and the answer", got)
	}
	for _, want := range []string{"incomplete: the run was stopped by steps", "The harness native answered, in place of other"} {
		if !strings.Contains(got[1], want) {
			t.Errorf("the answer %q does not say %q", got[1], want)
		}
	}
	if f := v.posts[1].Fields; len(f) != 2 || f[0].Name != "r1" || f[0].Value != "tool-metrics-query, avail == 0, 2026-01-02T03:04:05Z to 2026-01-02T04:04:05Z, https://dash.example/1" || f[1].Value != res.Run {
		t.Errorf("the fields of the answer are %+v; want what it cites, and the run", f)
	}
	if all := strings.Join(got, "") + v.thread.Title; strings.Contains(all, seed) || !strings.Contains(v.thread.Title, "slow?") {
		t.Errorf("%q left as it is, in %q", seed, all)
	}
	if l := v.line("k1"); l.Outcome != chatsurfaces.Incomplete {
		t.Errorf("the line is %+v, want it incomplete", l)
	}
}

// scripted gives one run its steps and its end.
type scripted struct {
	harnesses.Registry
	res   *harnesses.Result
	steps []*harnesses.Written
}

func (x scripted) Dispatch(context.Context, *harnesses.Task) (*harnesses.Result, error) {
	return x.res, nil
}

func (x scripted) Follow(_ context.Context, _ string, _ int64, out func(*harnesses.Written) error) (*harnesses.Record, error) {
	for _, w := range x.steps {
		if err := out(w); err != nil {
			return nil, err
		}
	}
	return &harnesses.Record{Result: *x.res}, nil
}

// A run with no answer gives the digest that code built, marked as incomplete, and the next question does not
// go on from it.
func TestARunWithNoAnswer(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	s.agents.Registry = scripted{Registry: s.agents.Registry, res: &harnesses.Result{Run: "run-12345678", StoppedBy: harnesses.Failed, Digest: "The run read [r1]."}}
	v.sends(question("alice", "k1", "why?"))
	s.settles(time.Second)
	if got := v.texts(); len(got) != 1 || !strings.Contains(got[0], "The run read [r1].") || !strings.Contains(got[0], "incomplete: the run gave no answer") || v.thread.Run != "" {
		t.Errorf("the messages are %q and the conversation has the run %q", got, v.thread.Run)
	}
}

// What cannot start now is said once, with why and until when, and the question comes again by itself. In
// between nobody loses it, and a stop ends it.
func TestAQuestionWaits(t *testing.T) {
	for why, want := range map[harnesses.Reason]string{harnesses.NoSlot: "queued behind", harnesses.NoBudget: "budget", harnesses.Paused: "paused", harnesses.NoModel: "overloaded"} {
		t.Run(string(why), func(t *testing.T) {
			s := newSite(t, nil)
			v := newService(t, s)
			s.runs.Refuse(&harnesses.Wait{Why: why, After: time.Hour})
			v.sends(question("alice", "k1", "why?"))
			v.sends(question("alice", "k2", "why not?"))
			s.settles(time.Second)
			s.settles(time.Hour)
			got := v.texts()
			if len(got) != 2 || !strings.Contains(got[0], want) || !strings.Contains(got[0], "UTC") || s.waiting() != 2 {
				t.Fatalf("the messages are %q and %d jobs wait; want one word for each question with %q", got, s.waiting(), want)
			}
			if st := v.states[len(v.states)-1]; st != chatsurfaces.Active {
				t.Errorf("while the question waits the conversation is %s", st)
			}
			s.runs.Refuse(nil)
			s.settles(time.Hour)
			if got := v.texts(); len(got) != 4 || !strings.HasPrefix(got[2], "answer") {
				t.Errorf("then the messages are %q, want both answers", got)
			}
		})
	}
	t.Run("stopped", func(t *testing.T) {
		s := newSite(t, nil)
		v := newService(t, s)
		s.runs.Refuse(&harnesses.Wait{Why: harnesses.NoSlot, After: time.Hour})
		v.sends(question("alice", "k1", "why?"))
		s.settles(time.Second)
		v.sends(does(question("alice", "k2", ""), chatsurfaces.Stop, ""))
		s.settles(time.Second)
		s.runs.Refuse(nil)
		s.settles(time.Hour)
		if v.line("k1").Outcome != chatsurfaces.Stopped || len(s.agents.questions()) != 0 || s.waiting() != 0 {
			t.Errorf("after the stop the line is %+v and %d questions ran", v.line("k1"), len(s.agents.questions()))
		}
		v.sends(question("alice", "k3", "and now?"))
		if s.settles(time.Second); len(s.agents.questions()) != 1 {
			t.Error("a question after the stop does not run")
		}
	})
}

// A stop ends the context of a run that goes on, and nothing more is said.
func TestAStopEndsARun(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	begun := make(chan struct{})
	s.agents.set(func(ctx context.Context, x *harnesses.Task) (*harnesses.Result, error) {
		close(begun)
		<-ctx.Done()
		return &harnesses.Result{Run: x.Run, StoppedBy: harnesses.Cancelled}, nil
	})
	v.sends(question("alice", "k1", "why?"))
	ran := make(chan error, 1)
	go func() { _, err := s.jobs.RunDue(t.Context()); ran <- err }()
	<-begun
	s.clk.Advance(time.Second)
	v.sends(does(question("alice", "k2", ""), chatsurfaces.Stop, ""))
	if _, err := s.jobs.RunDue(t.Context()); err != nil { // another worker
		t.Fatal(err)
	}
	select {
	case err := <-ran:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the run goes on after the stop")
	}
	if got := v.texts(); len(got) != 0 || v.line("k1").Outcome != chatsurfaces.Stopped || v.states[len(v.states)-1] != chatsurfaces.Active || s.waiting() != 0 {
		t.Errorf("after the stop there are %q, the line %+v and the states %v", got, v.line("k1"), v.states)
	}
}

// A run that a restart cut runs again, under another id, and the person gets one answer.
func TestARunThatARestartCut(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	begun := make(chan struct{}, 1)
	fake := s.agents.Registry
	s.agents.Registry = cutOnce{Registry: fake, begun: begun, cut: &struct{ run string }{}}
	v.sends(question("alice", "k1", "why?"))
	s.settles(time.Second)
	if n := s.waiting(); n != 1 || len(v.texts()) != 0 {
		t.Fatalf("after the cut %d jobs wait and there are %q", n, v.texts())
	}
	s.settles(time.Minute)
	if got := v.texts(); len(got) != 1 || !strings.HasPrefix(got[0], "answer") || v.line("k1").Outcome != chatsurfaces.Answered {
		t.Errorf("the messages are %q and the line %+v", got, v.line("k1"))
	}
}

// cutOnce ends the first run as cancelled.
type cutOnce struct {
	harnesses.Registry
	begun chan struct{}
	cut   *struct{ run string }
}

func (x cutOnce) Dispatch(ctx context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	if x.cut.run == "" {
		x.cut.run = t.Run
	}
	if t.Run == x.cut.run {
		return &harnesses.Result{Run: t.Run, StoppedBy: harnesses.Cancelled}, nil
	}
	return x.Registry.Dispatch(ctx, t)
}

func (x cutOnce) Get(ctx context.Context, run string) (*harnesses.Record, error) {
	if x.cut.run != "" && run == x.cut.run {
		return &harnesses.Record{Result: harnesses.Result{Run: run, StoppedBy: harnesses.Cancelled}}, nil
	}
	return x.Registry.Get(ctx, run)
}

// A question goes on from the last run of the conversation where that is of the same person, and starts anew
// where it is of somebody else, whose results the person may not read.
func TestAConversationGoesOn(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	for i, who := range []string{"alice", "alice", "bob"} {
		v.sends(question(who, "k"+string(rune('1'+i)), "why?"))
		s.settles(time.Second)
	}
	tasks := s.agents.tasks
	if len(tasks) != 3 || !strings.Contains(tasks[0], "Follows: ") || strings.Contains(tasks[1], "Follows: ") || !strings.Contains(tasks[2], "Follows: ") {
		t.Errorf("the tasks are %q; want the second alone to go on from the one before", tasks)
	}
}

// A service that is away loses nothing: the answer waits and is posted once, from the run that there was.
func TestAServiceThatIsAway(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	v.set(func() { v.fail = errDown })
	v.sends(question("alice", "k1", "why?"))
	for range 5 {
		s.settles(10 * time.Minute)
	}
	if v.line("k1").Key != "" || s.waiting() != 1 {
		t.Fatalf("with the service away the line is %+v and %d jobs wait", v.line("k1"), s.waiting())
	}
	v.set(func() { v.fail = &chatsurfaces.Later{After: 5 * time.Minute} })
	s.settles(10 * time.Minute)
	v.set(func() { v.fail = nil })
	s.settles(4 * time.Minute)
	if n := len(v.texts()); n != 0 {
		t.Errorf("%d messages are posted before the time that the service named", n)
	}
	s.settles(2 * time.Minute)
	if got := v.texts(); len(got) != 1 || v.line("k1").Outcome != chatsurfaces.Answered {
		t.Errorf("then there are %q and the line %+v", got, v.line("k1"))
	}
	v.sends(question("alice", "k2", "why?"))
	v.set(func() { v.fail = errDown })
	s.settles(49 * time.Hour)
	if s.waiting() != 0 {
		t.Error("an envelope waits for more than two days")
	}
	v.set(func() { v.fail = nil })
	s.runs.Refuse(&harnesses.Wait{Why: harnesses.NoBudget, After: 30 * time.Hour})
	v.sends(question("alice", "k3", "why?"))
	s.settles(time.Second)
	s.settles(49 * time.Hour)
	if got := v.texts(); !strings.Contains(got[len(got)-1], "given up") || v.line("k3").Outcome != chatsurfaces.Failed || s.waiting() != 0 {
		t.Errorf("a question that waited for two days leaves %q and the line %+v", got, v.line("k3"))
	}
}

// failsOnce is a provider of harnesses with one run, whose first attempt fails.
type failsOnce struct {
	harnesses.Registry
	mu    sync.Mutex
	rec   *harnesses.Record
	calls int
}

func (x *failsOnce) Get(context.Context, string) (*harnesses.Record, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.rec == nil {
		return nil, harnesses.ErrNotFound
	}
	rec := *x.rec
	return &rec, nil
}

func (x *failsOnce) Dispatch(_ context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	time.Sleep(50 * time.Millisecond) // the follower has looked
	x.mu.Lock()
	defer x.mu.Unlock()
	res := harnesses.Result{Run: t.Run, StoppedBy: harnesses.Failed, Digest: "It read nothing."}
	if x.calls++; x.calls > 1 {
		res = harnesses.Result{Run: t.Run, StoppedBy: harnesses.Done, Answer: &harnesses.Answer{Text: "because"}}
	}
	x.rec = &harnesses.Record{Task: *t, Result: res, Attempt: x.calls}
	return &res, nil
}

func (x *failsOnce) Follow(ctx context.Context, run string, _ int64, _ func(*harnesses.Written) error) (*harnesses.Record, error) {
	for {
		if rec, err := x.Get(ctx, run); err == nil {
			return rec, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

// A run that failed starts again where nobody has heard of it, and the person gets the answer of the attempt
// that gave one.
func TestARunThatFailedAndBeginsAgain(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	runs := &failsOnce{Registry: s.agents.Registry}
	s.agents.Registry = runs
	v.set(func() { v.fail = errDown })
	v.sends(question("alice", "k1", "why?"))
	s.settles(time.Second)
	v.set(func() { v.fail = nil })
	s.settles(10 * time.Minute)
	if got := v.texts(); len(got) != 1 || !strings.Contains(got[0], "because") || runs.calls != 2 {
		t.Errorf("after %d attempts the messages are %q, want the answer of the second", runs.calls, got)
	}
}

// A command whose work is done does not run again because its line could not be written.
func TestALineThatIsNotWritten(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	ran := v.command(chatsurfaces.Command{Verb: "status", Run: func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) { return nil, nil }})
	v.set(func() { v.unlog = errDown })
	v.sends(does(question("alice", "k1", ""), chatsurfaces.Click, "status"))
	s.settles(time.Second)
	v.set(func() { v.unlog = nil })
	s.settles(time.Minute)
	if ran() != 1 || v.logs != 2 || v.line("k1").Outcome != chatsurfaces.Done {
		t.Errorf("the command ran %d times, the line was tried %d times and is %+v", ran(), v.logs, v.line("k1"))
	}
}

// The way back of an envelope is a credential of the chat service for a while, and nobody keeps it.
func TestNobodyKeepsTheWayBack(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	v.set(func() { v.unlog = errDown }) // so that the line comes from kv
	in := question("alice", "k1", "why?")
	in.At.Back = "https://hooks.example/commands/secret-way-back"
	v.sends(in)
	s.settles(time.Second)
	v.set(func() { v.unlog = nil })
	s.settles(time.Minute)
	if got := v.line("k1"); got.Outcome != chatsurfaces.Answered || got.At.Channel == "" || got.At.Back != "" {
		t.Errorf("the line is %+v, want it with no way back", got)
	}
	if n := len(v.texts()); n != 1 || v.posts[0].At.Back != in.At.Back {
		t.Errorf("%d messages are posted, want one that has the way back", n)
	}
}

// A command that fails runs again for some minutes, and then the person hears of it.
func TestACommandThatFails(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	ran := v.command(chatsurfaces.Command{Verb: "status", Run: func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) { return nil, errDown }})
	v.sends(does(question("alice", "k1", ""), chatsurfaces.Click, "status"))
	s.settles(time.Second)
	if len(v.texts()) != 0 || s.waiting() != 1 {
		t.Fatalf("after one failure there are %q", v.texts())
	}
	s.settles(11 * time.Minute)
	if got := v.texts(); ran() != 2 || len(got) != 1 || !strings.Contains(got[0], "[alice] This did not work") || v.line("k1").Outcome != chatsurfaces.Failed || s.waiting() != 0 {
		t.Errorf("then the command ran %d times, and there are %q and %+v", ran(), got, v.line("k1"))
	}
}

// Without routing the questions wait, as without harnesses. A conversation whose pillar left the composition
// goes on with the next one that the surface gives.
func TestQuestionsAskRouting(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	if err := errors.Join(s.routes.Dispose(t.Context()), s.routes.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	v.set(func() { v.thread.Pillar, v.thread.Channel = "gardening", "change" })
	v.sends(question("alice", "k1", "why?"))
	if s.settles(time.Second); s.waiting() != 1 || len(s.agents.questions()) != 0 {
		t.Fatalf("with no routing %d questions wait and %d ran", s.waiting(), len(s.agents.questions()))
	}
	router, routes := routingfake.New()
	router.Compose(map[string]string{"incident": "", "change": ""})
	kerneltest.Mount(s.root, routes)
	s.settles(time.Hour)
	if got := s.agents.questions(); len(got) != 1 || got[0].Pillar != "change" {
		t.Errorf("the questions are %+v, want one for the pillar of the channel", got)
	}
}

// The timeline of an incident says once for each reason that a question on it waits (06-c3-chatops-oncall.md
// section 6). One of no incident is on no timeline.
func TestTheTimelineSaysThatAQuestionWaits(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	key, err := entity.New(entity.Service, "prod", "shop", "cart")
	if err != nil {
		t.Fatal(err)
	}
	in := s.cases.Apply("acme", signals.Placement{Key: key, Fingerprint: "a", Rule: correlator.Open})
	v.set(func() { v.thread.Subject = incidents.Subject(in.ID) })
	s.runs.Refuse(&harnesses.Wait{Why: harnesses.NoBudget, After: time.Hour})
	v.sends(question("alice", "k1", "why?"))
	s.settles(time.Second)
	s.settles(time.Hour)
	s.runs.Refuse(&harnesses.Wait{Why: harnesses.Paused, After: time.Hour})
	s.settles(time.Hour)
	var got []string
	for _, l := range s.cases.Kept("acme")[0].Lines[1:] {
		got = append(got, l.Text)
	}
	if want := []string{"A question of the chat waits: " + string(harnesses.NoBudget), "A question of the chat waits: " + string(harnesses.Paused)}; !slices.Equal(got, want) {
		t.Errorf("the timeline says %q, want %q", got, want)
	}
}

// A pillar that the composition does not have is said, and the question goes nowhere.
func TestAnUnknownPillar(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	in := question("alice", "k1", "why?")
	in.Pillar = "gardening"
	v.sends(in)
	s.settles(time.Second)
	if got := v.texts(); len(got) != 1 || !strings.Contains(got[0], `no agent "gardening"`) || v.thread.Pillar != "" || len(s.agents.questions()) != 0 {
		t.Errorf("the messages are %q and the conversation has the pillar %q", got, v.thread.Pillar)
	}
}

// Where nothing scrubs nothing leaves.
func TestAFailedScrubPostsNothing(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	s.pii.Fail(errDown)
	v.sends(question("alice", "k1", "why?"))
	s.settles(time.Second)
	if len(v.texts()) != 0 || len(v.states) != 0 || s.waiting() != 1 {
		t.Errorf("without a scrub there are %q and the states %v", v.texts(), v.states)
	}
	s.pii.Fail(nil)
	if s.settles(time.Minute); len(v.texts()) != 1 {
		t.Errorf("then there are %q", v.texts())
	}
}

// The tenant that is not active has no chat, whatever the surface says.
func TestATenantThatIsNotActive(t *testing.T) {
	s := newSite(t, nil)
	v := newService(t, s)
	s.tenants.Put(tenants.Record{ID: "acme", Status: "suspended"}, tenants.Limits{})
	in := question("alice", "k1", "why?")
	if err := v.sink().Send(t.Context(), &in); !errors.Is(err, chatsurfaces.ErrDropped) || s.waiting() != 0 {
		t.Errorf("Send for a suspended tenant = %v with %d jobs", err, s.waiting())
	}
	if n := s.count("aiops_chat_dropped_total", "service"); n != 1 {
		t.Errorf("%d drops are counted", n)
	}
}
