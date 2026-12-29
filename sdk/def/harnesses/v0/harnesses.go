// SPDX-License-Identifier: Apache-2.0

// Package harnesses is the registry of what an agent of a pillar runs on (ADR-051;
// 05-c3-pillars.md sections 2.5 and 5.4). A harness is a contribution that turns one task into
// calls of a model and of tools, and gives a stream of steps and one answer. The provider of Key is
// its dispatcher and its only caller, so what the dispatcher does around a run holds for every
// harness: it chooses the harness, takes the slot and the budget, builds the first message on the
// hook FirstMessage, writes each step before anybody sees it, holds the caps in the two views that
// the harness has, and hands the answer to the hook RunAnswer.
//
// This file has the contract of the two sides, step.go the steps, live.go what every dispatcher
// does with a run while it goes on.
package harnesses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the harnesses registry, class P: provider-bound and with an open consumer side.
var Key = kernel.NewKey[Registry]("harnesses", 0, kernel.ProviderBound())

// The errors of the registry, beside those of tenants.Table for a registration.
var (
	// ErrDescriptor refuses the registration of a harness that does not say what it is.
	ErrDescriptor = errors.New("harnesses: the descriptor is not valid")
	// ErrDeparture refuses the registration of a harness that departs from the contract in a way
	// that the dispatcher has no fallback for: one is built with the first harness that needs it.
	ErrDeparture = errors.New("harnesses: no fallback is built for the departure")
	// ErrTask refuses a task that is malformed, or whose pillar the composition does not have.
	ErrTask = errors.New("harnesses: the task is not valid")
	// ErrStep refuses a step that is malformed or names another run.
	ErrStep = errors.New("harnesses: the step is not valid")
	// ErrEnded is the answer to a step, a call or a run handle of a run that has ended, and to a
	// handle that no run has.
	ErrEnded = errors.New("harnesses: the run has ended")
	// ErrNotFound reports a run that the tenant does not have.
	ErrNotFound = errors.New("harnesses: no such run")
)

// Kind is what a run is for. A minor may add one.
type Kind string

// The kinds of v0. The tools of both only read, so a run of either may start again, and goes to
// the default harness where another one does not list it.
const (
	Investigate Kind = "investigate" // of a subject, such as an incident
	Ask         Kind = "ask"         // a question of a person
)

// Kinds returns every kind.
func Kinds() []Kind { return []Kind{Investigate, Ask} }

// Departure is a point of the contract that a harness cannot meet.
type Departure string

// The departures, a closed list (07-c4-plugin-sdk.md section 4.3 has the fallback of each).
const (
	AdvisorySteps    Departure = "advisory-steps"
	BestEffortCancel Departure = "best-effort-cancel"
	OpaqueHistory    Departure = "opaque-history"
	InstanceKey      Departure = "instance-key"
	NoModelSteps     Departure = "no-model-steps"
	NativeReads      Departure = "native-reads"
	WrappedPrompt    Departure = "wrapped-prompt"
	NoAnswerSchema   Departure = "no-answer-schema"
	RetainsRunData   Departure = "retains-run-data"
	OpaqueContext    Departure = "opaque-context"
)

// Departures returns every departure.
func Departures() []Departure {
	return []Departure{AdvisorySteps, BestEffortCancel, OpaqueHistory, InstanceKey, NoModelSteps, NativeReads, WrappedPrompt, NoAnswerSchema, RetainsRunData, OpaqueContext}
}

// Descriptor is what a harness says of itself.
type Descriptor struct {
	ID, Version string
	Upstream    string // what it drives, with its version; "" for one that is its own loop
	Kinds       []Kind
	Departures  []Departure
	// Instance names the process whose key opens the models for its runs, for one with the departure
	// InstanceKey (llm.CheckInstance).
	Instance string
	// Reads is what a person has to hold to read everything that the credential of the process reads,
	// for one with the departure NativeReads.
	Reads []tenants.Permission
}

