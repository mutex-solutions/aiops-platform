// SPDX-License-Identifier: Apache-2.0

package harnesses

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Tier is how capable a model a request asks for.
type Tier = llm.Tier

// TierRange are the tiers that a run may use.
type TierRange struct{ Lowest, Highest Tier }

// Request is one task as a harness gets it. The texts are content that others wrote or code built,
// and the harness sends them on as they are.
type Request struct {
	Run  RunHandle
	Task Task
	// Persona and Rules are content that the pillar group names.
	Persona, Rules string
	// FirstMessage is what code knows of the task. Text joins it to one text.
	FirstMessage []Block
	// History are the turns before this one.
	History History
	// Answer is the JSON Schema of the answer, nil for free text. It goes to the model as it is, with
	// the last request and never beside tools (ADR-052 decision 4), and the text of the answer is
	// then an object of it.
	Answer json.RawMessage
	Tools  ToolSet
	Model  Model
	Budget Budget
	Tiers  TierRange
	// Loop is what the pillar group says of the loop, a JSON object, nil for nothing: the words of its
	// notices, and what the rows of a loop override (ADR-052). A harness that has neither leaves it.
	Loop json.RawMessage
	// Audience is whom the hooks of a harness in this process reach for the tenant of the run.
	Audience []kernel.Audience
}

// Block is a part of the first message.
type Block struct {
	// Stage is that of FirstMessage at which it stands, StageExtra where it is empty.
	Stage string `json:"stage,omitempty"`
	Name  string `json:"name"`
	Text  string `json:"text"`
}

// Text is the first message as one text.
func Text(blocks []Block) string {
	parts := make([]string, len(blocks))
	for i, b := range blocks {
		parts[i] = b.Text
	}
	return strings.Join(parts, "\n\n")
}

// History is a conversation before the task.
type History struct {
	Turns []Turn
	// Opaque is the harness's own form of it, for one with the departure OpaqueHistory.
	Opaque []byte
	// Own is how many of the last turns are of this run itself, which the message of a checker goes on
	// from. A harness that leaves turns out keeps them.
	Own int
}

// Turn is one first message and the answer that it got.
type Turn struct {
	FirstMessage []Block
	Answer       string
}

// RunHandle names a run to its harness. Its secret opens the views of the run to a harness in another
// process, as long as the run goes on, and stands in no text of the handle (ADR-051 decision 9).
type RunHandle struct {
	ID     string
	secret *[32]byte
}

// NewRunHandle makes the handle of the run id, with a secret of 32 random bytes. The dispatcher alone
// calls it.
func NewRunHandle(id string) RunHandle {
	h := RunHandle{id, new([32]byte)}
	rand.Read(h.secret[:])
	return h
}

// Secret returns the secret, for the proxy that carries it to its harness.
func (h RunHandle) Secret() []byte {
	if h.secret == nil {
		return nil
	}
	return h.secret[:]
}

// Opens reports whether secret is that of h, in constant time.
func (h RunHandle) Opens(secret []byte) bool {
	return h.secret != nil && subtle.ConstantTimeCompare(h.secret[:], secret) == 1
}

func (h RunHandle) String() string   { return "run " + h.ID }
func (h RunHandle) GoString() string { return h.String() }

// runID is the form of the id of a run, and NewRunID makes one.
var runID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// NewRunID returns an id that no other run has.
func NewRunID() string { return "run-" + strings.ToLower(rand.Text()) }

// ToolSet is the tools of one run.
type ToolSet interface {
	// Specs returns the tools that the run is offered, sorted by name, the same for the whole run.
	Specs() []tools.ToolSpec
	// Invoke makes a call that a ToolCall step has announced, with the same id, name and arguments, and
	// each such step is for one call. Any other call is ErrStep: it asks no tool and counts against no
	// cap (ADR-051, the addition of 2026-12-25). Invoke returns how the call ended, a refusal included:
	// that of a tool outside the set and of each call past the cap on them. The first line of the text
	// is the id of the result in brackets, "[r1]" for the first call of the run, which an answer cites
	// (ADR-030 decision 3). Any other error is for a call that has no answer.
	Invoke(ctx context.Context, call *tools.InvokeRequest) (*tools.InvokeResult, error)
}

