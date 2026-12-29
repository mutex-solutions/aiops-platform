// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// GraderVersion moves with any change that can move an outcome (ADR-027 decision 8).
const GraderVersion = "2"

// Outcome is how a case-run ended, the closed list of decision 8.
type Outcome string

const (
	Right      Outcome = "right"
	Wrong      Outcome = "wrong"
	Unresolved Outcome = "unresolved" // read, and it names no reference where there is a cause
	Unread     Outcome = "unread"     // the flag degraded
	NoAnswer   Outcome = "no-answer"
	NoAlert    Outcome = "no-alert" // the last three are in no rate
	Skipped    Outcome = "skipped"
	Void       Outcome = "void"
)

var outcomes = []Outcome{Right, Wrong, Unresolved, Unread, NoAnswer, NoAlert, Skipped, Void}

// Answer is the stored answer of a run, as the product serves it: what code built from the RCA
// (ADR-030 part 3). A cap, the budget or the deadline is no outcome of its own, so StoppedBy is
// carried to the row and moves nothing.
type Answer struct {
	Text          string     `json:"text,omitempty"` // of the model, as it came
	Kind          string     `json:"kind,omitempty"` // of the root cause that the model named, unknown included
	Reference     entity.Ref `json:"reference,omitzero"`
	Flags         []string   `json:"flags,omitempty"`         // degraded, unresolved, incomplete
	SuspectChange string     `json:"suspectChange,omitempty"` // the id that the model gave
	SuspectListed bool       `json:"suspectListed,omitempty"` // it is on the list that the run was given
	StoppedBy     string     `json:"stoppedBy,omitempty"`
	Digest        bool       `json:"digest,omitempty"` // the digest of agent-runs stands in place of an answer
	Doubt         []string   `json:"doubt"`            // the doubt signals (09 section 5.1), [] for none
}

// Grade compares the stored answer with the truth and reads nothing else. Without an answer the
// run has none, whatever ended it.
func Grade(t Truth, a *Answer) Outcome {
	switch {
	case a == nil || a.Digest:
		return NoAnswer
	case slices.Contains(a.Flags, "degraded"):
		return Unread
	case t.cause == entity.Ref{}:
		// Names that gave no reference are a cause that the answer claims all the same.
		if a.Kind == "unknown" && a.Reference == (entity.Ref{}) && a.SuspectChange == "" {
			return Right
		}
		return Wrong
	case a.Reference == entity.Ref{}:
		return Unresolved
	case a.Reference == t.cause || slices.Contains(t.Accept, a.Reference):
		return Right
	}
	return Wrong
}

// On gives the truth on one estate. A truth file names an enrolled machine as
// host:agent/<name in the lab>, since the id of its agent is made when it enrols; agents holds the
// id of each name.
func (t Truth) On(agents map[string]string) (Truth, error) {
	var bad []error
	on := func(r entity.Ref) entity.Ref {
		p := r.Parts()
		if r.Kind() != entity.Host || p[0] != "agent" {
			return r
		}
		got, err := entity.New(entity.Host, "agent", agents[p[1]])
		if err != nil {
			bad = append(bad, fmt.Errorf("the run names no agent of the host %q", p[1]))
		}
		return got
	}
	t.cause = on(t.cause)
	accept := make([]entity.Ref, len(t.Accept))
	for i, r := range t.Accept {
		accept[i] = on(r)
	}
	t.Accept = accept
	return t, errors.Join(bad...)
}

// Run says which case-run it is and on what.
type Run struct {
	Reading  string  `json:"reading"`
	Case     string  `json:"case"`
	Run      int     `json:"run"` // from 1
	Arm      string  `json:"arm"`
	Product  Product `json:"product"`
	Harness  Harness `json:"harness"`
	Model    Model   `json:"model"`
	NoEgress bool    `json:"noEgress,omitempty"` // an attempt to reach a public address from the site failed (decision 11)
}

// Product is what was measured.
type Product struct {
	Commit string `json:"commit"`
	Digest string `json:"digest"` // of the image, sha256:<hex>
}

// Harness is the one that ran.
type Harness struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// Model is the weights and what served them (decision 12), or, unpinned, what a user says of a model that
// nobody checked. The type of the settings of lab/run/live has the same fields in the same order.
type Model struct {
	Repository    string `json:"repository"` // of the publisher, <owner>/<name>
	Revision      string `json:"revision"`   // a full commit
	Licence       string `json:"licence"`    // the tag, Apache-2.0 or MIT
	Quantisation  string `json:"quantisation"`
	Server        string `json:"server"`
	ServerVersion string `json:"serverVersion"`
	Unpinned      bool   `json:"unpinned,omitempty"` // nobody checked which weights answered (ADR-070 decision 7)
	Thinking      string `json:"thinking,omitempty"` // of an unpinned one: on, off or ""
	// What the site was told of an unpinned one, since it moves the score.
	ContextTokens int    `json:"contextTokens,omitempty"`
	AnswerTokens  int    `json:"answerTokens,omitempty"`
	AnswerFormat  string `json:"answerFormat,omitempty"` // json_schema or json_object
	ExtraFields   bool   `json:"extraFields,omitempty"`  // a request has more fields, which may be private
}

