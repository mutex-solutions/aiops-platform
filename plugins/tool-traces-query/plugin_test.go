// SPDX-License-Identifier: Apache-2.0

package tooltracesquery_test

import (
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	tooltracesquery "github.com/mutex-solutions/aiops-platform/plugins/tool-traces-query"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// answers are those of the store, by path.
var answers = map[string]string{
	"/gw/api/search": `{"traces":[
		{"traceID":"2f3e0cee77ae5dc9c17ade3689eb2e54","rootServiceName":"shop","rootTraceName":"POST /pay","startTimeUnixNano":"1798010641250000000","durationMs":4710,
		 "spanSets":[{"spans":[{"spanID":"563d623c76514f8e","startTimeUnixNano":"1798010641260000000","durationNanos":"4690000000","attributes":[{"key":"status","value":{"stringValue":"error"}},{"key":"http.status_code","value":{"intValue":"500"}}]}],"matched":3}]},
		{"traceID":"9c02","rootServiceName":"<root span not yet received>","startTimeUnixNano":"1798010642000000000","spanSet":{"spans":[{"durationNanos":"900","attributes":[{"key":"ok","value":{"boolValue":true}}]}],"matched":1}}],
		"metrics":{"totalBlocks":13}}`,
	"/gw/api/v2/search/tags":                             `{"scopes":[{"name":"resource","tags":["service.name"]},{"name":"span","tags":["http.route","db.statement"]},{"name":"intrinsic","tags":["duration"]}],"metrics":{}}`,
	"/gw/api/v2/search/tag/resource.service.name/values": `{"tagValues":[{"type":"string","value":"shop"},{"type":"string","value":"db"}],"metrics":{}}`,
	"/gw/api/v2/search/tag/span.a%20%22b%22%3F/values":   `{"tagValues":[]}`,
	"/gw/api/v2/traces/00":                               `{"trace":{},"metrics":{}}`,
	"/gw/api/v2/traces/2f3e0cee77ae5dc9c17ade3689eb2e54": traceOf(`{"spanId":"Vj1iPHZRT44=","name":"POST /pay","kind":"SPAN_KIND_SERVER","startTimeUnixNano":"1798010641250000000","endTimeUnixNano":"1798010645960000000"},
		{"spanId":"Aw==","parentSpanId":"Vj1iPHZRT44=","name":"cache.get","startTimeUnixNano":"1798010641251000000","endTimeUnixNano":"1798010641251450000"},
		{"spanId":"Ag==","parentSpanId":"Vj1iPHZRT44=","name":"db.query","kind":"SPAN_KIND_CLIENT","startTimeUnixNano":"1798010641260000000","endTimeUnixNano":"1798010645950000000",
		 "attributes":[{"key":"db.statement","value":{"stringValue":"SELECT 1\n-- {forged}"}}],"events":[{"name":"exception","attributes":[{"key":"exception.message","value":{"stringValue":"timeout"}}]}],
		 "status":{"code":"STATUS_CODE_ERROR","message":"canceled"}}`),
}

func traceOf(spans string) string {
	return `{"trace":{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"shop"}}]},"scopeSpans":[{"scope":{},"spans":[` + spans + `]}]}]},"metrics":{}}`
}

// refusals are calls that the tool does not serve as they were asked, with a part of what it says.
var refusals = map[string]string{
	`{"operation":"search","query":"{}","from":"2026-12-22T07:23:59Z","to":"2026-12-23T07:24:00Z","limit":5}`: "at most 24 hours",
	`{"operation":"search","query":"{}",` + span + `,"limit":51}`:                                             "from 1 to 50",
	`{"operation":"search","query":"\n",` + span + `,"limit":5}`:                                              "not blank",
	`{"operation":"search","query":"{}","from":"1798010640","to":"2026-12-23T07:24:00Z","limit":5}`:           "RFC 3339",
	`{"operation":"trace","id":"00","from":"2026-12-23T07:24:00Z","to":"2026-12-23T07:24:00Z"}`:               "is after its start",
	`{"operation":"values","tag":"span.a/b",` + span + `,"limit":5}`:                                          "a slash",
	`{"operation":"values","tag":"..",` + span + `,"limit":5}`:                                                "1 to 256 bytes",
}

// invoke makes one call of the tool for tenant, as its dispatcher would.
func (s *stand) invoke(t *testing.T, tenant, args string) *tools.InvokeResult {
	t.Helper()
	if s.fake == nil {
		var p kernel.Plugin
		s.fake, p = toolsfake.New()
		for _, f := range []*kernel.Fiber{s.root.Plugin(p, nil), s.fiber} {
			if err := f.Await(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
	tool, ok := s.fake.Contribution(tooltracesquery.Name)
	if !ok {
		t.Fatal("the row registers no tool")
	}
	r := req(args)
	return tools.Answer(tool.Invoke(tenantsfake.As(t.Context(), tenant), &r))
}

// A refusal says what to change, and what is past a bound reaches no store.
func TestWhatIsPastABoundIsRefusedWithTheBound(t *testing.T) {
	s := newStand(t, map[string]any{}, httptest.NewServer)
	for args, want := range refusals {
		if r := s.invoke(t, "default", args); r.Status != tools.Refused || !strings.Contains(r.Body, want) {
			t.Errorf("%s: %s %q, want it refused with %q", args, r.Status, r.Body, want)
		}
	}
	if got := s.requests(); len(got) != 0 {
		t.Errorf("the store was asked %q", got)
	}
}

// The form of ADR-053 decision 11, and what the store is asked: whole seconds that hold the range.
func TestTheFormOfAnAnswer(t *testing.T) {
	const in = " from 2026-12-23T07:24:00.5Z to 2026-12-23T07:25:00.5Z"
	const window = "end=1798010701&"
	for _, c := range []struct{ args, asked, want string }{
		{`"operation":"search","query":"{ status = error }","limit":2`, "search?" + window + "limit=2&q=%7B+status+%3D+error+%7D&start=1798010640", "search" + in + `: { status = error }
2f3e0cee77ae5dc9c17ade3689eb2e54 2026-12-23T07:24:01.25Z 4.71s shop POST /pay
  4.69s status=error http.status_code=500
  and 2 more spans that match
9c02 2026-12-23T07:24:02Z 0s <root span not yet received>
  900ns ok=true
[The answer is at its limit of 2, so the store may have more.]
`},
		{`"operation":"trace","id":"2f3e0cee77ae5dc9c17ade3689eb2e54"`, "v2/traces/2f3e0cee77ae5dc9c17ade3689eb2e54?" + window + "start=1798010640", "trace" + in + `: 2f3e0cee77ae5dc9c17ade3689eb2e54
3 spans in 4.71s from 2026-12-23T07:24:01.25Z
+0s 4.71s shop POST /pay [server]
  +1ms 450µs shop cache.get
  +10ms 4.69s shop db.query [client] FAILED canceled db.statement=SELECT 1\n-- {forged} event exception exception.message=timeout
`},
		{`"operation":"trace","id":"00"`, "v2/traces/00?" + window + "start=1798010640", "trace" + in + `: 00
Nothing matched.
[The store has no such trace in this range. A trace is also gone after its retention.]
`},
		{`"operation":"trace","id":"01"`, "v2/traces/01?" + window + "start=1798010640", "trace" + in + `: 01
Nothing matched.
[The store has no such trace in this range. A trace is also gone after its retention.]
`},
		{`"operation":"tags","limit":3`, "v2/search/tags?" + window + "limit=3&start=1798010640", "tags" + in + `
resource.service.name
span.http.route
span.db.statement
[The answer is at its limit of 3, so the store may have more.]
`},
		{`"operation":"tags","limit":10`, "v2/search/tags?" + window + "limit=10&start=1798010640", "tags" + in + `
resource.service.name
span.http.route
span.db.statement
duration
`},
		{`"operation":"values","tag":"resource.service.name","limit":10`, "v2/search/tag/resource.service.name/values?" + window + "limit=10&start=1798010640", "values" + in + `: resource.service.name
shop
db
`},
		{`"operation":"values","tag":"span.a \"b\"?","limit":10`, "v2/search/tag/span.a%20%22b%22%3F/values?" + window + "limit=10&start=1798010640", "values" + in + `: span.a "b"?
Nothing matched.
`},
	} {
		s := newStand(t, map[string]any{"linkTemplate": "https://traces.example.com/{query}"}, httptest.NewServer)
		r := s.invoke(t, "default", "{"+c.args+`,"from":"2026-12-23T07:24:00.5Z","to":"2026-12-23T07:25:00.5Z"}`)
		got := r.Body
		for _, n := range r.Notes {
			got += "[" + n + "]\n"
		}
		if r.Status != tools.OK || got != c.want || r.Reference == nil || !strings.HasPrefix(r.Reference.Link, "https://traces.example.com/") {
			t.Errorf("%s: %s %+v\n%s\nwant\n%s", c.args, r.Status, r.Reference, got, c.want)
		}
		if asked := s.requests(); !slices.Equal(asked, []string{"/gw/api/" + c.asked + " "}) {
			t.Errorf("%s: the store was asked %q, want %q", c.args, asked, c.asked)
		}
	}
}

// A long trace is cut to 500 spans: every failed one, the slowest, and the parents that they need.
func TestALongTraceKeepsWhatFailedAndWhatIsSlow(t *testing.T) {
	const start = 1798010641000000000
	one := func(id, parent int, name string, length int, more string) string {
		return fmt.Sprintf(`{"spanId":"s%d","parentSpanId":"s%d","name":%q,"startTimeUnixNano":%d,"endTimeUnixNano":%d%s}`, id, parent, name, start+id, start+id+length, more)
	}
	spans := []string{one(1, 0, "root", 1000000, "")}
	for i := 2; i <= 700; i++ {
		spans = append(spans, one(i, 1, fmt.Sprintf("fast-%d", i), i, ""))
	}
	// Four levels down, faster than all else, and failed.
	spans = append(spans, one(701, 2, "above-1", 1, ""), one(702, 701, "above-2", 1, ""), one(703, 702, "broken", 1, `,"status":{"code":2}`))
	s := newStand(t, map[string]any{}, httptest.NewServer)
	s.answers["/gw/api/v2/traces/0a"] = traceOf(strings.Join(spans, ","))
	r := s.invoke(t, "default", `{"operation":"trace","id":"0a",`+span+`}`)
	lines := strings.Split(strings.TrimSuffix(r.Body, "\n"), "\n")[2:] // behind what was asked and the summary
	if r.Status != tools.OK || len(lines) != 500 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "703 spans, and 500 are shown") {
		t.Fatalf("%s, %d spans, %q; want 500 of 703", r.Status, len(lines), r.Notes)
	}
	for name, want := range map[string]bool{"root": true, "above-1": true, "above-2": true, "broken FAILED": true, "fast-2": true, "fast-3": false, "fast-205": false, "fast-206": true, "fast-700": true} {
		if got := slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, " "+name) }); got != want {
			t.Errorf("the span %s is shown: %v, want %v", name, got, want)
		}
	}
	if !strings.HasPrefix(lines[1], "  +") || !strings.HasPrefix(lines[4], "        +") || !strings.HasSuffix(lines[4], "broken FAILED") {
		t.Errorf("the failed span is not below its parents:\n%s", strings.Join(lines[:5], "\n"))
	}
}

