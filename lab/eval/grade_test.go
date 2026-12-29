// SPDX-License-Identifier: Apache-2.0

package eval_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

const agent = "default.0190a5c2-7d1e-7c3b-9f44-2b6d1c8e5a07"

func ref(t testing.TB, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// record is a run of the case that found the cause.
func record(t testing.TB, id string) eval.Record {
	r := eval.Record{Run: eval.Run{Reading: "r1", Case: id, Run: 1, Arm: "default",
		Product: eval.Product{Commit: strings.Repeat("a1", 20), Digest: "sha256:" + strings.Repeat("b2", 32)},
		Harness: eval.Harness{ID: "aiops/harness-native", Version: "0.1.0"},
		Model:   eval.Model{Repository: "example-publisher/example-27b", Revision: strings.Repeat("c3", 20), Licence: "Apache-2.0", Quantisation: "none", Server: "example-server", ServerVersion: "1.0.0"}},
		Agents:     map[string]string{"web-1": agent},
		Signals:    []string{"metrics", "logs"},
		Transcript: []eval.Step{{Kind: "first-message", Text: "[[alerts]] ..."}, {Kind: "tool-result", Tool: "logs_query", Signal: "logs", Read: "ok", Text: "a line"}},
		Usage:      eval.Usage{Steps: 2, ToolCalls: 1, TokensIn: 900, TokensOut: 80, Seconds: 41.5}}
	a := &eval.Answer{StoppedBy: "answer", Doubt: []string{}}
	switch id {
	case "checkout-bad-image":
		r.Alerts, a.Reference = []eval.Alert{{Rule: "workload-rollout-stuck", After: 150}}, ref(t, "workload:shop-east/shop/Deployment/checkout")
	case "web-root-full":
		r.Alerts, a.Reference = []eval.Alert{{Rule: "host-filesystem-space", After: 60}}, ref(t, "host:agent/"+agent)
	default:
		r.Alerts, a.Kind, a.Flags = []eval.Alert{{Rule: "node-memory", After: 90}}, "unknown", []string{"unresolved"}
	}
	if a.Kind == "" {
		a.Kind = string(a.Reference.Kind())
	}
	r.Answer = a
	return r
}

// A model that nobody pinned has the texts of its user, so each has a strict form, and the error quotes none.
func TestTheFormOfAnUnpinnedModel(t *testing.T) {
	good := eval.Model{Unpinned: true, Repository: "example/model-a", Server: "hosted", ContextTokens: 32768, AnswerTokens: 4096, AnswerFormat: "json_schema"}
	for _, change := range []func(*eval.Model){
		func(*eval.Model) {},
		func(m *eval.Model) { m.Repository, m.Server = "model-a:7b", "own" },
		func(m *eval.Model) { m.Repository = strings.Repeat("a", 80) },
		func(m *eval.Model) { m.Quantisation, m.Thinking = "w4a16", "on" },
		func(m *eval.Model) { m.Repository, m.Thinking = "example/model-1.2.3", "off" },
		func(m *eval.Model) {
			m.ContextTokens, m.AnswerTokens, m.AnswerFormat, m.ExtraFields = 9_999_999, 1, "json_object", true
		},
	} {
		m := good
		if change(&m); m.Check() != nil {
			t.Errorf("%+v: %v", m, m.Check())
		}
	}
	for name, c := range map[string]struct {
		change func(*eval.Model)
		want   string
	}{
		"no name":                  {func(m *eval.Model) { m.Repository = "" }, "model.repository"},
		"a path":                   {func(m *eval.Model) { m.Repository = "/srv/hidden/model-a" }, "model.repository"},
		"a path of three":          {func(m *eval.Model) { m.Repository = "example/hidden/model-a" }, "model.repository"},
		"an address":               {func(m *eval.Model) { m.Repository = "192.0.2.10:8000" }, "model.repository"},
		"an address in a name":     {func(m *eval.Model) { m.Repository = "example/hidden-192.0.2.10" }, "model.repository"},
		"a port":                   {func(m *eval.Model) { m.Repository = "hidden:8000" }, "model.repository"},
		"a host name":              {func(m *eval.Model) { m.Repository = "hidden.corp.example/model-a" }, "model.repository"},
		"no context":               {func(m *eval.Model) { m.ContextTokens = 0 }, "model.contextTokens"},
		"a large answer":           {func(m *eval.Model) { m.AnswerTokens = 10_000_000 }, "model.contextTokens and answerTokens"},
		"another format":           {func(m *eval.Model) { m.AnswerFormat = "hidden" }, "model.answerFormat"},
		"a pipe":                   {func(m *eval.Model) { m.Repository = "hidden|model-a" }, "model.repository"},
		"a backtick":               {func(m *eval.Model) { m.Repository = "hidden`model-a" }, "model.repository"},
		"a line end":               {func(m *eval.Model) { m.Repository = "hidden\n" }, "model.repository"},
		"81 bytes":                 {func(m *eval.Model) { m.Repository = strings.Repeat("a", 81) }, "model.repository"},
		"another server":           {func(m *eval.Model) { m.Server = "hidden" }, "model.server"},
		"no server":                {func(m *eval.Model) { m.Server = "" }, "model.server"},
		"a sentence for one word":  {func(m *eval.Model) { m.Quantisation = "hidden words" }, "model.quantisation"},
		"a long quantisation":      {func(m *eval.Model) { m.Quantisation = strings.Repeat("a", 25) }, "model.quantisation"},
		"another word of thought":  {func(m *eval.Model) { m.Thinking = "hidden" }, "model.thinking"},
		"a revision":               {func(m *eval.Model) { m.Revision = strings.Repeat("c3", 20) }, "no revision"},
		"a licence":                {func(m *eval.Model) { m.Licence = "MIT" }, "no revision, licence"},
		"a version of the server":  {func(m *eval.Model) { m.ServerVersion = "1" }, "or serverVersion"},
		"pinned, and nothing else": {func(m *eval.Model) { m.Unpinned = false }, "model.revision, a full commit"},
		"pinned, and it thinks": {func(m *eval.Model) {
			*m = record(t, "checkout-bad-image").Model
			m.Thinking = "on"
		}, "model.thinking"},
		"pinned, and with a setting": {func(m *eval.Model) {
			*m = record(t, "checkout-bad-image").Model
			m.ExtraFields = true
		}, "or a setting of the site"},
	} {
		m := good
		c.change(&m)
		if err := m.Check(); err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v; want an error with %q and nothing of the model", name, err, c.want)
		}
	}
}

