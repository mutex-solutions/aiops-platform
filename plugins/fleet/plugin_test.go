// SPDX-License-Identifier: Apache-2.0

package fleet_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

const acme = "acme"

func machine(name string) fleet.EnrolFacts {
	return fleet.EnrolFacts{Kind: fleet.Host, Hostname: name, MachineID: "m-" + name, Token: "bt-1"}
}

// reports is what a host of tier A reports, with more.
func reports(more ...string) map[string]string {
	attrs := map[string]string{"collector.os": "linux", "collector.version": "v1.21.3", "host.arch": "amd64", "host.kernel": "6.8.0", "host.btf": "true", "host.cgroup": "v2"}
	for i := 0; i < len(more); i += 2 {
		attrs[more[i]] = more[i+1]
	}
	return attrs
}

func (s *site) enrol(name string) string {
	s.Helper()
	got, err := s.fleet.Enrol(s.as(acme), machine(name))
	if err != nil {
		s.Fatal(err)
	}
	return got.AgentID
}

func (s *site) poll(id, hash string, more ...string) fleet.Served {
	s.Helper()
	got, err := s.fleet.Serve(s.as(acme), fleet.ServeRequest{AgentID: id, Hash: hash, LocalAttributes: reports(more...)})
	if err != nil {
		s.Fatal(err)
	}
	return got
}

// operations are those that the row runs in fn.
func (s *site) operations(fn func()) []string {
	s.mu.Lock()
	s.ran = nil
	s.mu.Unlock()
	fn()
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ran)
}

func (s *site) agents() map[string]fleet.Agent {
	s.Helper()
	all, err := s.fleet.Agents(s.as(acme), fleet.AgentQuery{Limit: fleet.MaxPage})
	if err != nil {
		s.Fatal(err)
	}
	out := map[string]fleet.Agent{}
	for _, a := range all {
		out[a.ID] = a
	}
	return out
}

func (s *site) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatalf("not in 20 s: %s", what)
		}
	}
}

// features is a features document of one block.
func features(name string, matchers []string, blocks map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"apiVersion": "aiops/v1", "kind": "AgentFeatures", "metadata": map[string]any{"name": name, "matchers": matchers}, "features": blocks})
	return b
}

// templates are self-monitoring and pipe, whose bodies are what the test says, and count.
type templates struct {
	mu    sync.Mutex
	calls int
	body  func(fleettemplates.Values) (string, error)
}

func (p *templates) Body(_ context.Context, v fleettemplates.Values) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.body == nil {
		return "", nil
	}
	return p.body(v)
}

