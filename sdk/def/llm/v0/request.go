// SPDX-License-Identifier: Apache-2.0

package llm

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

// Request is a llmproviders.CompletionRequest with no model: the tier of the call stands for it.
type Request struct {
	Messages    []llmproviders.Message
	Tools       []llmproviders.ToolSpec
	ToolChoice  llmproviders.ToolChoice
	Answer      json.RawMessage
	MaxTokens   int // of the answer; the caps and the model may allow less
	Temperature *float64
	Stop        []string
}

// Digest is "sha256:" and the digest of what r says to a model: its messages, its tools and the schema of
// its answer, as JSON.
func (r *Request) Digest() string {
	b, _ := json.Marshal(struct {
		Messages []llmproviders.Message
		Tools    []llmproviders.ToolSpec
		Answer   json.RawMessage
	}{r.Messages, r.Tools, r.Answer}) // each has a form, or Check has refused r
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}

// For returns the request to model.
func (r *Request) For(model string) *llmproviders.CompletionRequest {
	return &llmproviders.CompletionRequest{Model: model, Messages: r.Messages, Tools: r.Tools, ToolChoice: r.ToolChoice,
		Answer: r.Answer, MaxTokens: r.MaxTokens, Temperature: r.Temperature, Stop: r.Stop}
}

// Size is the text of the request in bytes: no tokeniser makes more tokens of it.
func (r *Request) Size() int64 {
	n := len(r.Answer) + len(strings.Join(r.Stop, ""))
	for _, m := range r.Messages {
		n += len(m.Text) + len(m.ToolCallID)
		for _, c := range m.ToolCalls {
			n += len(c.ID) + len(c.Name) + len(c.Arguments)
		}
	}
	for _, t := range r.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Params)
	}
	return int64(n)
}

// Estimate is the count of its tokens by which a cap is held before a model has counted: one for
// each three bytes, rounded up, which is above that of the usual tokenisers for prose and logs.
func (r *Request) Estimate() int64 { return Estimate(r.Size()) }

// Estimate is that of a text of so many bytes.
func Estimate(bytes int64) int64 { return (bytes + 2) / 3 }

// The closed forms of what the model has to be able to repeat: Scrubbed replaces none of it but the
// ids, and refuses a name or a key that the scrub would change.
var (
	toolName  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	callID    = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	schemaKey = regexp.MustCompile(`^[A-Za-z0-9_$.-]{1,128}$`)
)

// Check holds a request to the rules of a CompletionRequest, and the names of tools, the ids of
// calls and the keys of a schema to closed forms, so that they carry no text. It returns an error
// that matches llmproviders.ErrRequest, or nil, and never what a text says.
func (r *Request) Check() error {
	if err := r.For("-").Check(); err != nil {
		return err
	}
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", llmproviders.ErrRequest, fmt.Sprintf(format, a...))
	}
	for i, m := range r.Messages {
		if m.ToolCallID != "" && !callID.MatchString(m.ToolCallID) {
			return refuse("the toolCallId of messages[%d] is not of the form %s", i, callID)
		}
		for j, c := range m.ToolCalls {
			if !callID.MatchString(c.ID) || !toolName.MatchString(c.Name) {
				return refuse("the id or the name of toolCalls[%d] of messages[%d] is not of the form %s or %s", j, i, callID, toolName)
			}
		}
	}
	keys := func(raw json.RawMessage) error {
		_, err := mapStrings(raw, false, func(k string) (string, error) {
			if !schemaKey.MatchString(k) {
				return "", refuse("a key is not of the form %s", schemaKey)
			}
			return k, nil
		}, func(_, v string) (string, error) { return v, nil }, nil)
		return err
	}
	for i, t := range r.Tools {
		if !toolName.MatchString(t.Name) {
			return refuse("the name of tools[%d] is not of the form %s", i, toolName)
		}
		if err := keys(t.Params); err != nil {
			return fmt.Errorf("the params of tools[%d]: %w", i, err)
		}
	}
	if err := keys(r.Answer); err != nil { // which has none where it is nil
		return fmt.Errorf("the answer: %w", err)
	}
	return nil
}