// Check returns what refuses the registration of a harness that says d, or nil: an error that
// matches ErrDescriptor, or ErrDeparture where built has no fallback of a departure.
func (d *Descriptor) Check(built ...Departure) error {
	switch {
	case d == nil:
		return fmt.Errorf("%w: there is none", ErrDescriptor)
	case d.ID == "" || d.Version == "" || len(d.Kinds) == 0 || slices.Contains(d.Kinds, ""):
		return fmt.Errorf("%w: it needs an id, a version and the kinds of its runs", ErrDescriptor)
	}
	for _, p := range d.Departures {
		if !slices.Contains(Departures(), p) {
			return fmt.Errorf("%w: %q is no departure of the list %v", ErrDescriptor, p, Departures())
		}
		if !slices.Contains(built, p) {
			return fmt.Errorf("%w: %s of %s", ErrDeparture, p, d.ID)
		}
	}
	return d.checkDepartures()
}

// Harness is the contribution. It never writes to a target, holds a credential, reaches the network
// but by a sidecar of its own row, names the tenant, makes a reference or sets a flag, and it keeps
// nothing of a run after it.
type Harness interface {
	// Describe says what the harness is, the same for the life of a registration.
	Describe() *Descriptor
	// Run does one task. It sends each step to out as it happens, and the answer last. The end of
	// ctx is the only cancel: Run then returns within Grace, with no answer. The error is for a run
	// that cannot go on; Run returns nil after an answer.
	Run(ctx context.Context, req *Request, out Sink) error
}

// Task is what a consumer asks for, for the tenant of the handle in ctx.
type Task struct {
	Kind Kind
	// Agent is the id of the pillar, whose group row is "pillar-<id>".
	Agent string
	// Subject is what the run is about, a reference of an entity or of an incident. A run of the
	// kind investigate has one.
	Subject string
	// Question is what a person asks. A run of the kind ask has one, and it stands at the end of the
	// first message.
	Question string
	// Trigger is a reference of the consumer. It is kept with the run, the listeners of the hooks in
	// this process get it, and nobody here reads it.
	Trigger string
	// Actor is the subject of the person who asked, and tools.PlatformActor, also for "", where none
	// did. The run is offered the tools that the actor may use.
	Actor string
	// Run is the id of the run, chosen by a consumer that has to know it before the run ends, or
	// that may dispatch one task twice: see Registry.Dispatch. The dispatcher makes one for "".
	Run string
	// Follows is the run whose conversation this one continues, of the same agent, kind and actor.
	Follows string
	// Priority orders the runs of the kind investigate that wait for a slot of the tenant, from 0 to
	// jobs.MaxPriority, which goes first; a question waits behind all of them. It is no part of what the run
	// is: the next Dispatch of the id may have another, and no Record has one.
	Priority int
}

// The bounds of a task, in bytes.
const (
	MaxQuestion = 32 << 10
	maxName     = 512
)

// Check returns an error that matches ErrTask for a task that no dispatcher takes.
func (t *Task) Check() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrTask, what) }
	switch {
	case t == nil || !slices.Contains(Kinds(), t.Kind):
		return bad("it has no kind of v0, investigate or ask")
	case t.Agent == "" || t.Kind == Investigate && t.Subject == "" || t.Kind == Ask && t.Question == "":
		return bad("it needs the id of a pillar, and a subject to investigate or a question to answer")
	case len(t.Question) > MaxQuestion:
		return bad(fmt.Sprintf("the question is longer than %d bytes", MaxQuestion))
	case !runID.MatchString(t.Run) && t.Run != "" || !runID.MatchString(t.Follows) && t.Follows != "":
		return bad("the id of a run is 8 to 64 letters, digits, hyphens and underscores")
	}
	if t.Priority < 0 || t.Priority > jobs.MaxPriority {
		return bad("its priority is none of a job")
	}
	for i, s := range []string{t.Question, t.Agent, t.Subject, t.Trigger, t.Actor} {
		if i > 0 && len(s) > maxName {
			return bad(fmt.Sprintf("one of its references is longer than %d bytes", maxName))
		}
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return bad("it holds what is no text")
		}
	}
	return nil
}

// StoppedBy says why a run ended.
type StoppedBy string

