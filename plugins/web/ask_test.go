// SPDX-License-Identifier: Apache-2.0

package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// desk stands in for the dispatcher of the agents, for the tenant acme alone: a test writes the runs and their
// steps.
type desk struct {
	harnesses.Registry
	mu     sync.Mutex
	recs   map[string]*harnesses.Record
	steps  map[string][]*harnesses.Written
	change chan struct{} // closed at each change
	asked  []harnesses.Task
	refuse error
	works  bool       // Dispatch works its run, which lasts until its context ends
	ended  chan error // how that context did
}

func newDesk() *desk {
	return &desk{recs: map[string]*harnesses.Record{}, steps: map[string][]*harnesses.Written{}, change: make(chan struct{}), ended: make(chan error, 8)}
}

func (d *desk) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/agents", Provides: []kernel.AnyKey{harnesses.Key},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Provide(c, harnesses.Registry(d)) }})
}

func (d *desk) set(do func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	do()
	close(d.change)
	d.change = make(chan struct{})
}

func (d *desk) questions() []harnesses.Task {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

func (d *desk) Get(ctx context.Context, run string) (*harnesses.Record, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := d.recs[run]
	if rec == nil || !ofAcme(ctx) {
		return nil, harnesses.ErrNotFound
	}
	out := *rec
	return &out, nil
}

func (d *desk) Follow(ctx context.Context, run string, after int64, out func(*harnesses.Written) error) (*harnesses.Record, error) {
	for {
		d.mu.Lock()
		steps, change := d.steps[run], d.change
		var rec harnesses.Record
		if r := d.recs[run]; r != nil {
			rec = *r
		}
		d.mu.Unlock()
		for _, s := range steps {
			if s.Seq <= after {
				continue
			}
			if err := out(s); err != nil {
				return nil, err
			}
			after = s.Seq
		}
		if rec.Result.StoppedBy != "" {
			return &rec, nil
		}
		select {
		case <-change:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (d *desk) Dispatch(ctx context.Context, t *harnesses.Task) (*harnesses.Result, error) {
	d.mu.Lock()
	d.asked = append(d.asked, *t)
	if d.refuse != nil {
		defer d.mu.Unlock()
		return nil, d.refuse
	}
	rec, works := &harnesses.Record{Task: *t, Asked: start}, d.works
	if works {
		rec.Started = start
	}
	d.recs[t.Run] = rec
	d.mu.Unlock()
	if !works { // as in a process with no worker role
		return &harnesses.Result{Run: t.Run}, nil
	}
	<-ctx.Done()
	d.ended <- ctx.Err()
	return nil, ctx.Err()
}

// numbered makes the steps of a first attempt, a second apart.
func numbered(steps ...harnesses.Step) (out []*harnesses.Written) {
	for i, s := range steps {
		out = append(out, &harnesses.Written{Seq: int64(i + 1), Attempt: 1, At: start.Add(time.Duration(i-60) * time.Second), Step: s})
	}
	return out
}

// worked is what an agent did: it read logs, had a finding, and asks for more. Nothing of the arguments is for a page.
func worked(text string) []harnesses.Step {
	return []harnesses.Step{
		{ModelCall: &harnesses.ModelCall{Request: 1}},
		{ToolCall: &harnesses.ToolCall{ID: "c1", Name: "tool-logs-query", Args: json.RawMessage(`{"query":"in the arguments"}`), Result: "r1"}},
		{ToolResult: &harnesses.ToolResult{CallID: "c1", Result: "r1", Tool: "tool-logs-query", Status: tools.OK, Body: "[r1]\nno connection to orders " + text + "\nno connection to stock", Seen: "what the model saw",
			Reference: &tools.Reference{Tool: "tool-logs-query", Operation: "lines", Query: `{service="checkout"} ` + text, From: start.Add(-time.Hour), To: start, Link: "https://logs.example.com/explore"}}},
		{Message: &harnesses.Message{Text: "First finding: no connections are left " + text}},
		{ToolCall: &harnesses.ToolCall{ID: "c2", Name: "tool-change-lookup", Args: json.RawMessage(`{}`), Result: "r2"}},
	}
}

// answered puts a question of who with its answer, and returns its address.
func (s *site) answered(d *desk, id, who, question, answer, text string) string {
	d.set(func() {
		d.recs[id] = &harnesses.Record{Task: harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Subject: incidents.Subject("i-1"), Question: question, Actor: s.idp.server.URL + "#" + who, Run: id},
			Result: harnesses.Result{Run: id, StoppedBy: harnesses.Done, Harness: "native", Answer: &harnesses.Answer{Text: answer, StoppedBy: harnesses.Done}},
			Asked:  start.Add(-time.Minute), Started: start.Add(-time.Minute), Closed: start.Add(-12 * time.Second)}
		d.steps[id] = numbered(append(worked(text), harnesses.Step{ToolResult: &harnesses.ToolResult{CallID: "c2", Result: "r2", Tool: "tool-change-lookup", Status: tools.OK, Body: "[r2]\n" + tools.Nothing}},
			harnesses.Step{Answer: &harnesses.Answer{Text: answer, StoppedBy: harnesses.Done}})...)
	})
	return "/ui/ask/" + id
}

// withAgents is a site with an incident, an agent and one person of each role, by its name.
func withAgents(t *testing.T) (*site, *desk) {
	t.Helper()
	d := newDesk()
	s := around(t, true, d.plugin())
	seeded(s, "")
	for _, r := range []tenants.Role{tenants.Viewer, tenants.Operator, tenants.Approver, tenants.TenantAdmin} {
		s.bind(string(r), r)
	}
	return s, d
}

var onceField = regexp.MustCompile(`name="once" value="([A-Z2-7]{26})"`)

// form is that of a page, with a question.
func (b *browser) form(page, question string) url.Values {
	b.s.Helper()
	out := b.do("GET", page)
	once := onceField.FindStringSubmatch(out.body)
	if once == nil {
		b.s.Fatalf("%s = %d with no form: %s", page, out.code, out.body)
	}
	form := url.Values{"once": {once[1]}, "question": {question}}
	for _, name := range []string{"about", "follows"} {
		if v := regexp.MustCompile(`name="` + name + `" value="([^"]+)"`).FindStringSubmatch(out.body); v != nil {
			form.Set(name, v[1])
		}
	}
	return form
}

func (b *browser) asks(form url.Values) got {
	b.s.Helper()
	return b.posts("/ui/ask", form.Encode(), ours...)
}

func TestAQuestionIsAskedOnce(t *testing.T) {
	s, d := withAgents(t)
	b := signedIn(s, "operator")
	has(t, "now", b.do("GET", "/ui/now").body, true, `<a href="/ui/ask">Ask</a>`)
	form := b.form("/ui/ask?about=i-1", "  Why?\r\nAnd since when?  ")
	first := b.asks(form)
	at := first.header.Get("Location")
	if first.code != 303 || !strings.HasPrefix(at, "/ui/ask/web-") {
		t.Fatalf("a question = %d %q %s", first.code, at, first.body)
	}
	want := harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Subject: "incident:i-1", Question: "Why?\nAnd since when?", Actor: s.idp.server.URL + "#operator", Run: strings.TrimPrefix(at, "/ui/ask/")}
	if got := d.questions(); !slices.Equal(got, []harnesses.Task{want}) {
		t.Errorf("the tasks are %+v, want %+v", got, want)
	}
	if again := b.asks(form); again.header.Get("Location") != at || len(d.questions()) != 1 {
		t.Errorf("the same form again = %d %q after %d questions", again.code, again.header.Get("Location"), len(d.questions()))
	}
	form.Set("question", "What else?")
	if other := b.asks(form); other.code != 303 || other.header.Get("Location") == at || len(d.questions()) != 2 {
		t.Errorf("another question in the same form = %d %q", other.code, other.header.Get("Location"))
	}
	if out := b.do("GET", at); out.code != 200 || !strings.Contains(out.body, "What the agent does now") || !strings.Contains(out.body, `data-live="`+at+`/steps?after=0"`) {
		t.Errorf("the page of the run = %d %s", out.code, out.body)
	}
}

// A write is of a page of this site, and only the person sends it.
func TestOnlyAPageOfTheSiteAsks(t *testing.T) {
	s, d := withAgents(t)
	b := signedIn(s, "operator")
	form := b.form("/ui/ask", "Why?")
	for _, h := range [][]string{nil, {"Origin", "null"}, {"Origin", "https://example.com"}, {"Sec-Fetch-Site", "same-origin"}, {"Origin", siteURL, "Sec-Fetch-Site", "cross-site"}, {"Origin", siteURL, "Sec-Fetch-Site", "same-site"}} {
		if out := b.posts("/ui/ask", form.Encode(), h...); out.code != 403 || !strings.Contains(out.body, "Nothing was asked.") {
			t.Errorf("a question with %q = %d %s", h, out.code, out.body)
		}
	}
	if out := b.do("GET", "/ui/ask?"+form.Encode()); out.code != 200 {
		t.Errorf("a GET with the fields of the form = %d", out.code)
	}
	if got := d.questions(); len(got) != 0 {
		t.Errorf("they asked %+v", got)
	}
}

func TestWhoMayAsk(t *testing.T) {
	s, d := withAgents(t)
	at := s.answered(d, "run-of-operator", "operator", "Why?", "Because.", "")
	form := url.Values{"once": {strings.Repeat("A", 26)}, "question": {"Why?"}}
	for _, who := range []string{"viewer", "approver", "tenant-admin", "nobody"} {
		b := signedIn(s, who)
		for _, path := range []string{"/ui/ask", at, at + "/steps"} {
			if out := b.do("GET", path); out.code != 303 || !strings.HasPrefix(out.header.Get("Location"), "/ui/?code=403") {
				t.Errorf("%s on %s = %d %q", who, path, out.code, out.header.Get("Location"))
			}
		}
		if out := b.asks(form); out.code != 303 || out.header.Get("Location") != "/ui/?code=403" {
			t.Errorf("a question of %s = %d %q", who, out.code, out.header.Get("Location"))
		}
		if who != "nobody" {
			has(t, "now of "+who, b.do("GET", "/ui/now").body, false, `href="/ui/ask"`)
		}
	}
	if out := s.browser().asks(form); out.code != 303 || out.header.Get("Location") != "/ui/?code=401" {
		t.Errorf("a question of a stranger = %d %q", out.code, out.header.Get("Location"))
	}
	if got := d.questions(); len(got) != 0 {
		t.Errorf("they asked %+v", got)
	}
}

func TestAQuestionIsOfOnePerson(t *testing.T) {
	s, d := withAgents(t)
	at := s.answered(d, "run-of-operator", "operator", "Why?", "Because.", "")
	d.set(func() {
		run := *d.recs["run-of-operator"]
		run.Task.Kind, run.Task.Run = harnesses.Investigate, "run-of-incident"
		d.recs["run-of-incident"] = &run
	})
	s.bind("kim", tenants.Operator)
	kim, own := signedIn(s, "kim"), signedIn(s, "operator")
	if out := own.do("GET", at); out.code != 200 || !strings.Contains(out.body, "Because.") {
		t.Fatalf("the question of the person = %d %s", out.code, out.body)
	}
	for name, x := range map[string]struct {
		b    *browser
		path string
	}{"another person": {kim, at}, "the same name in another tenant": {s.of("globex", "operator", tenants.Operator), at},
		"a run that is no question": {own, "/ui/ask/run-of-incident"}, "no run": {own, "/ui/ask/run-that-is-none"}, "no id": {own, "/ui/ask/a%00b"}} {
		for _, path := range []string{x.path, x.path + "/steps"} {
			if out := x.b.do("GET", path); out.code != 404 || strings.Contains(out.body, "Because") || strings.Contains(out.body, "Why?") {
				t.Errorf("%s: %s = %d %s", name, path, out.code, out.body)
			}
		}
	}
	form := kim.form("/ui/ask", "And then?")
	form.Set("follows", "run-of-operator")
	if out := kim.asks(form); out.code != 404 || len(d.questions()) != 0 {
		t.Errorf("a question that goes on from that of another person = %d, asked %+v", out.code, d.questions())
	}
	// The person's own goes on, for the same agent and about the same incident.
	if out := own.asks(own.form(at, "And then?")); out.code != 303 {
		t.Fatalf("a question that goes on = %d %s", out.code, out.body)
	}
	if got := d.questions(); len(got) != 1 || got[0].Follows != "run-of-operator" || got[0].Subject != "incident:i-1" || got[0].Agent != "incident" {
		t.Errorf("the tasks are %+v", got)
	}
}

// A question that is not taken comes back with the reason and in its words, and nobody but the person sends it again.
func TestAQuestionThatIsNotTaken(t *testing.T) {
	s, d := withAgents(t)
	b := signedIn(s, "operator")
	refused := func(name string, form url.Values, code int, says string) got {
		t.Helper()
		out := b.asks(form)
		if out.code != code || !strings.Contains(out.body, says) {
			t.Errorf("%s = %d %s; want %d and %q", name, out.code, out.body, code, says)
		}
		return out
	}
	refused("no question", b.form("/ui/ask", " \r\n "), 400, "There is no question.")
	refused("a form of nobody", url.Values{"question": {"Why?"}, "once": {"x"}}, 400, "The form was not whole")
	refused("no text", b.form("/ui/ask", "a\x00b"), 400, "it holds what is no text")
	refused("a long one", b.form("/ui/ask", strings.Repeat("a", harnesses.MaxQuestion+1)), 400, "the question is longer than")
	refused("a body with no end", b.form("/ui/ask", strings.Repeat("a", 4*harnesses.MaxQuestion)), 413, "Nothing was asked.")
	form := b.form("/ui/ask", "Why?")
	form.Set("about", "none")
	refused("an incident that is none", form, 404, "There is no such incident.")
	if out := b.do("GET", "/ui/ask?about=none"); out.code != 404 {
		t.Errorf("the form about an incident that is none = %d", out.code)
	}
	form = b.form("/ui/ask", "And then?")
	form.Set("follows", "run-that-is-none")
	has(t, "a question that goes on from none", refused("a question that goes on from none", form, 404, "nothing to go on from").body, false, `name="follows"`)
	// An incident that cannot be read now is not one that is none, and the form stays about it.
	form = b.form("/ui/ask?about=i-1", "Why?")
	s.cases.fail = errors.New("synthetic: the store is down")
	has(t, "an incident that cannot be read", refused("an incident that cannot be read", form, 503, "The service that keeps incidents does not answer. Nothing was asked.").body, true, `name="about" value="i-1"`)
	if out := b.do("GET", "/ui/ask?about=i-1"); out.code != 503 {
		t.Errorf("the form about an incident that cannot be read = %d", out.code)
	}
	s.cases.fail = nil
	if got := d.questions(); len(got) != 0 {
		t.Fatalf("they asked %+v", got)
	}
	for why, code := range map[harnesses.Reason]int{harnesses.NoSlot: 429, harnesses.NoBudget: 429, harnesses.Paused: 503} {
		d.set(func() { d.refuse = &harnesses.Wait{Why: why, After: 90 * time.Second} })
		out := refused(string(why), b.form("/ui/ask", "Why <b>so</b>?"), code, "Your question did not begin: "+string(why))
		if out.header.Get("Retry-After") != "90" || !strings.Contains(out.body, ">Why &lt;b&gt;so&lt;/b&gt;?</textarea>") {
			t.Errorf("%s: Retry-After %q, and the form is %s", why, out.header.Get("Retry-After"), out.body)
		}
	}
	d.set(func() { d.refuse = errors.New("synthetic: the store is down") })
	if out := refused("a store that is down", b.form("/ui/ask", "Why?"), 500, "the log of the site says why"); strings.Contains(out.body, "synthetic") {
		t.Errorf("the page tells the error: %s", out.body)
	}
}

// The process that works a run does so whether its person looks or not, and the run ends with the row.
func TestARunOutlastsItsRequest(t *testing.T) {
	s, d := withAgents(t)
	d.works = true
	b := signedIn(s, "operator")
	ctx, leave := context.WithCancel(t.Context())
	out := b.sends(ctx, "POST", "/ui/ask", b.form("/ui/ask", "Why?").Encode(), "Origin", siteURL)
	leave()
	if out.code != 303 {
		t.Fatalf("a question = %d %s", out.code, out.body)
	}
	select {
	case err := <-d.ended:
		t.Fatalf("the run ended with its request: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := s.row.Dispose(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.ended:
	case <-time.After(10 * time.Second):
		t.Error("the run goes on after its row")
	}
}

func TestWhatAnAnswerSays(t *testing.T) {
	s, d := withAgents(t)
	b := signedIn(s, "operator")
	at := s.answered(d, "run-0001", "operator", "Why?", "No connections are left [r1].\nThe pool is small.\n\nNothing changed [r2], as [r7] shows.", "")
	page := func() string { t.Helper(); return b.do("GET", at).body }
	out := page()
	has(t, "an answer", out, true, `No connections are left <a class="ref" href="#r1">r1</a>.`, `<li id="r1">`, "no connection to stock</pre>", "2 lines came back.", "Nothing matched.",
		"as [r7] shows.", "The answer names results that the run does not have: r7.", "After 3 steps, in 48s", "Open at logs.example.com", `<a href="/ui/incidents/i-1">Checkout is failing </a>`, "Ask further", `name="follows" value="run-0001"`)
	has(t, "an answer", out, false, "in the arguments", "what the model saw", "data-live", "data-watch", "incomplete", `class="cursor"`, "[r1]")

	change := func(do func(*harnesses.Record)) { d.set(func() { do(d.recs["run-0001"]) }) }
	change(func(r *harnesses.Record) { r.Result.StoppedBy, r.Result.Instead = harnesses.Deadline, "other" })
	has(t, "an answer that was cut short", page(), true, "The analysis is incomplete: it was stopped by deadline after 3 steps.", "By the agent native, in place of other, which did not come.")

	change(func(r *harnesses.Record) {
		r.Result.StoppedBy, r.Result.Answer, r.Result.Failure = harnesses.Failed, nil, "the model is down"
	})
	out = page()
	has(t, "no answer", out, true, "The run ended without an answer: the model is down.", "Searches the logs")
	has(t, "no answer", out, false, "Ask further")

	change(func(r *harnesses.Record) { r.Result = harnesses.Result{StoppedBy: harnesses.Cancelled} })
	has(t, "a run that was cancelled", page(), true, "The run ended without an answer: it was cancelled")

	// A process that works its runs records one that waits, and nobody has to take it up again.
	change(func(r *harnesses.Record) {
		r.Result = harnesses.Result{}
		r.Waits = (&harnesses.Wait{Why: harnesses.NoModel}).Error()
	})
	out = page()
	has(t, "a run that waits", out, true, "The run waits: the model is overloaded. It may not go on by itself", "What the agent does now", `data-watch="15"`)
	has(t, "a run that waits", out, false, "This is work that goes on.")

	d.set(func() {
		long := make([]string, 300)
		for i := range long {
			long[i] = "a line"
		}
		d.steps["run-0001"][2].ToolResult.Body = "[r1]\n" + strings.Join(long, "\n")
		d.steps["run-0001"][2].ToolResult.Cut = true
	})
	out = page()
	has(t, "much came back", out, true, "300 lines of a longer answer came back.", "Only the first 40 of 300 lines are shown.")
	if n := strings.Count(out, "a line"); n != 40 {
		t.Errorf("the page shows %d lines", n)
	}
}

func TestAskWithNoAgent(t *testing.T) {
	s := around(t, true)
	seeded(s, "")
	s.bind("alice", tenants.Operator)
	b := signedIn(s, "alice")
	has(t, "now", b.do("GET", "/ui/now").body, false, `href="/ui/ask"`)
	has(t, "an incident", b.do("GET", "/ui/incidents/i-1").body, false, "Ask about this incident", "What the agent does now")
	for _, path := range []string{"/ui/ask", "/ui/ask/run-0001", "/ui/ask/run-0001/steps", "/ui/incidents/i-1/runs/n-2/steps"} {
		if out := b.do("GET", path); out.code != 503 {
			t.Errorf("%s with no agent = %d", path, out.code)
		}
	}
	if out := b.asks(url.Values{"once": {strings.Repeat("A", 26)}, "question": {"Why?"}}); out.code != 503 {
		t.Errorf("a question with no agent = %d", out.code)
	}
}

// What the definition of the agents hands to the row, and what of it a person reads. GET /v1/ask/{run} shows
// every one of them to the person who asked. For an incident a viewer reads the first four.
func TestTheStepsShowTheseFieldsAlone(t *testing.T) {
	s, d := withAgents(t)
	var call harnesses.ToolCall
	var result harnesses.ToolResult
	var said harnesses.Message
	var note harnesses.Note
	var rec harnesses.Record
	for at, v := range map[string]any{"Call": &call, "Result": &result, "Message": &said, "Note": &note, "Run": &rec} {
		fill(reflect.ValueOf(v).Elem(), at)
	}
	call.ID, call.Result, result.CallID, result.Result = "c1", "r1", "c1", "r1"
	result.Reference.Link = "https://example.com/" + result.Reference.Link
	rec.Result.Answer.Text += " [r1]"
	rec.Result.Checked.Flags = append(rec.Result.Checked.Flags, incidents.Incomplete)
	rec.Task.Kind, rec.Task.Run, rec.Task.Actor = harnesses.Ask, "run-0001", s.idp.server.URL+"#operator"
	of := rec
	of.Task.Kind, of.Task.Run, of.Task.Actor, of.Task.Subject = harnesses.Investigate, "n-2", tools.PlatformActor, incidents.Subject("i-1")
	of.Result = harnesses.Result{}
	d.set(func() {
		d.recs["run-0001"], d.recs["n-2"] = &rec, &of
		steps := numbered(harnesses.Step{ToolCall: &call}, harnesses.Step{ToolResult: &result}, harnesses.Step{Message: &said}, harnesses.Step{Note: &note})
		d.steps["run-0001"], d.steps["n-2"] = steps, steps
	})
	shown := func(who string, paths ...string) (out []string) {
		b := signedIn(s, who)
		for _, path := range paths {
			page := b.do("GET", path)
			if page.code != 200 {
				t.Fatalf("%s = %d %s", path, page.code, page.body)
			}
			out = append(out, regexp.MustCompile(`zz[A-Za-z]+(\.[A-Za-z]+)*`).FindAllString(page.body, -1)...)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	steps := []string{"zzCall.Name", "zzMessage.Text", "zzResult.Reference.Link", "zzResult.Reference.Query"}
	for who, want := range map[string][]string{"viewer": steps, "approver": steps, "operator": append(slices.Clone(steps), "zzResult.Body")} {
		slices.Sort(want)
		if got := shown(who, "/ui/incidents/i-1"); !slices.Equal(got, want) {
			t.Errorf("an incident shows a person of the role %s\n%s\nwant\n%s", who, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	want := append(slices.Clone(steps), "zzResult.Body", "zzRun.Result.Answer.Text", "zzRun.Result.Checked.Flags", "zzRun.Result.Harness", "zzRun.Result.Instead", "zzRun.Result.StoppedBy", "zzRun.Task.Follows", "zzRun.Task.Question")
	slices.Sort(want)
	if got := shown("operator", "/ui/ask/run-0001", "/ui/ask/run-0001/steps"); !slices.Equal(got, want) {
		t.Errorf("a question shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestPagesOfTheAgent(t *testing.T) {
	s, d := withAgents(t)
	b := signedIn(s, "operator")
	at := s.answered(d, "run-0001", "operator", "Since when do payments fail, and why?", "Since 02:54. No connections are left [r1].\n\nNothing changed [r2].", "")
	d.set(func() {
		d.recs["run-0002"] = &harnesses.Record{Task: harnesses.Task{Kind: harnesses.Ask, Agent: "incident", Question: "And now?", Actor: s.idp.server.URL + "#operator", Run: "run-0002", Follows: "run-0001"},
			Asked: start.Add(-time.Minute), Started: start.Add(-time.Minute)}
		d.steps["run-0002"] = numbered(worked("")...)
	})
	s.cases.records[0].Runs = s.cases.records[0].Runs[:1]
	s.investigated(d, "n-2", tools.PlatformActor, "")
	pages := map[string]got{"ask": b.do("GET", "/ui/ask?about=i-1"), "question": b.do("GET", at), "question-running": b.do("GET", "/ui/ask/run-0002"), "incident-running": b.do("GET", "/ui/incidents/i-1")}
	for name, out := range pages {
		out.body = onceField.ReplaceAllString(out.body, `name="once" value="ONCE"`) // it is another one each time
		pages[name] = out
	}
	s.golden(pages)
}
