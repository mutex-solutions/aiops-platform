// SPDX-License-Identifier: Apache-2.0

// Package llm is the one way to a model (ADR-012; 03-c3-kernel.md section 8.7). A run is opened
// with its caps and then asks for answers at a tier: it names no provider, no model, no URL and no
// key. The provider of Key scrubs each request, holds the caps of the run and the daily budget of
// the tenant, and writes down each call that reached a model.
//
// The order of the checks of a request is: the run is open, the agents are not paused and the
// tenant is active, the tier is in the range of the run, the caps, the budget, the hooks Requests
// and Routes, the scrub, the model. Each has an error of its own, since each has another remedy.
// The errors of the last two are those of llmproviders: ErrRequest and *Overloaded.
//
// The package imports the standard library, sdk/kernel, sdk/gate and the definition of
// llmProviders, whose messages a request is made of.
package llm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the llm key, class P: provider-bound and with an open consumer side.
var Key = kernel.NewKey[Gateway]("llm", 0, kernel.ProviderBound())

// Tier is how capable a model a request asks for.
type Tier string

// The tiers, the lowest first.
const (
	Fast     Tier = "fast"
	Standard Tier = "standard"
	Deep     Tier = "deep"
)

// Tiers returns the tiers, the lowest first.
func Tiers() []Tier { return []Tier{Fast, Standard, Deep} }

// Between returns the tiers from lowest to highest, none where one of them is no tier or they are
// in the other order.
func Between(lowest, highest Tier) []Tier {
	all := Tiers()
	from, to := slices.Index(all, lowest), slices.Index(all, highest)
	if from < 0 || to < from {
		return nil
	}
	return all[from : to+1]
}

// Caps bound a run. Each is positive.
type Caps struct {
	Steps        int           // requests, the last one, which has no tools, included
	InputTokens  int64         // over all requests
	OutputTokens int64         // over all answers
	Deadline     time.Duration // from Open on
}

// Run is what Open is told of a run.
type Run struct {
	ID, Pillar, Kind string
	Instance         string // the external harness that serves the run; empty in process
	Caps             Caps
	Lowest, Highest  Tier
}

