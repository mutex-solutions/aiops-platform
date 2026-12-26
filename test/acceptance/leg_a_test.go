// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
)

// The people of the script. The operator asks for a change and has no vote on it, and the approver is
// somebody else.
const (
	admin    = "amy"
	operator = "ann"
	approver = "bob"
)

// The two things that break.
const (
	workload = "workload"
	host     = "host"
)

// estate is what the script cannot do by the interfaces of the site: what happens on the machines and in the
// cluster, and what is seen at the far end of what the site sends. A replay does it from fixtures and sees
// everything. On a site that is up some of it is done and seen by a person: seen is false then, and the record
// of the run names what that person has to confirm.
type estate interface {
	// ctl runs aiopsctl as the person, and ask makes a request of the public API as the person.
	ctl(t *testing.T, who string, args ...string) (string, error)
	ask(t *testing.T, who, route, body string) (int, string)
	// joins has a host and a cluster join the fleet by their installers, and returns the ids of the agents and
	// when that began, the zero time where they were there before.
	joins(t *testing.T) (host, cluster string, began time.Time)
	// sends reports whether each of the four signals of the host is where the dashboards read it, by signal.
	sends(t *testing.T, host string) map[string]bool
	// broken is the entity that breaks and heals.
	broken(what string) string
	// deploys changes the workload, breaks has the shipped rules fire on what until heals ends it, and scans
	// has the two scanners tell what they found.
	deploys(t *testing.T)
	breaks(t *testing.T, what string)
	heals(t *testing.T, what string)
	scans(t *testing.T)
	// told are the notices of an incident that left the site, and marked the texts on the graphs that name it.
	told(t *testing.T, incident string) (kinds []notice, seen bool)
	marked(t *testing.T, incident string) (texts []string, seen bool)
	// first is the first message of the investigation of an incident on the entity.
	first(t *testing.T, on string) (text string, seen bool)
	// written is how many writes reached the cluster, and read how many reads came after the last of them.
	written(t *testing.T) (writes, read int, seen bool)
	// shows runs a query of a dashboard as the dashboards do.
	shows(t *testing.T, query string) (rows []string, seen bool)
	// measured are the latencies of the ingest for the alerts of an incident, none where nobody sees them.
	measured(t *testing.T, incident string) map[string][]time.Duration
	// within is how long a step may take here, for one that takes d in a replay.
	within(d time.Duration) time.Duration
}

type notice struct {
	kind, title, body string
	at                time.Time
}

// leg is one run of the script.
type leg struct {
	*testing.T
	estate
	name   string // the leg, for the record, "" for A
	m      *ProviderMap
	where  string // the profile, for the record
	strict bool   // the model is a recording, whose answer is known

	host   string                     // the id of its agent
	took   map[string][]time.Duration // the latencies of the hot path
	person []string                   // what nobody but a person saw
	passed []string                   // the parts of the script
}

// envelope is the hot path (docs/architecture/03-c3-kernel.md section 6): the quantile of each latency and
// its target. An approval waits for a person and a write for the cluster, so both are measured with no target.
var envelope = []struct {
	name     string
	quantile float64
	target   time.Duration
}{
	{"webhook ack", 0.99, 250 * time.Millisecond},
	{"ack to incident", 0.99, 2 * time.Second},
	{"first notification", 0.95, 5 * time.Second},
	{"investigation", 0.5, 3 * time.Minute},
	{"approval", 0.5, 0},
	{"apply", 0.5, 0},
	{"verification, cleared", 0.5, 0},
}

// quantile is the nearest rank of the sample, so that of few values the high ones are the largest.
func quantile(q float64, of []time.Duration) time.Duration {
	of = slices.Sorted(slices.Values(of))
	return of[max(int(math.Ceil(q*float64(len(of))))-1, 0)]
}

// part runs one part of the script. What follows needs it, so the first one that fails ends the run.
func (x *leg) part(name string, do func(t *testing.T)) {
	x.Helper()
	if !x.Run(name, do) {
		x.FailNow()
	}
	x.passed = append(x.passed, name)
}

