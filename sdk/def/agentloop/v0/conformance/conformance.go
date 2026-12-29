// SPDX-License-Identifier: Apache-2.0

// Package conformance is the suite of the agentloop definition (07-c4-plugin-sdk.md section 8.2;
// ADR-052 decisions 7 to 9). It runs on the provider of agentLoop, the real loop and the scripted
// driver, and holds it to what it owes the rows: each request and each result goes through its hook, a
// listener can only tighten, and one that does more fails the run by its id.
//
// Every case has an id, and a failed case prints one line that starts with it. The package imports
// the standard library, sdk/kernel, definitions and fakes only.
package conformance

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	agentloop "github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/agentloop/v0/fake"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// AnswerKeys is the text of the block at the stage "answer" that the first message of a Scene has.
const AnswerKeys = "Give a summary."

// Scene is a run of the kind ask, for the pillar incident, whose model asks for the calls of Turns, one answer after
// another, and then answers with text. Two calls with the same tool and arguments have the same body.
type Scene struct {
	Tools []string
	Loop  string // of the pillar, "" for nothing
	Turns [][]fake.Did
}

// Ran is what became of a Scene.
type Ran struct {
	// Failure is why the run has no answer, "" for one that has.
	Failure string
	// Offered are the tools of each request, in its order.
	Offered [][]string
	// Results are the texts of the results in the last request, in the order of the calls.
	Results []string
	// Said is every other text of the last request that no result is.
	Said  string
	Steps []*harnesses.Step
}

// Notes returns the notes of the run of a kind.
func (r *Ran) Notes(kind harnesses.NoteKind) (out []harnesses.Note) {
	return (&fake.Played{Steps: r.Steps}).Notes(kind)
}

// Subject is a provider of agentLoop under test, on a root with the fakes of composition and of tenants,
// the latter by NewWithComposition.
type Subject struct {
	Fiber *kernel.Fiber
	// Play has the provider do the run of a scene for the tenant of ctx. The error is for a run that
	// did not begin.
	Play func(ctx context.Context, s Scene) (*Ran, error)
}

// Mount mounts the provider under test on a root of its own and returns it with the root. Run calls
// it once per case.
type Mount func(t *testing.T) (Subject, *kernel.Root)

// Run runs the suite, each case on a mount of its own.
func Run(t *testing.T, mount Mount) {
	t.Helper()
	rec := deftest.Ran(t, "agentloop", "obligations", "guard")
	for _, c := range cases {
		rec.Run(t, strings.TrimPrefix(c.id, "agentloop/"), func(t *testing.T) {
			s, root := mount(t)
			e := &env{t: t, id: c.id, Subject: s, root: root}
			deftest.Active(t, s.Fiber)
			_, _, e.trees = deftest.Consume(t, root, tenants.RootsKey)
			c.run(e)
		})
	}
}

type env struct {
	t  *testing.T
	id string
	Subject
	root  *kernel.Root
	trees tenants.Roots

	mu    sync.Mutex
	heard []string
}

func (e *env) fail(format string, a ...any) {
	e.t.Helper()
	e.t.Fatalf(e.id+": "+format, a...)
}

func (e *env) hears(what string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.heard = append(e.heard, what)
}

// row mounts a listener as a row, of the tree of a tenant for an id such as "@acme/x".
func (e *env) row(id string, uses []kernel.HookUse, on func(c *kernel.Context)) {
	e.t.Helper()
	at := e.root.Context()
	if tenant, _, ok := strings.Cut(strings.TrimPrefix(id, "@"), "/"); ok {
		at = e.tree(tenant)
	}
	e.at(at, id, uses, on)
}

func (e *env) tree(tenant string) *kernel.Context {
	e.t.Helper()
	h, _ := tenants.FromContext(tenantsfake.As(e.t.Context(), tenant))
	tree, err := e.trees.Tree(h)
	if err != nil {
		e.fail("the tree of %s: %v", tenant, err)
	}
	return tree
}

