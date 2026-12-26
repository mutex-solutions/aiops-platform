// SPDX-License-Identifier: Apache-2.0

package changes

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// MaxTier is the highest tier, L3 (00-decisions.md section 2.2).
const MaxTier = 3

// Noop is Plan.Rollback of an action that cannot be undone, such as a restart. A failed change of
// it asks a person, and no rollback is requested.
const Noop = "noop"

// Plan is one typed write before it is made. The dispatcher of executors makes it, never a model
// or a surface, and an approval binds to its Digest. A plan that is read back from its JSON has the
// digest that it had.
type Plan struct {
	Executor string          `json:"executor"` // the name under which the executor registered
	Action   string          `json:"action"`   // of the catalogue of the executor
	Target   entity.Ref      `json:"target"`
	Params   json.RawMessage `json:"params,omitempty"` // a JSON object: the typed parameters that were asked for; none is {}
	// Resolved is a JSON object: what the executor found Target to be, and what it will write, as
	// far as Params does not say it: the UID of the object, the revision that a rollback goes to.
	// The approval binds to it, so an object that took the place of another needs a new one.
	Resolved json.RawMessage `json:"resolved,omitempty"`
	// PreState is a JSON object: what a rollback goes back to, and what a write is compared with.
	// It is what the target was when the plan was made, and may change until the dispatch, which
	// captures it. So the digest leaves it out, but for a rollback, which writes it.
	PreState json.RawMessage `json:"preState,omitempty"`
	Blast    []entity.Ref    `json:"blast,omitempty"` // what else the write touches
	Tier     int             `json:"tier"`            // of the action, 0 to MaxTier: the size of the blast radius
	Rollback string          `json:"rollback"`        // what undoes the write, in words, or Noop
	// Window is how long after the write its checks may find the condition gone, as the catalogue of
	// the executor says. 0 leaves it to the ledger.
	Window time.Duration `json:"window,omitempty"`
	// RollbackOf is the id of the failed change that this plan undoes, and "" for an action. Then
	// the other fields are those of that change. The ledger alone sets it.
	RollbackOf string `json:"rollbackOf,omitempty"`
}

// Name is the action of p for a person. The plan of a rollback has that of the change which it undoes, and
// does the opposite.
func (p *Plan) Name() string {
	if p.RollbackOf != "" {
		return "the rollback of " + p.Action
	}
	return p.Action
}

// Says is what p writes, as names with their values, for each surface on which a person votes on it. A rollback
// writes back its PreState, and not the parameters that it has from the change which it undoes.
func (p *Plan) Says() [][2]string {
	if p.RollbackOf != "" {
		return [][2]string{{"undoes", p.RollbackOf}, {"writes back", string(p.PreState)}}
	}
	params, undo := string(p.Params), p.Rollback
	if params == "{}" {
		params = ""
	}
	if undo == Noop {
		undo = "nothing undoes it"
	}
	out := [][2]string{{"parameters", params}}
	if p.Action == "rollback-replicaset" { // the executor chooses the revision, not the requester (ADR-019)
		var found struct {
			To struct {
				ReplicaSet string `json:"replicaSet"`
				Revision   int64  `json:"revision"`
			} `json:"to"`
		}
		if json.Unmarshal(p.Resolved, &found) == nil && found.To.ReplicaSet != "" && found.To.Revision > 0 {
			out = append(out, [2]string{"ReplicaSet", found.To.ReplicaSet}, [2]string{"revision", fmt.Sprint(found.To.Revision)})
		}
	}
	return append(out, [2]string{"undo", undo})
}

