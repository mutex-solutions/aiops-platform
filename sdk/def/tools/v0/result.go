// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The bounds of an answer, in bytes.
const (
	// MaxBody is the most that a tool returns: what its client reads at most (ADR-053 decision 10).
	MaxBody = 8 << 20
	// MaxOutput is the most that the model sees of an answer, and MinOutput the lowest cap that a
	// listener of PostExecute can set.
	MaxOutput = 32 << 10
	MinOutput = 1 << 10
)

// Audited is the action of the audit record that a dispatcher writes for each call. Its object is the
// name of the tool.
const Audited = "tool.invoked"

// Answer makes a result with a status out of what a tool returned, one that shares nothing with it
// and holds text alone. An error is a failure of the tool, with its text; so is an answer that its
// contract does not allow. A dispatcher calls it before anything else reads the answer.
func Answer(r *InvokeResult, err error) *InvokeResult {
	failed := func(s Status, format string, a ...any) *InvokeResult {
		return &InvokeResult{Status: s, Body: text(fmt.Sprintf(format, a...))}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return failed(Timeout, "The tool did not answer in time. A smaller range may help.")
	case errors.Is(err, ErrUnavailable) || errors.Is(err, kernel.ErrInactive):
		return failed(Unavailable, "What the tool reads cannot be reached now: %v", err)
	case err != nil:
		return failed(Failed, "The tool failed: %v", err)
	case r == nil:
		return failed(Failed, "The tool failed: it gave no answer.")
	case r.Status != "" && !slices.Contains(Statuses(), r.Status):
		return failed(Failed, "The tool failed: it gave an answer of no status.")
	case len(r.Body) > MaxBody:
		return failed(Failed, "The tool failed: its answer is longer than %d bytes. Ask for less.", MaxBody)
	}
	out := &InvokeResult{Status: r.Status, Body: text(r.Body)}
	if out.Status == "" {
		out.Status = OK
	}
	for _, n := range r.Notes {
		out.Notes = append(out.Notes, strings.ReplaceAll(text(n), "\n", " "))
	}
	if r.Reference != nil && out.Status == OK {
		ref := *r.Reference
		ref.Query, ref.Link = text(ref.Query), text(ref.Link)
		out.Reference = &ref
	}
	return out
}

// text is s with nothing that a transcript, a wire or a database does not take as text.
func text(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

// ReplacedNote stands at the end of an answer in which the scrub replaced a value (ADR-012 decision
// 5), so that the model does not look for a pseudonym where nothing holds it.
const ReplacedNote = "[Values that name a person or a machine, or that open something, stand here as pseudonyms such as email-abc. A query for a pseudonym finds nothing.]"

// Finish makes the text that the model sees of an answer out of the one that a tool gave, once both
// parts are scrubbed: the body, cut where the whole is longer than most bytes, and then the notes,
// which a cut leaves alone. It sets Body and Whole and clears Notes. A dispatcher calls it for every
// result, so that each says in the same words what is missing.
func (r *InvokeResult) Finish(most int, replaced bool) {
	notes, own := strings.Join(r.Notes, "\n"), ""
	if replaced {
		own = ReplacedNote
	}
	whole := joined(joined(r.Body, notes), own)
	r.Notes, r.Whole = nil, ""
	if len(whole) <= most {
		r.Body = whole
		return
	}
	// The notes of a tool have a half at most: one that writes more of them loses their end.
	notes = cut(notes, most/2)
	const said = "[Cut: %d of %d bytes are shown. Ask for less to see all of it.]"
	body := cut(r.Body, most-len(notes)-len(own)-len(said)-20)
	r.Body, r.Whole = joined(joined(joined(body, notes), own), fmt.Sprintf(said, len(body), len(r.Body))), whole
}

func joined(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return strings.TrimSuffix(a, "\n") + "\n" + b
}

// cut returns the first most bytes of s at most, to the end of a line where one is near and else of
// a character.
func cut(s string, most int) string {
	if len(s) <= most {
		return s
	}
	for most > 0 && !utf8.RuneStart(s[most]) {
		most--
	}
	s = s[:most]
	if end := strings.LastIndexByte(s, '\n'); end > most-most/8 {
		return s[:end]
	}
	return s
}