// The ids of a trace are what a program sent, so a ring of spans is one tree with a root, and the
// store's word on a partial trace is passed on.
func TestATraceWithARing(t *testing.T) {
	s := newStand(t, map[string]any{}, httptest.NewServer)
	ring := traceOf(`{"spanId":"a","parentSpanId":"b","name":"A"},{"spanId":"b","parentSpanId":"a","name":"B"},{"spanId":"c","parentSpanId":"c","name":"C"},{"name":"D"},null`)
	s.answers["/gw/api/v2/traces/0a"] = strings.TrimSuffix(ring, "}") + `,"status":"PARTIAL","message":"Trace exceeds maximum size"}`
	r := s.invoke(t, "default", `{"operation":"trace","id":"0a",`+span+`}`)
	for _, name := range []string{"A", "B", "C", "D"} {
		if strings.Count(r.Body, " "+name+"\n") != 1 {
			t.Errorf("the span %s is not there once:\n%s", name, r.Body)
		}
	}
	if !slices.Equal(r.Notes, []string{"The store says: Trace exceeds maximum size"}) {
		t.Errorf("notes %q", r.Notes)
	}
}

// ADR-028 decision 5: with no secret the row sends no credential and serves the tenant of a site
// with one, and a call for another tenant reaches no store.
func TestWithNoSecretOnlyTheTenantOfTheSiteIsServed(t *testing.T) {
	s := newStand(t, map[string]any{}, httptest.NewServer)
	if r := s.invoke(t, "acme", `{"operation":"tags",`+span+`,"limit":9}`); r.Status != tools.Unavailable || !strings.Contains(r.Body, "auth.secret") {
		t.Errorf("a call for another tenant: %s %q, want it unavailable, with auth.secret named", r.Status, r.Body)
	}
	if got := s.requests(); len(got) != 0 {
		t.Errorf("the store was asked %q for another tenant", got)
	}
	if r := s.invoke(t, "default", `{"operation":"tags",`+span+`,"limit":9}`); r.Status != tools.OK {
		t.Errorf("a call for the tenant default: %s %q", r.Status, r.Body)
	}
	if got := s.requests(); len(got) != 1 || !strings.HasSuffix(got[0], " ") {
		t.Errorf("the store was asked %q, want one call with no credential", got)
	}
}

