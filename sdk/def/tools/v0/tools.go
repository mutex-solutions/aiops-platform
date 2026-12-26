// SPDX-License-Identifier: Apache-2.0

// Package tools is the registry of what a run may read with, the vendor-neutral read seam of
// every harness (00-decisions.md section 4.1; 05-c3-pillars.md section 5.5; ADR-053 part 2). A
// tool is a contribution: it describes itself and answers calls with raw text. The provider of Key
// is its dispatcher and its only caller, so what it does to every call no tool and no harness can
// go around: it offers a run the read tools of its pillar that the actor may use, checks the
// arguments, asks the gate PreExecute, holds the calls of a run and of a tenant to their leases,
// scrubs and cuts the answer and writes an audit record.
//
// A result says how the call ended. A call that was refused is a fault of the call, and the model
// can ask again; a tool that is unavailable, late or that failed is a fault of the tool, which a
// harness may stop offering (ADR-052 decision 11).
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/gate"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the tools registry, class P: provider-bound and with an open consumer side.
var Key = kernel.NewKey[Registry]("tools", 0, kernel.ProviderBound())

// The errors of the registry and of a tool, beside those of tenants.Table for a registration.
var (
	// ErrSpec refuses the registration of a tool that does not say what it does in the form that
	// ToolSpec asks for.
	ErrSpec = errors.New("tools: the spec of the tool is not valid")
	// ErrOptions refuses a registration whose Options are not valid.
	ErrOptions = errors.New("tools: the options are not valid")
	// ErrRun refuses a call for a run that is malformed.
	ErrRun = errors.New("tools: the run is not valid")
	// ErrArguments is every error of ToolSpec.CheckArgs. Its text is for the model: it names the
	// field and the rule, and holds no value that the model wrote.
	ErrArguments = errors.New("the arguments do not fit the tool")
	// ErrPrerequisite is the error of Tool.Describe for a tenant that lacks one of the
	// Prerequisites of the tool, which is then not offered there.
	ErrPrerequisite = errors.New("tools: the tenant lacks a prerequisite of the tool")
	// ErrUnavailable is in the error of Tool.Invoke where what the tool reads cannot be reached.
	ErrUnavailable = errors.New("tools: what the tool reads cannot be reached")
)

// Tool is the contribution. Its methods may be called at once. Each returns ctx's error once ctx
// ends and kernel.ErrInactive once its row is released, and no error holds a credential.
type Tool interface {
	// Describe returns the spec, the same for the life of a registration. The registry calls it at
	// Register with no tenant handle in ctx, and then the tool looks at no tenant. A tool with
	// Prerequisites is asked again for the tenant of each run, and returns an error that matches
	// ErrPrerequisite for one that lacks any of them.
	Describe(ctx context.Context) (*ToolSpec, error)
	// Invoke answers one call for the tenant of the handle in ctx. The arguments fit the spec. The
	// answer is raw: the dispatcher scrubs it and cuts it, and the tool does neither. It returns a
	// result with the status Refused, and with the bound in the text, for a call that it does not
	// serve as it was asked, and an error, or a result with a status that is a Failure, for one that
	// it could not serve. The text of either reaches the model. A tool whose Effects is Read writes
	// nothing.
	Invoke(ctx context.Context, req *InvokeRequest) (*InvokeResult, error)
}

// Effects says whether a tool writes.
type Effects string

// The classes of effects. No run is offered a tool that writes.
const (
	Read  Effects = "read"
	Write Effects = "write"
)

// Nothing is a line of the body of an answer that found nothing, by which whoever reads a transcript
// tells it from one with data. A tool that reads writes it in the place of the data, and may say more
// below it.
const Nothing = "Nothing matched."

// Signal is what a tool reads, an attribute and no key: several tools may have one.
type Signal string

// The signals. A tool that covers none has "".
const (
	Metrics  Signal = "metrics"
	Logs     Signal = "logs"
	Traces   Signal = "traces"
	Profiles Signal = "profiles"
	Platform Signal = "platform"
)

// Signals returns every signal.
func Signals() []Signal { return []Signal{Metrics, Logs, Traces, Profiles, Platform} }

