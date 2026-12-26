// SPDX-License-Identifier: Apache-2.0

package llmproviders

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

// CassetteSuffix ends the name of every cassette file, by which the register check finds it.
const CassetteSuffix = ".cassette.jsonl"

// CassetteKind is the Kind of a cassette of this definition.
const CassetteKind = "llmProviders"

// maxCassetteLine is the size of the longest line of a cassette, in bytes.
const maxCassetteLine = 16 << 20

// ErrUnrecorded reports a call that no interaction of a Replay answers.
var ErrUnrecorded = errors.New("llmproviders: no cassette holds the call")

// CassetteHeader is the first line of a cassette file, whatever its Kind.
type CassetteHeader struct {
	// Cassette is the version of the form, 1.
	Cassette int `json:"cassette"`
	// Kind says what the lines after the header are: CassetteKind for an Interaction each.
	Kind string `json:"kind"`
	// Upstream is the entry of the upstream register whose output the file copies, and "" for a
	// file that was written by hand. A copy has its Attribution, and it stays with the plugin that
	// wraps the upstream (ADR-054 decision 15).
	Upstream    string `json:"upstream"`
	Attribution string `json:"attribution,omitempty"`
	Note        string `json:"note,omitempty"`
}

// Cassette is a recording of calls of a Provider: a file of JSON lines, the header and then one
// Interaction to a line.
type Cassette struct {
	Header       CassetteHeader
	Interactions []Interaction
}

// Interaction is one call and its answer. It holds exactly one of Completion, Embedding and
// Models. One with no request is scripted: it answers the next call of its method, whatever that
// asks.
type Interaction struct {
	Completion *CompletionTake `json:"completion,omitempty"`
	Embedding  *EmbeddingTake  `json:"embedding,omitempty"`
	Models     *ModelsTake     `json:"models,omitempty"`
	// Error is how the call ends in place of a response, or after the Chunks.
	Error *TakeError `json:"error,omitempty"`
}

// CompletionTake is a call of Complete, with its Response, or of Stream, with its Chunks. Either
// answers both methods.
type CompletionTake struct {
	Request  *CompletionRequest  `json:"request,omitempty"`
	Response *CompletionResponse `json:"response,omitempty"`
	Chunks   []Chunk             `json:"chunks,omitempty"`
	// Stalls holds the call after the Chunks until its context ends, as an upstream does that
	// stopped to answer. No Recorder writes it.
	Stalls bool `json:"stalls,omitempty"`
}

// EmbeddingTake is a call of Embed.
type EmbeddingTake struct {
	Request  *EmbedRequest  `json:"request,omitempty"`
	Response *EmbedResponse `json:"response,omitempty"`
}

// ModelsTake is a call of Models.
type ModelsTake struct {
	List []Model `json:"list,omitempty"`
}

// TakeError is a recorded error: an *Overloaded, an ErrRequest, or any other.
type TakeError struct {
	Kind              string `json:"kind"` // overloaded, refused or failed
	Text              string `json:"text,omitempty"`
	RetryAfterSeconds int64  `json:"retryAfterSeconds,omitempty"` // of overloaded
}

func (e *TakeError) err() error {
	if e.Kind == "overloaded" {
		return &Overloaded{RetryAfter: time.Duration(e.RetryAfterSeconds) * time.Second, Reason: e.Text}
	}
	return replayed{e}
}

// replayed is a recorded error with its own text.
type replayed struct{ *TakeError }

func (r replayed) Error() string { return r.Text }

func (r replayed) Is(target error) bool { return target == ErrRequest && r.Kind == "refused" }

// check refuses an Interaction that no call could be.
func (i *Interaction) check() error {
	c, e, m := i.Completion, i.Embedding, i.Models
	n, answers := 0, i.Error != nil
	if c != nil {
		n++
		if r := c.Response; r != nil && (c.Chunks != nil || c.Stalls || i.Error != nil || r.Finish == "" || r.Message.Role != Assistant || r.Message.ToolCallID != "") {
			return errors.New("a completion with a response has a finish, a message of the assistant, no chunks and no error, and does not stall")
		}
		var whole Collector
		for k := range c.Chunks {
			if err := whole.Send(&c.Chunks[k]); err != nil {
				return err
			}
		}
		if _, err := whole.Response(); err == nil && (c.Stalls || i.Error != nil) {
			return errors.New("the chunks end the answer, and yet it stalls or fails")
		} else if err != nil && c.Chunks != nil && !c.Stalls && i.Error == nil {
			return errors.New("the last chunk has no finish")
		}
		answers = answers || c.Response != nil || c.Chunks != nil || c.Stalls
	}
	if e != nil {
		n++
		answers = answers || e.Response != nil
	}
	if m != nil {
		n++
		answers = true
	}
	switch {
	case n != 1:
		return errors.New("it holds not exactly one of completion, embedding and models")
	case !answers:
		return errors.New("it holds no answer")
	case i.Error != nil && !slices.Contains([]string{"overloaded", "refused", "failed"}, i.Error.Kind):
		return fmt.Errorf("the error is of the kind %q", i.Error.Kind)
	case i.Error != nil && i.Error.Kind != "overloaded" && i.Error.Text == "":
		return errors.New("the error has no text")
	}
	return nil
}

