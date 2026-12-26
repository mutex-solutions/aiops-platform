// SPDX-License-Identifier: Apache-2.0

// Package pack writes the first message of plugins/context-pack out of what the row read: a pure
// function, whose blocks, bounds and lines are those of ADR-030 decisions 4 to 7.
package pack

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// The bounds of ADR-030 decision 4, in bytes and in entries. A text above one is cut at a character and
// ends in cut.
const (
	mostAlerts   = 10
	maxAlert     = 1 << 10
	maxValue     = 200
	mostRunbooks = 10
	maxLine      = 160 // of a runbook and of the footer
	mostLines    = 20  // of the footer
	mostMissing  = 3   // of them on runbooks

	cut = "[cut]"
	// near is how close to the newest start the newest cluster of alerts began.
	near = 5 * time.Minute
	// fetch is the tool that reads a runbook.
	fetch = "tool-runbook-fetch"
)

// Pack is what one message is built from. It holds no time of now, and the message does not depend on
// the order in which a store gave its parts.
type Pack struct {
	Incident incidents.Record
	Alerts   []incidents.Told
	Changes  *changes.Candidates // nil where nobody could look
	Books    *Books              // nil where nothing serves content
	Offered  []tools.ToolSpec
}

// Books are the runbooks that content has for an incident.
type Books struct {
	Host   map[string]string // the whole name of the runbook of a tool, by the one that the tool says
	Named  []content.Runbook // those whose address an alert has
	Suited content.Runbooks  // to the labels of the alerts
}

// clip is s with most bytes at most.
func clip(s string, most int) string {
	if s = strings.ToValidUTF8(s, "\uFFFD"); len(s) > most {
		s = strings.ToValidUTF8(s[:most-len(cut)], "") + cut
	}
	return s
}

// line is s on one line, so that what a sender wrote does not begin one of its own.
func line(s string, most int) string { return clip(strings.Join(strings.Fields(s), " "), most) }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// fence is a block between two lines that hold the start of its own hash: a text that would end the
// block early would have to hold the hash of itself (ADR-030 decision 5).
func fence(stage, name string, lines ...string) harnesses.Block {
	text := strings.Join(lines, "\n")
	sum := sha256.Sum256([]byte(text))
	mark := name + " " + hex.EncodeToString(sum[:8])
	return harnesses.Block{Stage: stage, Name: name, Text: "[[" + mark + "]]\n" + text + "\n[[end " + mark + "]]"}
}

// order puts the alerts that are active first, then those that started last, then by fingerprint.
func order(a, b incidents.Told) int {
	if af, bf := a.Said.State == signals.Firing, b.Said.State == signals.Firing; af != bf {
		return map[bool]int{true: -1, false: 1}[af]
	}
	return cmp.Or(b.Said.StartsAt.Compare(a.Said.StartsAt), cmp.Compare(a.Fingerprint, b.Fingerprint))
}

// Blocks is the message: a block that found nothing is absent, and the footer says so.
func (p *Pack) Blocks() []harnesses.Block {
	slices.SortFunc(p.Alerts, order)
	var out []harnesses.Block
	if len(p.Alerts) > 0 {
		out = append(out, fence("alerts", "alerts", p.digest()...))
	}
	shown := min(len(p.Alerts), mostAlerts)
	out = append(out, fence("alerts", "group", fmt.Sprintf("alerts of the incident: %d, active: %d, not shown: %d", p.Incident.Total, p.Incident.Firing, max(p.Incident.Total-shown, 0))))
	if p.Changes != nil && len(p.Changes.List) > 0 {
		var lines []string
		for _, c := range p.Changes.List[:min(len(p.Changes.List), changes.MaxCandidates)] {
			lines = append(lines, c.Text())
		}
		out = append(out, fence("changes", "changes", lines...))
	}
	host, books := p.runbooks()
	if all := slices.Concat(host, books); len(all) > 0 {
		var lines []string
		for _, b := range all {
			lines = append(lines, line(b.name+": "+b.title, maxLine))
		}
		out = append(out, fence("runbooks", "runbooks", lines...))
	}
	return append(out, fence("answer", "answer", incidents.RCAKeys), fence("footer", "footer", p.footer(host, len(host)+len(books) == 0)...))
}

// digest is the text of the newest alerts, and a last line on the newest cluster of all.
func (p *Pack) digest() (out []string) {
	newest := p.Alerts[0].Said.StartsAt
	for _, a := range p.Alerts {
		if a.Said.StartsAt.After(newest) {
			newest = a.Said.StartsAt
		}
	}
	n, first := 0, newest
	for _, a := range p.Alerts {
		if at := a.Said.StartsAt; !at.Before(newest.Add(-near)) {
			if n++; at.Before(first) {
				first = at
			}
		}
	}
	for _, a := range p.Alerts[:min(len(p.Alerts), mostAlerts)] {
		out = append(out, entry(a))
	}
	return append(out, fmt.Sprintf("newest cluster: %d of the alerts started within five minutes of the newest start, the first at %s", n, stamp(first)))
}