// instance is the form of the name of an external harness. It is a part of the subject of its key.
var instance = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?$`)

// CheckInstance returns an error that matches ErrRun for a text that names no instance.
func CheckInstance(name string) error {
	if !instance.MatchString(name) {
		return fmt.Errorf("%w: the instance %q is no name of 1 to 63 lower-case letters, digits, dots and hyphens", ErrRun, name)
	}
	return nil
}

// KeyIssuer is the issuer of the subjects of the keys that MakeKey makes, by which identities knows the
// process of a harness.
const KeyIssuer = "llm-gateway"

// InstanceOf returns the instance whose key a caller has, by the subject of the caller
// (identities.Caller.Subject), and whether it is one.
func InstanceOf(subject string) (string, bool) { return strings.CutPrefix(subject, KeyIssuer+"#") }

// Check returns an error that matches ErrRun for a run that no provider opens.
func (r Run) Check() error {
	switch {
	case r.ID == "" || r.Pillar == "" || r.Kind == "":
		return fmt.Errorf("%w: it needs an id, a pillar and a kind", ErrRun)
	case r.Caps.Steps <= 0 || r.Caps.InputTokens <= 0 || r.Caps.OutputTokens <= 0 || r.Caps.Deadline <= 0:
		return fmt.Errorf("%w: each cap is positive, and they are %+v", ErrRun, r.Caps)
	case Between(r.Lowest, r.Highest) == nil:
		return fmt.Errorf("%w: %q to %q is no range of tiers", ErrRun, r.Lowest, r.Highest)
	case r.Instance != "":
		return CheckInstance(r.Instance)
	}
	return nil
}

// Limits are those of the model that serves a tier, with the alias of its entry: the name by which a
// transcript says what answered, and no id at an upstream.
type Limits struct {
	Alias                       string
	ContextTokens, OutputTokens int64
}

// Totals is what a run has used: the requests that reached a model, their tokens, and what they
// cost in millionths of a dollar, 0 for a model whose price is zero.
type Totals struct {
	Requests                                int
	InputTokens, CachedTokens, OutputTokens int64
	MicroUSD                                int64
	// FirstRequest is "sha256:" and the digest of the first request that a model got, as it left the
	// gateway (Request.Digest), "" where none did.
	FirstRequest string
}

// Gateway is what Key serves. The tenant of a call is that of the handle in ctx. Once the provider
// is released every method, and those of a View, return kernel.ErrInactive.
type Gateway interface {
	// Open takes the budget of a run and returns the run's view of the models. It returns
	// ErrPaused, ErrSuspended, or *Budget with the moment at which the budget starts again; ErrRun
	// for a run that is malformed; and ErrInstance as that says. The run ends with Close, at its
	// deadline, or with the fiber of c. In a budget that counts runs, the run is counted here.
	Open(c *kernel.Context, ctx context.Context, r Run) (View, error)
	// MakeKey makes the key of an external harness, in the place of the one that it had, whose run
	// then ends, and returns it. It is shown here alone: what is kept is its hash.
	MakeKey(ctx context.Context, instance string) (string, error)
	// DropKey deletes the key of instance and ends its run. An instance with no key is no error.
	DropKey(ctx context.Context, instance string) error
}

// View is the models as one run sees them. Its methods may be called at once.
type View interface {
	// Stream asks the model of t and sends the answer to out as it comes, as the Stream of a
	// llmproviders.Provider does.
	Stream(ctx context.Context, t Tier, r *Request, out llmproviders.ChunkSink) error
	// Limits returns the limits of t, which a harness compacts and budgets by.
	Limits(t Tier) (Limits, error)
	// Report gives what the harness itself counted for the request n of the run, from 1. It counts
	// where the model gave no figure, and never for less than the estimate that stands there. Such
	// a request is charged with its highest price, which a report does not lower.
	Report(ctx context.Context, n int, u llmproviders.Usage) error
	// Close ends the run and the calls of it that are in flight, and returns what it used. A second
	// Close returns the same. After an error the run is over none the less. Whoever opened a run
	// closes it, also one that has ended by itself: what was held for it goes back then.
	Close(ctx context.Context) (Totals, error)
}

// The refusals. Those of a request leave the run open.
var (
	// ErrRun refuses to open a malformed run.
	ErrRun = errors.New("llm: invalid run")
	// ErrNoRun refuses a request of a run that has ended.
	ErrNoRun = errors.New("llm: the run is not open")
	// ErrInstance refuses to open a run for an instance that has no key or serves another run.
	ErrInstance = errors.New("llm: the instance has no key, or another run is open for it")
	// ErrPaused refuses everything while agents-paused is set.
	ErrPaused = errors.New("llm: the agents are paused")
	// ErrSuspended refuses everything for a tenant that is not active.
	ErrSuspended = errors.New("llm: the tenant is not active")
	// ErrTier refuses a tier outside the range of the run.
	ErrTier = errors.New("llm: the tier is outside the range of the run")
	// ErrDenied refuses a request that a listener of a hook denied; the error names its row.
	ErrDenied = errors.New("llm: a listener denied the request")
	// ErrNoRequest refuses a Report of a request that the run did not make.
	ErrNoRequest = errors.New("llm: the run has no such request")
)

// The names of the caps.
const (
	CapSteps        = "steps"
	CapInputTokens  = "input tokens"
	CapOutputTokens = "output tokens"
	CapDeadline     = "deadline"
	CapContext      = "context tokens" // of the model, and not of the run
)

// Cap refuses a request that a cap does not admit. What is left to a caller is the last request,
// with no tools, where the cap is not on that too.
type Cap struct {
	Name  string
	Limit string // the cap, as text
}

func (c *Cap) Error() string {
	return fmt.Sprintf("llm: the cap on %s, %s, is reached", c.Name, c.Limit)
}

// Unit is what a daily budget counts.
type Unit string

// The units. USD is counted in millionths of a dollar.
const (
	Runs Unit = "runs"
	USD  Unit = "usd"
)

// Budget refuses what the daily budget of the tenant does not cover. A run that is open may still
// make one request with no tools: that one was paid for at Open.
type Budget struct {
	Unit   Unit
	Amount int64     // of the day
	Needed int64     // by what was refused
	Resets time.Time // when the next day starts, in UTC
}

func (b *Budget) Error() string {
	return fmt.Sprintf("llm: the budget of the day, %s, does not cover %s; the next one starts at %s",
		b.Unit.Text(b.Amount), b.Unit.Text(b.Needed), b.Resets.Format(time.RFC3339))
}

// Text is n in the unit, for a person.
func (u Unit) Text(n int64) string {
	if u == USD {
		return fmt.Sprintf("%d.%06d USD", n/1e6, n%1e6)
	}
	return fmt.Sprintf("%d %s", n, u)
}

// Asked is the payload of the hooks: what a request asks for, and no text of it, which nothing has
// scrubbed yet.
type Asked struct {
	Run, Pillar, Kind string
	Tier              Tier
	Tools             bool  // whether it offers tools
	InputTokens       int64 // an estimate
	OutputTokens      int64 // the most that the answer may have
}

// Verdict is the answer of a listener of Requests.
type Verdict string

// The verdicts, the loosest first.
const (
	Allow Verdict = "allow"
	Deny  Verdict = "deny"
)

var (
	// Requests is the gate on each request, after the caps and the budget: rates join here.
	Requests = gate.New[Asked]("llm/request", Key, []Verdict{Allow, Deny})
	// Routes then chooses the tier that serves the request. next returns the one that the request
	// asked for. A tier outside the range of the run is ErrTier, and another tier than the one asked
	// for passes the caps and the budget of its own model.
	Routes = gate.Chain[Asked, Tier]{Waterfall: kernel.NewWaterfall[Asked, Tier]("llm/route", kernel.OwnedBy(Key))}
)