// The reasons. Partial tells which of them cut a run short.
const (
	Done          StoppedBy = "done" // the harness had its answer
	Steps         StoppedBy = "steps"
	ToolCalls     StoppedBy = "tool-calls"
	InputTokens   StoppedBy = "input-tokens"
	OutputTokens  StoppedBy = "output-tokens"  // of the run, or of the last answer, which is cut there
	ContextTokens StoppedBy = "context-tokens" // what the run read is more than the model takes at once
	Deadline      StoppedBy = "deadline"
	Budgeted      StoppedBy = "budget"    // the daily one of the tenant
	NoProgress    StoppedBy = "repeat"    // the harness saw that it went round in circles
	Filtered      StoppedBy = "filtered"  // the provider of the model cut the last answer
	Cancelled     StoppedBy = "cancelled" // whoever asked for it left, or was unloaded; there is no answer
	Failed        StoppedBy = "failed"    // there is no answer
)

// Reasons returns every reason.
func Reasons() []StoppedBy {
	return []StoppedBy{Done, Steps, ToolCalls, InputTokens, OutputTokens, ContextTokens, Deadline, Budgeted, NoProgress, Filtered, Cancelled, Failed}
}

// Partial reports whether a cap, the budget, the deadline or a filter ended the run, whose answer then is
// incomplete (ADR-030 decision 13).
func (s StoppedBy) Partial() bool {
	return slices.Contains([]StoppedBy{Steps, ToolCalls, InputTokens, OutputTokens, ContextTokens, Deadline, Budgeted, Filtered}, s)
}

// Again reports whether a run that ended so starts again with the next Dispatch of its id: what it came to
// is no result.
func (s StoppedBy) Again() bool { return s == Cancelled || s == Failed }

// Result is how a run ended.
type Result struct {
	Run string `json:"run"`
	// StoppedBy is "" for a run that has not ended: one that the process of the caller recorded and
	// that another process works.
	StoppedBy StoppedBy `json:"stoppedBy,omitempty"`
	// Harness is the name of the harness that ran, with the version of itself and of what it
	// drives, and Instead the one that was selected and did not come: whoever shows the run names
	// both.
	Harness  string `json:"harness,omitempty"`
	Version  string `json:"version,omitempty"`
	Upstream string `json:"upstream,omitempty"`
	Instead  string `json:"instead,omitempty"`
	// Answer is nil where the run gave none. Digest then says, by code and from its steps, what the
	// run did, and Failure what went wrong.
	Answer  *Answer `json:"answer,omitempty"`
	Digest  string  `json:"digest,omitempty"`
	Failure string  `json:"failure,omitempty"`
	// Departures are those of the harness that ran. With NativeReads its calls of tools were not
	// gated: no filter of the actor, no gate on effects, no cap, no scrub and no audit held them.
	Departures []Departure `json:"departures,omitempty"`
	// FirstRequest is the digest of the first request that a model got, with WrappedPrompt, and
	// Requests how many models were asked, with NoModelSteps: both as the gateway has them.
	FirstRequest string `json:"firstRequest,omitempty"`
	Requests     int    `json:"requests,omitempty"`
	// Checked is what the listeners of RunAnswer made of the answer.
	Checked *Checked `json:"checked,omitempty"`
}

// Record is a run as it is kept: its task, and its result as far as there is one.
type Record struct {
	Task                   Task
	Result                 Result
	Attempt                int // counts the starts of the run; the steps of an earlier one are void
	Asked, Started, Closed time.Time
	Waits                  string  // why the run waits to start, "" for one that does not
	First                  []Block // the first message, once there is one
	// Opaque is the conversation in the form of the harness that ran, for one with OpaqueHistory, and
	// ReadSoFar what a run that ended with no answer had read (the function ReadSoFar). They are for the run
	// that follows this one, and Get leaves both out.
	Opaque    []byte
	ReadSoFar string
}

// Written is a step as it is kept. Seq counts the steps of a run from 1, over all of its attempts.
type Written struct {
	Seq     int64     `json:"seq"`
	Attempt int       `json:"attempt"`
	At      time.Time `json:"at"`
	Step
}

// Reason is why a run cannot start now.
type Reason string

// The reasons to wait.
const (
	Paused    Reason = "the agents are paused"
	Suspended Reason = "the tenant is not active"
	NoSlot    Reason = "every slot of the tenant is taken"
	NoBudget  Reason = "the budget of the day is spent"
	NoHarness Reason = "the harness is not active"              // the default one, or a selected one that is leaving
	NoPillar  Reason = "a row that the run needs is not active" // of its group, its builder or its checker
	NoContent Reason = "a text of the pillar cannot be read"
	NoModel   Reason = "the model is overloaded"
	Resting   Reason = "the harness failed several times and rests"     // its breaker is open
	Busy      Reason = "the harness has not returned from earlier runs" // its places are taken
	Going     Reason = "the run goes on in another place"
	NoKey     Reason = "the process of the harness has no key for the models"
)