func (p *templates) set(body func(fleettemplates.Values) (string, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.body, p.calls = body, 0
}

func (p *templates) count() int { p.mu.Lock(); defer p.mu.Unlock(); return p.calls }

type nothing struct{}

func (nothing) Body(context.Context, fleettemplates.Values) (string, error) { return "", nil }

// rows are the rows of the two, with pipe under the digest, so another digest is another set.
func (p *templates) rows(digest string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/templates", Inject: []kernel.Dep{kernel.Need(fleettemplates.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			reg := fleettemplates.Key.Of(c)
			return errors.Join(reg.Register(c, fleettemplates.Spec{Name: fleettemplates.SelfMonitoring, Floor: fleettemplates.TierC, Digest: "1"}, nothing{}),
				reg.Register(c, fleettemplates.Spec{Name: "pipe", Feature: "pipe", Floor: fleettemplates.TierC, Digest: digest, Default: true,
					Fields: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string","default":"none"}}}`)}, p))
		}})
}

// TestAPollIsOneReadAndACompare: a poll that changes nothing is the write of the heartbeat, which
// returns the row of the agent, and one read, and composes nothing (00-decisions.md section 2.1
// row 6). The poll before it that found the content by its key composed nothing either.
func TestAPollIsOneReadAndACompare(t *testing.T) {
	p := &templates{}
	s := newSite(t, p.rows("1"))
	one, two := s.enrol("one"), s.enrol("two")
	had := s.poll(one, "")
	if n := p.count(); n != 1 {
		t.Errorf("the first poll called the template %d times", n)
	}
	for _, id := range []string{two, one} {
		if got := s.poll(id, ""); got != had {
			t.Errorf("the poll of %s = %+v", id, got)
		}
		if got, want := s.operations(func() { s.poll(id, had.Hash) }), []string{"beat", "list_enabled"}; !slices.Equal(got, want) {
			t.Errorf("a poll that changes nothing runs %q, want %q", got, want)
		}
	}
	if n := p.count(); n != 1 {
		t.Errorf("agents of one input called the template %d times", n)
	}
}

// TestAComposeFailureKeepsWhatTheAgentRuns: whatever keeps a new set of templates from composing,
// an agent that runs is told that nothing changed, one that starts gets what it was served last,
// byte for byte, and the tenant hears of it once. It gets the new content once there is one.
func TestAComposeFailureKeepsWhatTheAgentRuns(t *testing.T) {
	text := func(text string) func(fleettemplates.Values) (string, error) {
		return func(fleettemplates.Values) (string, error) { return text, nil }
	}
	for name, broken := range map[string]func(fleettemplates.Values) (string, error){
		"a body that does not parse": text("}"),
		"a template that fails":      func(fleettemplates.Values) (string, error) { return "", errors.New("no body") },
		"a template that panics":     func(fleettemplates.Values) (string, error) { panic("no body") },
	} {
		t.Run(name, func(t *testing.T) {
			p := &templates{body: text("a = 1")}
			s := newSite(t)
			s.templates()
			row := s.root.Plugin(p.rows("1"), nil)
			if err := row.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
			id := s.enrol("one")
			had := s.poll(id, "")
			replace := func(digest string, body func(fleettemplates.Values) (string, error)) {
				t.Helper()
				if err := errors.Join(row.Dispose(t.Context()), row.Await(t.Context())); err != nil {
					t.Fatal(err)
				}
				p.set(body)
				row = s.root.Plugin(p.rows(digest), nil)
				if err := row.Await(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			replace("2", broken)
			before := len(s.said(acme))
			for range 5 {
				if got := s.poll(id, had.Hash); !got.NotModified || got.Hash != had.Hash || got.Content != "" {
					t.Errorf("a poll = %+v, want not modified", got)
				}
				if got := s.poll(id, ""); got != had {
					t.Errorf("a poll after a start = %+v, want what it ran", got)
				}
			}
			said := s.said(acme)[before:]
			if len(said) != 1 || said[0].Topic != fleet.Withheld || said[0].Object != id || said[0].Detail["error"] == "" {
				t.Errorf("the events are %+v, want one", said)
			}
			if a := s.agents()[id]; a.Withheld == "" || a.ServedHash != had.Hash || a.Inactive {
				t.Errorf("the inventory holds %+v", a)
			}
			if _, err := s.fleet.PutPipeline(s.as(acme), fleet.Pipeline{Document: features("all", nil, map[string]any{"pipe": map[string]any{"text": "x"}})}, false); !errors.Is(err, fleet.ErrRefused) {
				t.Errorf("a revision meanwhile = %v, want ErrRefused", err)
			}
			replace("3", text("a = 2"))
			if got := s.poll(id, had.Hash); got.NotModified || !strings.Contains(got.Content, "a = 2") {
				t.Errorf("once it composes the agent gets %+v", got)
			}
			if a := s.agents()[id]; a.Withheld != "" {
				t.Errorf("the inventory still holds %q", a.Withheld)
			}
		})
	}
}

// TestARevisionComposesForEveryAgentInUse: a document that composes for one agent and not for
// another is refused, and names where; with that agent gone it is published. What the check made
// is what the agents are then served. An agent on a system that nothing composes for holds up no
// revision.
func TestARevisionComposesForEveryAgentInUse(t *testing.T) {
	p := &templates{}
	s := newSite(t, p.rows("1"))
	high, low, odd := s.enrol("high"), s.enrol("low"), s.enrol("odd")
	s.enrol("never polled")
	s.poll(high, "")
	s.poll(low, "", "host.kernel", "3.10.0")
	s.poll(odd, "", "collector.os", "plan9")
	p.set(func(v fleettemplates.Values) (string, error) {
		if v.Tier == fleettemplates.TierC && v.Fields["text"] == `"new"` {
			return "}", nil
		}
		return "text = " + v.Fields["text"], nil
	})
	doc := features("all", nil, map[string]any{"pipe": map[string]any{"text": "new"}})
	put := func(doc []byte, only bool) (fleet.Revision, error) {
		return s.fleet.PutPipeline(s.as(acme), fleet.Pipeline{Document: doc}, only)
	}
	if _, err := put(doc, false); !errors.Is(err, fleet.ErrRefused) || !strings.Contains(err.Error(), "tier C") {
		t.Fatalf("a document that fails on tier C = %v, want ErrRefused that names it", err)
	}
	if n := s.held(acme, "SELECT count(*)::text FROM pipeline_revision"); !slices.Equal(n, []string{"0"}) {
		t.Errorf("a refused revision left %s rows", n)
	}
	if r, err := put(features("tier-a", []string{`host.kernel="6.8.0"`}, map[string]any{"pipe": map[string]any{"text": "new"}}), true); err != nil || r.Parsed != 2 {
		t.Errorf("a document that selects the other agent alone = %+v, %v; want it and the reference composed", r, err)
	}
	if err := s.fleet.Revoke(s.as(acme), low); err != nil {
		t.Fatal(err)
	}
	if _, err := put(doc, false); err != nil {
		t.Fatalf("with the agent of tier C revoked: %v", err)
	}
	n := p.count()
	if got := s.poll(high, ""); !strings.Contains(got.Content, `text = "new"`) || p.count() != n {
		t.Errorf("the agent gets %+v, with %d more calls of the template", got, p.count()-n)
	}
	if got := s.held(acme, "SELECT concat_ws(' ', id, kind, matchers, priority, enabled, current_revision) FROM pipeline"); !slices.Equal(got, []string{"all features [] 0 t 1"}) {
		t.Errorf("the pipeline is %q", got)
	}
}

// TestTooManyPipelinesAreRefused: each poll reads the enabled ones, so they have a bound, and a
// disabled one does not count.
func TestTooManyPipelinesAreRefused(t *testing.T) {
	p := &templates{}
	s := newSite(t, p.rows("1"))
	put := func(name string, disabled bool) error {
		_, err := s.fleet.PutPipeline(s.as(acme), fleet.Pipeline{Document: features(name, nil, nil), Disabled: disabled}, false)
		return err
	}
	for i := range fleet.MaxPipelines {
		if err := put(fmt.Sprintf("p%03d", i), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := put("more", false); !errors.Is(err, fleet.ErrInvalid) {
		t.Errorf("one more = %v, want ErrInvalid", err)
	}
	if err := errors.Join(put("more", true), put("p000", true), put("more", false)); err != nil {
		t.Errorf("in the place of a disabled one: %v", err)
	}
	if all, err := s.fleet.Pipelines(s.as(acme)); err != nil || len(all) != fleet.MaxPipelines+1 {
		t.Errorf("%d pipelines, %v", len(all), err)
	}
}

// TestEnrolmentsAtOnceMatch: the installs of one host that run at once end with one agent.
func TestEnrolmentsAtOnceMatch(t *testing.T) {
	s := newSite(t)
	s.slow = "match_agents" // so those that do not wait for each other all find nothing
	var wg sync.WaitGroup
	ids := make([]string, 16)
	for i := range ids {
		wg.Go(func() {
			got, err := s.fleet.Enrol(s.as(acme), machine("one"))
			if err != nil {
				t.Error(err)
			}
			ids[i] = got.AgentID
		})
	}
	wg.Wait()
	if len(slices.Compact(ids)) != 1 || len(s.agents()) != 1 {
		t.Errorf("16 enrolments of one host gave %q", ids)
	}
}

// TestWhatSomebodyDidIsInTheChain: an enrolment, a revocation, a revision and a removal are
// records of the tenant, and what an agent reports is none.
func TestWhatSomebodyDidIsInTheChain(t *testing.T) {
	p := &templates{}
	s := newSite(t, p.rows("1"))
	id, cut := s.enrol("one"), s.enrol("cut")
	got := s.poll(id, "")
	if _, err := s.fleet.Serve(s.as(acme), fleet.ServeRequest{AgentID: id, Hash: got.Hash, LocalAttributes: reports(), Status: &fleet.ConfigStatus{State: fleet.ConfigApplied}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.fleet.PutPipeline(s.as(acme), fleet.Pipeline{Document: features("all", nil, nil)}, false); err != nil {
		t.Fatal(err)
	}
	s.clock.Advance(25 * time.Hour)
	if _, err := s.fleet.Sweep(s.as(acme), fleet.Probe{HasClient: func(context.Context, string) (bool, error) { return false, nil }}); err != nil {
		t.Fatal(err)
	}
	if err := s.fleet.Revoke(s.as(acme), id); err != nil {
		t.Fatal(err)
	}
	page, err := s.chain.Export(s.as(acme), 0, audit.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	var records []string
	for _, e := range page.Events {
		records = append(records, e.Action+" "+e.Object)
	}
	if want := []string{fleet.Enrolled + " " + id, fleet.Enrolled + " " + cut, fleet.RevisionMade + " all", fleet.Removed + " " + cut, fleet.Revoked + " " + id}; !slices.Equal(records, want) {
		t.Errorf("the chain holds %q, want %q", records, want)
	}
}

// TestTheHistoryOfAnAgentIsBounded: an agent that loads another configuration at each poll keeps
// the newest ones.
func TestTheHistoryOfAnAgentIsBounded(t *testing.T) {
	s := newSite(t)
	id := s.enrol("one")
	for i := range 25 {
		s.clock.Advance(time.Minute)
		if _, err := s.fleet.Serve(s.as(acme), fleet.ServeRequest{AgentID: id, LocalAttributes: reports(), EffectiveConfig: fmt.Append(nil, i)}); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := s.fleet.EffectiveConfigs(s.as(acme), id, 100)
	if err != nil || len(kept) != 20 || string(kept[0].Body) != "24" || string(kept[19].Body) != "5" {
		t.Errorf("%d are kept, %v", len(kept), err)
	}
	if n := s.held(acme, "SELECT count(*)::text FROM effective_config"); !slices.Equal(n, []string{"20"}) {
		t.Errorf("the table holds %s", n)
	}
}

// TestWhatIsHeldIsBounded: in an outage the status of 10,000 agents waits, and what does not fit
// is counted. An agent that is held already is held again with what it says last, and none of it
// is an error to its caller.
func TestWhatIsHeldIsBounded(t *testing.T) {
	s := newSite(t)
	id := s.enrol("one")
	s.broken.Store(true)
	const agents = 10_003
	register := func(id, name string) {
		if err := s.fleet.Started(s.as(acme), id, name, reports()); err != nil {
			t.Fatal(err)
		}
	}
	register(id, "first")
	for i := range agents - 1 {
		register(fmt.Sprint("acme.", i), "x")
	}
	register(id, "last")
	dropped := func() (n float64) {
		for _, m := range s.metrics.Series() {
			if m.Name == "aiops_fleet_status_dropped_total" {
				n += m.Value
			}
		}
		return n
	}
	if got := dropped(); got != agents-10_000 {
		t.Errorf("%v are counted as dropped, want 3", got)
	}
	if err := s.fleet.Stopped(s.as(acme), id); err != nil {
		t.Fatal(err)
	}
	s.broken.Store(false)
	s.until("the registration that was held", func() bool { return s.agents()[id].Name == "last" })
	if a := s.agents()[id]; a.Inactive || a.LocalAttributes["host.arch"] != "amd64" {
		t.Errorf("the stop behind it took it back: %+v", a)
	}
	if got := s.held(acme, "SELECT stopped::text FROM agent_status"); !slices.Equal(got, []string{"true"}) {
		t.Errorf("the stop is %q", got)
	}
}

// TestANewerPollStands: what was held in an outage is older than a poll behind it, so of a
// registration the name alone is then written.
func TestANewerPollStands(t *testing.T) {
	s := newSite(t)
	id := s.enrol("one")
	s.broken.Store(true)
	if err := s.fleet.Started(s.as(acme), id, "renamed", reports("env", "old")); err != nil {
		t.Fatal(err)
	}
	s.clock.Advance(time.Minute)
	// The poll goes past the outage, as one does that comes between its end and the next try.
	s.exec(acme, "UPDATE agent_status SET last_seen = $1, local_attributes = '{\"env\":\"new\"}'", s.clock.Now())
	s.broken.Store(false)
	s.until("the name that was held", func() bool { return s.agents()[id].Name == "renamed" })
	if a := s.agents()[id]; a.LocalAttributes["env"] != "new" || !a.LastSeen.Equal(s.clock.Now()) {
		t.Errorf("what was held took the newer poll back: %+v", a)
	}
}

// TestASweepSeesWhatHappensMeanwhile: an agent that polls while the sweep asks for its telemetry
// did not fall silent, and an enrolment that matches an agent while the sweep asks for its client
// keeps it.
func TestASweepSeesWhatHappensMeanwhile(t *testing.T) {
	s := newSite(t)
	quiet, cut := s.enrol("quiet"), s.enrol("cut")
	s.poll(quiet, "")
	s.clock.Advance(25 * time.Hour)
	before := len(s.said(acme))
	got, err := s.fleet.Sweep(s.as(acme), fleet.Probe{
		Arriving:  func(context.Context, string) (bool, error) { s.poll(quiet, ""); return true, nil },
		HasClient: func(context.Context, string) (bool, error) { return false, enrolAgain(s, cut) },
	})
	if err != nil || got.Lapsed+got.Deaf+got.Removed != 0 {
		t.Errorf("Sweep = %+v, %v; want nothing", got, err)
	}
	if all := s.agents(); all[cut].ID == "" || all[quiet].Inactive {
		t.Errorf("the inventory holds %+v", all)
	}
	if said := s.said(acme)[before:]; len(said) != 1 || said[0].Topic != fleet.Enrolled {
		t.Errorf("the events are %+v, want that of the enrolment", said)
	}
}

// TestASweepKeepsTheCompositionsInUse: a composition goes once no agent has it and an hour has
// passed, and those of agents that are silent, but not revoked, stay.
func TestASweepKeepsTheCompositionsInUse(t *testing.T) {
	p := &templates{}
	s := newSite(t, p.rows("1"))
	stays, moves, ends := s.enrol("stays"), s.enrol("moves"), s.enrol("ends")
	s.poll(stays, "")
	s.poll(moves, "", "host.arch", "arm64")
	s.poll(moves, "")
	s.poll(ends, "", "host.arch", "riscv64")
	if err := s.fleet.Revoke(s.as(acme), ends); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		after      time.Duration
		gone, left int
	}{{59 * time.Minute, 0, 3}, {2 * time.Minute, 2, 1}, {48 * time.Hour, 0, 1}} {
		s.clock.Advance(step.after)
		if got, err := s.fleet.Sweep(s.as(acme), fleet.Probe{}); err != nil || got.Compositions != step.gone {
			t.Errorf("Sweep = %+v, %v; want %d compositions removed", got, err, step.gone)
		}
		if n := s.held(acme, "SELECT count(*)::text FROM served_config"); !slices.Equal(n, []string{fmt.Sprint(step.left)}) {
			t.Errorf("%s compositions are left, want %d", n, step.left)
		}
	}
}

func enrolAgain(s *site, want string) error {
	if got := s.enrol("cut"); got != want {
		return fmt.Errorf("the enrolment gave %s", got)
	}
	return s.fleet.Confirm(s.as(acme), want, machine("cut"))
}

// TestSweepsAtOnceSayATransitionOnce: of sweeps that run at once each transition has one event.
func TestSweepsAtOnceSayATransitionOnce(t *testing.T) {
	s := newSite(t)
	for i := range 10 {
		s.poll(s.enrol(fmt.Sprint("host-", i)), "")
	}
	s.clock.Advance(time.Hour)
	s.slow = "list_in_state" // of those that were never judged, so each has its list before the first judges
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := s.fleet.Sweep(s.as(acme), fleet.Probe{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	n := map[string]int{}
	for _, e := range s.said(acme) {
		if e.Topic == fleet.Lapsed {
			n[e.Object]++
		}
	}
	if len(n) != 10 || slices.Max(slices.Collect(maps.Values(n))) != 1 {
		t.Errorf("the agents fell silent %v times", n)
	}
}
