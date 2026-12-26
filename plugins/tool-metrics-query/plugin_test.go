// SPDX-License-Identifier: Apache-2.0

package toolmetricsquery_test

import (
	"fmt"
	"strings"
	"testing"

	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	metricsqueryfake "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// refusals are calls that the tool does not serve as they were asked, with a part of what it says.
var refusals = map[string]string{
	`{"operation":"instant","query":"node_load1","at":"2025-12-22T10:42:00Z","limit":51}`:                                      "from 1 to 50",
	`{"operation":"instant","query":"node_load1","at":"yesterday","limit":5}`:                                                  "RFC 3339",
	`{"operation":"instant","query":" ","at":"2025-12-22T10:42:00Z","limit":5}`:                                                "not blank",
	`{"operation":"instant","query":"{evidence=\"change\"} |= \"openssl\"","at":"2025-12-22T10:42:00Z","limit":5}`:             "parse error",
	`{"operation":"range","query":"node_load1","from":"2025-12-22T10:42:00Z","to":"2025-12-22T10:40:00Z","limit":5}`:           "is after its start",
	`{"operation":"range","query":"node_load1","from":"2025-11-22T10:41:59Z","to":"2025-12-22T10:42:00Z","limit":5}`:           "at most 30 days",
	`{"operation":"range","query":"node_load1","from":"2025-12-22T10:40:00Z","to":"2025-12-22T10:42:00Z","limit":21}`:          "from 1 to 20",
	`{"operation":"range","query":"node_load1","from":"2025-12-22T08:42:00Z","to":"2025-12-22T10:42:00Z","step":29,"limit":5}`: "at least 30 seconds",
	`{"operation":"labels","from":"2025-11-22T10:41:59Z","to":"2025-12-22T10:42:00Z","limit":5}`:                               "at most 30 days",
	`{"operation":"values","label":"../admin","from":"2025-12-22T10:40:00Z","to":"2025-12-22T10:42:00Z","limit":5}`:            "a label is letters",
	`{"operation":"series","match":"","from":"2025-12-22T10:40:00Z","to":"2025-12-22T10:42:00Z","limit":5}`:                    "matcher",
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
	tool, ok := s.fake.Contribution("tool-metrics-query")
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
		if asked := len(s.store.Calls()) != before; asked != (want == "parse error") {
			t.Errorf("%s reached the store: %v", args, asked)
		}
	}
}

// The form of ADR-053 decision 11: what was asked, the labels of each series and then its values with
// their times, and what is missing.
func TestTheFormOfAnAnswer(t *testing.T) {
	s := newStand(t, map[string]any{"linkTemplate": "https://metrics.example.com/{operation}?q={query}&from={from}&to={to}"})
	for args, want := range map[string]string{
		`{"operation":"range","query":"node_load1",` + span + `,"step":60,"limit":1}`: `range from 2025-12-22T10:40:00Z to 2025-12-22T10:42:00Z, step 1m0s: node_load1
node_load1{fleet_collector_id="agent-1", host_name="web-1"}
  2025-12-22 10:40:00 0.5, 10:41:00 1.25, 10:42:00 2
[The answer has 2 series, and the first 1 are shown.]
https://metrics.example.com/range?q=node_load1&from=1766400000000&to=1766400120000`,
		`{"operation":"instant","query":"quantile(2, node_load1)","at":"2025-12-22T10:42:00Z","limit":5}`: `instant at 2025-12-22T10:42:00Z: quantile(2, node_load1)
{}
  2025-12-22 10:42:00 +Inf
[The store says: PromQL warning: quantile value should be between 0 and 1, got 2 (1:10)]
https://metrics.example.com/instant?q=quantile%282%2C+node_load1%29&from=1766400120000&to=1766400120000`,
		`{"operation":"instant","query":"\"a text\"","at":"2025-12-22T10:42:00Z","limit":5}`: `instant at 2025-12-22T10:42:00Z: "a text"
a text
https://metrics.example.com/instant?q=%22a+text%22&from=1766400120000&to=1766400120000`,
		`{"operation":"instant","query":"node_absent","at":"2025-12-22T10:42:00Z","limit":5}`: `instant at 2025-12-22T10:42:00Z: node_absent
Nothing matched.
https://metrics.example.com/instant?q=node_absent&from=1766400120000&to=1766400120000`,
		`{"operation":"values","label":"host_name",` + span + `,"limit":1}`: `values from 2025-12-22T10:40:00Z to 2025-12-22T10:42:00Z: host_name
web-1
[The answer is at its limit of 1, so the store may have more.]
[The store says: results truncated due to limit]
https://metrics.example.com/values?q=host_name&from=1766400000000&to=1766400120000`,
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

// With no step a range has one of a 240th of it, and never one under 15 s. A line has the values of
// one day, and a sample of a native histogram is written with its buckets.
func TestTheStepAndTheLinesOfARange(t *testing.T) {
	for span, step := range map[string]string{
		`"from":"2025-12-22T23:59:00Z","to":"2025-12-23T00:59:00Z"`:     "15",
		`"from":"2025-12-22T23:59:00Z","to":"2025-12-23T00:59:00.001Z"`: "16",
		`"from":"2025-11-23T00:00:00Z","to":"2025-12-23T00:00:00Z"`:     "10800",
	} {
		s := newStand(t, nil)
		if s.invoke(t, `{"operation":"range","query":"h",`+span+`,"limit":5}`); len(s.store.Calls()) != 1 || s.store.Calls()[0].Params.Get("step") != step {
			t.Errorf("%s was asked as %+v, want a step of %s", span, s.store.Calls(), step)
		}
	}
	s := newStand(t, nil)
	q := metricsquery.Call{Path: "query_range", Params: map[string][]string{"query": {"h"}, "start": {"1766447940"}, "end": {"1766448240"}, "step": {"60"}}}
	s.store.Load(exchange(q, `{"resultType":"matrix","result":[{"metric":{"__name__":"h"},"values":[[1766447940,"7"],[1766448000,"NaN"]],
		"histograms":[[1766448060,{"count":"3","sum":"4.5","buckets":[[0,"1","2","2"],[3,"-0.5","0.5","1"]]}]]}]}`))
	r := s.invoke(t, `{"operation":"range","query":"h","from":"2025-12-22T23:59:00Z","to":"2025-12-23T00:04:00Z","step":60,"limit":5}`)
	if want := "h{}\n  2025-12-22 23:59:00 7\n  2025-12-23 00:00:00 NaN, 00:01:00 count 3 sum 4.5 (1..2]=2 [-0.5..0.5]=1\n"; !strings.HasSuffix(r.Body, want) {
		t.Errorf("the answer is %s %q, want %q at its end", r.Status, r.Body, want)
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

func exchange(c metricsquery.Call, data string) (e metricsqueryfake.Exchange) {
	e.Call, e.Status, e.Body = c, 200, fmt.Sprintf(`{"status":"success","data":%s}`, data)
	return e
}