// Wait is the error of a Dispatch that may succeed later. A job snoozes for After, and the timeline
// says what it waited for.
type Wait struct {
	Why   Reason
	What  string // such as the id of the row, or the amount of the budget
	After time.Duration
}

func (w *Wait) Error() string {
	if w.What == "" {
		return "harnesses: " + string(w.Why)
	}
	return fmt.Sprintf("harnesses: %s: %s", w.Why, w.What)
}

// Entry is a registration with what the harness says of itself.
type Entry struct {
	tenants.Registration
	Descriptor
}

// Table is a tenants.Table of harnesses that keeps what each says of itself, which is asked once.
type Table struct {
	*tenants.Table[Registered]

	mu sync.Mutex
	is map[[2]string]Descriptor // by tenant and name
}

// Registered is a harness with its descriptor.
type Registered struct {
	Harness
	Is *Descriptor
}

// NewTable returns an empty table of the activation owner, which provides Key.
func NewTable(owner *kernel.Context, t tenants.Tenants, r composition.Reader) *Table {
	return &Table{Table: tenants.NewTable[Registered](owner, Key, t, r), is: map[[2]string]Descriptor{}}
}

// Register files h as Registry.Register says, with the departures for which there is a fallback.
func (t *Table) Register(c *kernel.Context, name string, h Harness, built ...Departure) (*Descriptor, error) {
	if h == nil {
		return nil, fmt.Errorf("%w: %q has no harness", ErrDescriptor, name)
	}
	is := h.Describe()
	if err := is.Check(built...); err != nil {
		return nil, err
	}
	kept := *is
	of, _ := tenants.Scope.From(c)
	at := [2]string{of.Tenant(), name}
	return &kept, c.Effect(Label(name), func() (kernel.Disposer, error) {
		out, err := t.Add(c, name, Registered{h, &kept})
		if err != nil {
			return nil, err
		}
		t.mu.Lock()
		t.is[at] = kept
		t.mu.Unlock()
		return out, nil
	})
}

// Entries returns every registration as Registry.Inventory does.
func (t *Table) Entries() (out []Entry) {
	all := t.Inventory()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range all {
		out = append(out, Entry{Registration: r, Descriptor: t.is[[2]string{r.Tenant, r.Name}]})
	}
	return out
}

// Views is what the harness of a run holds of it, for the proxy of one in another process.
type Views struct {
	Run    string
	Tenant tenants.Handle
	Tools  ToolSet
	Model  Model
}

// Registry is what Key serves, for the tenant of the handle in ctx. Once the provider's activation
// is released every method returns kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds h under name as an effect of c's fiber, labelled Label(name). The tenant is that
	// of the tree that c is in. It returns ErrDescriptor, ErrDeparture, and tenants.ErrName for a
	// name that is empty or taken.
	Register(c *kernel.Context, name string, h Harness) error
	// Dispatch runs a task and returns how it ended, an end with no answer included. It is the only
	// way to a harness. The end of ctx cancels the run. The error is for a run that no harness could
	// be asked for: ErrTask, *Wait, tenants.ErrNoTenant, or a store that is away.
	//
	// In a process with no worker role it records the run and a job for it in one transaction, and
	// returns a Result with no StoppedBy. Follow has the rest.
	//
	// With the id of a run that has ended it returns that Result and starts nothing. One that ended
	// as Failed or as Cancelled, that waited, or whose process died, starts again from its first
	// message, since its tools only read.
	Dispatch(ctx context.Context, t *Task) (*Result, error)
	// Get returns the record of a run, or ErrNotFound.
	Get(ctx context.Context, run string) (*Record, error)
	// Follow sends the steps of a run whose Seq is above after, those that are written and then each
	// as it is written, until the run has ended, and returns its record. It may be called before the
	// run is there: it then waits for it as long as ctx lasts. A run that is to start again has ended
	// already: FollowOn is for whoever dispatches it.
	Follow(ctx context.Context, run string, after int64, out func(*Written) error) (*Record, error)
	// Views returns the views of the run whose handle has the secret, or ErrEnded. It is for
	// aiops/remote, which has the secret from a callback of the harness and takes the tenant from
	// here: that of ctx is not read.
	Views(ctx context.Context, secret []byte) (*Views, error)
	// Leased returns the views of the run that is open here for an instance (Descriptor.Instance) of
	// the tenant in ctx, or ErrEnded, as the function Leased says. It is for the row that serves the
	// tools of a run to such a process, which knows the instance from its key.
	Leased(ctx context.Context, instance, run string) (*Views, error)
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Entry
}

