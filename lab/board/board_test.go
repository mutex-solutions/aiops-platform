// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

var (
	six = []string{"checkout-bad-image", "orders-hold-connections", "report-old-table", "report-shop-closed", "worker-stock-take", "worker-unknown-flag"}
	now = time.Date(2027, 1, 16, 2, 0, 0, 0, time.FixedZone("", 7*3600)) // the 15th in UTC
)

func lab(t *testing.T) *eval.Set {
	t.Helper()
	set, err := eval.Load(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// results are rounds of the six cases, all right, of a model that nobody made.
func results(set *eval.Set, rounds int) []eval.Result {
	var rows []eval.Result
	for n := range rounds {
		for _, id := range six {
			rows = append(rows, eval.Result{
				Run: eval.Run{
					Reading: "board", Case: id, Run: n + 1, Arm: "mine",
					Product: eval.Product{Commit: strings.Repeat("1", 40), Digest: "sha256:" + strings.Repeat("2", 64)},
					Harness: eval.Harness{ID: harness, Version: "0.2.0"},
					Model:   eval.Model{Repository: "example/model-a", Server: "hosted", Unpinned: true, Thinking: "off", ContextTokens: 32768, AnswerTokens: 4096, AnswerFormat: "json_schema"},
				},
				Outcome: eval.Right, StoppedBy: "done", CaseSet: set.Hash, Grader: eval.GraderVersion,
				Usage: eval.Usage{Steps: 5, ToolCalls: 7, TokensIn: 61200, TokensOut: 2100, Seconds: 90},
			})
		}
	}
	return rows
}

func text(t *testing.T, v any) string {
	t.Helper()
	b, err := encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// lines are the rows as the grader writes them.
func lines(t *testing.T, rows []eval.Result) io.Reader {
	t.Helper()
	b := &bytes.Buffer{}
	for _, r := range rows {
		if err := json.NewEncoder(b).Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// board is a directory with these files.
func board(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		name = filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// CI calls this one by its name.
func TestTheFilesOfTheBoard(t *testing.T) {
	if _, err := read("."); err != nil {
		t.Error(err)
	}
}

func TestTheReleaseOfThisCheckout(t *testing.T) {
	commit, digest := strings.Repeat("1", 40), "sha256:"+strings.Repeat("2", 64)
	var out bytes.Buffer
	if err := do([]string{"open", "..", "0.2.0", commit, digest}, nil, &out, now); err != nil {
		t.Fatal(err)
	}
	r, err := decode[release](out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"checkout-bad-image": alert, "report-old-table": alert, "worker-unknown-flag": alert, "report-shop-closed": unknown, "worker-stock-take": unknown, "orders-hold-connections": ""}
	if !reflect.DeepEqual(r.Cases, want) || r.source != (source{commit, digest, lab(t).Hash, eval.GraderVersion}) {
		t.Errorf("the release is %+v", r)
	}
	for _, bad := range [][]string{{"v0.2.0", commit, digest}, {"0.2", commit, digest}, {"0.02.0", commit, digest}, {"0.2.0", commit[1:], digest}, {"0.2.0", commit, digest[1:]}} {
		out.Reset()
		if err := do(append([]string{"open", ".."}, bad...), nil, &out, now); err == nil || out.Len() > 0 {
			t.Errorf("open %q: %v, and it wrote %q", bad, err, &out)
		}
	}
}

func TestWhatShareWritesIsAccepted(t *testing.T) {
	set := lab(t)
	rows := results(set, 2)
	rows[0].StoppedBy, rows[1].StoppedBy = "repeat", "steps"
	rows[2].Outcome, rows[3].Outcome, rows[4].Outcome, rows[5].Outcome = eval.Wrong, eval.Unresolved, eval.Unread, eval.NoAnswer
	void := rows[0]
	void.Outcome, void.Reason = eval.Void, "fault: it did not take hold"
	// Neither says anything of the model: the budget cut the one, and the server answered no request of the other.
	cut, away := rows[6], rows[7]
	cut.StoppedBy, away.Outcome, away.StoppedBy, away.Usage = "budget", eval.NoAnswer, "failed", eval.Usage{}
	var out bytes.Buffer
	if err := do([]string{"share", ".."}, lines(t, append(rows, void, cut, away)), &out, now); err != nil {
		t.Fatal(err)
	}
	f, err := decode[file](out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	r, err := releaseOf(set, f.Commit, f.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.check(r); err != nil {
		t.Error(err)
	}
	if text(t, f) != out.String() {
		t.Errorf("written again it is\n%s, and was\n%s", text(t, f), &out)
	}
	if want := (model{Name: "example/model-a", Server: "hosted", Thinking: "off", ContextTokens: 32768, AnswerTokens: 4096, AnswerFormat: "json_schema"}); f.Model != want {
		t.Errorf("the model is %+v", f.Model)
	}
	if f.Shared != "2027-01-15" || f.NotMeasured != 3 || len(f.Runs) != 12 {
		t.Errorf("shared on %s, %d not measured, %d runs", f.Shared, f.NotMeasured, len(f.Runs))
	}
	// By case, and in the order of the rounds: the first of each pair is of the first round.
	if f.Runs[0].Ended || !f.Runs[1].Ended || f.Runs[2].Ended || !f.Runs[4].Ended || f.Runs[4].Outcome != eval.Wrong || f.Runs[5].Outcome != eval.Right {
		t.Errorf("the runs are %+v", f.Runs)
	}
}

func TestShareRefuses(t *testing.T) {
	set := lab(t)
	each := func(change func(*eval.Result)) func([]eval.Result) []eval.Result {
		return func(rows []eval.Result) []eval.Result {
			for i := range rows {
				change(&rows[i])
			}
			return rows
		}
	}
	last := func(change func(*eval.Result)) func([]eval.Result) []eval.Result {
		return func(rows []eval.Result) []eval.Result {
			change(&rows[len(rows)-1])
			return rows
		}
	}
	for name, c := range map[string]struct {
		change func([]eval.Result) []eval.Result
		want   string
	}{
		"no row": {func([]eval.Result) []eval.Result { return nil }, "no row"},
		"a pinned model": {each(func(r *eval.Result) {
			r.Model = eval.Model{Repository: "example/model-a", Revision: strings.Repeat("3", 40), Licence: "MIT", Quantisation: "none", Server: "vllm", ServerVersion: "1"}
		}), "pinned"},
		"two models":         {last(func(r *eval.Result) { r.Model.Repository = "example/model-b" }), "two"},
		"two settings":       {last(func(r *eval.Result) { r.Model.ContextTokens = 65536 }), "two"},
		"two products":       {last(func(r *eval.Result) { r.Product.Commit = strings.Repeat("4", 40) }), "two"},
		"another case set":   {each(func(r *eval.Result) { r.CaseSet = strings.Repeat("5", 64) }), "case set"},
		"another grader":     {each(func(r *eval.Result) { r.Grader = "1" }), "grader"},
		"no commit":          {each(func(r *eval.Result) { r.Product.Commit = "main" }), "commit"},
		"another harness":    {last(func(r *eval.Result) { r.Harness.ID = "example/harness" }), "harness"},
		"a case with no tag": {last(func(r *eval.Result) { r.Case = "web-disk-full" }), "tag"},
		"a name of its own":  {each(func(r *eval.Result) { r.Model.Repository = "a | b" }), "model."},
		"a case that is short": {func(rows []eval.Result) []eval.Result {
			rows[2].Outcome, rows[2].Reason = eval.Void, "fault: it did not take hold"
			return rows
		}, "report-old-table was measured 0 times and another case 1: run it again"},
		"nothing measured": {each(func(r *eval.Result) { r.Outcome = eval.NoAlert }), "run it again"},
	} {
		var out bytes.Buffer
		err := do([]string{"share", ".."}, lines(t, c.change(results(set, 1))), &out, now)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		} else if strings.HasSuffix(c.want, "again") != strings.HasSuffix(err.Error(), ": run it again") {
			t.Errorf("%s: the script reads the end of %q", name, err)
		}
		if out.Len() > 0 {
			t.Errorf("%s: it wrote %s", name, &out)
		}
	}
	for _, args := range [][]string{nil, {"share"}, {"send", ".."}, {"open", ".."}} {
		if err := do(args, strings.NewReader(""), io.Discard, now); err == nil || !strings.HasPrefix(err.Error(), "usage: ") {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// texts are the fields of v that hold a text, with their names. A field of a kind that is not here fails the
// test, so that whoever adds one looks at what is shared.
func texts(v reflect.Value, in string) (names []string, fields []reflect.Value) {
	for i := range v.NumField() {
		f, name := v.Field(i), in+v.Type().Field(i).Name
		switch f.Interface().(type) {
		case string, eval.Outcome, []string, entity.Ref:
			names, fields = append(names, name), append(fields, f)
		case int, bool, float64, *float64:
		default:
			n, more := texts(f, name+".")
			names, fields = append(names, n...), append(fields, more...)
		}
	}
	return names, fields
}

// Each text of a result holds a secret, a path or an address in turn. Either share refuses, or the marker is
// not in the file.
func TestNothingElseIsShared(t *testing.T) {
	set := lab(t)
	// Of the user, who names the model. TestAFileIsRefused holds their forms.
	chosen := []string{"Run.Model.Repository", "Run.Model.Quantisation"}
	for _, marker := range []string{"MARKER-OF-A-SECRET", "/srv/marker/of/a/path", "203.0.113.77"} {
		rows := results(set, 1)
		void := rows[0]
		void.Outcome = eval.Void
		rows = append(rows, void)
		ref, err := entity.New(entity.Host, "agent", marker)
		if err != nil {
			t.Fatal(err)
		}
		names, _ := texts(reflect.ValueOf(&rows[0]).Elem(), "")
		var free []string
		for i, name := range names {
			if slices.Contains(chosen, name) {
				continue
			}
			marked := slices.Clone(rows)
			for j := range marked {
				_, fields := texts(reflect.ValueOf(&marked[j]).Elem(), "")
				switch f := fields[i]; f.Interface().(type) {
				case []string:
					f.Set(reflect.ValueOf([]string{marker}))
				case entity.Ref:
					f.Set(reflect.ValueOf(ref))
				default:
					f.SetString(marker)
				}
			}
			f, err := share(set, marked, now)
			if err != nil {
				continue
			}
			if got := text(t, f); strings.Contains(got, marker) || strings.Contains(got, ref.String()) {
				t.Errorf("%s is in the file:\n%s", name, got)
			}
			free, rows = append(free, name), marked // the marks of all of them stay
		}
		if len(free) < 12 { // reading, arm, reason, reference, flags, doubt, others and more
			t.Errorf("%s: only %q may hold any text, so little was looked at", marker, free)
		}
	}
}

func TestAFileIsRefused(t *testing.T) {
	const at = "results/0.2.0/model-a.json"
	set := lab(t)
	f, err := share(set, results(set, 1), now)
	if err != nil {
		t.Fatal(err)
	}
	r, err := releaseOf(set, f.Commit, f.Digest)
	if err != nil {
		t.Fatal(err)
	}
	good, open := text(t, f), text(t, r)
	f.NotMeasured = 1_000 // more than were measured, as after a fault of the lab that was mended late
	often := text(t, f)
	f.NotMeasured = 0
	for _, fine := range []string{good, often, "\n " + good + "\n", strings.TrimSpace(good), good + strings.Repeat(" ", maxFile-len(good))} {
		all, err := read(board(t, map[string]string{"releases/0.2.0.json": open, at: fine}))
		if err != nil || len(all) != 1 || len(all[0].files) != 1 {
			t.Fatalf("a good file: %d versions, %v", len(all), err)
		}
	}
	refused := func(name, dir, path, want string) {
		t.Helper()
		_, err := read(dir)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), fmt.Sprintf("%q", filepath.Join(dir, path))) {
			t.Errorf("%s: %v, want the file and %q", name, err, want)
		} else if strings.Contains(err.Error(), "STRANGER") {
			t.Errorf("%s: the error quotes the file: %v", name, err)
		}
	}
	edit := func(old, new string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("the file holds no %q", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	with := func(change func(*file)) string {
		g := f
		g.Runs = slices.Clone(f.Runs)
		change(&g)
		return text(t, g)
	}
	const other, count = "not byte for byte", `"notMeasured": 0,`
	for name, c := range map[string]struct{ text, want string }{
		"another key":          {edit(count, count+"\n  \"STRANGER\": 1,"), other},
		"a key twice":          {edit(count, count+"\n  "+count), other},
		"a key in capitals":    {edit("notMeasured", "NOTMEASURED"), other},
		"a key that is absent": {edit("  "+count+"\n", ""), other},
		"other space inside":   {edit(count, count+" "), other},
		"a comment":            {edit(count, count+" // STRANGER"), "no JSON"},
		"a trailing document":  {good + good, "no JSON"},
		"a hidden character":   {"\u200b" + good, "no JSON"},
		"no JSON":              {"STRANGER", "no JSON"},
		"no text":              {"", "no JSON"},
		"a number too large":   {edit(`"tokensIn": 61200`, `"tokensIn": 1e99`), "no JSON"},
		"8 KiB and one byte":   {good + strings.Repeat(" ", maxFile+1-len(good)), "no plain file"},

		"another form":       {with(func(g *file) { g.Version = 2 }), "form"},
		"a day that is none": {with(func(g *file) { g.Shared = "2027-02-30" }), "no day"},
		"a text for a day":   {with(func(g *file) { g.Shared = "STRANGER" }), "no day"},
		"another commit":     {with(func(g *file) { g.Commit = "STRANGER" }), "commit"},
		"another digest":     {with(func(g *file) { g.Digest = "STRANGER" }), "digest"},
		"another case set":   {with(func(g *file) { g.CaseSet = "STRANGER" }), "case set"},
		"another grader":     {with(func(g *file) { g.Grader = "STRANGER" }), "grader"},

		"a name with a pipe":       {with(func(g *file) { g.Model.Name = "STRANGER|a" }), "model."},
		"a name with a backtick":   {with(func(g *file) { g.Model.Name = "STRANGER`a" }), "model."},
		"a name with a line end":   {with(func(g *file) { g.Model.Name = "STRANGER\n" }), "model."},
		"a name with an address":   {with(func(g *file) { g.Model.Name = "STRANGER-203.0.113.7" }), "model."},
		"a name that is a path":    {with(func(g *file) { g.Model.Name = "/srv/STRANGER" }), "model."},
		"another server":           {with(func(g *file) { g.Model.Server = "STRANGER" }), "model."},
		"a name with a host":       {with(func(g *file) { g.Model.Name = "STRANGER.corp.example/model-a" }), "model."},
		"a context of none":        {with(func(g *file) { g.Model.ContextTokens = 0 }), "model."},
		"a format with text":       {with(func(g *file) { g.Model.AnswerFormat = "STRANGER" }), "model."},
		"a quantisation with text": {with(func(g *file) { g.Model.Quantisation = "a STRANGER" }), "model."},
		"thinking with text":       {with(func(g *file) { g.Model.Thinking = "STRANGER" }), "model."},

		"five cases":           {with(func(g *file) { g.Runs = g.Runs[1:] }), "run it again"},
		"seven cases":          {with(func(g *file) { g.Runs = append(g.Runs, run{Case: "zz-STRANGER", Outcome: eval.Right}) }), "cases of the board"},
		"unequal rounds":       {with(func(g *file) { g.Runs = append(g.Runs, g.Runs[5]) }), "run it again"},
		"four rounds":          {with(func(g *file) { g.Runs = slices.Concat(four(f.Runs)...) }), "too often"},
		"no run":               {with(func(g *file) { g.Runs = nil }), "run it again"},
		"another order":        {with(func(g *file) { slices.Reverse(g.Runs) }), "order"},
		"a void run":           {with(func(g *file) { g.Runs[0].Outcome = eval.Void }), "outcome"},
		"another outcome":      {with(func(g *file) { g.Runs[0].Outcome = "STRANGER" }), "outcome"},
		"a negative number":    {with(func(g *file) { g.Runs[0].TokensOut = -1 }), "number"},
		"too many calls":       {with(func(g *file) { g.Runs[0].ToolCalls = 1_001 }), "number"},
		"too many tokens":      {with(func(g *file) { g.Runs[0].TokensIn = 10_000_001 }), "number"},
		"fewer than none void": {with(func(g *file) { g.NotMeasured = -1 }), "not measured"},
		"too many void":        {with(func(g *file) { g.NotMeasured = 1_001 }), "not measured"},
	} {
		refused(name, board(t, map[string]string{"releases/0.2.0.json": open, at: c.text}), at, c.want)
	}
	for path, want := range map[string]string{
		"results/0.2.0/X.JSON":        "no plain file",
		"results/0.2.0/a b.json":      "no plain file",
		"results/0.2.0/more/a.json":   "no plain file",
		"results/a.json":              "no plain file",
		"results/latest/a.json":       "no plain file",
		"results/0.3.0/a.json":        "not open",
		"releases/latest.json":        "no plain file",
		"results/0.2.0/.hidden.json":  "no plain file",
		"results/0.2.0/program.sh":    "no plain file",
		"results/0.2.0/a.json/b.json": "no plain file",
	} {
		refused(path, board(t, map[string]string{"releases/0.2.0.json": open, path: good}), path, want)
	}
	elsewhere := board(t, map[string]string{"model-a.json": good, "0.2.0/model-a.json": good})
	for path, to := range map[string]string{at: "model-a.json", "results/0.2.0": "0.2.0", "results": ""} {
		dir := board(t, map[string]string{"releases/0.2.0.json": open})
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(elsewhere, to), filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
		refused("a link at "+path, dir, path, "no plain file")
	}
}

// four has each run four times.
func four(runs []run) (out [][]run) {
	for _, r := range runs {
		out = append(out, slices.Repeat([]run{r}, 4))
	}
	return out
}

// invented is a release of six cases, three of them right by repeating and two by saying unknown.
var invented = release{source{"commit", "digest", "set", "2"}, map[string]string{"a": alert, "b": alert, "c": alert, "d": unknown, "e": unknown, "f": ""}}

// tried is a file with so many rounds of the invented cases, whose first runs are right.
func tried(name string, right, rounds int) file {
	f := file{Version: form, Shared: "2027-01-15", source: invented.source, Model: model{Name: name, Server: "hosted", ContextTokens: 32768, AnswerTokens: 4096, AnswerFormat: "json_schema"}}
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		for range rounds {
			r := run{id, eval.Wrong, true, 7, 61200, 2100}
			if len(f.Runs) < right {
				r.Outcome = eval.Right
			}
			f.Runs = append(f.Runs, r)
		}
	}
	return f
}

func TestThePlaces(t *testing.T) {
	for _, c := range []struct {
		a, n, b, m int
		want       bool
	}{
		{6, 6, 2, 6, true}, {6, 6, 3, 6, false}, // so nothing is clearly above a row that repeats the alert
		{18, 18, 6, 18, true}, {18, 18, 9, 18, false}, {18, 18, 12, 18, false}, // and more rounds of the same cases change nothing
		{12, 12, 5, 12, true}, {12, 12, 6, 12, false}, {18, 18, 7, 18, true}, {18, 18, 8, 18, false},
		{12, 12, 2, 6, true}, {11, 12, 2, 6, true}, {12, 12, 3, 6, false},
		{2, 6, 6, 6, false}, {6, 6, 6, 6, false}, {0, 6, 0, 18, false},
	} {
		if got := apart(c.a, c.n, c.b, c.m, 6); got != c.want {
			t.Errorf("%d of %d against %d of %d: apart is %v", c.a, c.n, c.b, c.m, got)
		}
	}
	e := edition{release: invented, files: []file{
		tried("m-d", 2, 1), tried("m-c", 9, 3), tried("m-e", 4, 1), tried("m-b", 18, 3), tried("m-a", 6, 1),
	}}
	var got []string
	for _, x := range places(e) {
		got = append(got, fmt.Sprintf("%s %d to %d", x.Model.Name, x.Low, x.High))
	}
	if want := []string{"m-a 1 to 4", "m-b 1 to 4", "m-c 1 to 5", "m-e 1 to 5", "m-d 3 to 5"}; !slices.Equal(got, want) {
		t.Errorf("the places are %q, want %q", got, want)
	}
}

func TestThePage(t *testing.T) {
	a, b := tried("example/model-a", 6, 1), tried("example/model-b", 3, 2)
	a.Model.Thinking = "off"
	a.Model.AnswerFormat, a.Model.ExtraFields = "json_object", true
	b.Model.Server, b.Model.Quantisation, b.NotMeasured = "own", "q8", 2
	for i := range b.Runs {
		b.Runs[i].ToolCalls, b.Runs[i].TokensIn, b.Runs[i].TokensOut = i, 1000*i, 10*i
	}
	b.Runs[3].Ended, b.Runs[11].Outcome = false, eval.NoAnswer
	open := text(t, invented)
	dir := board(t, map[string]string{
		"releases/0.9.0.json": open, "releases/0.10.0.json": open, "releases/0.11.0.json": open,
		"results/0.10.0/b.json": text(t, b), "results/0.10.0/c.json": text(t, a), "results/0.9.0/a.json": text(t, a),
	})
	if err := do([]string{"page", dir}, nil, io.Discard, now); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	const top = "| Place | Model | Served by | Context and answer tokens, and format | Through the flow | Right | Right where the alert is not the answer | Rounds | Not measured | Tool calls a run | Tokens a run, in and out | Shared |\n" +
		"|---|---|---|---|---|---|---|---|---|---|---|---|\n"
	const last = "| | *Repeats the alert, reads nothing* | | | | 3 of 6 (50 %) | 0 of 3 (0 %) | | | | | |\n" +
		"| | *Always says unknown, reads nothing* | | | | 2 of 6 (33 %) | 2 of 3 (67 %) | | | | | |\n"
	const ofA = "| 1 | `example/model-a`, thinking off | a host | 32768 and 4096, json_object, extra fields | 6 of 6 | 6 of 6 (100 %) | 3 of 3 (100 %) | 1 | 0 | 7 | 61200 and 2100 | 2027-01-15 |\n"
	want := "\n## Version 0.10.0\n\n" + top + ofA +
		"| 2 | `example/model-b`, `q8` | its user | 32768 and 4096, json_schema | 10 of 12 | 3 of 12 (25 %) | 0 of 6 (0 %) | 2 | 2 | 5 | 5500 and 55 | 2027-01-15 |\n" + last +
		"\n## Version 0.9.0\n\n" + top + ofA + last
	head, tables, _ := strings.Cut(string(got), "\n## ")
	if tables = "\n## " + tables; tables != want {
		t.Errorf("the tables are\n%s\nwant\n%s", tables, want)
	}
	for _, says := range []string{"# The board\n", "made-up faults", "nobody checked them", "public", "overlap", "More rounds ask the same", "always says unknown", "The settings differ", "no two versions are compared", "(../../docs/leaderboard.md)"} {
		if !strings.Contains(head, says) {
			t.Errorf("the page does not say %q", says)
		}
	}
	for _, all := range [][]edition{nil, {{version: "0.9.0", release: invented}}} {
		if got := page(all); got != head+"\nNo result was shared yet.\n" {
			t.Errorf("with no result the page is\n%s", got)
		}
	}
	guide, err := os.ReadFile("../../docs/leaderboard.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"best", "winner", "verified", "recommended"} {
		if strings.Contains(strings.ToLower(string(got)), word) || strings.Contains(strings.ToLower(string(guide)), word) {
			t.Errorf("the page or the guide says %q", word)
		}
	}
}