// Each key of the config of a query row has its meaning here too (ADR-028 decision 10).
func TestTheConfigOfAQueryRow(t *testing.T) {
	const tags = `{"operation":"tags",` + span + `,"limit":9}`
	srv := httptest.NewTLSServer(nil)
	srv.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})) // that of every such server
	s := newStand(t, map[string]any{"ca": ca, "auth": map[string]any{"secret": "store-login", "scheme": "basic"}}, httptest.NewTLSServer)
	for _, tenant := range []string{"acme", "globex"} {
		s.secrets.Seed(tenant, tooltracesquery.ID, "", "store-login", []byte(tenant+":word"))
		if r := s.invoke(t, tenant, tags); r.Status != tools.OK {
			t.Errorf("%s: %s %q", tenant, r.Status, r.Body)
		}
	}
	for i, tenant := range []string{"acme", "globex"} {
		if got := s.requests(); len(got) != 2 || !strings.HasSuffix(got[i], " Basic "+base64.StdEncoding.EncodeToString([]byte(tenant+":word"))) {
			t.Errorf("the store was asked %q, want the login of %s in %d", got, tenant, i)
		}
	}
	if r := newStand(t, map[string]any{}, httptest.NewTLSServer).invoke(t, "default", tags); r.Status != tools.Unavailable {
		t.Errorf("a store whose certificate no authority signed: %s %q", r.Status, r.Body)
	}
	if r := newStand(t, map[string]any{"maxBytes": int64(10)}, httptest.NewServer).invoke(t, "default", tags); r.Status != tools.Refused || !strings.Contains(r.Body, "Ask for less") {
		t.Errorf("an answer above maxBytes: %s %q, want it refused", r.Status, r.Body)
	}
	slow := newStand(t, map[string]any{"timeout": "50ms"}, func(http.Handler) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	})
	if begin, r := time.Now(), slow.invoke(t, "default", tags); r.Status != tools.Timeout || time.Since(begin) > 20*time.Second {
		t.Errorf("a store that stalls: %s %q after %s, want a timeout", r.Status, r.Body, time.Since(begin))
	}
}

func TestRefusedConfigs(t *testing.T) {
	for field, cfg := range map[string]map[string]any{
		"endpoint":     {"endpoint": "file://hidden"},
		"auth.secret":  {"auth": map[string]any{"secret": "hidden\nhidden"}},
		"auth.scheme":  {"auth": map[string]any{"scheme": "hidden"}},
		"ca must":      {"ca": "hidden"},
		"timeout":      {"timeout": "0s"},
		"maxBytes":     {"maxBytes": int64(0)},
		"linkTemplate": {"linkTemplate": "ftp://hidden/{query}"},
	} {
		s := newStand(t, cfg, httptest.NewServer)
		_, dispatcher := toolsfake.New()
		if err := s.root.Plugin(dispatcher, nil).Await(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := s.fiber.Await(t.Context()); err == nil || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%v: the row loads with %v, want an error that names %s", cfg, err, field)
		}
	}
}
