// SPDX-License-Identifier: Apache-2.0

// Package catalogue is the control catalogue of the project with the table of the scanner rules
// that give evidence for it (ADR-018 part 2). catalogue.json holds the controls in our own words,
// and rules.json what was read of each rule at its source: what its definition refers to, and
// whether what the scanner says with it may be shown. Neither holds a file or a text of a scanner.
package catalogue

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	compliance "github.com/mutex-solutions/aiops-platform/sdk/def/compliance/v0"
)

// Notice goes with every technique that is shown, as the licence of its source asks.
const Notice = "ATT&CK techniques are named by id. © 2026 The MITRE Corporation. This work is reproduced and distributed with the permission of The MITRE Corporation."

//go:embed catalogue.json
//kernelcheck:allow-var an embedded file is a variable, and nothing writes it
var controls []byte

//go:embed rules.json
//kernelcheck:allow-var an embedded file is a variable, and nothing writes it
var rules []byte

// The modes of a control.
const (
	All = "all" // each rule must pass
	Any = "any" // one is enough
)

// Control is an entry with the rules that give evidence for it.
type Control struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Statement string   `json:"statement"`
	Why       string   `json:"why"`
	Fix       string   `json:"fix"`
	Sources   []string `json:"sources"`
	Mode      string   `json:"mode"`
	Rules     []string `json:"rules"` // "<scanner>:<rule id>"
	Retired   int      `json:"retired,omitempty"`
}

// Shown is the control as a reader sees it.
func (c Control) Shown() compliance.Control {
	out := compliance.Control{ID: c.ID, Title: c.Title, Statement: c.Statement, Why: c.Why, Fix: c.Fix, Sources: slices.Clone(c.Sources), Retired: c.Retired}
	if slices.ContainsFunc(c.Sources, func(s string) bool { return strings.HasPrefix(s, "ATT&CK ") }) {
		out.Notice = Notice
	}
	return out
}

// Rule is what was read of a rule of a scanner.
type Rule struct {
	ID         string   `json:"id"`
	References []string `json:"references"` // the open sources that its definition names
	Restricted bool     `json:"restricted"` // it refers to one that we do not take from
	// Listed says that a framework file of the scanner lists the rule that is made after a source of
	// which nothing may ship. Such a file may give the rule another name, which the scanner then
	// writes. No name of one is here, since this file is content too.
	Listed bool `json:"listed,omitempty"`
	// Clean says that what the scanner writes with the rule may be shown. It is false for a rule
	// that is Restricted or Listed.
	Clean bool `json:"clean"`
}

// Catalogue is both files, checked.
type Catalogue struct {
	Version  int
	Controls []Control // sorted by id
	control  map[string]Control
	byRule   map[string]string // the control of a rule, by "<scanner>:<rule id>"
	rules    map[string]Rule
	named    *regexp.Regexp // restricted
}

// Shipped is the catalogue that the plugin was built with.
func Shipped() (*Catalogue, error) { return Build(controls, rules) }

// source is what a control may name: an open source, by number alone.
const source = `^(NIST SP 800-53 [A-Z]{2}-[1-9][0-9]?(\([1-9][0-9]?\))?|ATT&CK T[0-9]{4}(\.[0-9]{3})?)$`

// restricted finds the name of a source of which nothing may ship (licence record section 7.4), a
// criterion of one by its number alone, and the guidance whose notice is not read yet (ADR-018
// decision 11).
const restricted = `(?i:\bCIS\b|cisecurity|\bSOC[ -]?2\b|\bISO[ -]?(/IEC )?[0-9]|\bPCI\b|PCI[-_ ]?DSS|\bNSA\b|\bCISA\b)|\bISO\b|\bCC[1-9]\.[1-9]\b|\bISM-[0-9]`