// ReadCassette reads a cassette file. It refuses a field that it does not know.
func ReadCassette(r io.Reader) (*Cassette, error) {
	c := &Cassette{}
	lines := lineReader(r)
	for n := 1; lines.Scan(); n++ {
		dec := json.NewDecoder(bytes.NewReader(lines.Bytes()))
		dec.DisallowUnknownFields()
		var err error
		if n == 1 {
			if err = dec.Decode(&c.Header); err == nil && (c.Header.Cassette != 1 || c.Header.Kind != CassetteKind) {
				err = fmt.Errorf("the header names version %d and kind %q, not 1 and %q", c.Header.Cassette, c.Header.Kind, CassetteKind)
			}
		} else {
			var i Interaction
			if err = dec.Decode(&i); err == nil {
				err = i.check()
			}
			c.Interactions = append(c.Interactions, i)
		}
		if err == nil && dec.More() {
			err = errors.New("more than one value on the line")
		}
		if err != nil {
			return nil, fmt.Errorf("llmproviders: line %d of the cassette: %w", n, err)
		}
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("llmproviders: read the cassette: %w", err)
	}
	if c.Header.Cassette == 0 {
		return nil, errors.New("llmproviders: the cassette is empty")
	}
	return c, nil
}

// Write writes c as ReadCassette reads it. What it writes is a function of c alone.
func (c *Cassette) Write(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	err := enc.Encode(c.Header)
	for i := 0; err == nil && i < len(c.Interactions); i++ {
		err = enc.Encode(&c.Interactions[i])
	}
	return err
}

// Replay is the Provider that answers from cassettes. A call is matched by its method and its
// whole request, in which the order of the members of a schema does not count. Calls that are
// alike take their interactions in the order of the cassettes, and the last of them answers every
// call after it too. A call that no request matches takes the next scripted interaction, which
// answers once. Any other call is ErrUnrecorded.
type Replay struct {
	mu    sync.Mutex
	takes []*take
}

type take struct {
	*Interaction
	method, key string // key is "" for a scripted one
	used        bool
}

// lineReader reads the lines of a cassette.
func lineReader(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(nil, maxCassetteLine)
	return s
}

// NewReplay returns the provider that answers from cs, which it does not copy.
func NewReplay(cs ...*Cassette) *Replay {
	r := &Replay{}
	for _, c := range cs {
		for i := range c.Interactions {
			t := &take{Interaction: &c.Interactions[i]}
			switch {
			case t.Completion != nil:
				t.method = "completion"
				if t.Completion.Request != nil {
					t.key = keyOf(t.Completion.Request)
				}
			case t.Embedding != nil:
				t.method = "embedding"
				if t.Embedding.Request != nil {
					t.key = keyOf(t.Embedding.Request)
				}
			default:
				t.method, t.key = "models", keyOf(nil)
			}
			r.takes = append(r.takes, t)
		}
	}
	return r
}

// keyOf is the canonical text of a request: the members of every object in one order.
func keyOf(req any) string {
	b, err := json.Marshal(req)
	if err != nil {
		return "" // a schema that is no JSON, which Check refuses
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return ""
	}
	b, _ = json.Marshal(v)
	return string(b)
}

// take picks the interaction of a call.
func (r *Replay) take(method string, req any) (*take, error) {
	key := keyOf(req)
	r.mu.Lock()
	defer r.mu.Unlock()
	var found *take
	for _, t := range r.takes {
		if t.method == method && t.key == key && key != "" {
			if found = t; !t.used {
				break
			}
		}
	}
	for i := 0; found == nil && i < len(r.takes); i++ {
		if t := r.takes[i]; t.method == method && t.key == "" && !t.used {
			found = t
		}
	}
	if found == nil {
		const most = 4096 // of a request, which may be long
		if len(key) > most {
			key = key[:most] + "..."
		}
		return nil, fmt.Errorf("%w: %s %s", ErrUnrecorded, method, key)
	}
	found.used = true
	return found, nil
}

func (r *Replay) Complete(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error) {
	var whole Collector
	if err := r.Stream(ctx, req, &whole); err != nil {
		return nil, err
	}
	return whole.Response()
}