// byHand notes what this run did not see.
func (x *leg) byHand(what string) {
	if !slices.Contains(x.person, what) {
		x.person = append(x.person, what)
	}
}

// must is ctl for a command that has to do what it is asked.
func (x *leg) must(t *testing.T, who string, args ...string) string {
	t.Helper()
	out, err := x.ctl(t, who, args...)
	if err != nil {
		t.Fatalf("aiopsctl %s, as %s: %v", strings.Join(args, " "), who, err)
	}
	return out
}

// get reads the answer of a route into to.
func (x *leg) get(t *testing.T, who, route string, to any) {
	t.Helper()
	code, text := x.ask(t, who, "GET "+route, "")
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", route, code, text)
	}
	if err := json.Unmarshal([]byte(text), to); err != nil {
		t.Fatalf("GET %s answers %s: %v", route, text, err)
	}
}

// await waits for ok, which returns what it saw instead.
func (x *leg) await(t *testing.T, what string, d time.Duration, ok func() (bool, any)) {
	t.Helper()
	for end := time.Now().Add(x.within(d)); ; time.Sleep(100 * time.Millisecond) {
		is, saw := ok()
		if is {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("not in %s: %s; last seen: %v", x.within(d), what, saw)
		}
	}
}

// on returns the open incidents on the entity.
func (x *leg) on(t *testing.T, entity string) (out []incidents.Record) {
	t.Helper()
	var page struct{ Incidents []incidents.Record }
	x.get(t, operator, "/v1/incidents?open=true&limit=1000", &page)
	for _, r := range page.Incidents {
		if r.Key.String() == entity {
			out = append(out, r)
		}
	}
	return out
}

func (x *leg) incident(t *testing.T, id string) (r incidents.Record) {
	t.Helper()
	x.get(t, operator, "/v1/incidents/"+id, &r)
	return r
}

func (x *leg) timeline(t *testing.T, id string) []incidents.Entry {
	t.Helper()
	var page struct{ Entries []incidents.Entry }
	x.get(t, operator, "/v1/incidents/"+id+"/timeline", &page)
	return page.Entries
}

func texts(entries []incidents.Entry) (out []string) {
	for _, e := range entries {
		out = append(out, e.Kind+": "+e.Text)
	}
	return out
}

// legA is the script of leg A.
func legA(x *leg) {
	if x.m.Rows[OnCall] != "" || x.m.Rows[Chat] != "" {
		x.Fatalf("the map %s binds an on-call provider or a chat surface: the script of 0.1.0 is that of a site with neither (ADR-055)", x.m.Name)
	}
	x.took = map[string][]time.Duration{}
	defer x.record()

	x.part("step 1, a host and a cluster join the fleet and four signals show", x.joinsTheFleet)
	x.deploys(x.T)

	var one incidents.Record
	x.part("step 2, a burst on the workload is one incident and nobody is bound to be paged", func(t *testing.T) { one = x.opens(t, workload) })
	x.part("step 3, the analysis cites the last deployment and the logs", func(t *testing.T) { x.explains(t, workload, one.ID) })
	var repair string
	x.part("step 4, a restart that a second person approves repairs it", func(t *testing.T) { repair = x.repairs(t, one.ID) })
	var control string
	x.part("step 5, the score answers from two scanners and a failed control is an incident", func(t *testing.T) { control = x.scores(t) })

	var two incidents.Record
	x.part("host leg, step 2", func(t *testing.T) { two = x.opens(t, host) })
	x.part("host leg, step 3", func(t *testing.T) { x.explains(t, host, two.ID) })
	x.part("host leg, no action is offered", func(t *testing.T) { x.offersNothing(t, two) })
	x.heals(x.T, host)
	x.part("step 6, the loop is in the dashboards and in the audit chain", func(t *testing.T) { x.leavesATrace(t, one.ID, two.ID, repair, control) })
	x.part("the latencies of the hot path", x.keepsTheEnvelope)
}