// Digest is the SHA-256 of the canonical JSON of every field but PreState, which only that of a
// rollback has: the keys of each object in byte order, no space, each number as it was written, and
// the blast radius sorted. Plans that differ only in the order of keys, in space or, for an action,
// in PreState have one digest.
func (p Plan) Digest() [32]byte {
	blast := []string{}
	for _, r := range p.Blast {
		blast = append(blast, r.String())
	}
	slices.Sort(blast)
	form := func(raw json.RawMessage) any {
		v, err := object(raw)
		if err != nil {
			return [][]byte{raw} // no object, so no valid plan has its digest
		}
		return v
	}
	all := map[string]any{"executor": p.Executor, "action": p.Action, "target": p.Target.String(), "params": form(p.Params), "resolved": form(p.Resolved),
		"blast": slices.Compact(blast), "tier": p.Tier, "rollback": p.Rollback, "rollbackOf": p.RollbackOf}
	if p.Window != 0 {
		all["window"] = p.Window.String()
	}
	if p.RollbackOf != "" {
		all["preState"] = form(p.PreState)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(all) // of decoded JSON and strings: no error
	return sha256.Sum256(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// Check returns an error that matches ErrPlan, or nil. It never says what a parameter holds.
func (p Plan) Check() error {
	bad := func(format string, a ...any) error { return fmt.Errorf("%w: "+format, append([]any{ErrPlan}, a...)...) }
	switch {
	case !oneWord(p.Executor) || !oneWord(p.Action):
		return bad("it needs the name of an executor and of an action")
	case KindOf(p.Target) == "":
		return bad("%q is no target", p.Target)
	case p.Tier < 0 || p.Tier > MaxTier:
		return bad("there is no tier %d", p.Tier)
	case p.Rollback == "" || !text(p.Rollback):
		return bad("it does not say what undoes it")
	case p.Window < 0:
		return bad("its checks have no time")
	case p.RollbackOf != "" && !oneWord(p.RollbackOf):
		return bad("it names no change that it undoes")
	}
	for _, r := range p.Blast {
		if KindOf(r) == "" {
			return bad("the blast radius holds %q, which is no entity", r)
		}
	}
	for _, f := range []struct {
		name string
		raw  json.RawMessage
	}{{"params", p.Params}, {"resolved", p.Resolved}, {"preState", p.PreState}} {
		if _, err := object(f.raw); err != nil {
			return bad("%s: %v", f.name, err)
		}
	}
	return nil
}

// Remakes reports whether p is the plan of before made again: the same action of the same executor
// with the same parameters on the same target. What the executor found there may differ. A
// rollback is not made again: it is the plan of before.
func (p Plan) Remakes(before Plan) bool {
	if before.RollbackOf == "" {
		p.Resolved, p.Blast, p.Tier, p.Rollback, p.Window = before.Resolved, before.Blast, before.Tier, before.Rollback, before.Window
	}
	return p.Digest() == before.Digest()
}

// Warning is what whoever decides on p has to know beside it, on one line, "" for nothing: that a GitOps
// controller owns the target, so that it undoes the write (05-c3-pillars.md section 6.2). An executor
// says so with the label or the annotation of the owner in managedBy of Resolved, for each action that such a
// controller undoes.
func (p Plan) Warning() string {
	var found struct {
		ManagedBy string `json:"managedBy"`
	}
	if _ = json.Unmarshal(p.Resolved, &found); found.ManagedBy == "" { // Check has read it as an object
		return ""
	}
	owner := []rune(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return utf8.RuneError
	}, found.ManagedBy)) // which somebody wrote on an object of the cluster
	return fmt.Sprintf("A GitOps controller owns the target (%q) and undoes this write at its next reconcile, unless the source says the same", string(owner[:min(len(owner), 200)]))
}

// Clone returns a copy of p that shares nothing with it.
func (p Plan) Clone() Plan {
	p.Params, p.Resolved, p.PreState, p.Blast = bytes.Clone(p.Params), bytes.Clone(p.Resolved), bytes.Clone(p.PreState), slices.Clone(p.Blast)
	return p
}

// Clone returns a copy of c that shares nothing with it.
func (c Change) Clone() Change {
	c.Plan = c.Plan.Clone()
	if c.Receipt != nil {
		r := *c.Receipt
		c.Receipt = &r
	}
	return c
}

// object reads raw as one JSON object that every reader reads alike: no key twice, whatever its
// case, since encoding/json finds a field by either, and no text that JSON writes in more than one
// way. An empty raw is {}, and so is null.
func object(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" { // as encoding/json writes an empty one
		return map[string]any{}, nil
	}
	if !utf8.Valid(raw) || !json.Valid(raw) { // which bounds the depth as well
		return nil, errors.New("it is no JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := value(d)
	if err != nil {
		return nil, err
	}
	o, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("it is no JSON object")
	}
	return o, nil
}

func value(d *json.Decoder) (any, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		o, seen := map[string]any{}, map[string]bool{}
		for d.More() {
			k, err := value(d)
			if err != nil {
				return nil, err
			}
			name, _ := k.(string) // of valid JSON: a string
			folded := strings.Map(fold, name)
			if seen[folded] {
				return nil, errors.New("a key is there twice, or once more in another case")
			}
			seen[folded] = true
			if o[name], err = value(d); err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return o, err
	case json.Delim('['):
		a := []any{}
		for d.More() {
			v, err := value(d)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err = d.Token()
		return a, err
	}
	if s, ok := t.(string); ok && strings.ContainsAny(s, "\x00\uFFFD") {
		return nil, errors.New("a text holds a character that is none") // each U+FFFD reads as one and the same, and the database makes no text of U+0000
	}
	return t, nil
}

// fold returns one rune for all that strings.EqualFold takes for the same.
func fold(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

func notInWord(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == utf8.RuneError }

func text(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == utf8.RuneError })
}

// oneWord reports whether s is a name that code gives: not empty, with no space and no control.
func oneWord(s string) bool { return s != "" && !strings.ContainsFunc(s, notInWord) }