// Model is the models as the run sees them: by tier, and never a provider, a URL or a key.
type Model interface {
	// Stream asks the model of a tier in the range of the run. It refuses a request past a cap with
	// an *llm.Cap or an *llm.Budget: what is then left is the last request, which has no tools.
	Stream(ctx context.Context, t Tier, r *llm.Request, out llmproviders.ChunkSink) error
	Limits(t Tier) (llm.Limits, error)
}

// Sink takes the steps of a run. Send may be called at once. When it returns, the step is written.
type Sink interface{ Send(*Step) error }

// Budget is the caps of a run (07-c4-plugin-sdk.md section 4.6). The fields of tenants.RunBudget are
// held by the views of the run and its context.
type Budget struct {
	tenants.RunBudget
	// USD is what the run may cost, for information, and nil where nobody states it.
	USD *float64
}

// Grace is how long a harness has to return once its context has ended.
const Grace = 5 * time.Second

// BudgetOf returns the caps of the runs of agent and kind in the limits of a tenant: those of
// "<agent>/<kind>", or else of "", or else the initial values of ADR-052 decision 12, which also
// stand for each field that is 0.
func BudgetOf(l tenants.Limits, agent string, kind Kind) Budget {
	is := tenants.RunBudget{Steps: 20, ToolCalls: 50, InputTokens: 1_000_000, OutputTokens: 40_000, Deadline: 10 * time.Minute, WrapUp: 2 * time.Minute}
	if kind == Ask {
		is = tenants.RunBudget{Steps: 12, ToolCalls: 25, InputTokens: 400_000, OutputTokens: 16_000, Deadline: 5 * time.Minute, WrapUp: time.Minute}
	}
	set, ok := l.RunBudgets[agent+"/"+string(kind)]
	if !ok {
		set = l.RunBudgets[""]
	}
	b := tenants.RunBudget{Steps: cmp.Or(set.Steps, is.Steps), ToolCalls: cmp.Or(set.ToolCalls, is.ToolCalls),
		InputTokens: cmp.Or(set.InputTokens, is.InputTokens), OutputTokens: cmp.Or(set.OutputTokens, is.OutputTokens),
		Deadline: cmp.Or(set.Deadline, is.Deadline), WrapUp: cmp.Or(set.WrapUp, is.WrapUp)}
	b.WrapUp = min(b.WrapUp, b.Deadline/2) // of a deadline that is shorter than the wrap-up
	return Budget{RunBudget: b}
}

// Kept is the time that is kept for the last request of a run whose longest request until now took longest.
// It is three times that, since the last one writes the whole answer, but never less than WrapUp says, and by
// itself never more than half of the deadline, so that a run on a slow model has the other half to read.
func (b Budget) Kept(longest time.Duration) time.Duration {
	return max(b.WrapUp, min(3*longest, b.Deadline/2))
}

// Names reports whether the row that c belongs to is the one that a pillar group names as by, the By
// of First and Check.
func Names(c *kernel.Context, by string) bool {
	row, ok := composition.RowOf(c)
	return ok && by != "" && tenants.RowID(row) == by
}

// Pillar is what the group row of a pillar says of its runs (05-c3-pillars.md section 2.3). Other
// readers have fields of their own there, which are none of an error here.
type Pillar struct {
	// Persona and OperatingRules are texts for the model, each the text itself or the name of a file of
	// content, such as personas/incident.md, which Load reads.
	Persona        string `json:"persona"`
	OperatingRules string `json:"operatingRules"`
	// Harness is the name of the harness of its runs, "" for the default one.
	Harness string `json:"harness"`
	// Kinds are the kinds of runs that the pillar has, with the rows that build and check them.
	Kinds map[Kind]KindRows `json:"kinds"`
	// Tools are the names of its tools, beside those whose rows name the pillar.
	Tools []string `json:"tools"`
	// Loop is Request.Loop.
	Loop json.RawMessage `json:"loop"`
}

// KindRows are the ids of two rows, each "" for none. A row that is a child of the group may be named
// without the id of the group.
type KindRows struct {
	FirstMessage string `json:"firstMessage"`
	Answer       string `json:"answer"`
}