// joinsTheFleet is step 1: both are in the inventory within two minutes, and the four signals of the host
// are where the dashboards of the tenant read them.
func (x *leg) joinsTheFleet(t *testing.T) {
	id, cluster, began := x.joins(t)
	x.host = id
	listed := ""
	// The agent of a host polls for its configuration, by which it is active. The collectors of a cluster have
	// theirs from the chart and poll for none (ADR-005 decision 7), so a cluster is there once it has enrolled.
	for _, a := range [][3]string{{id, "host", ` +active\b`}, {cluster, "cluster", ""}} {
		row := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(a[0]) + ` .* ` + a[1] + a[2])
		x.await(t, "the "+a[1]+" in the inventory", 2*time.Minute, func() (bool, any) {
			listed = x.must(t, operator, "agent", "list")
			return row.MatchString(listed), listed
		})
	}
	if d := time.Since(began); began.IsZero() {
		x.byHand("the host and the cluster were in the inventory within two minutes")
	} else if x.took["inventory"] = append(x.took["inventory"], d); d > 2*time.Minute {
		t.Errorf("both are in the inventory after %s, want two minutes at the most", d)
	}
	var signals map[string]bool
	x.await(t, "the four signals of the host", 3*time.Minute, func() (bool, any) {
		signals = x.sends(t, id)
		return !slices.ContainsFunc(Signals(), func(s string) bool { return !signals[s] }), signals
	})
	x.byHand("the four signals on the pages of the dashboards: the script reads them where those pages do, and opens none")
	t.Logf("the inventory:\n%s", listed)
}

// opens is step 2 on what breaks: the burst is one incident on the entity, which the API and aiopsctl show;
// with no provider bound the incident says so once, and the notice of it reaches the receiver.
func (x *leg) opens(t *testing.T, what string) incidents.Record {
	on := x.broken(what)
	if n := len(x.on(t, on)); n != 0 {
		t.Fatalf("%d incidents are open on %s before anything breaks", n, on)
	}
	x.breaks(t, what)
	var r incidents.Record
	x.await(t, "the incident on "+on, time.Minute, func() (bool, any) {
		all := x.on(t, on)
		if len(all) > 0 {
			r = x.incident(t, all[0].ID)
		}
		return len(all) > 0, all
	})
	for _, a := range r.Members {
		if a.RuleID == "" {
			t.Errorf("the alert %s is of no rule of the release", a.Name)
		}
	}
	x.await(t, "the line that nobody is paged", time.Minute, func() (bool, any) {
		lines := texts(x.timeline(t, r.ID))
		return slices.Contains(lines, incidents.KindNote+": "+oncallproviders.SaysNoProvider), lines
	})
	if n := strings.Count(strings.Join(texts(x.timeline(t, r.ID)), "\n"), oncallproviders.SaysNoProvider); n != 1 {
		t.Errorf("the timeline says %d times that nobody is paged, want once", n)
	}
	var state struct{ Providers []string }
	if x.get(t, operator, "/v1/oncall", &state); len(state.Providers) != 0 {
		t.Errorf("the site has the on-call providers %q, and the map binds none", state.Providers)
	}
	if code, text := x.ask(t, operator, "POST /v1/incidents/"+r.ID+"/ack", ""); code != http.StatusNotFound || !strings.Contains(text, "no page is open") {
		t.Errorf("an acknowledgement where nobody is paged is answered %d %s", code, text)
	}
	if all := x.on(t, on); len(all) != 1 {
		t.Errorf("the burst made %d incidents on %s, want one", len(all), on)
	}
	for _, args := range [][]string{{"incident", "list"}, {"incident", "show", r.ID}} {
		if out := x.must(t, operator, args...); !strings.Contains(out, r.ID) || !strings.Contains(out, on) {
			t.Errorf("aiopsctl %s does not show the incident on %s:\n%s", strings.Join(args, " "), on, out)
		}
	}
	// The opening leaves first, whatever joins as soon as the incident is open. Where the pace of the target holds
	// it back, a digest has it with what came since.
	var got []notice
	x.await(t, "the notice that the incident opened", 5*time.Minute, func() (bool, any) {
		var seen bool
		if got, seen = x.told(t, r.ID); !seen {
			x.byHand("the notice that the incident on " + on + " opened reached its receiver")
			return true, nil
		}
		return len(got) > 0, got
	})
	if len(got) > 0 && got[0].kind != incidents.TopicOpened && !strings.Contains(got[0].body, "The priority is that of: ") {
		t.Errorf("the first notice of the incident on %s is %+v, want its opening", on, got[0])
	}
	if len(got) > 0 {
		x.took["first notification"] = append(x.took["first notification"], got[0].at.Sub(r.Opened))
	}
	for name, of := range x.measured(t, r.ID) {
		x.took[name] = append(x.took[name], of...)
	}
	return r
}

