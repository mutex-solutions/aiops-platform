// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// matcher splits a matcher that fleettemplates.ParseDocument took: a name, an operator and a
// value, each of the outer two bare or quoted.
var matcher = regexp.MustCompile("^\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|[^\\s!=~]+)\\s*(=~|!~|!=|=)\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|\\S+)\\s*$")

// Selects reports whether every matcher of d holds for attrs. An attribute that is not there is
// the empty string, and an expression has to match the whole value.
func Selects(d fleettemplates.Document, attrs map[string]string) bool {
	for _, m := range d.Metadata.Matchers {
		p := matcher.FindStringSubmatch(m)
		if p == nil {
			return false
		}
		for _, i := range []int{1, 3} {
			if s, err := strconv.Unquote(p[i]); err == nil && p[i][0] == '"' {
				p[i] = s
			}
		}
		holds := attrs[p[1]] == p[3]
		if p[2][1:] == "~" {
			re, err := regexp.Compile("^(?:" + p[3] + ")$")
			holds = err == nil && re.MatchString(attrs[p[1]])
		}
		if holds == (p[2][0] == '!') {
			return false
		}
	}
	return true
}

// InputOf returns the input of the composition for an agent: the published revisions that select
// it by what it reports and what the server gave it, which wins, and the facts of its host, which
// it alone knows. composer is the version of the templates.
func InputOf(published []Revision, local, remote map[string]string, composer string) fleettemplates.Input {
	attrs := maps.Clone(local)
	if attrs == nil {
		attrs = map[string]string{}
	}
	maps.Copy(attrs, remote)
	in := fleettemplates.Input{Tier: fleettemplates.TierOf(local), OS: local["collector.os"], Arch: local["host.arch"], AgentMinor: minor(local["collector.version"]), Composer: composer}
	sorted := slices.SortedFunc(slices.Values(published), func(a, b Revision) int {
		return cmp.Or(cmp.Compare(b.Document.Metadata.Priority, a.Document.Metadata.Priority), cmp.Compare(a.Pipeline, b.Pipeline))
	})
	for _, r := range sorted {
		if !r.Disabled && Selects(r.Document, attrs) {
			in.Pipelines = append(in.Pipelines, fleettemplates.Selected{Revision: fmt.Sprintf("%s@%d", r.Pipeline, r.Number), Document: r.Document})
		}
	}
	return in
}

// minor returns the first two parts of a version, 1.21 of v1.21.3.
func minor(version string) string {
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	return strings.Join(parts[:min(2, len(parts))], ".")
}

// Name is the name of the agent that f enrols.
func (f EnrolFacts) Name() string {
	if f.Kind == Cluster {
		return f.ClusterName
	}
	return f.Hostname
}

// Entity is the reference of the agent id with that kind and name.
func (k Kind) Entity(id, name string) entity.Ref {
	r, _ := entity.New(entity.Host, "agent", id)
	if k == Cluster {
		r, _ = entity.New(entity.Cluster, name)
	}
	return r
}

// Check refuses, with ErrInvalid, facts that no provider keeps. An empty name or machine id of a
// host is none of them.
func (f EnrolFacts) Check() error {
	switch {
	case f.Kind != Host && f.Kind != Cluster:
		return fmt.Errorf("%w: the kind %q", ErrInvalid, f.Kind)
	case f.Kind == Cluster && f.ClusterName == "":
		return fmt.Errorf("%w: a cluster with no name", ErrInvalid)
	case f.PodCount < 0 || len(f.Attributes) > MaxAttributes:
		return fmt.Errorf("%w: %d pods, %d attributes", ErrInvalid, f.PodCount, len(f.Attributes))
	}
	texts := []string{f.Hostname, f.MachineID, f.OS, f.Arch, f.Distro, f.Kernel, f.ClusterName, f.Address, f.Token}
	for name, value := range f.Attributes {
		if name == "" || ofAgent(name) {
			return fmt.Errorf("%w: the attribute %q is no name, or one that the agent reports", ErrInvalid, name)
		}
		texts = append(texts, name, value)
	}
	for _, s := range texts {
		if Text(s) != s {
			return fmt.Errorf("%w: %.40q is no text of at most %d bytes", ErrInvalid, s, MaxText)
		}
	}
	return nil
}

// Text cuts what an agent sent to what every store and every reader takes: UTF-8 with no control
// character, of at most MaxText bytes. The end of a line becomes a space.
func Text(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case r == utf8.RuneError || unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
	if len(s) > MaxText {
		s = strings.ToValidUTF8(s[:MaxText], "")
	}
	return s
}

// ofAgent reports whether name is one of the facts that the agent knows of itself.
func ofAgent(name string) bool {
	return strings.HasPrefix(name, "host.") || strings.HasPrefix(name, "collector.")
}

// Reported returns the attributes that an agent reports of itself as Text, the first MaxAttributes
// of them by name with its own facts before all others, on which its composition rests, and those with
// no name left out.
func Reported(attrs map[string]string) map[string]string {
	out := map[string]string{}
	names := slices.Sorted(maps.Keys(attrs))
	for _, name := range append(slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !ofAgent(n) }), slices.DeleteFunc(names, ofAgent)...) {
		if k := Text(name); k != "" && len(out) < MaxAttributes {
			out[k] = Text(attrs[name])
		}
	}
	return out
}