func (e *env) at(at *kernel.Context, id string, uses []kernel.HookUse, on func(c *kernel.Context)) {
	e.t.Helper()
	deftest.Active(e.t, at.Intercept(composition.Key, composition.RowInfo{ID: id}).Plugin(kernel.Define(kernel.Plugin{ID: "conformance/listener", Hooks: uses, Inject: []kernel.Dep{kernel.Need(agentloop.Key)},
		Apply: func(c *kernel.Context, _ any) error { on(c); return nil }}), nil))
}

func (e *env) pre(id, stage string, do func(*agentloop.Plan) error) {
	e.t.Helper()
	e.row(id, []kernel.HookUse{agentloop.PreStep.Use(stage)}, func(c *kernel.Context) {
		agentloop.OnPreStep(c, stage, func(_ context.Context, p *agentloop.Plan) error { return do(p) })
	})
}

func (e *env) result(id string, do func(*agentloop.Outcome) error) {
	e.t.Helper()
	e.row(id, []kernel.HookUse{agentloop.ToolResult.Use(kernel.DefaultStage)}, func(c *kernel.Context) {
		agentloop.OnToolResult(c, func(_ context.Context, o *agentloop.Outcome) error { return do(o) })
	})
}

func (e *env) plays(tenant string, s Scene) *Ran {
	e.t.Helper()
	r, err := e.Play(tenantsfake.As(e.t.Context(), tenant), s)
	if err != nil {
		e.fail("Play = %v", err)
	}
	return r
}

// ran is plays for a run that has to answer.
func (e *env) ran(s Scene) *Ran {
	e.t.Helper()
	r := e.plays("acme", s)
	if r.Failure != "" {
		e.fail("the run has no answer: %s", r.Failure)
	}
	return r
}

func did(tool, q string) fake.Did {
	return fake.Did{Tool: tool, Args: `{"q":"` + q + `"}`, Body: tool + " of " + q + strings.Repeat(" and more", 20)}
}

// four is a run of four answers with a call each.
func four() Scene {
	return Scene{Tools: []string{"look", "read"}, Turns: [][]fake.Did{{did("look", "1")}, {did("read", "2")}, {did("look", "3")}, {did("look", "4")}}}
}

type check struct {
	id  string
	run func(e *env)
}

