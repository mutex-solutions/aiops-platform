// SPDX-License-Identifier: Apache-2.0

package llm_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

const pem = "-----BEGIN PRIVATE KEY-----\nMC4C\n-----END PRIVATE KEY-----"

// scrub takes out an address and a key, as a scrub that reads text does.
func scrub(s string) (string, error) {
	return strings.NewReplacer("bob@example.org", "email-x", pem, "key-x", "+442079460958", "phone-x").Replace(s), nil
}

func whole() *llm.Request {
	return &llm.Request{
		Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "ask bob@example.org"},
			{Role: llmproviders.Assistant, ToolCalls: []llmproviders.ToolCall{
				{ID: "functions.logs:0", Name: "logs", Arguments: `{"q" : "bob@example.org", "n": 1.50}`},
				{ID: "c2", Name: "logs", Arguments: `{"q":"bob\u0040example.org","bob\u0040example.org":["` + strings.ReplaceAll(pem, "\n", `\n`) + `"]}`},
				{ID: "c3", Name: "logs", Arguments: `{"q": bob@example.org`}}},
			{Role: llmproviders.Tool, ToolCallID: "c2", Text: `{"body":"{\"to\":\"bob\\u0040example.org\"}"}`}},
		Tools: []llmproviders.ToolSpec{{Name: "logs", Description: "of bob@example.org",
			Params: json.RawMessage(`{"type":"object", "properties":{"q":{"type":"string","enum":["bob\u0040example.org","<b>"]}}}`)}},
		Answer: json.RawMessage(`{"type":"object","description":"for +442079460958"}`),
		Stop:   []string{"bob@example.org"},
	}
}