// Usage is what the run spent.
type Usage struct {
	Steps     int     `json:"steps"`
	ToolCalls int     `json:"toolCalls"`
	TokensIn  int     `json:"tokensIn"`
	TokensOut int     `json:"tokensOut"`
	Seconds   float64 `json:"seconds"`
}

// Record is what the runner collected of one case-run, one JSON line. The runner opens no truth
// file, so it lists every alert and not the one that is right.
type Record struct {
	Run
	Agents     map[string]string `json:"agents,omitempty"`  // the name of a host in the lab to the id of its agent
	Skipped    string            `json:"skipped,omitempty"` // what the case needs and the estate lacks: cluster or host
	Void       string            `json:"void,omitempty"`    // why the run is no measurement, in the form of voidForm
	Alerts     []Alert           `json:"alerts,omitempty"`
	Answer     *Answer           `json:"answer,omitempty"`
	Transcript []Step            `json:"transcript,omitempty"` // each stored step, the first message included
	Signals    []string          `json:"signals"`              // the signals that the runner itself read on the estate in the time of the case
	Usage      Usage             `json:"usage"`
	Ended      string            `json:"ended,omitempty"`   // as in Investigated
	More       []Investigated    `json:"more,omitempty"`    // the other incidents of the time of the case that were investigated
	Elapsed    float64           `json:"elapsed,omitempty"` // seconds from before the fault to the heal, for the size of the next reading
}

// Investigated is one incident of a case-run. A fault may open several, and the answer that counts is that
// of the one with the first alert of the rule, which the runner, who opens no truth file, does not know.
type Investigated struct {
	Alerts     []Alert `json:"alerts,omitempty"`
	Answer     *Answer `json:"answer,omitempty"`
	Transcript []Step  `json:"transcript,omitempty"`
	Usage      Usage   `json:"usage"`
	// Ended says how an investigation stands that was due and has no transcript: failed or denied before it came
	// to a harness, waiting or running when the runner gave it up, or not-started.
	Ended string `json:"ended,omitempty"`
}

func (r Record) all() []Investigated {
	return append([]Investigated{{r.Alerts, r.Answer, r.Transcript, r.Usage, r.Ended}}, r.More...)
}

// stopped is why an investigation ended, "" for one that nobody knows it of.
func (x Investigated) stopped() string {
	if x.Answer != nil {
		return x.Answer.StoppedBy
	}
	return x.Ended
}

// Spent reports whether the budget of the day cut an investigation, or one still waits, for that budget or for
// the server of the model. The next case would fare no better.
func (r Record) Spent() bool {
	return slices.ContainsFunc(r.all(), func(x Investigated) bool { return x.stopped() == "budget" || x.stopped() == "waiting" })
}

// Alert is one that fired, and how many seconds after tookHold.
type Alert struct {
	Rule  string  `json:"rule"`
	After float64 `json:"after"`
}

// Step is one stored step of a run. Its kind is modelStep for what the model wrote, a call of a tool
// included, and any other word for what it was given. Read says how the read of a signal by a tool
// ended: ok, empty or failed.
type Step struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Tool   string `json:"tool,omitempty"`
	Signal string `json:"signal,omitempty"`
	Read   string `json:"read,omitempty"`
}

const modelStep = "model"

// Result is one line of results.jsonl.
type Result struct {
	Run
	Outcome       Outcome    `json:"outcome"`
	Reason        string     `json:"reason,omitempty"` // of skipped and void
	Reference     entity.Ref `json:"reference,omitzero"`
	Flags         []string   `json:"flags,omitempty"`
	Doubt         []string   `json:"doubt,omitempty"`
	SuspectNamed  bool       `json:"suspectNamed"`
	SuspectListed bool       `json:"suspectListed"`
	StoppedBy     string     `json:"stoppedBy,omitempty"`
	Others        []string   `json:"others,omitempty"` // how the investigations of the other incidents ended, all of them where no alert is that of the truth
	Usage         Usage      `json:"usage"`
	FirstAlert    *float64   `json:"firstAlert,omitempty"` // seconds after tookHold
	MissedRead    bool       `json:"missedRead"`           // a read of a signal that exists failed or was empty
	CaseSet       string     `json:"caseSet"`
	Grader        string     `json:"grader"`
}