var cases = []check{
	{"agentloop/plan", func(e *env) {
		// Before each request a listener hears of the run and of all that happened in it.
		var plans []*agentloop.Plan
		e.pre("listens", agentloop.StageBudget, func(p *agentloop.Plan) error { plans = append(plans, p.Clone()); return nil })
		s := four()
		s.Loop = `{"listens": {"x": 1}}`
		r := e.ran(s)
		if len(plans) != 5 || len(r.Offered) != 5 {
			e.fail("the hook was asked %d times for %d requests, want 5", len(plans), len(r.Offered))
		}
		for i, p := range plans {
			var own struct{ X int }
			if p.Pillar != "incident" || p.Kind != harnesses.Ask || p.Run == "" || p.Settings("listens", &own) != nil || own.X != 1 || p.Budget.Steps == 0 || p.Limits.ContextTokens == 0 {
				e.fail("the plan %d is of %+v, want the run with its pillar, kind, budget, limits and what the pillar says", i+1, p.Of)
			}
			if !slices.Equal(p.Tools, []string{"look", "read"}) || !slices.Equal(p.Offered, p.Tools) || p.Directive != agentloop.Continue || p.Tier == "" || p.History.Bytes == 0 {
				e.fail("the plan %d is %+v, want both tools and nothing taken away", i+1, p)
			}
			if !slices.ContainsFunc(p.History.First, func(b harnesses.Block) bool { return b.Stage == "answer" && b.Text == AnswerKeys }) {
				e.fail("the first message of the plan %d is %+v, which lacks the answer keys", i+1, p.History.First)
			}
			if p.Spent.Steps != i || p.Spent.ToolCalls != i || len(p.History.Steps) != i || i > 0 && (p.Spent.InputTokens == 0 || p.Spent.OutputTokens == 0) {
				e.fail("the plan %d has %d steps and the use %+v", i+1, len(p.History.Steps), p.Spent)
			}
		}
		for i, c := range plans[4].Calls() {
			want := s.Turns[i][0]
			if c.Tool != want.Tool || string(c.Args) != want.Args || c.Status != tools.OK || c.Result != fmt.Sprintf("r%d", i+1) || c.Seen != "["+c.Result+"]\n"+want.Body || c.Bytes != len(c.Seen) || c.Hash == "" {
				e.fail("the call %d is %+v, want %+v", i+1, c, want)
			}
		}
	}},
	{"agentloop/tightens", func(e *env) {
		// What a listener takes away stays away, what it says stays there, and each change is a note.
		e.pre("tightens", agentloop.StageFailures, func(p *agentloop.Plan) error {
			switch p.Spent.Steps {
			case 1:
				p.Withdraw("read")
			case 2:
				p.Tell("it", "MIND THIS")
			case 3:
				if !p.Told("it") || p.Told("else") || slices.Contains(p.Tools, "read") {
					e.t.Errorf("%s: two steps later the plan has the notices %+v and the tools %v", e.id, p.Notices, p.Tools)
				}
				p.Answer(harnesses.NoProgress)
			}
			return nil
		})
		s := four()
		s.Turns[1] = s.Turns[0]
		r := e.ran(s)
		now := regexp.MustCompile(`\[answer-now: why repeat, unavailable read, tokens [1-9][0-9]*\]`)
		if want := [][]string{{"look", "read"}, {"look"}, {"look"}, {}}; !slices.EqualFunc(r.Offered, want, func(a, b []string) bool { return slices.Equal(a, b) }) {
			e.fail("the requests offer %v, want %v", r.Offered, want)
		}
		if strings.Count(r.Said, "MIND THIS") != 1 || !now.MatchString(r.Said) {
			e.fail("the last request says %q, want the notice once, and why to answer now, what is not there and how long the answer may be", r.Said)
		}
		for _, want := range []harnesses.Note{{Kind: harnesses.ToolWithdrawn, By: "tightens", Tool: "read"}, {Kind: harnesses.Notice, By: "tightens", Text: "MIND THIS"},
			{Kind: harnesses.AnswerNow, By: "tightens", Text: now.FindString(r.Said)}} {
			if got := r.Notes(want.Kind); !slices.Equal(got, []harnesses.Note{want}) {
				e.fail("the notes of the kind %s are %+v, want %+v", want.Kind, got, want)
			}
		}
	}},
	{"agentloop/words", func(e *env) {
		// The words of a notice are those of the pillar.
		e.pre("ends", agentloop.StageBudget, func(p *agentloop.Plan) error {
			if p.Spent.Steps == 1 {
				p.Answer(harnesses.ToolCalls)
			}
			return nil
		})
		s := four()
		s.Loop = `{"notices": {"answer-now": "WORDS OF THE PILLAR, {why}."}}`
		if r := e.ran(s); !strings.Contains(r.Said, "WORDS OF THE PILLAR, tool-calls.") || strings.Contains(r.Said, "[answer-now") {
			e.fail("the last request says %q, want the words of the pillar", r.Said)
		}
	}},
	{"agentloop/stops", func(e *env) {
		e.pre("stops", agentloop.StageBudget, func(p *agentloop.Plan) error {
			if p.Spent.Steps == 2 {
				p.Directive = agentloop.Stop
			}
			return nil
		})
		r := e.plays("acme", four())
		if !strings.Contains(r.Failure, "stops") || len(r.Offered) != 2 {
			e.fail("a run that a listener stops ends as %q after %d requests, want its row and 2", r.Failure, len(r.Offered))
		}
		if got := r.Notes(harnesses.Stopped); len(got) != 1 || got[0].By != "stops" {
			e.fail("the notes of the stop are %+v", got)
		}
	}},
	{"agentloop/loosens", loosens},
	{"agentloop/stages", func(e *env) {
		// The stages are asked in their order, whatever the ids and the trees of the rows are, and each
		// listener sees what the one before it took away.
		for id, stage := range map[string]string{"a": agentloop.StageCompaction, "b": agentloop.StageBudget, "@acme/c": agentloop.StageRepeat, "d": agentloop.StageFailures} {
			e.pre(id, stage, func(p *agentloop.Plan) error {
				e.hears(fmt.Sprintf("%s %d", stage, len(p.Tools)))
				p.Tools = p.Tools[1:]
				return nil
			})
		}
		e.ran(Scene{Tools: []string{"t1", "t2", "t3", "t4", "t5"}})
		if want := []string{"failures 5", "repeat 4", "budget 3", "compaction 2"}; !slices.Equal(e.heard, want) {
			e.fail("the listeners heard %q, want %q", e.heard, want)
		}
	}},
	{"agentloop/shortens", func(e *env) {
		// An old result stays as short as a listener made it, and one with a pin as long as it is.
		e.pre("pins", agentloop.StageFailures, func(p *agentloop.Plan) error {
			if p.Spent.Steps == 1 {
				p.History.Steps[0].Calls[0].Pinned = true
			}
			return nil
		})
		e.pre("shortens", agentloop.StageCompaction, func(p *agentloop.Plan) error {
			if p.Spent.Steps != 4 {
				return nil
			}
			for i := range p.History.Steps[:2] {
				if c := &p.History.Steps[i].Calls[0]; !c.Pinned {
					c.Seen = "[" + c.Result + "]\nshort"
				}
			}
			return nil
		})
		s := four()
		s.Turns = append(s.Turns, []fake.Did{did("read", "5")})
		r := e.ran(s)
		want := []string{"[r1]\n" + s.Turns[0][0].Body, "[r2]\nshort", "[r3]\n" + s.Turns[2][0].Body, "[r4]\n" + s.Turns[3][0].Body, "[r5]\n" + s.Turns[4][0].Body}
		if !slices.Equal(r.Results, want) {
			e.fail("the last request shows %.60q, want %.60q", r.Results, want)
		}
		if got := r.Notes(harnesses.Compacted); !slices.Equal(got, []harnesses.Note{{Kind: harnesses.Compacted, By: "shortens", Tool: "read", Text: "[r2]\nshort"}}) {
			e.fail("the notes are %+v, want the one result as it is now", got)
		}
	}},
	{"agentloop/tool-result", func(e *env) {
		// A listener replaces what the model sees of a result, and what is stored stays.
		e.result("replaces", func(o *agentloop.Outcome) error {
			e.hears(fmt.Sprintf("%s %d %s %s %v", o.Call.Tool, len(o.Earlier()), o.Pillar, o.Kind, o.Stored.Status))
			if o.Call.Tool == "read" {
				o.Replace("WITHHELD")
			}
			return nil
		})
		s := four()
		s.Turns = [][]fake.Did{{did("look", "1"), did("read", "2")}, {did("look", "3")}}
		r := e.ran(s)
		if want := []string{"look 0 incident ask ok", "read 1 incident ask ok", "look 2 incident ask ok"}; !slices.Equal(e.heard, want) {
			e.fail("the listener heard %q, want %q", e.heard, want)
		}
		if len(r.Results) != 3 || r.Results[1] != "[r2]\nWITHHELD" || r.Results[0] != "[r1]\n"+s.Turns[0][0].Body {
			e.fail("the last request shows %.60q, want the second result replaced", r.Results)
		}
		var seen []string
		for _, x := range r.Steps {
			if x.ToolResult != nil {
				seen = append(seen, x.ToolResult.Seen)
			}
		}
		if want := []string{"", "[r2]\nWITHHELD", ""}; !slices.Equal(seen, want) {
			e.fail("the steps of the results say that the model saw %q, want %q", seen, want)
		}
	}},
	{"agentloop/tool-result-loosens", func(e *env) {
		for what, do := range map[string]func(*agentloop.Outcome) error{
			"stored":  func(o *agentloop.Outcome) error { o.Stored.Body = "[r1]\nINVENTED"; return nil },
			"id":      func(o *agentloop.Outcome) error { o.Seen.Body = "INVENTED"; return nil },
			"nothing": func(o *agentloop.Outcome) error { o.Seen = nil; return nil },
			"long":    func(o *agentloop.Outcome) error { o.Replace(strings.Repeat("a", tools.MaxOutput)); return nil },
			"error":   func(*agentloop.Outcome) error { return errors.New("no") },
		} {
			on := true
			e.result(what, func(o *agentloop.Outcome) error {
				if on {
					return do(o)
				}
				return nil
			})
			if r := e.plays("acme", four()); !strings.Contains(r.Failure, "listener "+what) || strings.Contains(r.Failure, "INVENTED") {
				e.fail("a listener that changes a result (%s) ends the run as %q, want its row", what, r.Failure)
			}
			on = false
		}
	}},
	{"agentloop/tenants", func(e *env) {
		// The run of a tenant reaches the rows of the process and of its own tree.
		for _, id := range []string{"all", "@acme/mine", "@globex/theirs"} {
			e.pre(id, agentloop.StageBudget, func(p *agentloop.Plan) error { e.hears(id); return nil })
			e.result(id+"-result", func(*agentloop.Outcome) error { e.hears(id + "-result"); return nil })
		}
		s := four()
		s.Turns = s.Turns[:1]
		if r := e.plays("globex", s); r.Failure != "" {
			e.fail("the run has no answer: %s", r.Failure)
		}
		slices.Sort(e.heard)
		if want := []string{"@globex/theirs", "@globex/theirs", "@globex/theirs-result", "all", "all", "all-result"}; !slices.Equal(e.heard, want) {
			e.fail("a run of globex reaches %q, want %q", e.heard, want)
		}
	}},
	{"agentloop/audience", func(e *env) {
		// The copy of an artifact's row in the tree of another tenant is in the audience of every run,
		// and hears nothing of it (ADR-065 decision 7). That of the tenant's own tree hears once.
		_, _, dir := deftest.Consume(e.t, e.root, tenants.Key)
		aud, err := dir.Audience(tenantsfake.As(e.t.Context(), "acme"))
		if err != nil {
			e.fail("the audience of acme: %v", err)
		}
		for _, tenant := range []string{"acme", "globex"} {
			id := "@" + tenant + "/copy"
			tree, err := compositionfake.UnderIn(e.t.Context(), e.tree(tenant), "conformance/pack")
			if err != nil {
				e.fail("the tree of %s: %v", tenant, err)
			}
			if !slices.ContainsFunc(aud, func(a kernel.Audience) bool { return a.Matches(tree) }) {
				e.fail("the root has no audience of the rows of artifacts, so the case shows nothing")
			}
			e.at(tree, id, []kernel.HookUse{agentloop.PreStep.Use(agentloop.StageBudget)}, func(c *kernel.Context) {
				agentloop.OnPreStep(c, agentloop.StageBudget, func(_ context.Context, p *agentloop.Plan) error {
					e.hears(id)
					if tenant == "globex" {
						p.Directive, p.Why = agentloop.Stop, harnesses.Budgeted
					}
					return nil
				})
			})
			e.at(tree, id+"-result", []kernel.HookUse{agentloop.ToolResult.Use(kernel.DefaultStage)}, func(c *kernel.Context) {
				agentloop.OnToolResult(c, func(context.Context, *agentloop.Outcome) error { e.hears(id + "-result"); return nil })
			})
		}
		s := four()
		s.Turns = s.Turns[:1]
		r := e.plays("acme", s)
		slices.Sort(e.heard)
		if want := []string{"@acme/copy", "@acme/copy", "@acme/copy-result"}; r.Failure != "" || !slices.Equal(e.heard, want) {
			e.fail("a run of acme reaches %q and ends with %q, want %q and an answer", e.heard, r.Failure, want)
		}
	}},
	{"agentloop/dispose", func(e *env) {
		_, _, v := deftest.Consume(e.t, e.root, agentloop.Key)
		if n := reflect.TypeOf(v).NumMethod(); n != 0 {
			e.fail("the loop serves %d methods that the definition does not have", n)
		}
		deftest.Dispose(e.t, e.root, e.Fiber)
		if r, err := e.Play(tenantsfake.As(e.t.Context(), "acme"), four()); err == nil && r.Failure == "" {
			e.fail("after the release of the loop a run ends as %+v, want none", r)
		}
	}},
}