// explains is step 3: the harness of the pillar writes the analysis, on evidence that the bound logs tool
// read. That of the workload names the last deployment, which the kernel had put before it, and that of the
// host a line of the change evidence of the host, which the kernel says it did not read.
func (x *leg) explains(t *testing.T, what, id string) {
	on := x.broken(what)
	var run incidents.Run
	x.await(t, "the analysis", 3*time.Minute, func() (bool, any) {
		r := x.incident(t, id)
		if len(r.Runs) > 0 {
			run = r.Runs[len(r.Runs)-1] // the one that started by itself
		}
		return run.Over(), fmt.Sprintf("%+v, %q", r.Runs, texts(x.timeline(t, id)))
	})
	x.took["investigation"] = append(x.took["investigation"], run.Ended.Sub(run.Asked))
	if run.Harness != x.m.Rows[Harness] || run.Instead != "" || run.By != "" {
		t.Errorf("the harness %q did the investigation, in the place of %q and for %q; want %s, by itself", run.Harness, run.Instead, run.By, x.m.Rows[Harness])
	}
	var rca incidents.RCA
	if err := json.Unmarshal(run.RCA, &rca); err != nil && x.strict {
		t.Fatalf("the answer has no analysis: %v: %+v", err, run)
	}
	// With a model that nobody knows the run has to end as it should, and what it says has no threshold: it is
	// in the record.
	fails := t.Errorf
	if !x.strict {
		fails = func(f string, a ...any) { t.Helper(); x.byHand(on + ": " + fmt.Sprintf(f, a...)) }
		t.Logf("the analysis of %s: %s", on, run.RCA)
	}
	if run.State != incidents.RunComplete || run.StoppedBy != string(harnesses.Done) || run.Contract != incidents.RCAv1 || len(run.Flags) != 0 {
		fails("the run ends as %s by %s with the contract %q and the flags %q", run.State, run.StoppedBy, run.Contract, run.Flags)
	}
	if rca.Reference.String() != on {
		fails("the analysis is of %q", rca.Reference)
	}
	logs := slices.IndexFunc(rca.Evidence, func(e incidents.Evidence) bool { return e.Found && e.Tool == x.m.Rows[Logs] })
	if logs < 0 {
		fails("the analysis cites nothing that %s read: %+v", x.m.Rows[Logs], rca.Evidence)
	}
	first, seen := x.first(t, on)
	switch what {
	case workload:
		if rca.SuspectChangeID == "" || !rca.SuspectListed {
			fails("the analysis names the change %q, in the list that it was given: %t", rca.SuspectChangeID, rca.SuspectListed)
		}
		if seen && !strings.Contains(first, rca.SuspectChangeID+": same key") {
			t.Errorf("the first message does not list the change %s on the key of the incident:\n%s", rca.SuspectChangeID, first)
		}
	case host:
		if logs >= 0 && !strings.Contains(rca.Evidence[logs].Query, `evidence="change"`) {
			fails("the analysis cites the logs, and not the change evidence of the host: %q", rca.Evidence[logs].Query)
		}
		// Any of the first alerts may name another runbook, but the one of the host stands first.
		if seen && (!strings.Contains(first, "\nthe kernel did not read host change evidence") || !strings.Contains(first, "\nhost runbook: ")) {
			t.Errorf("the first message does not say what the kernel did not read, or names no host runbook:\n%s", first)
		}
	}
	if !seen {
		x.byHand("the first message of the investigation of " + on)
	}
	if out := x.must(t, operator, "incident", "show", id); rca.Summary != "" && !strings.Contains(strings.Join(strings.Fields(out), " "), rca.Summary) {
		t.Errorf("aiopsctl incident show does not have the analysis:\n%s", out)
	}
	x.await(t, "the analysis on the graphs", time.Minute, func() (bool, any) {
		marks, seen := x.marked(t, id)
		if !seen {
			x.byHand("the analysis of " + on + " is an annotation on the dashboards")
			return true, nil
		}
		return slices.ContainsFunc(marks, func(m string) bool { return strings.Contains(m, rca.Summary) }), marks
	})
}