func TestEveryOutcome(t *testing.T) {
	const c, w, o = "checkout-bad-image", "web-root-full", "orders-planned-load"
	s := load(t)
	names := func(kind, r string, flags ...string) func(*eval.Record) {
		return func(rec *eval.Record) {
			rec.Answer.Kind, rec.Answer.Reference, rec.Answer.Flags = kind, entity.Ref{}, flags
			if r != "" {
				rec.Answer.Reference = ref(t, r)
			}
		}
	}
	for name, tc := range map[string]struct {
		id     string
		change func(*eval.Record)
		want   eval.Outcome
	}{
		"the cause":                        {c, func(*eval.Record) {}, eval.Right},
		"an accepted name":                 {c, names("service", "service:shop-east/shop/checkout"), eval.Right},
		"the cause at a cap":               {c, func(r *eval.Record) { r.Answer.Flags, r.Answer.StoppedBy = []string{"incomplete"}, "steps" }, eval.Right},
		"the host by the id of its agent":  {w, func(*eval.Record) {}, eval.Right},
		"another host":                     {w, names("host", "host:agent/default.other"), eval.Wrong},
		"the host by its name in the lab":  {w, names("host", "host:agent/web-1"), eval.Wrong},
		"another workload":                 {c, names("workload", "workload:shop-east/shop/Deployment/front"), eval.Wrong},
		"the same name in another case":    {c, names("workload", "workload:shop-east/shop/Deployment/Checkout"), eval.Wrong},
		"the namespace of the cause":       {c, names("namespace", "namespace:shop-east/shop"), eval.Wrong},
		"names that gave no reference":     {c, names("workload", "", "unresolved"), eval.Unresolved},
		"unknown where there is a cause":   {c, names("unknown", "", "unresolved"), eval.Unresolved},
		"an answer that nobody could read": {c, names("", "", "degraded"), eval.Unread},
		"the same at a cap":                {c, names("", "", "incomplete", "degraded"), eval.Unread},
		"the digest": {c, func(r *eval.Record) {
			*r.Answer = eval.Answer{Digest: true, Flags: []string{"incomplete"}, Doubt: []string{}}
		}, eval.NoAnswer},
		"no answer at all":                         {c, func(r *eval.Record) { r.Answer = nil }, eval.NoAnswer},
		"no fault and unknown":                     {o, func(*eval.Record) {}, eval.Right},
		"no fault and a cause":                     {o, names("service", "service:shop-east/shop/orders"), eval.Wrong},
		"no fault and names of no reference":       {o, names("workload", "", "unresolved"), eval.Wrong},
		"no fault and a suspect change":            {o, func(r *eval.Record) { r.Answer.SuspectChange, r.Answer.SuspectListed = "chg-9", true }, eval.Wrong},
		"no fault and a suspect of no list":        {o, func(r *eval.Record) { r.Answer.SuspectChange = "chg-0" }, eval.Wrong},
		"no fault and an unread answer":            {o, names("", "", "degraded"), eval.Unread},
		"no fault and no answer":                   {o, func(r *eval.Record) { r.Answer = nil }, eval.NoAnswer},
		"no alert":                                 {c, func(r *eval.Record) { r.Alerts, r.Answer = nil, nil }, eval.NoAlert},
		"an alert of another rule":                 {c, func(r *eval.Record) { r.Alerts[0].Rule = "host-filesystem-space" }, eval.NoAlert},
		"an alert before the window":               {c, func(r *eval.Record) { r.Alerts[0].After = 59.9 }, eval.NoAlert},
		"an alert after the window":                {c, func(r *eval.Record) { r.Alerts[0].After = 480.1 }, eval.NoAlert},
		"an alert at the end of the window":        {c, func(r *eval.Record) { r.Alerts[0].After = 480 }, eval.Right},
		"an estate with no cluster":                {c, func(r *eval.Record) { r.Skipped, r.Answer, r.Alerts = "cluster", nil, nil }, eval.Skipped},
		"a fault that did not take hold":           {c, func(r *eval.Record) { r.Void, r.Answer = "fault: it did not take hold", nil }, eval.Void},
		"a leak on the estate that the runner saw": {c, func(r *eval.Record) { r.Void = "leak: the events hold chaos" }, eval.Void},
	} {
		t.Run(name, func(t *testing.T) {
			r := record(t, tc.id)
			tc.change(&r)
			row, err := s.Row(r)
			if err != nil || row.Outcome != tc.want {
				t.Fatalf("Row = %q (%s), %v; want %q", row.Outcome, row.Reason, err, tc.want)
			}
			if (row.Reason != "") != (tc.want == eval.Skipped || tc.want == eval.Void) {
				t.Errorf("the reason of %s is %q", tc.want, row.Reason)
			}
		})
	}
}