func TestScrubbedReachesEveryString(t *testing.T) {
	r := whole()
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	got, err := r.Scrubbed(scrub)
	if err != nil {
		t.Fatal(err)
	}
	want := whole()
	want.Messages[0].Text = "ask email-x"
	calls := want.Messages[1].ToolCalls
	calls[0].Arguments = `{"q" : "email-x", "n": 1.50}`
	calls[1].Arguments = `{"q":"email-x","email-x":["key-x"]}`
	calls[2].Arguments = `{"q": email-x`
	want.Messages[2].Text = `{"body":"{\"to\":\"email-x\"}"}`
	want.Tools[0].Description, want.Tools[0].Params = "of email-x", json.RawMessage(`{"type":"object", "properties":{"q":{"type":"string","enum":["email-x","<b>"]}}}`)
	want.Answer, want.Stop = json.RawMessage(`{"type":"object","description":"for phone-x"}`), []string{"email-x"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Scrubbed = %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(r, whole()) {
		t.Error("Scrubbed changed the request of the caller")
	}
	broken := errors.New("no scrub")
	if got, err := r.Scrubbed(func(string) (string, error) { return "", broken }); got != nil || !errors.Is(err, broken) {
		t.Errorf("Scrubbed with a scrub that fails = %v, %v; want its error and nothing", got, err)
	}
}

func TestWhatIsNotScrubbedHasAClosedForm(t *testing.T) {
	for name, change := range map[string]func(*llm.Request){
		"the name of a tool":      func(r *llm.Request) { r.Tools[0].Name = "bob@example.org" },
		"the id of a call":        func(r *llm.Request) { r.Messages[1].ToolCalls[0].ID = "bob@example.org" },
		"the name in a call":      func(r *llm.Request) { r.Messages[1].ToolCalls[0].Name = "a tool of Bob" },
		"the id that is answered": func(r *llm.Request) { r.Messages[2].ToolCallID = "bob@example.org" },
		"a key of the params": func(r *llm.Request) {
			r.Tools[0].Params = json.RawMessage(`{"properties":{"a":[{"bob@example.org":1}]}}`)
		},
		"an escaped key of the answer": func(r *llm.Request) { r.Answer = json.RawMessage(`{"x":{"bob\u0040example.org":{}}}`) },
		"a role":                       func(r *llm.Request) { r.Messages[0].Role = "bob" },
	} {
		r := whole()
		change(r)
		if err := r.Check(); !errors.Is(err, llmproviders.ErrRequest) || strings.Contains(err.Error(), "example.org") {
			t.Errorf("%s: Check = %v, want ErrRequest that does not repeat it", name, err)
		}
	}
	r := whole()
	r.Answer = json.RawMessage(`{"enum":["bob@example.org",{"a":"b c"}],"$defs":{"x.y-z":"a key: no"}}`)
	if err := r.Check(); err != nil {
		t.Errorf("a value is taken for a key: %v", err)
	}
}

// A credential is found by the name of its member, which a value on its own does not have. So each
// value of a schema is scrubbed with that name too, and whatever comes back, the schema is one.
func TestScrubbedReadsTheNamesOfASchema(t *testing.T) {
	field := regexp.MustCompile(`("api_key":)"[a-z0-9]{8,}"`)
	r := whole()
	r.Tools[0].Params = json.RawMessage(`{"type":"object","default":{"api_key":"abcdefgh12345678"}}`)
	r.Answer = json.RawMessage(`{"type":"object","examples":[{"api_key":["abcdefgh12345678","zyxwvuts87654321"],"q":"abcdefgh12345678"}]}`)
	for to, value := range map[string]string{`$1"key-x"`: "key-x", "key-x": "key-x"} { // what it takes may be the name as well
		got, err := r.Scrubbed(func(s string) (string, error) { return field.ReplaceAllString(s, to), nil })
		if err != nil || string(got.Tools[0].Params) != `{"type":"object","default":{"api_key":"`+value+`"}}` ||
			string(got.Answer) != `{"type":"object","examples":[{"api_key":["`+value+`","`+value+`"],"q":"abcdefgh12345678"}]}` {
			t.Errorf("Scrubbed = %+v, %v; want no credential in a schema", got, err)
		}
	}
}

// A number of a schema is scrubbed as a value of its member too. What takes its place would be no
// number, so such a schema is refused.
func TestScrubbedReadsTheNumbersOfASchema(t *testing.T) {
	find := regexp.MustCompile(`"api_key":"?[0-9]{8,}"?|\b9[0-9]{8}\b`)
	through := func(s string) (string, error) { return find.ReplaceAllString(s, "id-x"), nil }
	for params, refused := range map[string]bool{
		`{"default":{"api_key":12345678901}}`:                          true,
		`{"examples":[1,912345678]}`:                                   true,
		`{"properties":{"q":{"type":"integer","enum":[912345678.0]}}}`: true,
		`{"properties":{"q":{"maximum":12345678901,"minimum":-1.5}}}`:  false,
	} {
		r := whole()
		r.Tools[0].Params = json.RawMessage(params)
		got, err := r.Scrubbed(through)
		if refused && (got != nil || !errors.Is(err, llmproviders.ErrRequest) || !strings.Contains(err.Error(), "tools[0]") || strings.Contains(err.Error(), "123456")) {
			t.Errorf("Scrubbed of %s = %+v, %v; want ErrRequest for tools[0]", params, got, err)
		}
		if !refused && (err != nil || string(got.Tools[0].Params) != params) {
			t.Errorf("Scrubbed of %s = %+v, %v; want it as it is", params, got, err)
		}
	}
}

// A pattern of the site may read the member in the quotes of JSON, also where the value has an @.
func TestScrubbedReadsAnAddressByItsName(t *testing.T) {
	field := regexp.MustCompile(`("user(?:name)?":)"[a-z0-9._@-]+"`)
	r := whole()
	r.Tools[0].Params = json.RawMessage(`{"default":{"username":"jdoe@corp","domain":"@corp"}}`)
	got, err := r.Scrubbed(func(s string) (string, error) { return field.ReplaceAllString(s, `$1"user-x"`), nil })
	if err != nil || string(got.Tools[0].Params) != `{"default":{"username":"user-x","domain":"@corp"}}` {
		t.Errorf("Scrubbed = %+v, %v; want no name of a user", got, err)
	}
}

// The error says which tool cannot be sent, by its place: its name may be what is refused.
func TestTheErrorOfAScrubNamesTheTool(t *testing.T) {
	for _, change := range []func(*llm.Request){
		func(r *llm.Request) { r.Tools[1].Name = "bob@example.org" },
		func(r *llm.Request) { r.Tools[1].Params = json.RawMessage(`{"properties":{"bob@example.org":{}}}`) },
	} {
		r := whole()
		r.Tools = append(r.Tools, llmproviders.ToolSpec{Name: "other", Params: json.RawMessage(`{}`)})
		change(r)
		if got, err := r.Scrubbed(scrub); got != nil || !errors.Is(err, llmproviders.ErrRequest) || !strings.Contains(err.Error(), "tools[1]") || strings.Contains(err.Error(), "bob") {
			t.Errorf("Scrubbed = %+v, %v; want ErrRequest for tools[1]", got, err)
		}
	}
}

func TestEstimate(t *testing.T) {
	r := &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "1234567"}}}
	if r.Size() != 7 || r.Estimate() != 3 || llm.Estimate(0) != 0 || llm.Estimate(3) != 1 {
		t.Errorf("Size %d, Estimate %d; want 7 bytes and 3 tokens", r.Size(), r.Estimate())
	}
	if w := whole(); w.Estimate() < w.Size()/3 || w.Size() < 400 {
		t.Errorf("the size of a whole request is %d: a part of it is left out", w.Size())
	}
}