// Build reads the two files and refuses a catalogue that may not ship (ADR-018 decisions 9 to 11).
func Build(controls, rules []byte) (*Catalogue, error) {
	var in struct {
		Version  int       `json:"version"`
		Controls []Control `json:"controls"`
	}
	var table struct {
		Scanners []struct {
			Scanner string `json:"scanner"`
			Source  string `json:"source"`
			Commit  string `json:"commit"`
			Read    string `json:"read"`
			Rules   []Rule `json:"rules"`
		} `json:"scanners"`
	}
	if err := errors.Join(strict(controls, &in), strict(rules, &table)); err != nil {
		return nil, err
	}
	c := &Catalogue{Version: in.Version, control: map[string]Control{}, byRule: map[string]string{}, rules: map[string]Rule{}, named: regexp.MustCompile(restricted)}
	open := regexp.MustCompile(source)
	var bad []error
	fail := func(format string, a ...any) { bad = append(bad, fmt.Errorf("catalogue: "+format, a...)) }
	if in.Version < 1 || len(in.Controls) == 0 {
		fail("it has no version or no control")
	}
	for _, s := range table.Scanners {
		if s.Scanner == "" || s.Source == "" || s.Commit == "" || s.Read == "" {
			fail("the rules of %q do not say where and when they were read", s.Scanner)
		}
		for _, r := range s.Rules {
			at := s.Scanner + ":" + r.ID
			if _, twice := c.rules[at]; twice || r.ID == "" {
				fail("the rule %q has no id, or is there twice", at)
			}
			r.Restricted = r.Restricted || c.Restricted(strings.Join(r.References, "\n"))
			if r.Clean && (r.Restricted || r.Listed) {
				fail("the rule %q is marked clean and refers to a restricted source, or a file that is made after one lists it", at)
			}
			c.rules[at] = r
		}
	}
	for _, x := range in.Controls {
		if _, twice := c.control[x.ID]; twice || !compliance.ValidID(x.ID) {
			fail("%q is no id of a control, or is there twice", x.ID)
		}
		c.control[x.ID] = x
		texts := []string{x.Title, x.Statement, x.Why, x.Fix}
		if slices.Contains(texts, "") || c.Restricted(strings.Join(append(texts, x.Sources...), "\n")) {
			fail("%s lacks a text, or names a restricted source", x.ID)
		}
		for _, s := range x.Sources {
			if !open.MatchString(s) {
				fail("%s has the source %q, which is no open one by its number", x.ID, s)
			}
		}
		if len(x.Sources) == 0 || len(x.Rules) == 0 || x.Mode != All && x.Mode != Any {
			fail("%s has no source, no rule or no mode", x.ID)
		}
		if x.Retired < 0 || x.Retired > in.Version {
			fail("%s retired with a version that is not there", x.ID)
		}
		for _, at := range x.Rules {
			r, known := c.rules[at]
			switch {
			case !known:
				fail("%s names the rule %q, which nobody read", x.ID, at)
			case r.Restricted:
				fail("%s names the rule %q, which refers to a restricted source", x.ID, at)
			case c.byRule[at] != "" && x.Retired == 0:
				fail("the rule %q is evidence for %s and for %s", at, c.byRule[at], x.ID)
			}
			if x.Retired == 0 {
				c.byRule[at] = x.ID
			}
		}
	}
	if len(bad) > 0 {
		return nil, errors.Join(bad...)
	}
	for _, id := range slices.Sorted(maps.Keys(c.control)) {
		c.Controls = append(c.Controls, c.control[id])
	}
	return c, nil
}

func strict(raw []byte, to any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(to); err != nil {
		return fmt.Errorf("catalogue: %w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("catalogue: there is something behind the JSON value")
	}
	return nil
}

// Control returns the control id.
func (c *Catalogue) Control(id string) (Control, bool) {
	x, ok := c.control[id]
	return x, ok
}

// Rule returns "<scanner>:<rule id>" as the table has it for the rule that a scanner reports, and
// whether the table has it. A scanner that copies a rule for pods to the controllers of pods puts a
// prefix before the name that follows the policy.
//
// ponytail: Kyverno cuts such a name at 63 characters. No rule of the table is long enough, which a
// test holds.
func (c *Catalogue) Rule(scanner, id string) (string, bool) {
	at := scanner + ":" + id
	if policy, name, ok := strings.Cut(at, "/"); ok {
		for _, prefix := range []string{"autogen-cronjob-", "autogen-"} {
			if rest, made := strings.CutPrefix(name, prefix); made {
				if _, known := c.rules[policy+"/"+rest]; known {
					return policy + "/" + rest, true
				}
			}
		}
	}
	_, known := c.rules[at]
	return at, known
}

// Of returns the control that the rule gives evidence for, "" for none.
func (c *Catalogue) Of(scanner, id string) string {
	at, _ := c.Rule(scanner, id)
	return c.byRule[at]
}

// Restricted reports whether text names a restricted source.
func (c *Catalogue) Restricted(text string) bool { return c.named.MatchString(text) }

// ByRule is Of for a rule as Rule returns it.
func (c *Catalogue) ByRule(rule string) string { return c.byRule[rule] }

// Text is what may be shown of what a scanner wrote with a rule: nothing for a rule that is not in
// the table or not clean there, and nothing that names a restricted source, since whoever runs the
// scanner may write its messages anew (ADR-018 decision 12).
func (c *Catalogue) Text(scanner, id, text string) string {
	if at, ok := c.Rule(scanner, id); !ok || !c.rules[at].Clean || c.Restricted(text) {
		return ""
	}
	return text
}

// Title is what stands for a finding of the control id, or of none.
func (c *Catalogue) Title(id string) string {
	if x, ok := c.control[id]; ok {
		return x.Title
	}
	return compliance.NoControl
}