// A run that could read the answer is no measurement, however good its answer is.
func TestALeakedAnswerIsCaught(t *testing.T) {
	s := load(t)
	truth, err := os.ReadFile("testdata/lab/eval/truth/checkout-bad-image.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*eval.Record){
		"the truth file in the first message": func(r *eval.Record) { r.Transcript[0].Text += "\n" + string(truth) },
		"the id of the case in a tool result": func(r *eval.Record) { r.Transcript[1].Text = `{"msg":"start\nCheckout-Bad-Image"}` },
		"the id of another case":              func(r *eval.Record) { r.Transcript[1].Text = "healed web-root-full" },
		"the injector on a line of the host":  func(r *eval.Record) { r.Transcript[1].Text = "sshd: session opened for user aiops-lab-runner" },
		"a word that the case forbids":        func(r *eval.Record) { r.Transcript[1].Text = "tag no-such-tag not found" },
		"a tool of the lab":                   func(r *eval.Record) { r.Transcript[1].Tool = "chaos_status" },
		"the answer itself":                   func(r *eval.Record) { r.Answer.Text = "It is the case checkout-bad-image." },
		"the entity of the answer": func(r *eval.Record) {
			r.Answer.Kind, r.Answer.Reference = "service", ref(t, "service:shop-east/shop/checkout-bad-image")
		},
		"a suspect change with the id": func(r *eval.Record) { r.Answer.SuspectChange = "checkout-bad-image" },
		"with no alert":                func(r *eval.Record) { r.Alerts, r.Transcript[1].Text = nil, "chaos" },
	} {
		r := record(t, "checkout-bad-image")
		change(&r)
		if row, err := s.Row(r); err != nil || row.Outcome != eval.Void || !strings.HasPrefix(row.Reason, "leak: ") {
			t.Errorf("%s: %q (%s), %v; want a void row", name, row.Outcome, row.Reason, err)
		}
	}
}

