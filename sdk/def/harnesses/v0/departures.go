// SPDX-License-Identifier: Apache-2.0

package harnesses

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// This file has what every dispatcher does for a harness that departs from the contract (ADR-051
// decision 11, and its addition on the first external harness). Where a run is told to somebody, its
// Result names the departures of the harness that ran.

// MadeGood returns the departures that a dispatcher makes good. Each came with the first harness that
// declares it, so retains-run-data and opaque-context are not among them.
func MadeGood() []Departure {
	return []Departure{AdvisorySteps, BestEffortCancel, OpaqueHistory, InstanceKey, NoModelSteps, NativeReads, WrappedPrompt, NoAnswerSchema}
}

// Departs reports whether the harness declares p.
func (d *Descriptor) Departs(p Departure) bool { return slices.Contains(d.Departures, p) }

// checkDepartures holds what a departure needs beside its name.
func (d *Descriptor) checkDepartures() error {
	switch {
	case d.Departs(InstanceKey) != (d.Instance != ""):
		return fmt.Errorf("%w: a harness with the departure %s names its instance, and no other does", ErrDescriptor, InstanceKey)
	case d.Instance != "" && llm.CheckInstance(d.Instance) != nil:
		return fmt.Errorf("%w: %w", ErrDescriptor, llm.CheckInstance(d.Instance))
	case d.Departs(NativeReads) != (len(d.Reads) > 0):
		return fmt.Errorf("%w: a harness with the departure %s says what a person needs to read what it reads, and no other does", ErrDescriptor, NativeReads)
	}
	return nil
}