// change is what the script reads of a change.
type change struct {
	ID, State, Reason, Verdict, Digest, Requester string
	Tier                                          int
	Receipt                                       *struct{ Ref string }
	Created, Updated                              time.Time
}

const restart = "rollout-restart"

// repairs is step 4: the incident offers the restart, by its notice; the operator asks for the restart, which is of the tier L1 and which the ledger keeps;
// nothing is written until somebody else approves; then the action is applied once under a lease, the two checks
// verify it, and the incident ends when the alert clears. It returns the id of the change that repaired it.
//
// The ledger asks the cheaper check first, and an alert that cleared gives the verdict with no read of the
// cluster (docs/architecture/05-c3-pillars.md section 5.6). So a replay restarts twice. The alert outlives the
// first one, and only the check that reads the write back tells that verdict from a write that did not take.
func (x *leg) repairs(t *testing.T, id string) string {
	// The notice of the analysis offers the restart, where nobody has asked for it yet.
	offer := "aiopsctl change request " + restart + " --target " + x.broken(workload)
	x.await(t, "the offer of the restart", 5*time.Minute, func() (bool, any) {
		got, seen := x.told(t, id)
		if !seen {
			x.byHand("a notice of the incident offered the restart, as a button or as the command " + offer)
		}
		return !seen || slices.ContainsFunc(got, func(n notice) bool { return strings.Contains(n.body, offer) }), got
	})
	if x.strict {
		c := x.restarts(t, "still_present", func() {})
		if _, read, _ := x.written(t); read == 0 {
			t.Error("nobody read the write back")
		}
		x.await(t, "the incident open again after the change "+c.ID+", which did not help", time.Minute, func() (bool, any) {
			r := x.incident(t, id)
			return r.State == incidents.Open && r.Firing > 0, r
		})
	}
	c := x.restarts(t, "cleared", func() { x.heals(t, workload) })
	var r incidents.Record
	x.await(t, "the end of the incident", 2*time.Minute, func() (bool, any) {
		r = x.incident(t, id)
		return r.State.Ended(), r
	})
	if r.State != incidents.Resolved || r.Firing != 0 {
		t.Errorf("the incident ends as %s, with %d alerts that fire", r.State, r.Firing)
	}
	// After the first notice of an incident the next ones wait for the end of their window, two minutes by
	// default, and leave together.
	x.await(t, "the notice of the end", 5*time.Minute, func() (bool, any) {
		got, seen := x.told(t, id)
		return !seen || slices.ContainsFunc(got, func(n notice) bool { return strings.Contains(n.title+"\n"+n.body, "Resolved: "+r.Title) }), got
	})
	return c.ID
}