// loosens holds the provider to the comparison: each change that is no tightening fails the run, with
// the id of the row, and nothing more is asked of the model.
func loosens(e *env) {
	e.pre("another", agentloop.StageFailures, func(p *agentloop.Plan) error {
		if p.Spent.Steps == 2 {
			p.Tell("mine", "OF ANOTHER ONE")
		}
		return nil
	})
	var do func(*agentloop.Plan) error
	e.pre("loosens", agentloop.StageCompaction, func(p *agentloop.Plan) error {
		if p.Spent.Steps == 3 {
			return do(p)
		}
		return nil
	})
	first := func(p *agentloop.Plan) *agentloop.Call { return &p.History.Steps[0].Calls[0] }
	for what, change := range map[string]func(*agentloop.Plan) error{
		"a tool more":                     func(p *agentloop.Plan) error { p.Tools = append(p.Tools, "write"); return nil },
		"no notice of another":            func(p *agentloop.Plan) error { p.Notices = nil; return nil },
		"another notice of another":       func(p *agentloop.Plan) error { p.Notices[0].Text = "MINE"; return nil },
		"two notices":                     func(p *agentloop.Plan) error { p.Tell("a", "a"); p.Tell("b", "b"); return nil },
		"an empty notice":                 func(p *agentloop.Plan) error { p.Tell("a", " "); return nil },
		"a directive that is none":        func(p *agentloop.Plan) error { p.Directive = -1; return nil },
		"no reason":                       func(p *agentloop.Plan) error { p.Directive = agentloop.AnswerNow; return nil },
		"a tier that the run has not":     func(p *agentloop.Plan) error { p.Tier = "best"; return nil },
		"another first message":           func(p *agentloop.Plan) error { p.History.First[0].Text = "INVENTED"; return nil },
		"no answer keys":                  func(p *agentloop.Plan) error { p.History.First = p.History.First[:0]; return nil },
		"a step less":                     func(p *agentloop.Plan) error { p.History.Steps = p.History.Steps[1:]; return nil },
		"another text of the model":       func(p *agentloop.Plan) error { p.History.Steps[0].Text = "INVENTED"; return nil },
		"a shorter result of the last":    func(p *agentloop.Plan) error { p.History.Steps[2].Calls[0].Seen = ""; return nil },
		"a shorter result of the one but": func(p *agentloop.Plan) error { p.History.Steps[1].Calls[0].Seen = ""; return nil },
		"a longer result":                 func(p *agentloop.Plan) error { first(p).Seen += "INVENTED"; return nil },
		"another status":                  func(p *agentloop.Plan) error { first(p).Status = tools.Failed; return nil },
		"other arguments":                 func(p *agentloop.Plan) error { first(p).Args = []byte(`{"q":"INVENTED"}`); return nil },
		"an error":                        func(*agentloop.Plan) error { return errors.New("no") },
		"a panic":                         func(*agentloop.Plan) error { panic("no") },
	} {
		do = change
		r := e.plays("acme", four())
		if !strings.Contains(r.Failure, "listener loosens") || len(r.Offered) != 3 {
			e.fail("a listener that leaves %s ends the run as %q after %d requests, want its row and 3", what, r.Failure, len(r.Offered))
		}
	}
	// A directive stands, whoever set it.
	e.pre("first", agentloop.StageRepeat, func(p *agentloop.Plan) error {
		if p.Spent.Steps == 3 {
			p.Answer(harnesses.NoProgress)
		}
		return nil
	})
	for what, change := range map[string]func(*agentloop.Plan) error{
		"the loop go on": func(p *agentloop.Plan) error { p.Directive, p.Why = agentloop.Continue, ""; return nil },
		"another reason": func(p *agentloop.Plan) error { p.Why = harnesses.Deadline; return nil },
	} {
		do = change
		if r := e.plays("acme", four()); !strings.Contains(r.Failure, "listener loosens") {
			e.fail("a listener that lets %s ends the run as %q, want its row", what, r.Failure)
		}
	}
}