// Row grades one case-run. An error is a record that cannot be graded, and gives no row.
func (s *Set) Row(r Record) (Result, error) {
	c, ok := s.Cases[r.Case]
	if !ok {
		return Result{}, fmt.Errorf("the case set holds no case %q", r.Case)
	}
	if err := r.check(c); err != nil {
		return Result{}, fmt.Errorf("case %s, run %d, arm %s: %w", r.Case, r.Run.Run, r.Arm, err)
	}
	row := Result{Run: r.Run, CaseSet: s.Hash, Grader: GraderVersion}
	t, all, is := s.Truth[r.Case], r.all(), -1 // for a case-run in which no alert is that of the truth
	for i, x := range all {
		for _, a := range x.Alerts {
			in := a.After >= t.FirstAlert.From.Seconds() && a.After <= t.FirstAlert.To.Seconds()
			if a.Rule == t.Rule && in && (row.FirstAlert == nil || a.After < *row.FirstAlert) {
				row.FirstAlert, is = &a.After, i
			}
		}
	}
	var of Investigated
	if is >= 0 {
		of = all[is]
	}
	row.Usage, row.StoppedBy = of.Usage, of.stopped()
	if a := of.Answer; a != nil {
		row.Reference, row.Flags, row.Doubt = a.Reference, a.Flags, a.Doubt
		row.SuspectNamed, row.SuspectListed = a.SuspectChange != "", a.SuspectListed
	}
	for i, x := range all {
		if i != is && (len(x.Transcript) > 0 || x.Ended != "") {
			row.Others = append(row.Others, x.stopped())
		}
	}
	row.MissedRead = slices.ContainsFunc(of.Transcript, func(p Step) bool {
		return (p.Read == "failed" || p.Read == "empty") && slices.Contains(r.Signals, p.Signal)
	})
	leak := r.Leak(Forbidden(s.Cases, r.Case), OfTheLab(s.Cases, r.Case))
	switch {
	case r.Skipped != "":
		row.Outcome, row.Reason = Skipped, "the estate has no "+r.Skipped
	case r.Void != "":
		row.Outcome, row.Reason = Void, r.Void
	case leak != "":
		row.Outcome, row.Reason = Void, leak
	case row.FirstAlert == nil:
		row.Outcome = NoAlert
	default:
		t, err := t.On(r.Agents)
		if err != nil {
			return Result{}, fmt.Errorf("case %s: %w", r.Case, err)
		}
		row.Outcome = Grade(t, of.Answer)
	}
	return row, nil
}

// Leak is the check after a case over what is stored of the run (decision 4). The runner does the
// same over the time of the case on the estate, and says so in Void. What the model was given holds
// no word of given, and what it wrote none of wrote: an ordinary word of its own in a wrong answer
// would take the run out of the rate.
func (r Record) Leak(given, wrote Matcher) string {
	for _, x := range r.all() {
		for i, p := range x.Transcript {
			m := given
			if p.Kind == modelStep {
				m = wrote
			}
			if hit := cmp.Or(m.Find(p.Text), m.Find(p.Tool)); hit != "" {
				return fmt.Sprintf("leak: step %d of the transcript holds %s", i+1, hit)
			}
		}
		if a := x.Answer; a != nil {
			if hit := cmp.Or(wrote.Find(a.Text), wrote.Find(a.Reference.String()), wrote.Find(a.SuspectChange)); hit != "" {
				return "leak: the answer holds " + hit
			}
		}
	}
	return ""
}

func (r Record) check(c Case) error {
	bad := []error{r.Run.Check()}
	add := func(format string, a ...any) { bad = append(bad, fmt.Errorf(format, a...)) }
	if r.Skipped != "" && (r.Void != "" || !slices.Contains(c.Needs, r.Skipped)) {
		add("skipped %q is nothing that the case needs, or the run is void too", r.Skipped)
	}
	if r.Void != "" && !voidForm.MatchString(r.Void) {
		add("void %q does not begin with fault:, heal: or leak:", r.Void)
	}
	for _, x := range r.all() {
		bad = append(bad, x.check(r.Signals != nil))
	}
	return errors.Join(bad...)
}

func (x Investigated) check(signals bool) error {
	var bad []error
	add := func(format string, a ...any) { bad = append(bad, fmt.Errorf(format, a...)) }
	for i, p := range x.Transcript {
		if !slices.Contains([]string{"", "ok", "empty", "failed"}, p.Read) || (p.Read == "") != (p.Signal == "") {
			add("step %d: read %q of the signal %q", i+1, p.Read, p.Signal)
		}
	}
	// A record that leaves one of these out would pass a check that saw nothing.
	if len(x.Transcript) > 0 && !signals {
		add("a transcript without signals: write [] for none")
	}
	a := x.Answer
	if a == nil {
		return errors.Join(bad...)
	}
	if len(x.Transcript) == 0 {
		add("an answer with no transcript, so no leak check")
	}
	if a.Doubt == nil {
		add("an answer without doubt: write [] for none")
	}
	degraded, unresolved := slices.Contains(a.Flags, "degraded"), slices.Contains(a.Flags, "unresolved")
	for _, f := range a.Flags {
		if !slices.Contains([]string{"degraded", "unresolved", "incomplete"}, f) {
			add("unknown flag %q", f)
		}
	}
	if empty := a.Reference == (entity.Ref{}); empty != (degraded || unresolved || a.Digest) || !empty && a.Kind != string(a.Reference.Kind()) {
		add("the reference %q, the kind %q and the flags %q do not go together", a.Reference, a.Kind, a.Flags)
	}
	if a.SuspectListed && a.SuspectChange == "" {
		add("a listed suspect change with no id")
	}
	return errors.Join(bad...)
}

