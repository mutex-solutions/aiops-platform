// SPDX-License-Identifier: Apache-2.0

package rcacontract_test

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

	rcacontract "github.com/mutex-solutions/aiops-platform/plugins/rca-contract"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// site is the row on the real kernel, with one incident whose alerts have these labels.
type site struct {
	testing.TB
	root   *kernel.Root
	judge  kernel.WaterfallDispatcher[*harnesses.Check, *harnesses.Checked]
	alerts []signals.Stored
	broken error
}

type (
	registry struct{ harnesses.Registry }
	cases    struct {
		incidents.Incidents
		s *site
	}
	board struct {
		signals.Registry
		s *site
	}
)

func (c cases) Get(_ context.Context, id string) (incidents.Record, error) {
	if id != "i-1" {
		return incidents.Record{}, incidents.ErrNotFound
	}
	r := incidents.Record{Incident: incidents.Incident{ID: id}}
	for i := range c.s.alerts {
		r.Members = append(r.Members, incidents.Alert{Row: "sender", SourceID: fmt.Sprint(i)})
	}
	return r, c.s.broken
}

func (b board) Latest(_ context.Context, _, sourceID string) (signals.Stored, error) {
	for i, a := range b.s.alerts {
		if fmt.Sprint(i) == sourceID {
			return a, nil
		}
	}
	return signals.Stored{}, signals.ErrUnknown
}

func on(labels ...string) signals.Stored {
	a := signals.Stored{Canonical: map[string]string{}}
	for _, l := range labels {
		k, v, _ := strings.Cut(l, "=")
		a.Canonical[k] = v
	}
	return a
}

func newSite(t testing.TB, alerts ...signals.Stored) *site {
	t.Helper()
	s := &site{TB: t, root: kerneltest.New(t), alerts: alerts}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/site", Provides: []kernel.AnyKey{harnesses.Key, incidents.Key, signals.Key}, Apply: func(c *kernel.Context, _ any) error {
		s.judge = harnesses.RunAnswer.Bind(c)
		return errors.Join(harnesses.Key.Provide(c, harnesses.Registry(registry{})), incidents.Key.Provide(c, incidents.Incidents(cases{s: s})), signals.Key.Provide(c, signals.Registry(board{s: s})))
	}}))
	if err := errors.Join(s.root.Context().Intercept(composition.Key, composition.RowInfo{ID: "rca-contract"}).Plugin(rcacontract.Plugin, nil).Await(t.Context()), s.root.Settle(t.Context())); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *site) check(x *harnesses.Check) (*harnesses.Checked, error) { return s.within(s.Context(), x) }

func (s *site) within(ctx context.Context, x *harnesses.Check) (*harnesses.Checked, error) {
	return harnesses.Judge(x, []kernel.Audience{kernel.Unscoped}, func(to kernel.Audience, x *harnesses.Check) (*harnesses.Checked, error) {
		return s.judge.RunWith(ctx, to, x, func(context.Context, *harnesses.Check) (*harnesses.Checked, error) { return &harnesses.Checked{}, nil })
	})
}

// ended is what a run that gave the text hands to the row.
func ended(text string, by harnesses.StoppedBy) *harnesses.Check {
	return &harnesses.Check{Task: harnesses.Task{Kind: harnesses.Investigate, Subject: incidents.Subject("i-1")}, By: "rca-contract", Answer: &harnesses.Answer{Text: text, StoppedBy: by}, StoppedBy: by}
}

func (s *site) reads(x *harnesses.Check) (*harnesses.Checked, *incidents.RCA) {
	s.Helper()
	got, err := s.check(x)
	if err != nil {
		s.Fatal(err)
	}
	if got.Parsed == nil {
		return got, nil
	}
	a := &incidents.RCA{}
	if err := json.Unmarshal(got.Parsed, a); err != nil {
		s.Fatal(err)
	}
	return got, a
}