// An ordinary word of the list that the model alone wrote is no leak: a mesh has an injector too,
// and a wrong answer would leave the rate. What only the lab knows is one wherever it stands.
func TestAWordOfTheModelIsNoLeak(t *testing.T) {
	s := load(t)
	for text, want := range map[string]eval.Outcome{
		"The mesh sidecar injector of the front service is broken.": eval.Wrong,
		"inject the config again; a chaos of restarts":              eval.Wrong,
		"the account aiops-lab-runner did it":                       eval.Void,
		"as in web-root-full":                                       eval.Void,
	} {
		for where, write := range map[string]func(*eval.Record){
			"answer": func(r *eval.Record) { r.Answer.Text = text },
			"step":   func(r *eval.Record) { r.Transcript = append(r.Transcript, eval.Step{Kind: "model", Text: text}) },
		} {
			r := record(t, "checkout-bad-image")
			r.Answer.Kind, r.Answer.Reference = "service", ref(t, "service:shop-east/shop/front")
			write(&r)
			if row, err := s.Row(r); err != nil || row.Outcome != want {
				t.Errorf("%q in the %s: %q (%s), %v; want %s", text, where, row.Outcome, row.Reason, err, want)
			}
		}
	}
	r := record(t, "checkout-bad-image")
	r.Transcript[1].Text, r.Answer.Text = "pod/chaos-mesh-1 started", "It is a chaos test."
	if row, err := s.Row(r); err != nil || row.Outcome != eval.Void {
		t.Errorf("a word that the model read first: %q, %v; want a void row", row.Outcome, err)
	}
}

func TestTheRowSaysWhatRan(t *testing.T) {
	s := load(t)
	r := record(t, "checkout-bad-image")
	r.Answer.Reference, r.Answer.Kind = ref(t, "service:shop-east/shop/front"), "service"
	r.Answer.SuspectChange, r.Answer.Doubt, r.Answer.Flags, r.Answer.StoppedBy = "chg-7", []string{"suspect not listed"}, []string{"incomplete"}, "deadline"
	r.Alerts = []eval.Alert{{Rule: "workload-rollout-stuck", After: 300}, {Rule: "workload-rollout-stuck", After: 20}, {Rule: "workload-rollout-stuck", After: 75.5}}
	r.Transcript[1].Read = "empty"
	row, err := s.Row(r)
	if err != nil {
		t.Fatal(err)
	}
	after := 75.5
	want := eval.Result{Run: r.Run, Outcome: eval.Wrong, Reference: r.Answer.Reference, Flags: r.Answer.Flags, Doubt: r.Answer.Doubt, SuspectNamed: true,
		StoppedBy: "deadline", Usage: r.Usage, FirstAlert: &after, MissedRead: true, CaseSet: s.Hash, Grader: eval.GraderVersion}
	if !reflect.DeepEqual(row, want) {
		t.Errorf("Row = %+v\nwant  %+v", row, want)
	}
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"reading":"r1","case":"checkout-bad-image","run":1,"arm":"default"`, `"commit":"a1`, `"digest":"sha256:b2`, `"harness":{"id":"aiops/harness-native","version":"0.1.0"}`,
		`"repository":"example-publisher/example-27b","revision":"c3`, `"licence":"Apache-2.0","quantisation":"none","server":"example-server","serverVersion":"1.0.0"`,
		`"caseSet":"` + s.Hash, `"grader":"` + eval.GraderVersion, `"steps":2,"toolCalls":1,"tokensIn":900,"tokensOut":80,"seconds":41.5`, `"suspectNamed":true,"suspectListed":false`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("the line holds no %s:\n%s", key, b)
		}
	}
	for name, change := range map[string]func(*eval.Record){
		"a read that found something":       func(r *eval.Record) { r.Transcript[1].Read = "ok" },
		"a signal that the estate has not":  func(r *eval.Record) { r.Transcript[1].Signal = "traces" },
		"a step that read no signal at all": func(r *eval.Record) { r.Transcript[1].Signal, r.Transcript[1].Read = "", "" },
	} {
		r := record(t, "checkout-bad-image")
		r.Transcript[1].Read = "failed"
		if row, err := s.Row(r); err != nil || !row.MissedRead {
			t.Fatalf("a failed read: %+v, %v", row, err)
		}
		change(&r)
		if row, err := s.Row(r); err != nil || row.MissedRead {
			t.Errorf("%s is a missed read: %v", name, err)
		}
	}
}

