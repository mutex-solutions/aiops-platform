// SPDX-License-Identifier: Apache-2.0

// Package answer reads the text of a model for plugins/rca-contract, and builds the entity that it
// names, by ADR-030 decisions 9 and 10. Its functions are pure.
package answer

import (
	"encoding/json"
	"regexp"
	"strings"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
)

// The bounds of ADR-030 decision 9, in bytes and in entries.
const (
	maxAnswer = 256 << 10
	maxText   = 1 << 10 // of the summary and of each entry of a list
	maxCause  = 8 << 10
	mostItems = 20

	cut = "[cut]"
	// tries bounds the search for an object in a text: what stands before so many braces is not read.
	tries = 1000
)

type object = map[string]json.RawMessage

// Read is the answer in text, nil where it says nothing that can be read: the whole text, or else its
// last fenced block, or else its last object, the first of the three that is an object with a summary
// or a cause. A key that is missing or of another type is empty, and one that the contract does not have
// is left out.
func Read(text string) *incidents.RCA {
	if len(text) > maxAnswer {
		return nil
	}
	for _, find := range []func(string) string{func(s string) string { return s }, fenced, last} {
		var o object
		if json.Unmarshal([]byte(find(text)), &o) != nil {
			continue
		}
		if a := of(o); a.Summary != "" || a.Cause != "" {
			return a
		}
	}
	return nil
}

//kernelcheck:allow-var a compiled pattern, which nothing writes
var fences = regexp.MustCompile("(?s)```[^\n`]*\n(.*?)```")

func fenced(text string) string {
	all := fences.FindAllStringSubmatch(text, -1)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1][1]
}

// last is the last object in text that stands in no other one.
func last(text string) (out string) {
	from, to := -1, -1 // of the best one yet
	for i, n := len(text), 0; n < tries; n++ {
		if i = strings.LastIndexByte(text[:i], '{'); i < 0 {
			break
		}
		var raw json.RawMessage
		d := json.NewDecoder(strings.NewReader(text[i:]))
		if d.Decode(&raw) != nil {
			continue
		}
		end := i + int(d.InputOffset())
		if from >= 0 && end <= from { // it stands before the best one, which nothing else can be around
			break
		}
		from, to = i, end
	}
	if from < 0 {
		return ""
	}
	return text[from:to]
}

func of(o object) *incidents.RCA {
	cause := field[object](o, "rootCause")
	a := &incidents.RCA{Summary: field[string](o, "summary"), Cause: field[string](o, "cause"), SuspectChangeID: strings.TrimSpace(field[string](o, "suspectChangeId")),
		RootCause: incidents.Named{Kind: field[string](cause, "kind"), Names: []incidents.Label{}}, Evidence: []incidents.Evidence{}, ActionsTaken: texts(o, "actionsTaken"), FollowUps: texts(o, "followUps")}
	for _, n := range field[[]json.RawMessage](cause, "names") {
		if p := as[object](n); field[string](p, "label") != "" {
			a.RootCause.Names = append(a.RootCause.Names, incidents.Label{Label: field[string](p, "label"), Value: field[string](p, "value")})
		}
	}
	for _, e := range field[[]json.RawMessage](o, "evidence") {
		// The id of a result stands in brackets in what the model reads.
		x := incidents.Evidence{Result: strings.Trim(field[string](as[object](e), "result"), "[] "), Shows: field[string](as[object](e), "shows")}
		if x.Result != "" || x.Shows != "" {
			a.Evidence = append(a.Evidence, x)
		}
	}
	if c := field[*float64](o, "confidence"); c != nil && *c >= 0 && *c <= 1 {
		a.Confidence = c
	}
	return a
}

// as is raw as a T, the zero value for another type.
func as[T any](raw json.RawMessage) T {
	var out, none T
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil {
		return none
	}
	return out
}

func field[T any](o object, key string) T { return as[T](o[key]) }

func texts(o object, key string) []string {
	out := []string{}
	for _, raw := range field[[]json.RawMessage](o, key) {
		if s := as[string](raw); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Bound cuts what is longer than the contract has it, and says so: in the text, and in Cut for a list.
func Bound(a *incidents.RCA) {
	clip := func(s *string, most int) {
		if len(*s) > most {
			*s = strings.ToValidUTF8((*s)[:most-len(cut)], "") + cut
		}
	}
	a.RootCause.Names = shorten(a, "rootCause.names", a.RootCause.Names)
	a.Evidence = shorten(a, "evidence", a.Evidence)
	a.ActionsTaken = shorten(a, "actionsTaken", a.ActionsTaken)
	a.FollowUps = shorten(a, "followUps", a.FollowUps)
	clip(&a.Summary, maxText)
	clip(&a.Cause, maxCause)
	clip(&a.SuspectChangeID, maxText)
	clip(&a.RootCause.Kind, maxText)
	for i := range a.RootCause.Names {
		clip(&a.RootCause.Names[i].Label, maxText)
		clip(&a.RootCause.Names[i].Value, maxText)
	}
	for i := range a.Evidence {
		clip(&a.Evidence[i].Result, maxText)
		clip(&a.Evidence[i].Shows, maxText)
	}
	for _, list := range [][]string{a.ActionsTaken, a.FollowUps} {
		for i := range list {
			clip(&list[i], maxText)
		}
	}
}

func shorten[T any](a *incidents.RCA, key string, list []T) []T {
	if len(list) <= mostItems {
		return list
	}
	a.Cut = append(a.Cut, key)
	return list[:mostItems]
}
