// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/run/collect"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

var update = flag.Bool("update", false, "rewrite golden files")

const transcripts = "transcripts"

// sample is a product for a golden: that of a run is the checkout.
var sample = eval.Product{Commit: strings.Repeat("a1", 20), Digest: "sha256:" + strings.Repeat("b2", 32)}

func golden(t *testing.T, name, got string) {
	t.Helper()
	at := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(at); err != nil || string(want) != got {
		t.Errorf("%s is another one (%v; go test -update writes it):\n%s", at, err, got)
	}
}

func lines[T any](t *testing.T, all []T) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range all {
		if err := enc.Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

// TestTierV0 is the tier (ADR-027 decision 9): the loop of the product with its rows, on each
// transcript, and the grader on what came of it. A record holds what a person reads of a change: what
// the model was given and said, each notice, why the run stopped. The seconds of a run are of the
// machine.
func TestTierV0(t *testing.T) {
	records, err := reading(t.Context(), transcripts, "v0", sample)
	if err != nil {
		t.Fatal(err)
	}
	set, err := eval.Load(os.DirFS("../../eval/testdata/lab"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []eval.Result
	notes := map[string]bool{}
	for i := range records {
		r := &records[i]
		r.Usage.Seconds = 0
		row, err := set.Row(*r)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
		for _, s := range r.Transcript {
			what, _, _ := strings.Cut(s.Text, "\n")
			notes[what] = true
		}
		notes["stopped by "+r.Answer.StoppedBy] = true
	}
	table, err := eval.Table(set, rows)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "records.golden.jsonl", lines(t, records))
	golden(t, "results.golden.jsonl", lines(t, rows))
	golden(t, "table.golden.md", table)
	// The runner of the live tiers takes the signals of the tools from a list, which is that of their specs.
	_, all, err := load(transcripts)
	if err != nil {
		t.Fatal(err)
	}
	at, err := newSite(t.Context(), all[0], filepath.Join(all[0].dir, tapeFile))
	if err != nil {
		t.Fatal(err)
	}
	var reads []tools.ToolSpec
	for _, x := range at.tools.offered() {
		if x.Signal != "" {
			reads = append(reads, tools.ToolSpec{Name: x.Name, Signal: x.Signal})
		}
	}
	if err := at.close(t.Context()); err != nil || !reflect.DeepEqual(reads, collect.Offered()) {
		t.Errorf("collect.Offered has %v, and the read tools are %v, %v", collect.Offered(), reads, err)
	}
	// A golden that is written again must not lose what the tier is there for: the caps, the repeat
	// guard, the memory of tool failures, the compaction and the wrap-up.
	for _, want := range []string{"notice harness-native", "answer-now harness-native", "notice loop-budget", "answer-now loop-budget", "notice loop-repeat-guard", "compacted loop-repeat-guard",
		"answer-now loop-repeat-guard", "tool-withdrawn loop-tool-failures", "notice loop-tool-failures", "compacted loop-compaction",
		"stopped by done", "stopped by tool-calls", "stopped by repeat", "stopped by deadline"} {
		if !notes[want] {
			t.Errorf("no transcript has %q", want)
		}
	}
}

// The files of the pillar beside a copy of the transcripts, which has its own bundles.
const (
	pillarFile = "../bundles/aiops-pillars-mvp/bundle.yaml"
	persona    = "../bundles/aiops-pillars-mvp/personas/incident.md"
)

// copied is a copy of the transcripts that a test changes, without the one that waits for its wrap-up.
func copied(t *testing.T, name string, change func(string) string) string {
	t.Helper()
	root := t.TempDir()
	dir, bundles := filepath.Join(root, transcripts), filepath.Join(root, "bundles")
	if err := os.CopyFS(dir, os.DirFS(transcripts)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "orders-planned-load-3")); err != nil {
		t.Fatal(err)
	}
	for _, bundle := range carrying {
		if err := os.CopyFS(filepath.Join(bundles, bundle), os.DirFS(filepath.Join("../../../dist/bundles", bundle))); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(name string, change func(string) string) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		now := change(string(b))
		if now == string(b) {
			t.Fatalf("%s is as it was", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(now), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit(sharedFile, replaced("../../../dist/bundles", bundles))
	edit(name, change)
	return dir
}

func replaced(from, to string) func(string) string {
	return func(s string) string { return strings.Replace(s, from, to, 1) }
}

// A text that a model reads, a result and a number of the loop each change the requests, and then the
// tier fails, by the name of the transcript. No record is written of a reading that is none.
func TestARequestThatDrifted(t *testing.T) {
	const one = "checkout-bad-image-1"
	for name, c := range map[string]struct {
		file   string
		change func(string) string
		want   string
	}{
		"the persona":               {persona, replaced("You read, and you change nothing.", "You only read."), "no cassette holds the call"},
		"the runbook of a host":     {"../bundles/aiops-datasources/runbooks/host.md", replaced("Ask first what changed", "Ask what changed"), "web-root-full-1: "},
		"the words of a notice":     {pillarFile, replaced("Ask something else, or answer.", "Stop."), "checkout-bad-image-3: "},
		"a result":                  {one + "/" + runFile, replaced("Failed to pull", "Could not pull"), one + ": "},
		"a cap":                     {one + "/" + runFile, replaced("signals:", "budget: {steps: 3}\nsignals:"), one + ": "},
		"a query that is not there": {one + "/" + runFile, replaced("kube_deployment_status", "kube_statefulset_status"), "the transcript holds no such query of the metrics store"},
		"a change of the ledger":    {one + "/" + runFile, replaced("image 2.4.0 to 2.4.1", "image 2.4.0 to 2.4.2"), one + ": "},
		"a request too many":        {one + "/" + tapeFile, func(s string) string { return s + s[strings.LastIndex(strings.TrimSpace(s), "\n")+1:] }, "made 5 requests, and the cassette holds 6"},
		"a cassette of a model":     {one + "/" + tapeFile, replaced(`"upstream":""`, `"upstream":"vllm"`), "its upstream is"},
		// The specs are those of the rows, so what differs here is what the cassette recorded of them.
		"the description of a tool": {one + "/" + tapeFile, replaced("Reads the logs store.", "Guesses at the logs store."), one + ": "},
		"a tool that nobody calls":  {one + "/" + tapeFile, replaced("tool-kubernetes-read", "tool-kubernetes-look"), one + ": "},
		"the form of a result":      {one + "/" + tapeFile, replaced("the newest first: {", "the newest first; {"), one + ": "},
		"the tier of the model":     {one + "/" + runFile, replaced("signals:", "tier: deep\nsignals:"), one + ": the request 1 goes to the tier standard, and the transcript has deep"},
		"a request that nobody recorded": {one + "/" + tapeFile, func(s string) string {
			return regexp.MustCompile(`"request":\{.*\},"response"`).ReplaceAllString(s, `"response"`)
		}, "replay record"},
	} {
		t.Run(name, func(t *testing.T) { // one after the other: a hook has the listeners of every site of the process
			var out bytes.Buffer
			err := run(t.Context(), []string{"run", copied(t, c.file, c.change), "v0"}, &out)
			if err == nil || !strings.Contains(err.Error(), c.want) || out.Len() > 0 {
				t.Errorf("the reading = %v, and %d bytes of records; want an error with %q", err, out.Len(), c.want)
			}
		})
	}
}

// record writes the requests as the loop makes them, and keeps every answer. On the transcripts as
// they are it writes the same bytes.
func TestRecordWritesTheRequests(t *testing.T) {
	drifted := copied(t, persona, replaced("You read, and you change nothing.", "You only read."))
	if err := run(t.Context(), []string{"record", drifted}, nil); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"run", drifted, "v0"}, new(bytes.Buffer)); err != nil {
		t.Errorf("the transcripts that were recorded again: %v", err)
	}
	same := copied(t, "orders-planned-load-1/"+tapeFile, func(s string) string {
		return regexp.MustCompile(`"request":\{.*\},"response"`).ReplaceAllString(s, `"response"`)
	})
	if err := run(t.Context(), []string{"record", same}, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"orders-planned-load-1", "web-root-full-3"} {
		was, err := os.ReadFile(filepath.Join(transcripts, name, tapeFile))
		if err != nil {
			t.Fatal(err)
		}
		if is, err := os.ReadFile(filepath.Join(same, name, tapeFile)); err != nil || !bytes.Equal(is, was) {
			t.Errorf("%s: the cassette that is recorded again is another one, %v", name, err)
		}
	}
	short := copied(t, "web-root-full-1/"+tapeFile, func(s string) string { // the last answer is gone
		return s[:strings.LastIndex(strings.TrimSpace(s), "\n")+1]
	})
	if err := run(t.Context(), []string{"record", short}, nil); err == nil || !strings.Contains(err.Error(), "web-root-full-1: ") {
		t.Errorf("a cassette with an answer too few is recorded: %v", err)
	}
}

func TestATranscriptThatIsNone(t *testing.T) {
	const one = "web-root-full-1/" + runFile
	for name, c := range map[string]struct {
		file   string
		change func(string) string
		want   string
	}{
		"another key":            {one, replaced("signals:", "truth: host\nsignals:"), "truth"},
		"another case":           {one, replaced("case: web-root-full", "case: web-other"), "the case and the run that its directory names"},
		"an alert with no start": {one, func(s string) string { return strings.Replace(s, "start: 2027-01-12T11:02:00Z, ", "", 1) }, "alerts that name an entity"},
		"a reading of no query":  {one, replaced("  - query: ", "  - away: true\n  - query: "), "a reading of metrics has a query"},
		"another version":        {sharedFile, replaced("version: 1", "version: 2"), "version 2"},
		"no pillar":              {pillarFile, replaced("id: pillar-incident", "id: pillar-other"), "no bundle has the pillar incident"},
		"no bundles":             {sharedFile, replaced("bundles: ", "bundles: none"), "the bundle aiops-datasources"},
		"a tool of its own":      {sharedFile, replaced("upstream:", "tools: [{name: tool-logs-query}]\nupstream:"), "tools"},
	} {
		if _, _, err := load(copied(t, c.file, c.change)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, c.want)
		}
	}
	for _, args := range [][]string{nil, {"run"}, {"run", transcripts}, {"record"}, {"grade", transcripts, "v0"}} {
		if err := run(t.Context(), args, nil); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("replay %q: %v, want the usage", args, err)
		}
	}
	if _, _, err := load(t.TempDir()); err == nil {
		t.Error("an empty directory is read as transcripts")
	}
}