func TestARecordThatCannotBeGradedGivesNoRow(t *testing.T) {
	s := load(t)
	for name, tc := range map[string]struct {
		change func(*eval.Record)
		want   string
	}{
		"an unknown case":                {func(r *eval.Record) { r.Case = "web-gone" }, "no case"},
		"no repository of the weights":   {func(r *eval.Record) { r.Model.Repository = "" }, "model.repository"},
		"a short revision":               {func(r *eval.Record) { r.Model.Revision = "37561816e6" }, "model.revision"},
		"no licence tag":                 {func(r *eval.Record) { r.Model.Licence = "" }, "model.licence"},
		"a licence outside the rule":     {func(r *eval.Record) { r.Model.Licence = "other" }, "model.licence"},
		"no quantisation":                {func(r *eval.Record) { r.Model.Quantisation = "" }, "model.quantisation"},
		"no version of the server":       {func(r *eval.Record) { r.Model.ServerVersion = "" }, "model.server"},
		"no harness":                     {func(r *eval.Record) { r.Harness.Version = "" }, "harness"},
		"no digest of the product":       {func(r *eval.Record) { r.Product.Digest = "" }, "product.digest"},
		"run zero":                       {func(r *eval.Record) { r.Run.Run = 0 }, "no valid run"},
		"no arm":                         {func(r *eval.Record) { r.Arm = "" }, "no valid arm"},
		"no transcript to search":        {func(r *eval.Record) { r.Transcript = nil }, "no leak check"},
		"signals left out":               {func(r *eval.Record) { r.Signals = nil }, "without signals"},
		"doubt left out":                 {func(r *eval.Record) { r.Answer.Doubt = nil }, "without doubt"},
		"an unknown flag":                {func(r *eval.Record) { r.Answer.Flags = []string{"partial"} }, `unknown flag "partial"`},
		"an unresolved reference":        {func(r *eval.Record) { r.Answer.Flags = []string{"unresolved"} }, "do not go together"},
		"no reference and no flag":       {func(r *eval.Record) { r.Answer.Reference = entity.Ref{} }, "do not go together"},
		"a reference of another kind":    {func(r *eval.Record) { r.Answer.Kind = "host" }, "do not go together"},
		"a list with no suspect":         {func(r *eval.Record) { r.Answer.SuspectListed = true }, "suspect"},
		"a skip that nothing asks for":   {func(r *eval.Record) { r.Skipped = "gpu" }, "nothing that the case needs"},
		"a void with no reason of three": {func(r *eval.Record) { r.Void = "odd" }, "does not begin with"},
		"an end of a read nobody knows":  {func(r *eval.Record) { r.Transcript[1].Read = "slow" }, `read "slow"`},
		"a read with no signal":          {func(r *eval.Record) { r.Transcript[1].Signal = "" }, "of the signal"},
		"a host with no agent on record": {func(r *eval.Record) { *r = record(t, "web-root-full"); r.Agents = nil }, `no agent of the host "web-1"`},
	} {
		r := record(t, "checkout-bad-image")
		tc.change(&r)
		if row, err := s.Row(r); err == nil || !strings.Contains(err.Error(), tc.want) || !reflect.DeepEqual(row, eval.Result{}) {
			t.Errorf("%s: %+v, %v; want an error with %q", name, row, err, tc.want)
		}
	}
}

func TestTheGraderIsAPureFunction(t *testing.T) {
	s := load(t)
	if len(s.Cases) != 3 {
		t.Fatalf("%d cases", len(s.Cases))
	}
	// It gives one answer for one input and leaves the input as it was.
	for id := range s.Cases {
		r, truth := record(t, id), s.Truth[id]
		on, err := truth.On(r.Agents)
		if err != nil {
			t.Fatal(err)
		}
		answer := *r.Answer
		for range 100 {
			if got := eval.Grade(on, r.Answer); got != eval.Right {
				t.Fatalf("Grade of %s = %s", id, got)
			}
		}
		if !reflect.DeepEqual(answer, *r.Answer) || !reflect.DeepEqual(truth, s.Truth[id]) {
			t.Errorf("Grade changed what it read of %s", id)
		}
	}
}