// restarts asks for the restart of the workload, has it approved, and waits for the verdict. after is what
// happens once it is applied.
func (x *leg) restarts(t *testing.T, verdict string, after func()) change {
	t.Helper()
	target := x.broken(workload)
	made := strings.TrimSpace(x.must(t, operator, "change", "request", restart, "--target", target))
	var c change
	now := func() change { c = change{}; x.get(t, operator, "/v1/changes/"+made, &c); return c }
	if now(); c.State != "pending_approval" || c.Tier != 1 {
		t.Fatalf("the change that was asked for is %+v, want one of the tier 1 that waits for its approval", c)
	}
	before, _, seen := x.written(t)
	type ticket struct {
		ID, Digest, Requester string
		Tier                  int
	}
	var open struct{ Approvals []ticket }
	x.get(t, approver, "/v1/approvals?state=open", &open)
	i := slices.IndexFunc(open.Approvals, func(a ticket) bool { return a.Digest == c.Digest })
	if i < 0 || open.Approvals[i].Tier != 1 || open.Approvals[i].Requester != c.Requester {
		t.Fatalf("what waits for an approval is %+v, want the plan %s that %s asked for", open.Approvals, c.Digest, c.Requester)
	}
	id := open.Approvals[i].ID
	if _, err := x.ctl(t, operator, "approvals", "approve", id, "--plan", c.Digest); err == nil {
		t.Fatal("the one who asked for the change approved it")
	}
	if n, _, _ := x.written(t); seen && n != before || now().Receipt != nil {
		t.Fatalf("%d writes reached the cluster before the approval, and the change is %+v", n-before, c)
	}
	x.must(t, approver, "approvals", "approve", id, "--plan", c.Digest)
	approved := time.Now()
	x.took["approval"] = append(x.took["approval"], approved.Sub(c.Created))
	x.await(t, "the write", 5*time.Minute, func() (bool, any) { return now().Receipt != nil, c })
	x.took["apply"] = append(x.took["apply"], time.Since(approved))
	if n, _, seen := x.written(t); !seen {
		x.byHand("one restart of " + target + " in the cluster, and none before the approval")
	} else if n != before+1 {
		t.Errorf("one approval made %d writes", n-before)
	}
	applied := time.Now()
	after()
	x.await(t, "the verdict", 20*time.Minute, func() (bool, any) {
		return slices.Contains([]string{"completed", "failed", "uncertain", "denied", "expired"}, now().State), c
	})
	x.took["verification, "+verdict] = append(x.took["verification, "+verdict], time.Since(applied))
	if c.State != "completed" || c.Verdict != verdict {
		t.Fatalf("the change ends as %+v, want completed and %s", c, verdict)
	}
	return c
}

// offersNothing ends the host leg: there is no executor for a host, so an action on it is refused.
func (x *leg) offersNothing(t *testing.T, r incidents.Record) {
	if out, err := x.ctl(t, operator, "change", "request", restart, "--target", r.Key.String()); err == nil {
		t.Errorf("a change is asked for on a host: %s", out)
	}
	var list struct {
		Changes []struct{ Plan struct{ Target string } }
	}
	x.get(t, operator, "/v1/changes", &list)
	for _, c := range list.Changes {
		if c.Plan.Target == r.Key.String() {
			t.Errorf("the ledger has a change on %s", c.Plan.Target)
		}
	}
	if got, seen := x.told(t, r.ID); seen {
		for _, n := range got {
			if strings.Contains(n.body, restart) {
				t.Errorf("the notice %q offers an action on a host: %s", n.title, n.body)
			}
		}
	}
}