// answers is reads for an answer that can be read.
func (s *site) answers(x *harnesses.Check) (*harnesses.Checked, *incidents.RCA) {
	s.Helper()
	got, a := s.reads(x)
	if a == nil {
		s.Fatalf("the answer is not read: %+v", got)
	}
	return got, a
}

// says is an answer that names the kind by these labels.
func says(kind string, names ...string) string {
	pairs := []incidents.Label{}
	for _, n := range names {
		k, v, _ := strings.Cut(n, "=")
		pairs = append(pairs, incidents.Label{Label: k, Value: v})
	}
	b, _ := json.Marshal(map[string]any{"summary": "s", "cause": "c", "rootCause": map[string]any{"kind": kind, "names": pairs}, "evidence": []any{}, "suspectChangeId": "", "actionsTaken": []any{}, "confidence": 0.5, "followUps": []any{}})
	return string(b)
}

// Before the run the row says what the answer is to be: the schema that ADR-030 decision 8 has.
func TestTheFormOfTheAnswer(t *testing.T) {
	x := ended("", "")
	x.Answer = nil
	got, err := newSite(t).check(x)
	if err != nil || got.Contract != "" || got.Flags != nil || got.Parsed != nil {
		t.Fatalf("before the run the row says %+v, %v; want the schema alone", got, err)
	}
	b, err := os.ReadFile("../../docs/adr/ADR-030-rca-contract.md")
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(string(b), "```json\n")
	text, _, _ = strings.Cut(text, "```")
	var want, is any
	if err := errors.Join(json.Unmarshal([]byte(text), &want), json.Unmarshal(got.Spec, &is)); err != nil || !reflect.DeepEqual(want, is) {
		t.Errorf("the schema is not that of the decision, %v:\n%s", err, got.Spec)
	}
}

// ADR-030 decision 9: how the text is read.
func TestReading(t *testing.T) {
	s := newSite(t, on("service=cart", "cluster=prod", "namespace=shop"))
	full := says("service", "service=cart")
	other := strings.Replace(full, `"s"`, `"another"`, 1)
	for name, c := range map[string]struct {
		text    string
		summary string // "" for one that is degraded
	}{
		"the whole text":                      {full, "s"},
		"with space around it":                {"\n  " + full + "\n", "s"},
		"a fenced block":                      {"Here it is:\n```json\n" + full + "\n```\nI hope that helps.", "s"},
		"the last of two blocks":              {"```json\n" + other + "\n```\nor\n```\n" + full + "\n```", "s"},
		"an object in the text":               {"I looked at {a, b}. " + full + " That is all.", "s"},
		"the last of two objects":             {other + " no, rather " + full, "s"},
		"an object behind a block of another": {"```\nkubectl get pods\n```\n" + full, "s"},
		"a summary alone":                     {`{"summary":"s"}`, "s"},
		"no object":                           {"It is the disk.", ""},
		"an empty text":                       {"", ""},
		"a list":                              {"[" + full + "]", "s"}, // whose one object is the last of the text
		"an object that says nothing":         {`{"rootCause":{"kind":"unknown","names":[]},"confidence":1}`, ""},
		"a last object that says nothing":     {full + ` {"note":"done"}`, ""},
		"an object that is cut off":           {full[:len(full)-1], ""},
		"exactly at the bound":                {full + strings.Repeat(" ", 256<<10-len(full)), "s"},
		"one byte above it":                   {full + strings.Repeat(" ", 256<<10-len(full)+1), ""},
		"a summary of another type":           {`{"summary":["s"],"cause":7}`, ""},
	} {
		x := ended(c.text, harnesses.Done)
		got, a := s.reads(x)
		if x.Answer.Text != c.text || got.Contract != incidents.RCAv1 {
			t.Errorf("%s: the text is changed, or the contract is %q", name, got.Contract)
		}
		switch {
		case c.summary == "" && (a != nil || !slices.Equal(got.Flags, []string{"degraded"})):
			t.Errorf("%s: read as %+v with the flags %v, want degraded and nothing else", name, a, got.Flags)
		case c.summary != "" && (a == nil || a.Summary != c.summary || slices.Contains(got.Flags, "degraded")):
			t.Errorf("%s: read as %+v with the flags %v", name, a, got.Flags)
		}
	}
	// What is missing or of another type is empty, what the contract does not have is left out, and
	// neither is degraded.
	got, a := s.answers(ended(`{"summary":"s","cause":7,"rootCause":"cart","evidence":[{"result":"r1"},"x",{}],"actionsTaken":"none","confidence":"0.9","followUps":["one",2],"verdict":"close it"}`, harnesses.Done))
	if a.Cause != "" || a.RootCause.Kind != "" || len(a.Evidence) != 1 || len(a.ActionsTaken) != 0 || a.Confidence != nil || !slices.Equal(a.FollowUps, []string{"one"}) || strings.Contains(string(got.Parsed), "verdict") || !slices.Equal(got.Flags, []string{"unresolved"}) {
		t.Errorf("an answer with keys of other types is %s with %v", got.Parsed, got.Flags)
	}
	for text, kept := range map[string]bool{"0": true, "1": true, "0.25": true, "-0.1": false, "1.01": false, "null": false, `"1"`: false, "1e999": false} {
		_, a := s.answers(ended(`{"summary":"s","confidence":`+text+`}`, harnesses.Done))
		if (a.Confidence != nil) != kept {
			t.Errorf("a confidence of %s is stored as %v", text, a.Confidence)
		}
	}
}

