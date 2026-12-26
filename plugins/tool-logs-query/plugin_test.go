// SPDX-License-Identifier: Apache-2.0

package toollogsquery_test

import (
	"encoding/json"
	"strings"
	"testing"

	toollogsquery "github.com/mutex-solutions/aiops-platform/plugins/tool-logs-query"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	logsqueryfake "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// refusals are calls that the tool does not serve as they were asked, with a part of what it says.
var refusals = map[string]string{
	`{"operation":"lines","query":"{a=\"b\"}","from":"2026-12-16T07:23:59Z","to":"2026-12-23T07:24:00Z","limit":5}`:            "at most 7 days",
	`{"operation":"lines","query":"{a=\"b\"}","from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:24:00Z","limit":5}`:            "is after its start",
	`{"operation":"lines","query":" ",` + span + `,"limit":5}`:                                                                 "not blank",
	`{"operation":"lines","query":"{a=\"b\"}","from":"07:24","to":"2026-12-23T07:24:00Z","limit":5}`:                           "RFC 3339",
	`{"operation":"lines","query":"rate(node_load1[5m])",` + span + `,"limit":10}`:                                             "syntax error",
	`{"operation":"lines","query":"count_over_time({evidence=\"change\"}[1m])",` + span + `,"limit":10}`:                       "counts lines",
	`{"operation":"labels",` + span + `,"limit":201}`:                                                                          "from 1 to 200",
	`{"operation":"values","label":"a/b",` + span + `,"limit":5}`:                                                              "a label is letters",
	`{"operation":"patterns","selector":"{job=\"shop\"}","from":"2026-12-23T04:23:59Z","to":"2026-12-23T07:24:00Z","limit":5}`: "at most 3 hours",
	`{"operation":"patterns","selector":"{job=\"shop\"}",` + span + `,"limit":51}`:                                             "from 1 to 50",
}

// invoke makes one call of the tool for acme, as its dispatcher would.
func (s *stand) invoke(t *testing.T, args string) *tools.InvokeResult {
	t.Helper()
	r := req(args)
	res, err := s.tool(t).Invoke(tenantsfake.As(t.Context(), "acme"), &r)
	return tools.Answer(res, err)
}

func (s *stand) tool(t *testing.T) tools.Tool {
	t.Helper()
	if s.fake == nil {
		var p kernel.Plugin
		s.fake, p = toolsfake.New()
		if err := s.root.Plugin(p, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := s.fiber.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	tool, ok := s.fake.Contribution("tool-logs-query")
	if !ok {
		t.Fatal("the row registers no tool")
	}
	return tool
}

// A refusal says what to change, and what is past a bound of the tool reaches no store.
func TestWhatIsPastABoundIsRefusedWithTheBound(t *testing.T) {
	s := newStand(t, nil)
	for args, want := range refusals {
		before := len(s.store.Calls())
		r := s.invoke(t, args)
		if r.Status != tools.Refused || !strings.Contains(r.Body, want) {
			t.Errorf("%s: %s %q, want it refused with %q", args, r.Status, r.Body, want)
		}
		if asked := len(s.store.Calls()) != before; asked != (want == "syntax error" || want == "counts lines") {
			t.Errorf("%s reached the store: %v", args, asked)
		}
	}
}

// The form of ADR-053 decision 11: what was asked, the labels of each stream once and then its lines,
// and what is missing.
func TestTheFormOfAnAnswer(t *testing.T) {
	s := newStand(t, map[string]any{"linkTemplate": "https://logs.example.com/{operation}?q={query}"})
	const labels = `{detected_level="unknown", evidence="change", host_name="web-1", operation="upgrade", outcome="succeeded", service_name="unknown_service", source="package", target=`
	for args, want := range map[string]string{
		`{"operation":"lines","query":"{evidence=\"change\"}",` + span + `,"limit":2,"oldestFirst":true}`: `lines from 2026-12-23T07:24:00Z to 2026-12-23T07:25:00Z, the oldest first: {evidence="change"}
` + labels + `"curl"}
  2026-12-23T07:24:02Z upgrade curl:amd64 8.14.1-1 8.14.1-2
` + labels + `"openssl"}
  2026-12-23T07:24:01Z upgrade openssl:amd64 3.0.15-1 3.0.17-1
[The answer is at its limit of 2, so the store may have more.]
https://logs.example.com/lines?q=%7Bevidence%3D%22change%22%7D`,
		`{"operation":"values","label":"source","selector":"{evidence=\"change\"}",` + span + `,"limit":10}`: `values from 2026-12-23T07:24:00Z to 2026-12-23T07:25:00Z: source {evidence="change"}
package
unit
https://logs.example.com/values?q=source+%7Bevidence%3D%22change%22%7D`,
		`{"operation":"patterns","selector":"{job=\"shop\"}",` + span + `,"limit":1}`: `patterns from 2026-12-23T07:24:00Z to 2026-12-23T07:25:00Z: {job="shop"}
70 lines: served cart <_> in <_>
[The answer is at its limit of 1, so the store may have more.]
https://logs.example.com/patterns?q=%7Bjob%3D%22shop%22%7D`,
	} {
		r := s.invoke(t, args)
		got := r.Body
		for _, n := range r.Notes {
			got += "[" + n + "]\n"
		}
		if r.Reference != nil {
			got += r.Reference.Link
		}
		if r.Status != tools.OK || got != want {
			t.Errorf("%s: %s\n%s\nwant\n%s", args, r.Status, got, want)
		}
	}
}

// A line is cut at 2 KiB and stays one line, whatever a program wrote into it.
func TestALineIsOneLine(t *testing.T) {
	s := newStand(t, nil)
	values, _ := json.Marshal([][2]string{{"1798010641000000000", "panic: x\n{app=\"forged\"}\x1b[2J"}, {"1798010642000000000", strings.Repeat("a", 2047) + "\u00e9"}})
	q := logsquery.Call{Path: "query_range", Params: map[string][]string{"query": {`{a="b"}`}, "start": {"1798010640000000000"}, "end": {"1798010700000000000"}, "limit": {"5"}, "direction": {"backward"}}}
	s.store.Load(logsqueryfake.Exchange{Call: q, Status: 200, Body: `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"a":"b"},"values":` + string(values) + `}]}}`})
	r := s.invoke(t, `{"operation":"lines","query":"{a=\"b\"}",`+span+`,"limit":5}`)
	want := "{a=\"b\"}\n  2026-12-23T07:24:01Z panic: x\\n{app=\"forged\"}\\x1b[2J\n  2026-12-23T07:24:02Z " + strings.Repeat("a", 2047) + "...\n"
	if !strings.HasSuffix(r.Body, want) || len(r.Notes) != 1 || !strings.HasPrefix(r.Notes[0], "1 lines are longer than 2048 bytes") {
		t.Errorf("the answer is %s %q with %q, want %q at its end and a note", r.Status, r.Body, r.Notes, want)
	}
}

func TestRefusedConfigs(t *testing.T) {
	for _, link := range []string{"store/{query}", "https://x/{tenant}", "https://me:hidden@x/"} {
		s := newStand(t, map[string]any{"linkTemplate": link})
		_, dispatcher := toolsfake.New()
		if err := s.root.Plugin(dispatcher, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := s.fiber.Await(t.Context()); err == nil || !strings.Contains(err.Error(), "linkTemplate") || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: the row loads with %v, want an error that names linkTemplate", link, err)
		}
	}
}

// The tool names the host runbook that its row gives it, and a name that no line holds is refused.
func TestTheRunbookOfTheTool(t *testing.T) {
	s := newStand(t, map[string]any{"runbook": "runbooks/host.md"})
	spec, err := s.tool(t).Describe(t.Context())
	if err != nil || spec.Runbook != "runbooks/host.md" {
		t.Errorf("the tool says %+v, %v", spec, err)
	}
	if _, err := toollogsquery.Plugin.Decode(map[string]any{"runbook": "a\nb"}); err == nil {
		t.Error("a runbook of two lines is taken")
	}
}