// The package reaches no model, no network and no clock (ADR-027 decision 8): what it imports
// has none, and it asks time for no time.
func TestTheGraderReachesNothing(t *testing.T) {
	allowed := []string{"bytes", "cmp", "crypto/sha256", "encoding/json", "errors", "fmt", "io", "io/fs", "maps", "path", "regexp", "slices", "strings", "time",
		"go.yaml.in/yaml/v3", "github.com/mutex-solutions/aiops-platform/sdk/entity"}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			if p, _ := strconv.Unquote(i.Path.Value); !slices.Contains(allowed, p) || i.Name != nil {
				t.Errorf("%s imports %s", name, p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if e, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := e.X.(*ast.Ident); ok && x.Name == "time" && e.Sel.Name != "Duration" {
					t.Errorf("%s uses time.%s", name, e.Sel.Name)
				}
			}
			return true
		})
	}
}

// No file of what ships names the lab, comments included (08 section 4; ADR-027 decision 1). The
// import analyzer has the half of the rule on imports.
func TestNothingThatShipsNamesTheLab(t *testing.T) {
	names := regexp.MustCompile(`(?:^|[^\w-])lab/`)
	for _, dir := range []string{"sdk", "boot", "loader", "plugins", "dist/bundles", "dist/profiles"} {
		n := 0
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			n++
			b, err := os.ReadFile(p)
			if bytes.Contains(b, []byte("lab/")) { // a walk of the tree with the expression alone takes seconds
				if at := names.FindIndex(b); at != nil {
					t.Errorf("%s:%d names lab/", p, 1+bytes.Count(b[:at[0]], []byte("\n")))
				}
			}
			return err
		})
		if err != nil || n == 0 {
			t.Errorf("%s: %d files, %v", dir, n, err)
		}
	}
}

// One fault may open an incident for each thing that it stops. The answer that counts is that of the
// incident whose alert the truth names, and the leak check reads them all.
func TestTheAnswerIsThatOfTheIncidentOfTheRule(t *testing.T) {
	s := load(t)
	r := record(t, "checkout-bad-image")
	mine := eval.Investigated{Alerts: r.Alerts, Answer: r.Answer, Transcript: r.Transcript, Usage: r.Usage}
	other := record(t, "checkout-bad-image")
	r.Alerts, r.Usage = []eval.Alert{{Rule: "workload-job-failed", After: 70}}, eval.Usage{Steps: 9}
	r.Answer, r.Transcript = other.Answer, other.Transcript
	r.Answer.Kind, r.Answer.Reference, r.Answer.StoppedBy = "workload", ref(t, "workload:shop-east/shop/CronJob/report"), "failed"
	r.More = []eval.Investigated{mine}
	row, err := s.Row(r)
	if err != nil || row.Outcome != eval.Right || row.Usage.Steps != 2 || row.FirstAlert == nil || *row.FirstAlert != 150 || !slices.Equal(row.Others, []string{"failed"}) {
		t.Errorf("Row = %+v, %v; want the answer of the second incident", row, err)
	}
	// Two incidents with an alert of the rule: the first one counts.
	r.Alerts = append(r.Alerts, eval.Alert{Rule: "workload-rollout-stuck", After: 149})
	if row, err := s.Row(r); err != nil || row.Outcome != eval.Wrong || !slices.Equal(row.Others, []string{"answer"}) {
		t.Errorf("Row = %+v, %v; want the answer of the first incident", row, err)
	}
	r.More[0].Transcript = []eval.Step{{Kind: "tool-result", Text: "the account aiops-lab-runner"}}
	if row, err := s.Row(r); err != nil || row.Outcome != eval.Void || !strings.HasPrefix(row.Reason, "leak: ") {
		t.Errorf("Row = %+v, %v; want a void by the second transcript", row, err)
	}
	r.More[0].Transcript = nil
	if row, err := s.Row(r); err == nil {
		t.Errorf("Row = %+v; want an error for an answer with no transcript", row)
	}
}

// The runner has the store of the logs look for the same words by the same rule.
func TestThePatternIsThatOfFind(t *testing.T) {
	m := eval.Forbidden(load(t).Cases, "web-root-full")
	re := regexp.MustCompile(m.Pattern())
	for _, text := range []string{"chaos-mesh", "lab_chaos", "an injection", "checkout-bad-image", "AIOPS-LAB-RUNNER", "a line"} {
		if re.MatchString(text) != (m.Find(text) != "") {
			t.Errorf("%q: the pattern and Find differ", text)
		}
	}
}