// Scrubbed returns a copy of a request that Check admits, of which each string went through scrub:
// the texts, the arguments and the ids of the calls, the descriptions of the tools, the texts that
// end an answer, and each string value of the schemas, also with the name of its member. What stays
// keeps its bytes. The error is that of scrub, or llmproviders.ErrRequest where the name of a tool
// or a key of a schema holds what scrub takes out, or an id is none after it.
func (r *Request) Scrubbed(scrub func(string) (string, error)) (*Request, error) {
	out := *r
	out.Messages, out.Tools, out.Stop = slices.Clone(r.Messages), slices.Clone(r.Tools), slices.Clone(r.Stop)
	var failed error
	text := func(s string) string {
		if failed == nil {
			s, failed = clean(s, scrub)
		}
		return s
	}
	name := func(s string) (string, error) {
		if to, err := scrub(s); err != nil || to == s {
			return s, err
		}
		return "", fmt.Errorf("%w: the name of a tool or a key of a schema holds an identifier", llmproviders.ErrRequest)
	}
	schema := func(raw json.RawMessage) json.RawMessage {
		if failed == nil && raw != nil {
			raw, failed = mapStrings(raw, false, name, func(of, v string) (string, error) { return cleanOf(of, v, scrub) }, func(of, v string) error {
				if to, err := cleanOf(of, v, scrub); err != nil || to == v {
					return err
				}
				return fmt.Errorf("%w: a number of a schema holds an identifier", llmproviders.ErrRequest)
			})
		}
		return raw
	}
	id := func(s string) string {
		if s = text(s); failed == nil && s != "" && !callID.MatchString(s) {
			failed = fmt.Errorf("%w: the id of a call is none after the scrub", llmproviders.ErrRequest)
		}
		return s
	}
	tool := func(s string) string {
		if failed == nil {
			s, failed = name(s)
		}
		return s
	}
	for i := range out.Messages {
		m := &out.Messages[i]
		m.Text, m.ToolCallID, m.ToolCalls = text(m.Text), id(m.ToolCallID), slices.Clone(m.ToolCalls)
		for j := range m.ToolCalls {
			c := &m.ToolCalls[j]
			c.ID, c.Name, c.Arguments = id(c.ID), tool(c.Name), text(c.Arguments)
		}
	}
	for i := 0; failed == nil && i < len(out.Tools); i++ {
		t := &out.Tools[i]
		t.Name, t.Description, t.Params = tool(t.Name), text(t.Description), schema(t.Params)
		if failed != nil {
			return nil, fmt.Errorf("tools[%d]: %w", i, failed)
		}
	}
	for i := range out.Stop {
		out.Stop[i] = text(out.Stop[i])
	}
	out.Answer = schema(out.Answer)
	if failed != nil {
		return nil, failed
	}
	return &out, nil
}

// clean scrubs a text. In one that is JSON, an escape hides an identifier from a scrub that reads
// text, such as the @ of an address or the line ends of a key, so each string with an escape is
// scrubbed as what it says first.
func clean(s string, scrub func(string) (string, error)) (string, error) {
	if s == "" {
		return s, nil
	}
	if t := strings.TrimLeft(s, " \t\r\n"); strings.Contains(s, `\`) && t != "" && strings.ContainsRune(`{["`, rune(t[0])) && json.Valid([]byte(s)) {
		in := func(v string) (string, error) { return clean(v, scrub) }
		b, err := mapStrings([]byte(s), true, in, func(_, v string) (string, error) { return in(v) }, nil)
		if err != nil {
			return "", err
		}
		s = string(b)
	}
	return scrub(s)
}

// cleanOf scrubs v on its own and then as a value of the member name, by which a credential is found.
// The quote of JSON before an @ would read as part of an address, so there it is another one first,
// and what a scrub makes of the member in the quotes of JSON counts where they are left in place.
func cleanOf(name, v string, scrub func(string) (string, error)) (string, error) {
	v, err := clean(v, scrub)
	if err != nil || name == "" {
		return v, err
	}
	as := func(q string) (to string, whole bool, err error) {
		member := q + name + q + ":" + q
		to, err = scrub(member + v + q)
		return strings.TrimSuffix(strings.TrimPrefix(to, member), q), strings.HasPrefix(to, member) && strings.HasSuffix(to, q), err
	}
	if strings.Contains(v, "@") {
		if v, _, err = as("'"); err != nil {
			return "", err
		}
	}
	to, whole, err := as(`"`)
	if !whole && strings.Contains(v, "@") {
		return v, err
	}
	return to, err // the scrub may take the name with it
}

// mapStrings returns raw, JSON, with each key of an object through key and each other string through
// value, with the name of its member; with escaped, only those with an escape. Each number is shown to
// number in the same way, where there is one. The rest keeps its bytes.
func mapStrings(raw []byte, escaped bool, key func(string) (string, error), value func(name, v string) (string, error), number func(name, v string) error) ([]byte, error) {
	type container struct {
		object, key bool   // key: the string that comes is one
		name        string // of the member at hand
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var out bytes.Buffer
	in, copied, last := []container{{}}, 0, 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			out.Write(raw[copied:])
			return out.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
		end, at := int(d.InputOffset()), &in[len(in)-1]
		if s, ok := tok.(string); ok {
			start := last + bytes.IndexByte(raw[last:end], '"')
			if !escaped || bytes.IndexByte(raw[start:end], '\\') >= 0 {
				to := s
				if at.key {
					at.name = s
					to, err = key(s)
				} else {
					to, err = value(at.name, s)
				}
				if err != nil {
					return nil, err
				}
				if to != s {
					out.Write(raw[copied:start])
					enc := json.NewEncoder(&out)
					enc.SetEscapeHTML(false)
					_ = enc.Encode(to)          // a string into a buffer
					out.Truncate(out.Len() - 1) // the line end of Encode
					copied = end
				}
			}
		}
		if n, ok := tok.(json.Number); ok && number != nil {
			if err := number(at.name, n.String()); err != nil {
				return nil, err
			}
		}
		last = end
		switch tok {
		case json.Delim('{'), json.Delim('['):
			in = append(in, container{tok == json.Delim('{'), tok == json.Delim('{'), at.name})
			continue
		case json.Delim('}'), json.Delim(']'):
			in = in[:len(in)-1]
			at = &in[len(in)-1]
		}
		at.key = at.object && !at.key // after a key comes its value, and after a value of an object a key
	}
}