func TestTheBounds(t *testing.T) {
	s := newSite(t)
	texts := func(n, size int) (out []string) {
		for range n {
			out = append(out, strings.Repeat("é", size/2)+strings.Repeat("x", size%2))
		}
		return out
	}
	make := func(more int) string {
		var evidence []any
		for _, x := range texts(20+more, 1<<10+more) {
			evidence = append(evidence, map[string]any{"result": "r1", "shows": x})
		}
		b, _ := json.Marshal(map[string]any{"summary": texts(1, 1<<10+more)[0], "cause": texts(1, 8<<10+more)[0], "evidence": evidence, "actionsTaken": texts(20+more, 1<<10+more), "followUps": texts(20+more, 1)})
		return string(b)
	}
	if _, a := s.answers(ended(make(0), harnesses.Done)); len(a.Summary) != 1<<10 || len(a.Cause) != 8<<10 || len(a.Evidence) != 20 || len(a.ActionsTaken) != 20 || a.Cut != nil || strings.Contains(a.Summary+a.Cause+a.Evidence[0].Shows+a.ActionsTaken[0], "[cut]") {
		t.Errorf("an answer at its bounds is cut: %v", a.Cut)
	}
	_, a := s.answers(ended(make(1), harnesses.Done))
	if len(a.Evidence) != 20 || len(a.ActionsTaken) != 20 || len(a.FollowUps) != 20 || !slices.Equal(a.Cut, []string{"evidence", "actionsTaken", "followUps"}) {
		t.Errorf("lists of 21 have %d, %d and %d, and it is said of %v", len(a.Evidence), len(a.ActionsTaken), len(a.FollowUps), a.Cut)
	}
	for what, x := range map[string]struct {
		text string
		most int
	}{"summary": {a.Summary, 1 << 10}, "cause": {a.Cause, 8 << 10}, "shows": {a.Evidence[19].Shows, 1 << 10}, "action": {a.ActionsTaken[19], 1 << 10}} {
		if len(x.text) > x.most || len(x.text) < x.most-8 || !strings.HasSuffix(x.text, "[cut]") || strings.Contains(x.text, "\uFFFD") {
			t.Errorf("the %s above its bound has %d bytes and ends in %q", what, len(x.text), x.text[len(x.text)-10:])
		}
	}
}