func (r *Replay) Stream(ctx context.Context, req *CompletionRequest, out ChunkSink) error {
	if err := errors.Join(ctx.Err(), req.Check()); err != nil {
		return err
	}
	t, err := r.take("completion", req)
	if err != nil {
		return err
	}
	chunks := t.Completion.Chunks
	if whole := t.Completion.Response; whole != nil {
		k := Chunk{Text: whole.Message.Text, Model: whole.Model, Finish: whole.Finish, Usage: whole.Usage}
		for i, c := range whole.Message.ToolCalls {
			k.ToolCalls = append(k.ToolCalls, ToolCallChunk{Index: i, ID: c.ID, Name: c.Name, Arguments: c.Arguments})
		}
		chunks = []Chunk{k}
	}
	for _, k := range chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		k = k.clone()
		if err := out.Send(&k); err != nil {
			return err
		}
	}
	if t.Completion.Stalls {
		<-ctx.Done()
		return ctx.Err()
	}
	if t.Error != nil {
		return t.Error.err()
	}
	return nil
}

func (r *Replay) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	if err := errors.Join(ctx.Err(), req.Check()); err != nil {
		return nil, err
	}
	t, err := r.take("embedding", req)
	if err != nil {
		return nil, err
	}
	if t.Error != nil {
		return nil, t.Error.err()
	}
	out := *t.Embedding.Response
	out.Vectors = make([][]float32, len(out.Vectors))
	for i, v := range t.Embedding.Response.Vectors {
		out.Vectors[i] = slices.Clone(v)
	}
	out.Usage = out.Usage.clone()
	return &out, nil
}

func (r *Replay) Models(ctx context.Context) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t, err := r.take("models", nil)
	if err != nil {
		return nil, err
	}
	if t.Error != nil {
		return nil, t.Error.err()
	}
	return slices.Clone(t.Interaction.Models.List), nil
}

func (u *Usage) clone() *Usage {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

func (k Chunk) clone() Chunk {
	k.ToolCalls, k.Usage = slices.Clone(k.ToolCalls), k.Usage.clone()
	return k
}

// Recorder is the Provider that passes every call on to another and records it. A call that ends
// with its caller's context is not recorded, since the upstream did not end it.
type Recorder struct {
	p    Provider
	mu   sync.Mutex
	tape Cassette
}

// NewRecorder records the calls of p under header, whose version and kind it sets.
func NewRecorder(p Provider, header CassetteHeader) *Recorder {
	header.Cassette, header.Kind = 1, CassetteKind
	return &Recorder{p: p, tape: Cassette{Header: header}}
}

// Cassette returns what was recorded so far, in the order in which the calls ended.
func (r *Recorder) Cassette() *Cassette {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &Cassette{Header: r.tape.Header, Interactions: slices.Clone(r.tape.Interactions)}
}

func (r *Recorder) keep(ctx context.Context, i Interaction, err error) {
	var full *Overloaded
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return
	case errors.As(err, &full):
		wait := full.RetryAfter + time.Second - 1 // a wait is recorded in whole seconds, never shorter
		i.Error = &TakeError{Kind: "overloaded", Text: full.Reason, RetryAfterSeconds: int64(wait / time.Second)}
	case errors.Is(err, ErrRequest):
		i.Error = &TakeError{Kind: "refused", Text: err.Error()}
	default:
		i.Error = &TakeError{Kind: "failed", Text: err.Error()}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tape.Interactions = append(r.tape.Interactions, i)
}

// again returns a copy of v through its JSON form, the one that is written.
func again[T any](v *T) *T {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	c := new(T)
	if err != nil || json.Unmarshal(b, c) != nil {
		return v
	}
	return c
}

func (r *Recorder) Complete(ctx context.Context, req *CompletionRequest) (*CompletionResponse, error) {
	resp, err := r.p.Complete(ctx, req)
	r.keep(ctx, Interaction{Completion: &CompletionTake{Request: again(req), Response: again(resp)}}, err)
	return resp, err
}

func (r *Recorder) Stream(ctx context.Context, req *CompletionRequest, out ChunkSink) error {
	t := &CompletionTake{Request: again(req)}
	refused := false
	err := r.p.Stream(ctx, req, sink(func(k *Chunk) error {
		t.Chunks = append(t.Chunks, k.clone())
		err := out.Send(k)
		refused = err != nil
		return err
	}))
	if !refused { // a sink that ends the stream is the caller's own end too
		r.keep(ctx, Interaction{Completion: t}, err)
	}
	return err
}

func (r *Recorder) Embed(ctx context.Context, req *EmbedRequest) (*EmbedResponse, error) {
	resp, err := r.p.Embed(ctx, req)
	r.keep(ctx, Interaction{Embedding: &EmbeddingTake{Request: again(req), Response: again(resp)}}, err)
	return resp, err
}

func (r *Recorder) Models(ctx context.Context) ([]Model, error) {
	list, err := r.p.Models(ctx)
	r.keep(ctx, Interaction{Models: &ModelsTake{List: slices.Clone(list)}}, err)
	return list, err
}

// sink is a ChunkSink made of a function.
type sink func(*Chunk) error

func (s sink) Send(k *Chunk) error { return s(k) }