// On returns nil where the rows of r and the pillar agent are on for the tenant of ctx, and else the
// *Wait for one that is not. PillarOf looks at the rows of the process, and the hooks leave out a row
// that is off for the tenant: a run would end with an answer that its checker never saw. Any other error is
// of a directory that cannot say.
func (r KindRows) On(ctx context.Context, t tenants.Tenants, agent string) error {
	for _, id := range []string{PillarRow(agent), r.FirstMessage, r.Answer} {
		if id == "" {
			continue
		}
		on, err := t.Switch(ctx, id)
		if err != nil && !errors.Is(err, tenants.ErrNotFound) {
			return fmt.Errorf("harnesses: whether the row %q is enabled: %w", id, err)
		}
		if !on {
			return &Wait{Why: NoPillar, What: id, After: time.Minute}
		}
	}
	return nil
}

// Load reads the files that Persona and OperatingRules name and puts their texts in the place of the
// names. from is nil while nothing provides content. It returns *Wait for a file that cannot be read
// now, since a run whose persona is the name of a file would seem to work, and ErrTask for one that is
// not there.
func (p *Pillar) Load(ctx context.Context, from content.Content) error {
	for _, text := range []*string{&p.Persona, &p.OperatingRules} {
		name := *text
		if !strings.HasSuffix(name, ".md") || strings.ContainsAny(name, " \n") {
			continue
		}
		err := error(kernel.ErrInactive)
		var f *content.File
		if from != nil {
			f, err = from.Read(ctx, name)
		}
		switch {
		case errors.Is(err, kernel.ErrInactive), errors.Is(err, content.ErrUnavailable):
			return &Wait{Why: NoContent, What: name, After: time.Minute}
		case errors.Is(err, content.ErrNotFound), errors.Is(err, content.ErrOutside):
			return fmt.Errorf("%w: the pillar names the content %s: %w", ErrTask, name, err)
		case err != nil:
			return err
		}
		*text = strings.TrimSpace(string(f.Data))
	}
	return nil
}

// PillarRow is the id of the group row of a pillar.
func PillarRow(agent string) string { return "pillar-" + agent }

// PillarOf finds the pillar agent in the committed generation, with the ids of the rows that the kind
// needs in KindRows. The error is ErrTask for a pillar or a kind that is not there, and *Wait where a
// row that is needed is not ACTIVE: no run starts while one is not.
func PillarOf(g composition.Generation, agent string, kind Kind) (*Pillar, KindRows, error) {
	fail := func(err error) (*Pillar, KindRows, error) { return nil, KindRows{}, err }
	needs := func(id string) (composition.Row, error) {
		for _, r := range g.Rows {
			if r.ID == id && r.State == kernel.Active {
				return r, nil
			}
		}
		return composition.Row{}, &Wait{Why: NoPillar, What: id, After: time.Minute}
	}
	has := func(id string) bool {
		for _, rows := range [][]composition.Row{g.Rows, g.Unmounted} {
			for _, r := range rows {
				if r.ID == id {
					return true
				}
			}
		}
		return false
	}
	group := PillarRow(agent)
	if !has(group) {
		return fail(fmt.Errorf("%w: the composition has no pillar %q", ErrTask, agent))
	}
	row, err := needs(group)
	if err != nil {
		return fail(err)
	}
	p := &Pillar{}
	b, err := json.Marshal(row.Config)
	if err == nil {
		err = json.Unmarshal(b, p)
	}
	if err != nil {
		return fail(fmt.Errorf("%w: the config of %s: %w", ErrTask, group, err))
	}
	if string(p.Loop) == "null" {
		p.Loop = nil
	}
	if p.Loop != nil && !object(p.Loop) {
		return fail(fmt.Errorf("%w: the config of %s: loop is no object", ErrTask, group))
	}
	rows, ok := p.Kinds[kind]
	if !ok {
		return fail(fmt.Errorf("%w: the pillar %q has no runs of the kind %s", ErrTask, agent, kind))
	}
	for _, name := range []*string{&rows.FirstMessage, &rows.Answer} {
		if *name == "" {
			continue
		}
		if child := group + ":" + *name; has(child) {
			*name = child
		}
		if _, err := needs(*name); err != nil {
			return fail(err)
		}
	}
	return p, rows, nil
}
