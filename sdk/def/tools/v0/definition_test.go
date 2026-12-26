// SPDX-License-Identifier: Apache-2.0

package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{tools.Key}, Signed: []string{"tools/post-execute"},
		Hooks:   []deftest.Hook{deftest.Gate(tools.PreExecute), deftest.Waterfall(tools.PostExecute.Waterfall)},
		Provide: func(c *kernel.Context) error { return tools.Key.Provide(c, nil) }})
}

// The wire form carries every field of the Go types, under its name in snake case, so that the
// adapter can be generated from it.
func TestTheProtoCarriesEveryField(t *testing.T) {
	b, err := os.ReadFile("tools.proto")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []any{tools.ToolSpec{}, tools.Operation{}, tools.InvokeRequest{}, tools.InvokeResult{}, tools.Reference{}, tools.Options{}} {
		typ := reflect.TypeOf(x)
		_, body, ok := strings.Cut(string(b), "\nmessage "+typ.Name()+" {\n")
		if !ok {
			t.Errorf("the proto has no message %s", typ.Name())
			continue
		}
		body, _, _ = strings.Cut(body, "\n}")
		var want, got []string
		for i := range typ.NumField() {
			want = append(want, snake(typ.Field(i).Name))
		}
		for _, l := range strings.Split(body, "\n") {
			if decl, _, ok := strings.Cut(l, " = "); ok && !strings.Contains(decl, "//") {
				got = append(got, strings.TrimSuffix(decl[strings.LastIndex(decl, " ")+1:], "_")) // a word that a language of an SDK keeps
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("the message %s has the fields %v, and the Go type %v", typ.Name(), got, want)
		}
	}
}

func snake(name string) string {
	var b strings.Builder
	for i, r := range name {
		if i > 0 && 'A' <= r && r <= 'Z' && name != "ID" {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

const params = `{"type":"object","additionalProperties":false,"required":["operation"],"properties":{
	"operation":{"type":"string","enum":["range","labels"],"description":"What to read."},"query":{"type":"string","pattern":"^[^;]*$"},
	"from":{"type":"string"},"to":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":50},"ratio":{"type":"number"},"old":{"type":"boolean"},
	"kinds":{"type":"array","items":{"type":"string","enum":["a","b"]}},"selector":{"type":"object","additionalProperties":{"type":"string"}}}}`

func spec() *tools.ToolSpec {
	return &tools.ToolSpec{Name: "tool-metrics-query", Description: "Reads metrics.", Params: json.RawMessage(params), Effects: tools.Read,
		Operations: []tools.Operation{{Name: "range", Needs: []string{"query", "from", "to", "limit"}}, {Name: "labels", Needs: []string{"limit"}}},
		Signal:     tools.Metrics, Dialect: "PromQL", ScopeNote: "Metrics of the cluster", Prerequisites: []string{"A metrics store is set for the tenant"}}
}

func TestCheckOfASpec(t *testing.T) {
	bare := &tools.ToolSpec{Name: "a", Description: "Reads.", Params: json.RawMessage(`{"type":"object"}`), Effects: tools.Write, Permission: tenants.IncidentsAct}
	for _, s := range []*tools.ToolSpec{spec(), bare} {
		if err := s.Check(); err != nil {
			t.Error(err)
		}
	}
	schema := func(s string) func(*tools.ToolSpec) {
		return func(spec *tools.ToolSpec) { spec.Operations, spec.Params = nil, json.RawMessage(s) }
	}
	for name, change := range map[string]func(*tools.ToolSpec){
		"no name":                           func(s *tools.ToolSpec) { s.Name = "" },
		"a name with a dot":                 func(s *tools.ToolSpec) { s.Name = "a.b" },
		"a long name":                       func(s *tools.ToolSpec) { s.Name = strings.Repeat("a", 65) },
		"no description":                    func(s *tools.ToolSpec) { s.Description = "" },
		"no effects":                        func(s *tools.ToolSpec) { s.Effects = "" },
		"an unknown permission":             func(s *tools.ToolSpec) { s.Permission = "incident.view" },
		"a permission of the platform":      func(s *tools.ToolSpec) { s.Permission = tenants.ManagePlatform },
		"the permission of no person":       func(s *tools.ToolSpec) { s.Permission = tenants.ModelsUse },
		"an unknown signal":                 func(s *tools.ToolSpec) { s.Signal = "metric" },
		"a dialect of 41 bytes":             func(s *tools.ToolSpec) { s.Dialect = strings.Repeat("a", 41) },
		"a scope note of 121 bytes":         func(s *tools.ToolSpec) { s.ScopeNote = strings.Repeat("a", 121) },
		"a scope note of two lines":         func(s *tools.ToolSpec) { s.ScopeNote = "a\nb" },
		"a dialect with a control":          func(s *tools.ToolSpec) { s.Dialect = "a\x1b[31m" },
		"an empty prerequisite":             func(s *tools.ToolSpec) { s.Prerequisites = []string{""} },
		"a runbook of two lines":            func(s *tools.ToolSpec) { s.Runbook = "a\nb" },
		"an operation that is no parameter": func(s *tools.ToolSpec) { s.Operations[0].Name = "instant" },
		"an operation that is there twice":  func(s *tools.ToolSpec) { s.Operations[0].Name = "labels" },
		"an operation left out":             func(s *tools.ToolSpec) { s.Operations = s.Operations[:1] },
		"a need that is no parameter":       func(s *tools.ToolSpec) { s.Operations[0].Needs = []string{"at"} },
		"no params":                         func(s *tools.ToolSpec) { s.Params = nil },
		"an operation that is optional": func(s *tools.ToolSpec) {
			s.Params = json.RawMessage(strings.Replace(params, `"required":["operation"]`, `"required":[]`, 1))
		},
		"params that are a list":         schema(`[]`),
		"params of a text":               schema(`{"type":"string"}`),
		"a keyword that nobody checks":   schema(`{"type":"object","properties":{"a":{"type":"string","format":"date-time"}}}`),
		"a keyword at the root":          schema(`{"type":"object","anyOf":[]}`),
		"a type that is none":            schema(`{"type":"object","properties":{"a":{"type":"text"}}}`),
		"a type that is a list":          schema(`{"type":"object","properties":{"a":{"type":["string","null"]}}}`),
		"an enum with no entry":          schema(`{"type":"object","properties":{"a":{"enum":[]}}}`),
		"a pattern that does not read":   schema(`{"type":"object","properties":{"a":{"pattern":"("}}}`),
		"a minimum that is no number":    schema(`{"type":"object","properties":{"a":{"minimum":"1"}}}`),
		"a keyword in a list of objects": schema(`{"type":"object","properties":{"a":{"type":"array","items":{"$ref":"#"}}}}`),
	} {
		s := spec()
		change(s)
		if err := s.Check(); !errors.Is(err, tools.ErrSpec) {
			t.Errorf("%s: Check = %v, want ErrSpec", name, err)
		}
	}
	if err := (*tools.ToolSpec)(nil).Check(); !errors.Is(err, tools.ErrSpec) {
		t.Errorf("Check of nothing = %v, want ErrSpec", err)
	}
}

func TestCheckArgs(t *testing.T) {
	s := spec()
	good := func(more string) string { return `{"operation":"labels","limit":5` + more + `}` }
	for args, op := range map[string]string{
		good(``): "labels", good(`,"ratio":0.5,"old":false,"kinds":["a","b"],"selector":{"app":"x"}`): "labels", good(`,"ratio":2`): "labels",
		`{"operation":"range","query":"up","from":"a","to":"b","limit":50}`: "range",
	} {
		if err := s.CheckArgs([]byte(args)); err != nil || s.Operation([]byte(args)) != op {
			t.Errorf("CheckArgs(%s) = %v of the operation %q, want none of %q", args, err, s.Operation([]byte(args)), op)
		}
	}
	for args, want := range map[string][]string{
		``: {"one JSON object"}, `[]`: {"one JSON object"}, `null`: {"one JSON object"}, `{"operation":"labels","limit":5}{}`: {"one JSON object"}, `{"operation":`: {"one JSON object"},
		`{"limit":5}`: {"operation is required"}, `{"operation":"SECRET","limit":5}`: {"operation is none of", "range"},
		good(`,"tenant":"SECRET"`): {"tenant", "the fields are"}, good(`,"Limit":5000`): {"Limit", "capitals"},
		`{"operation":"labels","limit":0}`: {"limit", "minimum of 1"}, `{"operation":"labels","limit":51}`: {"limit", "maximum of 50"},
		`{"operation":"labels","limit":"5"}`: {"limit", "integer"}, `{"operation":"labels","limit":1.5}`: {"limit", "integer"}, `{"operation":"labels","limit":null}`: {"limit", "integer"},
		`{"operation":"labels","limit":1e400}`: {"limit", "integer"}, good(`,"ratio":1e400`): {"ratio", "range"}, good(`,"query":"SECRET;"`): {"query", "match"},
		good(`,"kinds":["a","SECRET"]`): {"kinds[1]", "none of"}, good(`,"kinds":"a"`): {"kinds", "array"}, good(`,"selector":{"app":1}`): {"selector.app", "string"}, good(`,"old":"true"`): {"old", "boolean"},
		`{"operation":"labels"}`:                                      {"labels needs limit", "no limit"},
		`{"operation":"range","query":"up","limit":5}`:                {"range needs query, from, to, limit", "no from, to"},
		good(`,"query":"` + strings.Repeat("a", tools.MaxArgs) + `"`): {"longer than"},
	} {
		err := s.CheckArgs([]byte(args))
		if !errors.Is(err, tools.ErrArguments) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("CheckArgs(%.80s) = %v, want ErrArguments with no value of the call", args, err)
			continue
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("CheckArgs(%.80s) = %v, want %q in it", args, err, w)
			}
		}
	}
	open := &tools.ToolSpec{Name: "a", Params: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","maximum":5}}}`)}
	if err := open.CheckArgs([]byte(`{"other":1}`)); err != nil {
		t.Errorf("a schema that is open refuses another field: %v", err)
	}
	if err := open.CheckArgs([]byte(`{"LIMIT":6}`)); !errors.Is(err, tools.ErrArguments) {
		t.Errorf("a field that a tool in Go reads as limit passes: %v", err)
	}
	typed := &tools.ToolSpec{Name: "a", Params: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","maximum":5}},"additionalProperties":{"type":"integer"}}`)}
	if err := typed.CheckArgs([]byte(`{"other":9}`)); err != nil {
		t.Errorf("a schema with a type for each other field refuses one of it: %v", err)
	}
	if err := typed.CheckArgs([]byte(`{"Limit":6}`)); !errors.Is(err, tools.ErrArguments) {
		t.Errorf("a field that a tool in Go reads as limit passes as another one: %v", err)
	}
	if op := open.Operation([]byte(`{"operation":"x"}`)); op != "" {
		t.Errorf("a tool with no operations has the operation %q", op)
	}
}

// A run is told what each operation needs, and by whom the tool is asked for.
func TestOffered(t *testing.T) {
	s := spec()
	got := s.Offered()
	if want := "Reads metrics.\nBy operation: range needs query, from, to, limit; labels needs limit."; got.Description != want || got.Permission != tenants.IncidentsView {
		t.Errorf("Offered = %q for %q, want %q for %q", got.Description, got.Permission, want, tenants.IncidentsView)
	}
	if s.Description != "Reads metrics." || s.Permission != "" {
		t.Errorf("Offered changes the spec: %+v", s)
	}
	plain := tools.ToolSpec{Description: "Reads.", Permission: tenants.ChatAsk}
	if got := plain.Offered(); !reflect.DeepEqual(got, plain) {
		t.Errorf("Offered of a tool with no operation = %+v", got)
	}
}

func TestOptionsAndRuns(t *testing.T) {
	for _, o := range []tools.Options{{Pillars: []string{""}}, {Pillars: []string{"a", "a"}}} {
		if err := o.Check(); !errors.Is(err, tools.ErrOptions) {
			t.Errorf("Check of %+v = %v, want ErrOptions", o, err)
		}
	}
	o := tools.Options{Pillars: []string{"incident", "compliance"}}
	run := tools.Run{ID: "r", Pillar: "incident", Kind: "ask", Actor: tools.PlatformActor, Tools: []string{"b"}}
	if err := errors.Join(o.Check(), tools.Options{}.Check(), run.Check()); err != nil {
		t.Error(err)
	}
	if !run.Gets("a", o) || !run.Gets("b", tools.Options{}) || run.Gets("a", tools.Options{}) || run.Gets("a", tools.Options{Pillars: []string{"compliance"}}) {
		t.Error("a run gets the tools of its set and those whose rows name its pillar, and no other")
	}
	for _, change := range []func(*tools.Run){func(r *tools.Run) { r.ID = "" }, func(r *tools.Run) { r.Pillar = "" }, func(r *tools.Run) { r.Kind = "" }, func(r *tools.Run) { r.Actor = "" }} {
		r := run
		change(&r)
		if err := r.Check(); !errors.Is(err, tools.ErrRun) {
			t.Errorf("Check of %+v = %v, want ErrRun", r, err)
		}
	}
}

func TestAnswer(t *testing.T) {
	ref := &tools.Reference{Query: "up", From: time.Unix(1, 0)}
	given := &tools.InvokeResult{Body: "a\x00b\xff", Notes: []string{"two\nlines"}, Reference: ref, Whole: "not of a tool"}
	got := tools.Answer(given, nil)
	if want := (&tools.InvokeResult{Status: tools.OK, Body: "a\uFFFDb\uFFFD", Notes: []string{"two lines"}, Reference: &tools.Reference{Query: "up", From: time.Unix(1, 0)}}); !reflect.DeepEqual(got, want) {
		t.Errorf("Answer = %+v, want %+v", got, want)
	}
	if got.Reference == ref {
		t.Error("the answer shares its reference with the tool")
	}
	for _, c := range []struct {
		r    *tools.InvokeResult
		err  error
		want tools.Status
	}{
		{nil, fmt.Errorf("far: %w", context.DeadlineExceeded), tools.Timeout}, {nil, fmt.Errorf("far: %w", tools.ErrUnavailable), tools.Unavailable}, {nil, kernel.ErrInactive, tools.Unavailable},
		{nil, errors.New("far"), tools.Failed}, {given, errors.New("far"), tools.Failed}, {nil, nil, tools.Failed}, {&tools.InvokeResult{Status: "fine"}, nil, tools.Failed},
		{&tools.InvokeResult{Body: strings.Repeat("a", tools.MaxBody+1)}, nil, tools.Failed}, {&tools.InvokeResult{Status: tools.Refused, Body: "limit", Reference: ref}, nil, tools.Refused},
	} {
		got := tools.Answer(c.r, c.err)
		if got.Status != c.want || got.Body == "" || got.Reference != nil || got.Status.Failure() != (c.want != tools.Refused) || got.Err() == nil {
			t.Errorf("Answer(%v, %v) = %+v, want the status %s, a text and no reference", c.r != nil, c.err, got, c.want)
		}
		if c.err != nil && c.want == tools.Failed && !strings.Contains(got.Body, "far") {
			t.Errorf("the model is not told why the tool failed: %q", got.Body)
		}
	}
	if err := (&tools.InvokeResult{Status: tools.OK}).Err(); err != nil || tools.OK.Failure() {
		t.Errorf("Err of a call that was served = %v", err)
	}
}

func TestFinish(t *testing.T) {
	r := &tools.InvokeResult{Body: "one\ntwo\n", Notes: []string{"The store had more."}}
	if r.Finish(tools.MinOutput, false); r.Body != "one\ntwo\nThe store had more." || r.Whole != "" || r.Notes != nil {
		t.Errorf("Finish of a short answer = %+v", r)
	}
	r = &tools.InvokeResult{Body: "one"}
	if r.Finish(tools.MinOutput, true); r.Body != "one\n"+tools.ReplacedNote {
		t.Errorf("Finish of an answer with a pseudonym = %q", r.Body)
	}
	for name, body := range map[string]string{"lines": strings.Repeat("a line of the log\n", 400), "one line": strings.Repeat("é", 4000), "notes": "short"} {
		notes := []string{"The store had more."}
		if name == "notes" {
			notes = append(notes, strings.Repeat("w", 8000))
		}
		r := &tools.InvokeResult{Body: body, Notes: notes}
		r.Finish(tools.MinOutput, true)
		if len(r.Body) > tools.MinOutput || !utf8.ValidString(r.Body) || !strings.Contains(r.Body, "The store had more.") || !strings.Contains(r.Body, tools.ReplacedNote) || !strings.Contains(r.Body, fmt.Sprintf("of %d bytes", len(body))) {
			t.Errorf("%s: Finish = %d bytes %q; want %d at most, with the note of the tool and what is missing", name, len(r.Body), r.Body, tools.MinOutput)
		}
		if len(r.Body) < tools.MinOutput/2 {
			t.Errorf("%s: Finish leaves %d bytes of %d", name, len(r.Body), tools.MinOutput)
		}
		if !strings.HasPrefix(r.Whole, body) || !strings.Contains(r.Whole, tools.ReplacedNote) {
			t.Errorf("%s: the whole text is %d bytes", name, len(r.Whole))
		}
	}
}