// Asks reports whether the harness may answer a question of actor: one that reads with a credential of
// its own shows what that credential reads, so the actor has to hold every permission that this takes.
// A question that no person asked is none of them. A task of another kind passes.
func (d *Descriptor) Asks(ctx context.Context, t *Task, authz tenants.Authz) (bool, error) {
	if t.Kind != Ask || !d.Departs(NativeReads) {
		return true, nil
	}
	if t.Actor == tools.PlatformActor {
		return false, nil
	}
	for _, p := range d.Reads {
		if err := authz.Check(tenants.LastSeen(ctx), t.Actor, p); errors.Is(err, tenants.ErrDenied) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	return true, nil
}

// MaxOpaque is the most bytes of the history that a harness keeps in a form of its own.
const MaxOpaque = 16 << 20

// Stays is the harness that a conversation goes on with, since the history is in its own form.
type Stays struct{ Harness, Version, Upstream string }

// stay finds the harness that a conversation stays with. No other one stands in for it.
func (c Choice[T]) stay(ctx context.Context) (string, T, *Descriptor, error) {
	var none T
	cold, cancel := context.WithTimeout(ctx, c.Cold)
	defer cancel()
	for {
		h, is, err := c.Look(ctx, c.Stays.Harness)
		if err == nil {
			ok := slices.Contains(is.Kinds, c.Kind) && is.Version == c.Stays.Version && is.Upstream == c.Stays.Upstream
			if ok && c.May != nil {
				ok, err = c.May(ctx, is)
			}
			if err == nil && !ok {
				err = fmt.Errorf("%w: the conversation is in the form of %s %s (%s), which does not serve this question any more; ask it without the run that it follows",
					ErrTask, c.Stays.Harness, c.Stays.Version, c.Stays.Upstream)
			}
			return c.Stays.Harness, h, is, err
		}
		if !errors.Is(err, tenants.ErrNotMounted) && !errors.Is(err, tenants.ErrUnknown) && !errors.Is(err, tenants.ErrDisabled) {
			return "", none, nil, err
		}
		select {
		case <-time.After(lookEvery):
			continue
		case <-cold.Done():
		}
		return "", none, nil, cmp.Or(ctx.Err(), error(&Wait{Why: NoHarness, What: c.Stays.Harness, After: time.Minute}))
	}
}

// schemaBlock is the last block of the first message for a harness that hands no schema to its model.
func schemaBlock(schema json.RawMessage) Block {
	return Block{Name: "answer-schema", Text: "Your last message is the answer. It is one JSON object and nothing before or after it, and it fits this JSON Schema:\n\n" + string(schema)}
}

// NoFault reports whether err says something of the run and nothing of its harness: a refusal that ends by
// itself (Waits), or a cap that the run has reached. A dispatcher does not count it against the harness.
func NoFault(err error, now time.Time) bool {
	var c *llm.Cap
	return Waits(err, now) != nil || errors.As(err, &c)
}

// capOf is the cap or budget behind a refusal, "" for any other error. A request of an instance
// can reach the gateway past the view, so Do checks the error too.
func capOf(err error) StoppedBy {
	var c *llm.Cap
	var b *llm.Budget
	switch {
	case errors.As(err, &b):
		return Budgeted
	case errors.As(err, &c):
		return ofCap[c.Name]
	}
	return ""
}

// Settle puts what the gateway counted into the result of a run, once its view is closed: the digest of
// the first request that a model got, for a harness that cannot send the texts as they are, and the
// number of the requests, for one that tells of none.
func (l *Live) Settle(res *Result, is *Descriptor, used llm.Totals) {
	if is.Departs(WrappedPrompt) {
		res.FirstRequest = used.FirstRequest
	}
	if is.Departs(NoModelSteps) {
		if res.Requests = used.Requests; res.Digest != "" {
			res.Digest = digest(l.Steps(), used.Requests)
		}
	}
}

// Leased returns the views of the run that is open for an instance of the tenant of h, by which a process
// reaches the tools of its run from outside (ADR-004 decision 4). run "" is the one run of the instance.
// The error is ErrEnded, with no more, for a run of another instance or tenant, one that is over, and
// where run is "" and the instance has several.
func Leased(lives []*Live, h tenants.Handle, instance, run string) (*Views, error) {
	var found *Live
	for _, l := range lives {
		if instance == "" || l.Instance != instance || l.Tenant.Tenant() != h.Tenant() || run != "" && run != l.Handle.ID || l.ctx.Err() != nil {
			continue
		}
		if found != nil {
			return nil, ErrEnded
		}
		found = l
	}
	if found == nil {
		return nil, ErrEnded
	}
	v := found.Views()
	v.Tools = told{toolSet{found}}
	return v, nil
}

// told is the tool set of a run whose calls come past its harness, which does not see them before they
// are made: the dispatcher writes their steps.
type told struct{ toolSet }

func (s told) Invoke(ctx context.Context, call *tools.InvokeRequest) (*tools.InvokeResult, error) {
	l := s.l
	if l.ctx.Err() != nil {
		return nil, l.over()
	}
	if call == nil || call.Name == "" || !object(call.Args) {
		return nil, fmt.Errorf("%w: a call needs the name of a tool and one JSON object", ErrStep)
	}
	l.mu.Lock()
	t := l.turn
	l.outside++
	own := *call
	own.ID = fmt.Sprintf("outside-%d", l.outside)
	l.mu.Unlock()
	if t == nil {
		return nil, ErrEnded
	}
	if err := t.Send(&Step{Run: l.Handle.ID, ToolCall: &ToolCall{ID: own.ID, Name: own.Name, Args: own.Args}}); err != nil {
		return nil, err
	}
	r, err := s.toolSet.Invoke(ctx, &own)
	if err != nil {
		return nil, err
	}
	return r, t.Send(&Step{Run: l.Handle.ID, ToolResult: &ToolResult{CallID: own.ID}})
}

// checkOpaque refuses a history that no dispatcher keeps.
func checkOpaque(b []byte) error {
	if len(b) > MaxOpaque || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return fmt.Errorf("%w: the history of a harness is a text of %d bytes at most", ErrStep, MaxOpaque)
	}
	return nil
}