// scores is step 5: the score is named after our own catalogue and counts what both scanners found; a rule
// that may quote a restricted source is shown by its id and in our words alone; and a control that fails has an
// incident. It returns the id of that control.
func (x *leg) scores(t *testing.T) string {
	x.scans(t)
	var s compliance.Score
	var page struct {
		Findings []compliance.Finding
		Controls []compliance.Result
	}
	// The index of a scanner may be read before the scopes that it names, so its findings are waited for too.
	x.await(t, "a score and the findings from two scanners", 5*time.Minute, func() (bool, any) {
		s, page.Findings = compliance.Score{}, nil
		x.get(t, operator, "/v1/findings?open=true&limit=1000", &page)
		by := map[string]bool{}
		for _, f := range page.Findings {
			by[f.Scanner] = true
		}
		x.get(t, operator, "/v1/findings/score", &s)
		return s.Evaluated > 0 && len(s.Sources) >= len(x.m.Scanners) && len(by) >= len(x.m.Scanners), s
	})
	if s.Name != compliance.NameOf(s.Version) {
		t.Errorf("the score is named %q, want %q", s.Name, compliance.NameOf(s.Version))
	}
	for _, want := range x.m.Scanners {
		if !slices.ContainsFunc(s.Sources, func(o compliance.Source) bool { return o.Scanner == want.Name && !o.Listed.IsZero() }) {
			t.Errorf("the score has the sources %+v, and none is a whole listing of %s", s.Sources, want.Name)
		}
	}
	x.get(t, operator, "/v1/findings/controls", &page)
	of := map[string]int{}
	for _, f := range page.Findings {
		of[f.Scanner]++
		if f.Rule == "" || f.Title == "" {
			t.Errorf("a finding is shown with no rule or no title: %+v", f)
		}
		// No rule of the second family is known to be free of a restricted source, and one of the first is.
		if x.strict && (f.Text != "") != (f.Scanner == x.m.Scanners[0].Name) || strings.Contains(f.Text, "second family") {
			t.Errorf("a finding is shown with the text %q: %+v", f.Text, f)
		}
	}
	if len(of) < len(x.m.Scanners) {
		t.Errorf("the open findings are by %v, want some of each scanner", of)
	}
	i := slices.IndexFunc(page.Controls, func(c compliance.Result) bool { return c.State == compliance.Failed })
	if i < 0 {
		t.Fatalf("no control fails: %+v", page.Controls)
	}
	failed := page.Controls[i]
	x.await(t, "the incident of the control "+failed.ID, 3*time.Minute, func() (bool, any) {
		all := x.on(t, "control:"+failed.ID)
		return len(all) == 1, all
	})
	r := x.incident(t, x.on(t, "control:"+failed.ID)[0].ID)
	if len(r.Runs) != 0 {
		t.Errorf("the incident of a control is investigated by itself: %+v", r.Runs)
	}
	t.Logf("%s: %d of %d controls pass; %s fails", s.Name, s.Passed, s.Evaluated, failed.ID)
	return failed.ID
}