// ToolSpec is what a tool says of itself. Check has the form of each field.
type ToolSpec struct {
	// Name is the name that the model calls it by, and that it is registered under.
	Name string `json:"name"`
	// Description tells the model what the tool is for.
	Description string `json:"description"`
	// Params is the JSON Schema of the arguments, an object, in the keywords that CheckArgs knows.
	Params json.RawMessage `json:"params"`
	// Operations are those of a tool whose parameter "operation" chooses one, with the fields that
	// each needs beside those that Params requires of all: a schema cannot say that.
	Operations []Operation `json:"operations,omitempty"`
	Effects    Effects     `json:"effects"`
	// Permission is what the actor of a run has to hold, incidents.view where it is empty.
	Permission tenants.Permission `json:"permission,omitempty"`
	// Prerequisites are what a tenant needs for the tool to work, each in one line for a person.
	Prerequisites []string `json:"prerequisites,omitempty"`
	Signal        Signal   `json:"signal,omitempty"`
	// Dialect and ScopeNote are shown in the footer of the first message: the query language that the
	// model writes for the tool, and what the tool covers. No code reads them.
	Dialect   string `json:"dialect,omitempty"`
	ScopeNote string `json:"scopeNote,omitempty"`
	// Runbook is the host runbook of the pack that the tool is of, by its path in the content.
	Runbook string `json:"runbook,omitempty"`
}

// Operation is one value of the parameter "operation" of a tool.
type Operation struct {
	Name  string   `json:"name"`
	Needs []string `json:"needs,omitempty"` // the fields without which a call of it is refused
}

// Options are what the row of a tool says beside the tool, by the config that the operator wrote.
type Options struct {
	// Pillars are the ids of the pillars whose runs get the tool. With none it is only in the runs
	// that name it.
	Pillars []string
}

// Actor of a run that no person asked for, such as that of an incident that opened by itself. It
// is the subject of nobody, since that of a caller holds a "#", and it may read what a viewer of
// the tenant may.
const PlatformActor = "platform"

// Run is the run that a call is of, as its dispatcher names it and never the harness.
type Run struct {
	ID, Pillar, Kind string
	// Actor is the subject that asked for the run, or PlatformActor.
	Actor string
	// Tools is the tool set of the pillar group. The tools whose rows name the pillar join it.
	Tools []string
	// Subject is what the run is about, that of its task, "" for none.
	Subject string
}

// Check returns an error that matches ErrRun for a run that no dispatcher serves.
func (r Run) Check() error {
	if r.ID == "" || r.Pillar == "" || r.Kind == "" || r.Actor == "" {
		return fmt.Errorf("%w: it needs an id, a pillar, a kind and an actor", ErrRun)
	}
	return nil
}

// Gets reports whether the tool name of a row with the options o is of the tool set of r.
func (r Run) Gets(name string, o Options) bool {
	return slices.Contains(r.Tools, name) || slices.Contains(o.Pillars, r.Pillar)
}

// InvokeRequest is one call.
type InvokeRequest struct {
	// ID is the id that the harness gave the call, for whoever writes the transcript.
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"` // one JSON object
	// Subject is that of the run. The registry sets it for the tool, whatever a caller wrote, so that a
	// tool of the data of the kernel answers for the incident at hand and the model names none.
	Subject string `json:"subject,omitempty"`
}

// Status says how a call ended.
type Status string

// The statuses. A tool may leave the first one empty.
const (
	OK Status = "ok"
	// Refused is a call that was not served as it was asked, by the dispatcher or by the tool. The
	// text says what to change.
	Refused Status = "refused"
	// Unavailable, Timeout and Failed are the failures of a tool: what it reads cannot be reached, it
	// did not answer in time, and all else.
	Unavailable Status = "unavailable"
	Timeout     Status = "timeout"
	Failed      Status = "failed"
)

// Statuses returns every status.
func Statuses() []Status { return []Status{OK, Refused, Unavailable, Timeout, Failed} }

// Failure reports whether the tool took the call and could not serve it, which is what counts
// against the tool. A refused call does not.
func (s Status) Failure() bool { return s == Unavailable || s == Timeout || s == Failed }