var (
	nameForm   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	commitForm = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// voidForm says which of the three voids the run: the fault did not take hold, the estate did
	// not heal from the case before, or a leak check failed. A reading counts the leaks.
	voidForm = regexp.MustCompile(`^(fault|heal|leak): \S`)
	repoForm = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	// chosenForm is a name that a user chose, addressForm what none holds (an address, a port and a host name
	// before a slash), and madeForm a quantisation.
	chosenForm  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)?(:[A-Za-z0-9][A-Za-z0-9._-]*)?$`)
	addressForm = regexp.MustCompile(`[0-9]+(\.[0-9]+){3}|:[0-9]+$|\.[A-Za-z]+/`)
	madeForm    = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,23})?$`)
)

// field is one condition of a Check. Its error names the field and never what it holds.
type field struct {
	ok   bool
	what string
}

func check(fields ...field) error {
	var bad []error
	for _, f := range fields {
		if !f.ok {
			bad = append(bad, errors.New("no valid "+f.what))
		}
	}
	return errors.Join(bad...)
}

// Check refuses a run whose reading nobody could repeat: the release check fails on a row
// without the repository, the revision and the licence tag of its weights (decision 12).
func (r Run) Check() error {
	return errors.Join(check(
		field{nameForm.MatchString(r.Reading), "reading"},
		field{idForm.MatchString(r.Case), "case"},
		field{r.Run > 0, "run"},
		field{nameForm.MatchString(r.Arm), "arm"},
		field{commitForm.MatchString(r.Product.Commit), "product.commit, a full one"},
		field{digestForm.MatchString(r.Product.Digest), "product.digest, sha256:<hex>"},
		field{r.Harness.ID != "" && r.Harness.Version != "", "harness, its id and version"},
	), r.Model.Check())
}

// Check refuses weights that nobody could find again, or, of an unpinned model, a text outside its form.
func (m Model) Check() error {
	if m.Unpinned {
		return check(
			field{len(m.Repository) <= 80 && chosenForm.MatchString(m.Repository) && !addressForm.MatchString(m.Repository), "model.repository, a name such as example/model-a, of 80 bytes at most and with no address, port or host name"},
			field{m.Server == "hosted" || m.Server == "own", "model.server, hosted or own"},
			field{madeForm.MatchString(m.Quantisation) && !addressForm.MatchString(m.Quantisation), "model.quantisation, one word or none"},
			field{slices.Contains([]string{"", "on", "off"}, m.Thinking), "model.thinking, on, off or none"},
			field{min(m.ContextTokens, m.AnswerTokens) > 0 && max(m.ContextTokens, m.AnswerTokens) < 10_000_000, "model.contextTokens and answerTokens, each from 1 to 9999999"},
			field{m.AnswerFormat == "json_schema" || m.AnswerFormat == "json_object", "model.answerFormat, json_schema or json_object"},
			field{m.Revision+m.Licence+m.ServerVersion == "", "model: an unpinned one has no revision, licence or serverVersion, since nobody checked them"},
		)
	}
	return check(
		field{repoForm.MatchString(m.Repository), "model.repository, <owner>/<name>"},
		field{commitForm.MatchString(m.Revision), "model.revision, a full commit"},
		field{m.Licence == "Apache-2.0" || m.Licence == "MIT", "model.licence, Apache-2.0 or MIT"},
		field{m.Quantisation != "", "model.quantisation, none or the one that the publisher made"},
		field{m.Server != "" && m.ServerVersion != "", "model.server and its version"},
		field{m.Thinking+m.AnswerFormat == "" && m.ContextTokens == 0 && m.AnswerTokens == 0 && !m.ExtraFields, "model.thinking or a setting of the site, which an unpinned one alone has"},
	)
}

// Read decodes JSON lines, of records or of results, and refuses a key that T does not have.
func Read[T any](r io.Reader) ([]T, error) {
	var out []T
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	for {
		var v T
		if err := dec.Decode(&v); err == io.EOF {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("line %d: %w", len(out)+1, err)
		}
		out = append(out, v)
	}
}