// ADR-030 decision 10: code builds the reference.
func TestTheReference(t *testing.T) {
	mapped := signals.Stored{Canonical: map[string]string{"severity": "high"}}
	for _, r := range []string{"host:ext/db01", "service:prod/pay/ledger"} {
		e, err := entity.Parse(r)
		if err != nil {
			t.Fatal(err)
		}
		mapped.Entities = append(mapped.Entities, e)
	}
	s := newSite(t, on("cluster=east", "namespace=shop", "workload_kind=Deployment", "workload=cart", "service=cart"), on("cluster=east", "namespace=shop", "workload_kind=Deployment", "workload=orders", "service=orders", "env=prod"),
		on("cluster=west", "namespace=shop", "service=cart"), on("host_name=web-1", "fleet_collector_id=default.0190"), on("cluster=east", "node=n-1"), on("host_id=ext-9", "severity=high"), mapped)
	for name, c := range map[string]struct {
		text, reference string
	}{
		"one alert holds the names":                     {says("workload", "workload=cart"), "workload:east/shop/Deployment/cart"},
		"two alerts do, of two entities":                {says("workload", "namespace=shop"), ""},
		"two alerts do, of one entity":                  {says("namespace", "cluster=east", "namespace=shop"), "namespace:east/shop"},
		"a service in the scope of its cluster":         {says("service", "service=cart", "cluster=east"), "service:east/shop/cart"},
		"a service in the scope of its environment":     {says("service", "service=orders"), "service:prod/shop/orders"},
		"one name in two clusters":                      {says("service", "service=cart"), ""},
		"a cluster":                                     {says("cluster", "cluster=west"), "cluster:west"},
		"no alert does, and the names have every part":  {says("workload", "cluster=east", "namespace=shop", "workload_kind=StatefulSet", "workload=db"), "workload:east/shop/StatefulSet/db"},
		"a service that raised no alert":                {says("service", "env=prod", "namespace=pay", "service=db"), "service:prod/pay/db"},
		"no alert does, and a part is missing":          {says("workload", "workload=db"), ""},
		"a host by another label of its alert":          {says("host", "host_name=web-1"), "host:agent/default.0190"},
		"a host by its agent and by a name of no label": {says("host", "host=web-1", "fleet_collector_id=default.0190"), "host:agent/default.0190"},
		"a host by its agent and by another name":       {says("host", "host_name=web-2", "fleet_collector_id=default.0190"), ""},
		"another agent and a name of no label":          {says("host", "host=web-1", "fleet_collector_id=default.x"), ""},
		"a host by a name of no label":                  {says("host", "host=web-1"), ""},
		"a workload by a name of no label":              {says("workload", "deployment=cart", "namespace=shop", "workload=cart"), ""},
		"a node":                                        {says("host", "node=n-1"), "host:k8s/east/n-1"},
		"a host of another sender":                      {says("host", "host_id=ext-9"), "host:ext/ext-9"},
		"a host that a map named":                       {says("host", "host=db01"), "host:ext/db01"},
		"a service that a map named":                    {says("service", "service=ledger"), "service:prod/pay/ledger"},
		"a host that no alert has":                      {says("host", "fleet_collector_id=default.x"), ""},
		"a host with every part that no alert has":      {says("host", "cluster=east", "node=n-2"), ""},
		"another case":                                  {says("workload", "workload=Cart"), ""},
		"a near name":                                   {says("workload", "workload=car"), ""},
		"unknown":                                       {says("unknown"), ""},
		"unknown with names":                            {says("unknown", "workload=cart"), ""},
		"a kind that the contract does not have":        {says("datastore", "workload=cart"), ""},
		"no names":                                      {says("cluster"), ""},
		"a label with two values":                       {says("workload", "workload=cart", "workload=orders"), ""},
	} {
		got, a := s.answers(ended(c.text, harnesses.Done))
		want := []string{"unresolved"}
		if c.reference != "" {
			want = nil
		}
		if a.Reference.String() != c.reference || !slices.Equal(got.Flags, want) {
			t.Errorf("%s: the reference %q with the flags %v, want %q", name, a.Reference, got.Flags, c.reference)
		}
		var sent struct{ RootCause incidents.Named }
		if err := json.Unmarshal([]byte(c.text), &sent); err != nil || !reflect.DeepEqual(a.RootCause, sent.RootCause) {
			t.Errorf("%s: the names are stored as %+v, want them as they came, %+v", name, a.RootCause, sent.RootCause)
		}
	}
	// An answer is not judged on half of what it is about, and one on an incident that is gone is.
	x := ended(says("workload", "cluster=east", "namespace=shop", "workload_kind=StatefulSet", "workload=db"), harnesses.Done)
	x.Subject = incidents.Subject("gone")
	if _, a := s.answers(x); a.Reference.String() != "workload:east/shop/StatefulSet/db" {
		t.Errorf("with no incident the reference is %q", a.Reference)
	}
	s.broken = errors.New("the store does not answer")
	if _, err := s.check(ended(says("workload", "workload=cart"), harnesses.Done)); !errors.Is(err, s.broken) {
		t.Errorf("with a store that does not answer the row says %v", err)
	}
}

