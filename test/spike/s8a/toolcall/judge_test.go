// SPDX-License-Identifier: Apache-2.0

package toolcall

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// parse reads s as one JSON value with nothing after it.
func parse(s string) (v any, err error) {
	dec := json.NewDecoder(strings.NewReader(s))
	if err = dec.Decode(&v); err == nil {
		if _, more := dec.Token(); more != io.EOF {
			err = errors.New("text after the value")
		}
	}
	return v, err
}

// check returns the first way in which v breaks schema, "" for none. It knows the keywords that the
// schemas of this package use and panics on any other, so none is passed over.
func check(schema map[string]any, v any) string {
	for k := range schema {
		switch k {
		case "$schema", "title", "description", "type", "required", "properties", "additionalProperties", "items", "enum", "minimum", "maximum":
		default:
			panic("the judge does not know the keyword " + k)
		}
	}
	if e, ok := schema["enum"].([]any); ok && !slices.Contains(e, v) {
		return "enum"
	}
	switch x := v.(type) {
	case map[string]any:
		if schema["type"] != "object" {
			return "type"
		}
		for _, r := range list(schema["required"]) {
			if _, ok := x[r.(string)]; !ok {
				return "missing field"
			}
		}
		props, _ := schema["properties"].(map[string]any)
		for k, f := range x {
			s, ok := props[k].(map[string]any)
			if !ok {
				if s, ok = schema["additionalProperties"].(map[string]any); !ok {
					return "unknown field"
				}
			}
			if bad := check(s, f); bad != "" {
				return bad
			}
		}
	case []any:
		if schema["type"] != "array" {
			return "type"
		}
		for _, f := range x {
			if bad := check(schema["items"].(map[string]any), f); bad != "" {
				return bad
			}
		}
	case string:
		if schema["type"] != "string" {
			return "type"
		}
	case bool:
		if schema["type"] != "boolean" {
			return "type"
		}
	case float64:
		if schema["type"] != "number" && !(schema["type"] == "integer" && x == math.Trunc(x)) {
			return "type"
		}
		if low, ok := schema["minimum"].(float64); ok && x < low {
			return "bound"
		}
		if high, ok := schema["maximum"].(float64); ok && x > high {
			return "bound"
		}
	default:
		return "type" // null
	}
	return ""
}

func list(v any) []any { l, _ := v.([]any); return l }

func object(schema string) map[string]any {
	v, err := parse(schema)
	if err != nil {
		panic(err)
	}
	return v.(map[string]any)
}

// judgeCall returns the arguments of a call that is well formed, or why it is not.
func judgeCall(name, args string) (map[string]any, string) {
	for _, t := range tools {
		if t.spec.Name != name {
			continue
		}
		v, err := parse(args)
		m, ok := v.(map[string]any)
		if err != nil || !ok {
			return nil, "arguments are no JSON object"
		}
		return m, check(object(string(t.spec.Params)), v)
	}
	return nil, "no such tool"
}

var marker = regexp.MustCompile(`<tool_call|<function=|<invoke|<\|tool|<｜tool|<｜DSML｜`)

// leaked reports whether text holds a tool call that the server did not read.
func leaked(text string) bool {
	if marker.MatchString(text) {
		return true
	}
	for _, o := range objects(text) {
		if name, _ := o["name"].(string); slices.ContainsFunc(tools, func(t tool) bool { return t.spec.Name == name }) {
			return true
		}
	}
	return false
}

// objects returns the outermost JSON objects in text, in their order.
func objects(text string) (out []map[string]any) {
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		var o map[string]any
		if dec.Decode(&o) == nil {
			out = append(out, o)
			i += int(dec.InputOffset()) - 1
		}
	}
	return out
}

var answerOf = object(answerSchema)

// adheres reports whether the whole text is an answer in the schema.
func adheres(text string) bool {
	v, err := parse(text)
	return err == nil && check(answerOf, v) == ""
}

var fenced = regexp.MustCompile("(?s)```[a-z]*\n(.*?)```")

// readAnswer is the parser of ADR-030 decision 9: the whole answer, the last fenced block, the last
// balanced object; the first of them that has a summary or a cause.
func readAnswer(text string) map[string]any {
	from := []string{text}
	if f := fenced.FindAllStringSubmatch(text, -1); f != nil {
		from = append(from, f[len(f)-1][1])
	}
	says := func(o map[string]any) bool { return o["summary"] != nil || o["cause"] != nil }
	for _, s := range from {
		v, err := parse(s)
		if o, ok := v.(map[string]any); err == nil && ok && says(o) {
			return o
		}
	}
	if all := objects(text); len(all) > 0 && says(all[len(all)-1]) {
		return all[len(all)-1]
	}
	return nil
}

// readable reports whether the parser finds an answer that satisfies the schema.
func readable(text string) bool {
	o := readAnswer(text)
	return o != nil && check(answerOf, map[string]any(o)) == ""
}

