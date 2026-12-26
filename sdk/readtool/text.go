// SPDX-License-Identifier: Apache-2.0

package readtool

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Time writes t in UTC, to the millisecond where it has one.
func Time(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.999Z07:00") }

// plainName is a name that the two dialects take without quotes.
var plainName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

// Labels writes a label set as a selector of the two dialects, sorted, with the name of a series before
// it. A program chose the names as it did the values, and a name of any text goes in quotes, that of the series
// inside the braces, as the dialect of the metrics has it: none writes a line that looks like one of the tool.
func Labels(l map[string]string) string {
	const series = "__name__"
	name := l[series]
	var parts []string
	if name != "" && !plainName.MatchString(name) {
		name, parts = "", append(parts, strconv.Quote(name))
	}
	for _, k := range slices.Sorted(maps.Keys(l)) {
		if k == series {
			continue
		}
		v := strconv.Quote(l[k])
		if !plainName.MatchString(k) {
			k = strconv.Quote(k)
		}
		parts = append(parts, k+"="+v)
	}
	return name + "{" + strings.Join(parts, ", ") + "}"
}

// OneLine writes s with its line ends and other controls escaped, cut to most bytes, and says whether
// it was.
func OneLine(s string, most int) (line string, cut bool) {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) > most {
		for !utf8.RuneStart(s[most]) {
			most--
		}
		s, cut = s[:most], true
	}
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
		var b strings.Builder
		for _, r := range s {
			if unicode.IsControl(r) && r != '\t' {
				q := strconv.QuoteRune(r)
				b.WriteString(q[1 : len(q)-1])
			} else {
				b.WriteRune(r)
			}
		}
		s = b.String()
	}
	if cut {
		s += "..."
	}
	return s, cut
}

// Link is the template of a link to a page for a person, "" for none. In it {operation}, {query},
// {from} and {to} stand for those of a call, the times in milliseconds of the Unix clock.
type Link string

var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

// Check refuses a template that makes no link.
func (l Link) Check() error {
	bad := ""
	u, err := url.Parse(placeholder.ReplaceAllStringFunc(string(l), func(p string) string {
		if !slices.Contains([]string{"{operation}", "{query}", "{from}", "{to}"}, p) {
			bad = p
		}
		return "x"
	}))
	switch {
	case l == "":
	case bad != "":
		return fmt.Errorf("linkTemplate has the placeholder %s, which is none of {operation}, {query}, {from} and {to}", bad)
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil:
		return errors.New("linkTemplate must be an http or https URL with a host and no user")
	}
	return nil
}

func (l Link) of(c *Call, query string) string {
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return strconv.FormatInt(t.UnixMilli(), 10)
	}
	return strings.NewReplacer("{operation}", c.Operation, "{query}", url.QueryEscape(query), "{from}", at(c.From), "{to}", at(c.To)).Replace(string(l))
}