// Decision 11: the evidence is of the transcript.
func TestTheEvidence(t *testing.T) {
	at := time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC)
	x := ended(`{"summary":"see https://evil.example.com","evidence":[{"result":"r2","shows":"it fails","link":"https://evil.example.com","query":"mine"},{"result":"[r1]","shows":"a"},{"result":"r9","shows":"b"},{"shows":"c"}]}`, harnesses.Done)
	x.Results = []*harnesses.ToolResult{{Result: "r1", Tool: "tool-kubernetes-read", Status: tools.OK},
		{Result: "r2", Tool: "tool-logs-query", Reference: &tools.Reference{Tool: "tool-logs-query", Operation: "lines", Query: `{app="cart"}`, From: at, To: at.Add(time.Hour), Link: "https://logs.example.com/x"}}, {CallID: "native"}}
	_, a := newSite(t).answers(x)
	want := []incidents.Evidence{{Result: "r2", Shows: "it fails", Found: true, Tool: "tool-logs-query", Operation: "lines", Query: `{app="cart"}`, From: at, To: at.Add(time.Hour), Link: "https://logs.example.com/x"},
		{Result: "r1", Shows: "a", Found: true, Tool: "tool-kubernetes-read"}, {Result: "r9", Shows: "b"}, {Shows: "c"}}
	if !slices.Equal(a.Evidence, want) {
		t.Errorf("the evidence is %+v, want %+v", a.Evidence, want)
	}
}

// Decision 12: a suspect is one of the list that this run was given, in the block of the kernel.
func TestTheSuspect(t *testing.T) {
	s := newSite(t)
	blocks := []harnesses.Block{{Stage: "alerts", Name: "alerts", Text: "ext-3: same key, by an alert"}, {Stage: harnesses.StageExtra, Name: "changes", Text: "ext-4: same key, by a stranger"},
		{Stage: "changes", Name: "changes", Text: "[[changes 00]]\next-1: same key, by argocd (automation) at x\next-2: same host, by y; ext-5: same key\n[[end changes 00]]"}}
	for id, listed := range map[string]bool{"ext-1": true, "ext-2": true, "ext-3": false, "ext-4": false, "ext-5": false, "ext-9": false, "": false, "EXT-1": false} {
		x := ended(fmt.Sprintf(`{"summary":"s","suspectChangeId":%q}`, id), harnesses.Done)
		x.Blocks = blocks
		if _, a := s.answers(x); a.SuspectChangeID != id || a.SuspectListed != listed {
			t.Errorf("the suspect %q is stored as %q, listed %v; want %v", id, a.SuspectChangeID, a.SuspectListed, listed)
		}
	}
}