// entry is one alert: its name, state and start, its labels in the order of their names, and its two
// texts for a reader.
func entry(a incidents.Told) string {
	out := []string{fmt.Sprintf("%s %s since %s", cmp.Or(line(a.Name, maxValue), "an alert with no name"), a.Said.State, stamp(a.Said.StartsAt))}
	labels := a.Labels()
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(labels)) {
		if v := line(labels[name], maxValue); v != "" {
			pairs = append(pairs, name+"="+v)
		}
	}
	if len(pairs) > 0 {
		out = append(out, strings.Join(pairs, " "))
	}
	for _, name := range []string{"summary", "description"} {
		if v := line(a.Said.Annotations[name], maxValue); v != "" {
			out = append(out, name+": "+v)
		}
	}
	return clip(strings.Join(out, "\n"), maxAlert)
}

// runbook is one that tool-runbook-fetch takes by its name.
type runbook struct{ name, title string }

// runbooks are, on the key of a host, the host runbooks of the packs whose logs tools are offered, in
// the order of the tools: each is in the language of its own store. Behind them come those that an
// alert names, and then those that its labels suit. One that is not served is not named, but for a site
// where nobody can say.
func (p *Pack) runbooks() (host, rest []runbook) {
	had := map[string]bool{}
	add := func(to *[]runbook, whole string, b runbook) {
		if !had[whole] && len(host)+len(rest) < mostRunbooks {
			had[whole] = true
			*to = append(*to, b)
		}
	}
	for _, t := range p.reads() {
		if p.Incident.Key.Kind() != entity.Host || t.Signal != tools.Logs || t.Runbook == "" {
			continue
		}
		whole := t.Runbook
		if p.Books != nil {
			whole = p.Books.Host[t.Runbook]
		}
		if whole != "" {
			add(&host, whole, runbook{t.Runbook, "the host runbook for " + t.Name})
		}
	}
	if p.Books != nil {
		for _, b := range slices.Concat(p.Books.Named, p.Books.Suited.List) {
			add(&rest, b.Name, runbook{b.Name, b.Title})
		}
	}
	return host, rest
}

// reads are the offered tools that name a signal, by signal and name.
func (p *Pack) reads() []tools.ToolSpec {
	out := slices.DeleteFunc(slices.Clone(p.Offered), func(t tools.ToolSpec) bool { return t.Signal == "" })
	slices.SortFunc(out, func(a, b tools.ToolSpec) int {
		return cmp.Or(cmp.Compare(a.Signal, b.Signal), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// footer says what the reader has and what nobody looked at (ADR-030 decision 7).
func (p *Pack) footer(host []runbook, none bool) []string {
	var signal, rest []string
	reads := p.reads()
	for _, t := range reads {
		signal = append(signal, line(strings.Join(slices.DeleteFunc([]string{fmt.Sprintf("signal %s: %s", t.Signal, t.Name), t.Dialect, t.ScopeNote}, func(s string) bool { return s == "" }), ", "), maxLine))
	}
	how := ""
	if slices.ContainsFunc(p.Offered, func(t tools.ToolSpec) bool { return t.Name == fetch }) {
		how = ", read it with " + fetch
	}
	for _, b := range host {
		rest = append(rest, line("host runbook: "+b.name+how, maxLine))
	}
	if len(host) == 0 && !none && how != "" {
		rest = append(rest, "read a runbook by its name with "+fetch)
	}
	var blind []string
	for _, s := range []tools.Signal{tools.Metrics, tools.Logs, tools.Traces, tools.Profiles} {
		if !slices.ContainsFunc(reads, func(t tools.ToolSpec) bool { return t.Signal == s }) {
			blind = append(blind, string(s))
		}
	}
	if len(blind) > 0 {
		rest = append(rest, "no tool is offered for: "+strings.Join(blind, ", "))
	}
	switch {
	case p.Changes == nil:
		rest = append(rest, "no ledger of changes is there, so nobody looked for a change")
	case len(p.Changes.List) == 0:
		rest = append(rest, "the ledger holds no change for this key, its hosts or its namespace since "+stamp(p.Changes.Since))
	}
	switch {
	case p.Books == nil && none:
		rest = append(rest, "nothing serves runbooks here, so nobody looked for one")
	case none:
		rest = append(rest, "no runbook matches these labels")
	}
	if p.Books != nil {
		missing := p.Books.Suited.Missing
		for _, m := range missing[:min(len(missing), mostMissing)] {
			rest = append(rest, line("not looked at: "+m, maxLine))
		}
	}
	rest = append(rest, "the kernel did not read host change evidence; the lines are in the logs, under evidence=change")
	if room := mostLines - len(rest); len(signal) > room { // what is absent keeps its line
		left := len(signal) - room + 1
		signal = append(signal[:room-1], fmt.Sprintf("%d more tools name a signal", left))
	}
	return append(signal, rest...)
}