// leavesATrace is step 6: the dashboards of the release show the incidents, the analysis, the change, the
// control and both agents, and the exported audit chain verifies and has the way of the change in it.
func (x *leg) leavesATrace(t *testing.T, one, two, repair, control string) {
	for _, c := range []struct{ file, panel, variable, value, shows string }{
		{"incident-overview.json", "", "", "", one},
		{"incident-overview.json", "", "", "", two},
		{"incident.json", "Analysis", "incident", one, x.m.Rows[Harness]},
		{"incident.json", "Timeline", "incident", one, oncallproviders.SaysNoProvider},
		{"incident.json", "Changes", "incident", one, "cleared"},
		{"changes.json", "Ledger", "change", repair, restart},
		{"findings.json", "Controls", "control", "all", control},
		{"fleet.json", "Agents", "", "", x.host},
	} {
		x.await(t, c.file+" "+c.panel, time.Minute, func() (bool, any) {
			var all []string
			for _, q := range queries(t, c.file, c.panel, c.variable, c.value) {
				rows, seen := x.shows(t, q)
				if !seen {
					x.byHand("the dashboards of the release show the loop")
					return true, nil
				}
				all = append(all, rows...)
			}
			return strings.Contains(strings.Join(all, "\n"), c.shows), all
		})
	}

	x.byHand("the pages of the dashboards: the script runs their queries as their login, and opens none")

	export := filepath.Join(t.TempDir(), "chain.jsonl")
	if err := os.WriteFile(export, []byte(x.must(t, admin, "audit", "export")), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("the audit chain: %s", x.must(t, admin, "audit", "verify", export))
	b, err := os.ReadFile(export)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for line := range strings.Lines(string(b)) {
		var page struct {
			Events []struct{ Action, Object string }
		}
		if err := json.Unmarshal([]byte(line), &page); err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Events {
			if e.Object == repair {
				actions = append(actions, e.Action)
			}
		}
	}
	for _, state := range []string{"planned", "pending_approval", "approved", "applying", "applied", "completed"} {
		if !slices.Contains(actions, "change."+state) {
			t.Errorf("the chain has no change.%s of %s: %q", state, repair, actions)
		}
	}
}

// queries are those of the panel of a dashboard of the release that read the kernel, of every panel for "", as
// the dashboard server sends them for the value of the variable.
func queries(t *testing.T, file, panel, variable, value string) (out []string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo(), "dist", "bundles", "aiops-dashboards", "dashboards", file))
	if err != nil {
		t.Fatal(err)
	}
	var board struct {
		Panels []struct {
			Title      string
			Datasource struct{ UID string }
			Targets    []struct {
				RawSQL string `json:"rawSql"`
			}
		}
	}
	if err := json.Unmarshal(b, &board); err != nil {
		t.Fatal(err)
	}
	for _, p := range board.Panels {
		if p.Datasource.UID != "kernel" || panel != "" && p.Title != panel {
			continue
		}
		for _, q := range p.Targets {
			sql := strings.ReplaceAll(q.RawSQL, "${"+variable+":sqlstring}", "'"+strings.ReplaceAll(value, "'", "''")+"'")
			sql = regexp.MustCompile(`\$__timeGroupAlias\((.+?), '1d', 0\)`).ReplaceAllString(sql, `date_trunc('day', $1) AS "time"`)
			out = append(out, timeFilter.ReplaceAllString(sql, "($1) BETWEEN now() - interval '1 day' AND now() + interval '1 minute'"))
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s has no panel %q on the kernel", file, panel)
	}
	return out
}

// timeFilter is the macro of a time range, whose argument holds no parenthesis in a query of the release.
var timeFilter = regexp.MustCompile(`\$__timeFilter\(([^()]+)\)`)

// keepsTheEnvelope compares what the run took with the targets.
func (x *leg) keepsTheEnvelope(t *testing.T) {
	for _, e := range envelope {
		of := x.took[e.name]
		if len(of) == 0 {
			x.byHand("the latency " + e.name)
			continue
		}
		is := quantile(e.quantile, of)
		t.Logf("%s: p%g of %d is %s, the target %s", e.name, 100*e.quantile, len(of), is, e.target)
		if e.target > 0 && is > e.target {
			t.Errorf("%s: p%g of %d is %s, over the target of %s: %v", e.name, 100*e.quantile, len(of), is, e.target, of)
		}
	}
}

// record writes what the run came to, to the log and, where a target of the Makefile names a directory, there.
func (x *leg) record() {
	took := map[string][]string{}
	for name, of := range x.took {
		for _, d := range of {
			took[name] = append(took[name], d.String())
		}
	}
	b, err := json.MarshalIndent(map[string]any{"leg": cmp.Or(x.name, "A"), "where": x.where, "providerMap": x.m.Name, "at": time.Now().UTC(), "passed": x.passed, "failed": x.Failed(), "latencies": took, "forAPerson": x.person}, "", " ")
	if err != nil {
		x.Error(err)
		return
	}
	x.Logf("the record of the run:\n%s", b)
	if dir := os.Getenv("AIOPS_EXIT_LOGS"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "leg-"+strings.ToLower(cmp.Or(x.name, "A"))+"-"+x.where+".json"), append(b, '\n'), 0o600); err != nil {
			x.Error(err)
		}
	}
}
