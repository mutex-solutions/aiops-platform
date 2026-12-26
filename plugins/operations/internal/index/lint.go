// SPDX-License-Identifier: Apache-2.0

package index

import (
	"fmt"
	"path"
	"slices"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The rules of a finding, each the reason that one refusal names.
const (
	RuleSchema    = "schema"           // an entry or index.yaml breaks format 1.0
	RuleDigest    = "digest"           // an artifact that is not named by digest
	RulePath      = "path"             // a file that is not plugins/<owner>/<name>.yaml of its id
	RuleReserved  = "reserved-owner"   // aiops/ or contrib/ outside the project index
	RuleSource    = "source"           // no source
	RuleSupport   = "support"          // no support
	RuleCredit    = "credential"       // credential: broader
	RuleLicence   = "licence"          // the plugin is not under an open licence
	RuleDriven    = "driven-licence"   // the process that it drives is not
	RuleMark      = "mark"             // a deny-listed mark in the id, the title or a content path
	RuleTier      = "tier"             // a word such as official or certified
	RuleName      = "name"             // the form of a name for another vendor's system (T7)
	RuleDashboard = "dashboard-plugin" // a plugin.json of the dashboard server
	RuleGroup     = "group"            // two entries whose rows mount under one group
	RuleRename    = "renamed-to"       // a rename to an id that the index does not list
	RuleImmutable = "immutable"        // a published version whose artifact changed
	RuleCompat    = "compat"           // an entry that states its own compat
	RuleToolText  = "tool-text"        // recorded tool text of a server that is not under an open licence
)

// Finding is one thing that the lint or a composition found in File: a refusal, or with
// Warning a rule of the project index that another index may set aside (T7 of
// 08-profiles-roadmap-adrs.md section 5.2).
type Finding struct {
	File, Rule, Text string
	Warning          bool
}

// Rules is what the lint of an index holds an entry to. Project is set for the project
// index, whose rules of content are refusals and which alone lists aiops/ and contrib/.
// Marks and Tiers are the deny-lists of a name, lowercase: data that aiopsctl hands in, as
// it does to boot's lint of a manifest, since the marks name upstreams. With none, no mark
// and no tier is found.
type Rules struct {
	Project      bool
	Marks, Tiers []string
}

// Lint returns the findings of one entry: its breaches of the format, and the rules of
// ADR-067 decision 16.
func (r Rules) Lint(p Plugin) []Finding {
	out := p.faults(true)
	hard := func(rule, format string, a ...any) {
		out = append(out, Finding{Rule: rule, Text: fmt.Sprintf(format, a...)})
	}
	soft := func(rule, format string, a ...any) {
		out = append(out, Finding{Rule: rule, Text: fmt.Sprintf(format, a...), Warning: !r.Project})
	}
	owner, name, _ := strings.Cut(p.ID, "/")
	reserved := owner == "aiops" || owner == "contrib"
	if reserved && !r.Project {
		hard(RuleReserved, "the owner %s is reserved to the release pipeline, and only the project index lists it", owner)
	}
	if p.Source == "" {
		soft(RuleSource, "the entry states no source")
	}
	if p.Support == nil {
		soft(RuleSupport, "the entry states no support")
	}
	named := [][2]string{{"id", p.ID}, {"title", p.Title}}
	var systems []string
	for _, v := range p.Versions {
		if is, ok := open(v.License); ok && (!is || strings.Contains(v.License, "Ref-")) {
			soft(RuleLicence, "%s is under %s, which is not an open licence by ids of the SPDX License List", v.Version, v.License)
		}
		for _, in := range v.Integrates {
			if in.Credential == "broader" {
				soft(RuleCredit, "%s declares credential: broader for %s", v.Version, in.System)
			}
			if is, ok := open(in.License); ok && !is {
				soft(RuleDriven, "%s drives %s, which is under %s and not under an open licence", v.Version, in.System, in.License)
			}
			if !slices.Contains(systems, in.System) {
				systems = append(systems, in.System)
			}
		}
		if len(v.ToolText) > 0 && !Driven(v.Integrates) {
			soft(RuleToolText, "%s records in %s what a server says of its tools, and integrates does not state an open licence for that server: state it, or describe the tools in your own words", v.Version, strings.Join(v.ToolText, ", "))
		}
		for _, c := range v.Content {
			named = append(named, [2]string{"content path", c})
			if path.Base(c) == "plugin.json" {
				hard(RuleDashboard, "%s carries %s, a plugin of the dashboard server, which no artifact carries", v.Version, c)
			}
		}
	}
	for _, n := range named {
		for _, w := range launch.NameWords(n[1]) {
			if slices.Contains(r.Marks, w) {
				soft(RuleMark, "the %s %q holds the mark %s", n[0], n[1], w)
			}
		}
	}
	claims := []string{"official", "certified", "compliant"} // whatever Tiers says (T7, T9)
	for _, n := range [][2]string{{"name", name}, {"title", p.Title}} {
		for _, w := range launch.NameWords(n[1]) {
			if slices.Contains(claims, w) || len(systems) > 0 && slices.Contains(r.Tiers, w) {
				soft(RuleTier, "the %s %q holds %q, which no name or title of an entry holds", n[0], n[1], w)
			}
		}
	}
	if !reserved {
		for _, text := range launch.NameForm(name, p.Title, systems) {
			soft(RuleName, "%s", text)
		}
	}
	return out
}

// Driven reports whether a plugin that integrates in may carry recorded texts of what it drives: it names
// one process at least, and each under an open licence.
func Driven(in []Integration) bool {
	for _, x := range in {
		if is, _ := open(x.License); !is {
			return false
		}
	}
	return len(in) > 0
}

// open reports whether the SPDX license expression e lets its user take an open licence:
// one side of an OR and both of an AND, an id with an exception as the id; and whether e is
// an expression. The id is looked up in openLicences, so a LicenseRef- id is not open.
func open(e string) (is, ok bool) {
	licences := strings.Fields(openLicences)
	toks := strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ").Replace(e))
	next := func() string {
		if len(toks) == 0 {
			return ""
		}
		t := toks[0]
		toks = toks[1:]
		return t
	}
	word := func(t string) bool { return t != "" && !slices.Contains([]string{"(", ")", "AND", "OR", "WITH"}, t) }
	at := func(op string) bool { return len(toks) > 0 && toks[0] == op && next() != "" }
	ok = true
	var or func() bool
	term := func() bool {
		t := next()
		if t == "(" {
			v := or()
			ok = ok && next() == ")"
			return v
		}
		ok = ok && word(t)
		if at("WITH") {
			ok = ok && word(next())
		}
		return slices.Contains(licences, strings.TrimSuffix(t, "+"))
	}
	and := func() bool {
		v := term()
		for ok && at("AND") {
			v = term() && v
		}
		return v
	}
	or = func() bool {
		v := and()
		for ok && at("OR") {
			v = and() || v
		}
		return v
	}
	if len(e) > 1024 { // no expression is, and the parentheses of one nest
		return false, false
	}
	is = or()
	ok = ok && len(toks) == 0
	return is && ok, ok
}
