// SPDX-License-Identifier: Apache-2.0

// Package readtool is what the tools have in common that read a store of things that happened
// (ADR-053 decisions 9 to 11): the bounds of a call, the errors of a store told apart into faults of
// the call and of the tool, and the form of an answer. A tool gives its spec, its bounds and Read,
// which asks the store once. It parses no query.
package readtool

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Bound is the bound of an operation: the longest time range, and the highest limit. One of zero is
// none.
type Bound struct {
	Window time.Duration
	Limit  int
}

// Tool is a tools.Tool whose operations each ask a store once.
type Tool struct {
	Act    *kernel.Context
	Spec   tools.ToolSpec
	Bounds map[string]Bound // by operation, each of the spec
	Link   Link
	// Read asks the store for c, which is within its bounds. Its error is one of Refuse, one of the
	// two query definitions, whose kinds a client of its own has too, or any other, which is a
	// failure of the tool.
	Read func(ctx context.Context, c *Call) (*Answer, error)
}

// Describe returns the spec.
func (t *Tool) Describe(context.Context) (*tools.ToolSpec, error) { s := t.Spec; return &s, nil }

// Call is one call. From, To and Limit are zero for an operation that has none.
type Call struct {
	Operation string
	From, To  time.Time
	Limit     int
	// Subject is what the run is about, as the dispatcher has it.
	Subject string `json:"-"`
	args    json.RawMessage
}

// Args reads the other fields of the call into v, a pointer to a struct.
func (c *Call) Args(v any) error {
	if err := json.Unmarshal(c.args, v); err != nil { // the schema let all but a time through
		return Refuse("A time is written in UTC as RFC 3339 has it, such as 2026-12-23T07:00:00Z.")
	}
	return nil
}

// refusal is the text of a call that is not served as it was asked.
type refusal string

func (r refusal) Error() string { return string(r) }

// Refuse is the error of Read for a call past a bound of the tool. Its text is for the model and says
// what to change.
func Refuse(format string, a ...any) error { return refusal(fmt.Sprintf(format, a...)) }

// Invoke implements tools.Tool.
func (t *Tool) Invoke(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	leave, ok := t.Act.Enter()
	if !ok {
		return nil, fmt.Errorf("a read after release: %w", kernel.ErrInactive)
	}
	defer leave()
	within, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(t.Act.Std(), cancel)()
	res, err := t.read(within, req)
	var said refusal
	switch {
	case err == nil:
		return res, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case t.Act.Std().Err() != nil:
		return nil, fmt.Errorf("a read while the row unloads: %w", kernel.ErrInactive)
	case errors.As(err, &said):
	case errors.Is(err, logsquery.ErrTooLarge):
		said = refusal(fmt.Sprintf("%v. Ask for less: a shorter range, a longer step or a narrower query.", err))
	case errors.Is(err, logsquery.ErrRequest), errors.Is(err, logsquery.ErrQuery), errors.Is(err, logsquery.ErrNumbers):
		said = refusal(err.Error())
	case errors.Is(err, logsquery.ErrDenied), errors.Is(err, logsquery.ErrBusy), errors.Is(err, logsquery.ErrUnavailable):
		return nil, fmt.Errorf("%w: %w", tools.ErrUnavailable, err)
	default:
		return nil, err
	}
	return &tools.InvokeResult{Status: tools.Refused, Body: string(said)}, nil
}

func (t *Tool) read(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	c := &Call{args: req.Args, Subject: req.Subject}
	if err := c.Args(c); err != nil {
		return nil, err
	}
	switch b := t.Bounds[c.Operation]; {
	case (b.Window > 0 || !c.From.IsZero()) && !c.From.Before(c.To):
		return nil, Refuse("%s needs a time range, whose end, to, is after its start, from.", c.Operation)
	case b.Window > 0 && c.To.Sub(c.From) > b.Window:
		return nil, Refuse("The time range of %s is at most %s. Ask for a shorter one.", c.Operation, length(b.Window))
	case b.Limit > 0 && (c.Limit < 1 || c.Limit > b.Limit):
		return nil, Refuse("The limit of %s is from 1 to %d.", c.Operation, b.Limit)
	}
	a, err := t.Read(ctx, c)
	if err != nil {
		return nil, err
	}
	return a.result(c, t.Link), nil
}

// length is d in hours, or in days where it is that many of more than one.
func length(d time.Duration) string {
	if days := d / (24 * time.Hour); days > 1 && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d days", days)
	}
	return fmt.Sprintf("%d hours", d/time.Hour)
}

// Answer is what one read found.
type Answer struct {
	// Query is what was asked, for the first line and the reference.
	Query string
	// How is more of what was asked, such as the step of a range, for the first line alone.
	How  string
	Body strings.Builder // none where nothing matched
	// Link is the page of what was read, in place of the one that the template makes, "" for none.
	Link string
	// Notes say what is missing, each in one line.
	Notes []string
}

// Line adds a line to the body.
func (a *Answer) Line(format string, args ...any) { fmt.Fprintf(&a.Body, format+"\n", args...) }

// Note adds a line that says what is missing.
func (a *Answer) Note(format string, args ...any) {
	a.Notes = append(a.Notes, fmt.Sprintf(format, args...))
}

// maxEntry is the most bytes of one entry of a list.
const maxEntry = 1 << 10

// List adds a list of names or values, one to a line, with what the store says of it.
func (a *Answer) List(c *Call, l *logsquery.List) {
	for _, v := range l.Values {
		line, _ := OneLine(v, maxEntry)
		a.Line("%s", line)
	}
	a.Store(c, l.AtLimit, l.Warnings)
}

// Store adds what the store says of its answer: that it is at the limit of c, and its warnings.
func (a *Answer) Store(c *Call, atLimit bool, warnings []string) {
	if atLimit {
		a.Note("The answer is at its limit of %d, so the store may have more.", c.Limit)
	}
	for _, w := range warnings {
		a.Note("The store says: %s", w)
	}
}

func (a *Answer) result(c *Call, link Link) *tools.InvokeResult {
	head := c.Operation
	switch {
	case c.From.IsZero():
	case c.From.Equal(c.To):
		head += " at " + Time(c.To)
	default:
		head += " from " + Time(c.From) + " to " + Time(c.To)
	}
	if a.How != "" {
		head += ", " + a.How
	}
	if a.Query != "" {
		head += ": " + a.Query
	}
	body := a.Body.String()
	if body == "" {
		body = tools.Nothing + "\n"
	}
	return &tools.InvokeResult{Body: head + "\n" + body, Notes: a.Notes,
		Reference: &tools.Reference{Query: a.Query, From: c.From, To: c.To, Link: cmp.Or(a.Link, link.of(c, a.Query))}}
}