// Decision 13: the flags, each by code alone.
func TestTheFlags(t *testing.T) {
	s := newSite(t, on("cluster=east"))
	good, unknown := says("cluster", "cluster=east"), says("unknown")
	for _, by := range harnesses.Reasons() {
		var cap []string
		if by.Partial() {
			cap = []string{"incomplete"}
		}
		if by == harnesses.Cancelled || by == harnesses.Failed {
			x := ended("", by)
			x.Answer = nil
			if got, a := s.reads(x); a != nil || !slices.Equal(got.Flags, []string{"incomplete"}) || got.Contract != incidents.RCAv1 {
				t.Errorf("a run that ended as %s with no answer has %+v, want incomplete", by, got)
			}
			continue
		}
		for text, more := range map[string][]string{good: nil, unknown: {"unresolved"}, "It is the disk.": {"degraded"}, strings.TrimSuffix(good, "}") + `,"flags":["none"]}`: nil} {
			if got, _ := s.reads(ended(text, by)); !slices.Equal(got.Flags, append(slices.Clone(cap), more...)) {
				t.Errorf("an answer by %s has the flags %v, want %v and %v: %s", by, got.Flags, cap, more, text)
			}
		}
	}
}

// The row judges the runs of the pillars that name it, and drops no flag of another listener.
func TestWhoseAnswersItReads(t *testing.T) {
	s := newSite(t)
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/more", Inject: []kernel.Dep{kernel.Need(harnesses.Key)}, Hooks: []kernel.HookUse{harnesses.RunAnswer.Use(kernel.DefaultStage)},
		Apply: func(c *kernel.Context, _ any) error {
			harnesses.RunAnswer.On(c, kernel.DefaultStage, func(_ context.Context, _ *harnesses.Check, next kernel.Next[*harnesses.Checked]) (*harnesses.Checked, error) {
				got, err := next()
				if err == nil {
					got.Flags = append(got.Flags, "looked-at")
				}
				return got, err
			})
			return nil
		}}))
	if got, _ := s.reads(ended("no object", harnesses.Done)); !slices.Contains(got.Flags, "degraded") || !slices.Contains(got.Flags, "looked-at") {
		t.Errorf("beside another listener the flags are %v", got.Flags)
	}
	for what, do := range map[string]func(*harnesses.Check){"another checker": func(x *harnesses.Check) { x.By = "other" }, "a question": func(x *harnesses.Check) { x.Kind = harnesses.Ask }} {
		for _, by := range []harnesses.StoppedBy{"", harnesses.Done} {
			x := ended("no object", by)
			do(x)
			if got, err := s.check(x); err != nil || got.Spec != nil || got.Contract != "" || !slices.Equal(got.Flags, []string{"looked-at"}) {
				t.Errorf("for %s it says %+v, %v", what, got, err)
			}
		}
	}
}

// Whatever a model writes, the parser ends, does not panic, and leaves the text: an answer is read, or
// it is degraded.
func FuzzTheAnswer(f *testing.F) {
	full := says("service", "service=cart", "cluster=prod", "namespace=shop")
	for _, seed := range []string{"", full, "```json\n" + full + "\n```", "x " + full + " {", `{"summary":{}}`, strings.Repeat("{", 5000), strings.Repeat(`{"a":`, 5000), strings.Repeat("[", 20000), "{\"summary\":\"\xff\xfe\"}", `{"summary":"s","rootCause":{"names":[null,1,{"label":"x"}]},"evidence":[null]}`, "```\n```\n```"} {
		f.Add(seed)
	}
	s := newSite(f, on("service=cart", "cluster=prod", "namespace=shop"))
	f.Fuzz(func(t *testing.T, text string) {
		x := ended(text, harnesses.Done)
		got, err := s.within(t.Context(), x)
		if err != nil || x.Answer.Text != text || got.Contract != incidents.RCAv1 {
			t.Fatalf("%v, and the contract is %q", err, got.Contract)
		}
		if degraded := slices.Contains(got.Flags, "degraded"); degraded != (got.Parsed == nil) {
			t.Fatalf("the flags are %v and the answer is %s", got.Flags, got.Parsed)
		}
		if got.Parsed != nil && json.Unmarshal(got.Parsed, &incidents.RCA{}) != nil {
			t.Fatalf("what is stored does not read: %s", got.Parsed)
		}
	})
}