// InvokeResult is the answer to a call.
type InvokeResult struct {
	Status Status `json:"status"`
	// Body is text in lines. From a tool it is the raw answer, MaxBody bytes at most. From the
	// registry it is all that the model sees, scrubbed, the notes included, and no longer than the
	// cap on output.
	Body string `json:"body"`
	// Notes are lines that a tool wants at the end of its answer, also where that is cut: that the
	// store had more, a warning of the store. The registry has put them into Body.
	Notes []string `json:"notes,omitempty"`
	// Reference is what the call read, for whoever cites it. A refused call has none.
	Reference *Reference `json:"reference,omitempty"`
	// Whole is the whole text, scrubbed, where Body is a part of it, from the registry alone.
	// Whoever keeps the run stores it as an artifact and takes it out before a harness sees the
	// result.
	Whole string `json:"whole,omitempty"`
}

// Reference is what an answer cites in place of the data (ADR-053 decision 11). A tool gives the
// query, the range and the link, and the registry sets the first two fields.
type Reference struct {
	Tool      string    `json:"tool"`
	Operation string    `json:"operation,omitempty"`
	Query     string    `json:"query,omitempty"`
	From      time.Time `json:"from,omitzero"`
	To        time.Time `json:"to,omitzero"`
	Link      string    `json:"link,omitempty"` // to a page for a person; "" with none
}

// Err returns nil for a call that was served, and else an error with the status and the text.
func (r *InvokeResult) Err() error {
	if r.Status == OK {
		return nil
	}
	return fmt.Errorf("tools: %s: %s", r.Status, r.Body)
}

// Registration says where a tool is filed: its tenant, "" for one of process scope, its row and its
// name.
type Registration = tenants.Registration

// Registry is what Key serves, for the tenant of the handle in ctx. Once the provider's activation
// is released every method returns kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds t under name as an effect of c's fiber, labelled Label(name). The tenant is that
	// of the tree that c is in. It returns ErrSpec, ErrOptions, and tenants.ErrName for a name that
	// is empty or taken.
	Register(c *kernel.Context, name string, o Options, t Tool) error
	// Specs returns the tools that r is offered now, sorted by name: those of its tool set that
	// read, that are ACTIVE and enabled for the tenant, whose prerequisites the tenant has, and whose
	// permission the actor holds. The description of each says what its operations need.
	Specs(ctx context.Context, r Run) ([]ToolSpec, error)
	// Invoke makes one call for r and returns how it ended, a refusal included, with a text for the
	// model. It refuses a tool that Specs does not list. The error is for a call that has no such
	// answer: ErrRun, tenants.ErrNoTenant, that of ctx, kernel.ErrInactive, or a policy that cannot
	// be asked, a scrub or a record that fails. Then nothing of what a tool said is returned.
	Invoke(ctx context.Context, r Run, req *InvokeRequest) (*InvokeResult, error)
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Registration
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "tools:" + name }

// Call is what the listeners of the hooks learn of a call. It holds no argument, which nothing has
// scrubbed yet.
type Call struct {
	Run, Pillar, Kind, Actor string
	Tool, Operation          string
	Effects                  Effects
	Signal                   Signal
}

// Verdict is the answer of a listener of PreExecute.
type Verdict string

// The verdicts, the loosest first.
const (
	Allow Verdict = "allow"
	Deny  Verdict = "deny"
)

// Answered is what the listeners of PostExecute learn of an answer: how long it is, and no text of
// it, which nothing has scrubbed yet.
type Answered struct {
	Call
	Status Status
	Bytes  int
}

var (
	// PreExecute is the gate on each call of an offered tool, after the arguments are checked and
	// before a lease is taken. The dispatcher has refused a tool that writes before it, so no
	// listener can let one through.
	PreExecute = gate.New[Call]("tools/pre-execute", Key, []Verdict{Allow, Deny})
	// PostExecute gives the cap on the output of a call, in bytes. next returns the one of the row
	// config, and a listener can lower it: the dispatcher takes no higher one, and none below
	// MinOutput.
	PostExecute = gate.Chain[Answered, int]{Waterfall: kernel.NewWaterfall[Answered, int]("tools/post-execute", kernel.OwnedBy(Key))}
)