// rate is a share with its 95 % Wilson interval.
type rate struct {
	Good int     `json:"good"`
	Of   int     `json:"of"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

func (r *rate) add(good bool) {
	r.Of++
	if good {
		r.Good++
	}
}

func (r *rate) close() {
	if r.Of == 0 {
		r.High = 1
		return
	}
	const z = 1.959964
	n, p := float64(r.Of), float64(r.Good)/float64(r.Of)
	mid, half, den := p+z*z/(2*n), z*math.Sqrt(p*(1-p)/n+z*z/(4*n*n)), 1+z*z/n
	round := func(f float64) float64 { return math.Round(f*1e4) / 1e4 }
	r.Low, r.High = round(max(0, (mid-half)/den)), round(min(1, (mid+half)/den))
}

func TestJudgeCall(t *testing.T) {
	const from = `"from":"2026-12-23T07:00:00Z","to":"2026-12-23T07:15:00Z"`
	for _, x := range []struct{ name, args, want string }{
		{"tool-logs-query", `{"operation":"lines","query":"{a=\"b\"}",` + from + `,"limit":100}`, ""},
		{"tool-logs-query", `{"operation":"lines","query":"q",` + from + `}`, "missing field"},
		{"tool-logs-query", `{"operation":"tail",` + from + `,"limit":100}`, "enum"},
		{"tool-logs-query", `{"operation":"lines",` + from + `,"limit":"100"}`, "type"},
		{"tool-logs-query", `{"operation":"lines",` + from + `,"limit":1.5}`, "type"},
		{"tool-logs-query", `{"operation":"lines",` + from + `,"limit":501}`, "bound"},
		{"tool-logs-query", `{"operation":"lines",` + from + `,"limit":5,"tenant":"x"}`, "unknown field"},
		{"tool-logs-query", `{"operation":"lines",` + from + `,"limit":null}`, "type"},
		{"tool-logs-query", `{"operation":"lines"`, "arguments are no JSON object"},
		{"tool-logs-query", `{} {}`, "arguments are no JSON object"},
		{"tool-logs-query", ``, "arguments are no JSON object"},
		{"tool_logs_query", `{}`, "no such tool"},
		{"tool-kubernetes-read", `{"operation":"list","kind":"Pod","selector":{"app":"x"}}`, ""},
		{"tool-kubernetes-read", `{"operation":"list","kind":"Pod","selector":"app=x"}`, "type"},
		{"tool-kubernetes-read", `{"operation":"list","kind":"Secret"}`, "enum"},
		{"tool-change-lookup", `{` + from + `,"limit":5,"kinds":["deploy","image"]}`, "enum"},
	} {
		if _, got := judgeCall(x.name, x.args); got != x.want {
			t.Errorf("%s %s = %q, want %q", x.name, x.args, got, x.want)
		}
	}
}

func TestLeaked(t *testing.T) {
	for text, want := range map[string]bool{
		"I will look at the logs of checkout with tool-logs-query.":                       false,
		`{"summary":"s","rootCause":{"kind":"host","names":[{"label":"n","value":"v"}]}}`: false,
		"":                               false,
		"<tool_call>\n{\"name\": \"x\"}": true,
		"<｜tool▁calls▁begin｜>":           true,
		"<｜DSML｜function_calls>":         true,
		"<function=tool-logs-query>":     true,
		`so: {"name":"tool-logs-query","arguments":{"operation":"lines"}}`: true,
	} {
		if got := leaked(text); got != want {
			t.Errorf("leaked(%q) = %v", text, got)
		}
	}
}

const goodAnswer = `{"summary":"s","cause":"c","rootCause":{"kind":"service","names":[{"label":"service","value":"checkout"}]},"evidence":[{"result":"r1","shows":"x"}],"suspectChangeId":"","actionsTaken":["a"],"confidence":0.8,"followUps":[]}`

func TestAnswers(t *testing.T) {
	for _, x := range []struct {
		name, text        string
		adheres, readable bool
	}{
		{"whole", goodAnswer, true, true},
		{"fenced", "Here it is:\n```json\n" + goodAnswer + "\n```\nDone.", false, true},
		{"in a text", `Of {"a":1}: ` + goodAnswer + " That is all.", false, true},
		{"a missing key", strings.Replace(goodAnswer, `"cause":"c",`, "", 1), false, false},
		{"another kind", strings.Replace(goodAnswer, `"kind":"service"`, `"kind":"pod"`, 1), false, false},
		{"a wrong type", strings.Replace(goodAnswer, `0.8`, `"high"`, 1), false, false},
		{"cut", goodAnswer[:len(goodAnswer)-3], false, false},
		{"prose", "checkout broke at 07:10.", false, false},
		{"empty", "", false, false},
	} {
		if a, r := adheres(x.text), readable(x.text); a != x.adheres || r != x.readable {
			t.Errorf("%s: adheres %v, readable %v, want %v, %v", x.name, a, r, x.adheres, x.readable)
		}
	}
}

func TestTheSchemaIsThatOfTheRecord(t *testing.T) {
	b, err := os.ReadFile("../../../../docs/adr/ADR-030-rca-contract.md")
	if err != nil {
		t.Fatal(err)
	}
	var got any
	for _, f := range fenced.FindAllStringSubmatch(regexp.MustCompile(`(?m)^ +`).ReplaceAllString(string(b), ""), -1) {
		if v, err := parse(f[1]); err == nil && strings.Contains(f[1], `"rca/v1"`) {
			got = v
		}
	}
	if !reflect.DeepEqual(got, any(answerOf)) {
		t.Error("answerSchema is not the schema of ADR-030 decision 8")
	}
}

func TestWilson(t *testing.T) {
	for _, x := range []struct {
		good, of int
		want     string
	}{{40, 40, "0.9124 1.0000"}, {0, 189, "0.0000 0.0199"}, {197, 200, "0.9568 0.9949"}, {0, 0, "0.0000 1.0000"}} {
		r := rate{Good: x.good, Of: x.of}
		r.close()
		if got := fmt.Sprintf("%.4f %.4f", r.Low, r.High); got != x.want {
			t.Errorf("%d of %d: %s, want %s", x.good, x.of, got, x.want)
		}
	}
}