// FollowOn is r.Follow for who dispatches the run meanwhile, and closes dispatched once Dispatch has
// returned. A run that starts again has the end of the attempt before until then, which is not the one that
// is waited for.
func FollowOn(ctx context.Context, r Registry, run string, after int64, dispatched <-chan struct{}, out func(*Written) error) (*Record, error) {
	for {
		last := false
		select {
		case <-dispatched:
			last = true
		default:
		}
		rec, err := r.Follow(ctx, run, after, func(w *Written) error { after = w.Seq; return out(w) })
		if err != nil || last {
			return rec, err
		}
		select {
		case <-dispatched:
		case <-time.After(time.Second): // for the steps of the attempt that starts
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "harnesses:" + name }

// First is what the listeners of FirstMessage build from.
type First struct {
	Task
	// By is the id of the row that the pillar group names as the builder of the kind, "" where it
	// names none: that row builds the message, and says so with Names.
	By string
	// Tools are those that the run is offered, for the text on what it can read and what it cannot.
	Tools []tools.ToolSpec
}

// Check is what the listeners of RunAnswer read. A pillar group names the checker of a kind, and it
// is asked twice: before the run, with no StoppedBy, for the schema that the answer is to have, and
// after it, with the answer or none.
type Check struct {
	Task
	By        string // the id of the row that the pillar group names as the checker of the kind
	Harness   string
	Answer    *Answer       // nil before the run, and after one that gave none
	StoppedBy StoppedBy     // "" before the run
	Blocks    []Block       // the first message
	Results   []*ToolResult // what the run read, r1 first, for the references of the answer
}

// Checked is what a listener of RunAnswer returns. Before the run Spec alone is read.
type Checked struct {
	// Spec is the JSON Schema of the answer, nil for free text.
	Spec json.RawMessage `json:"-"`
	// Contract names the form of Parsed, such as rca/v1, and Flags are the marks that code sets.
	Contract string          `json:"contract,omitempty"`
	Parsed   json.RawMessage `json:"parsed,omitempty"`
	Flags    []string        `json:"flags,omitempty"`
	// FollowUp is one more message to the harness, which goes on with what it has. The dispatcher
	// sends one for each run and refuses a second.
	FollowUp string `json:"-"`
}

// Stages are those of FirstMessage, in the order of the message. The rows of one tenant and of an
// installed artifact have the stage StageExtra alone (ADR-030 decision 4).
func Stages() []string {
	return []string{"alerts", "changes", "runbooks", StageExtra, "answer", "footer"}
}

// StageExtra is the stage of what another plugin adds, with the bounds of it: the most bytes of one
// block and the most blocks. The dispatcher cuts what is longer and drops the rest.
const (
	StageExtra = "extra"
	MaxExtra   = 2 << 10
	MostExtra  = 8
)

// The two hooks of a run. Every listener hears of the runs of each pillar and kind, and leaves those
// that are not its own alone. An error of one fails the run. No listener hears of a run of a tenant
// whose tree it is not in, or for whom its row is off.
var (
	// FirstMessage builds the first message. A listener returns its blocks before those of next.
	FirstMessage = gate.Chain[*First, []Block]{Waterfall: kernel.NewWaterfall[*First, []Block]("run/first-message", kernel.OwnedBy(Key), kernel.Stages(Stages()...))}
	// RunAnswer reads the answer. A listener changes what next returns and never drops a flag.
	RunAnswer = gate.Chain[*Check, *Checked]{Waterfall: kernel.NewWaterfall[*Check, *Checked]("run/answer", kernel.OwnedBy(Key))}
)
