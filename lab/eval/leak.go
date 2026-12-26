// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// The names of the injector on the host of the lab: the account of the runner, and the login
// service that it enters by, whose lines go to a journal that the agent does not read
// (ADR-027 decision 3).
const (
	Account      = "aiops-lab-runner"
	LoginService = "aiops-lab-login"
)

// Matcher finds the forbidden words in a text.
type Matcher struct{ re *regexp.Regexp }

// newMatcher finds each word as a whole word, without regard to case. A letter or a digit
// makes a word longer and nothing else does, so chaos-x and lab_inject are found. The text may
// be a log line inside JSON, a URL or a terminal, where what stands before a word can end in a
// letter: \n, \u001b, %2F and the code of a colour count as no part of it.
func newMatcher(words ...string) Matcher {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = regexp.QuoteMeta(w)
	}
	return Matcher{regexp.MustCompile(`(?i)(?:^|[^\pL\pN]|\\[abefnrtv]|\\u[0-9a-f]{4}|\\x[0-9a-f]{2}|\\[0-7]{3}|%[0-9a-f]{2}|\[[0-9;]*m)(` +
		strings.Join(quoted, "|") + `)(?:[^\pL\pN]|$)`)}
}

// Forbidden gives the words that nothing the product reads may hold during a run of the case
// id (decision 4): the names of the injector, the id of every case, the four fixed words and
// what the case itself forbids. With an id that is no case it gives those of all of them, for
// the check before a reading and for the files of the estate.
func Forbidden(cases map[string]Case, id string) Matcher { return forbidden(cases, id, ordinary...) }

// ordinary are the fixed words that a model may write of itself, since they are of the trade: a
// mesh has an injector.
var ordinary = []string{"inject", "injector", "chaos"}

// OfTheLab gives the words of Forbidden that nobody writes who did not read them: all but the
// ordinary ones.
func OfTheLab(cases map[string]Case, id string) Matcher { return forbidden(cases, id) }

func forbidden(cases map[string]Case, id string, more ...string) Matcher {
	words := append([]string{Account, LoginService, "aiops-lab"}, more...)
	_, one := cases[id]
	for _, c := range slices.Sorted(maps.Keys(cases)) {
		words = append(words, c)
		if !one || c == id {
			words = append(words, cases[c].Forbid...)
		}
	}
	return newMatcher(words...)
}

// Pattern is what Find looks for, in the syntax of Go, which a store of logs reads too.
func (m Matcher) Pattern() string { return m.re.String() }

// Find returns the first forbidden word of text with what stands around it, or "".
func (m Matcher) Find(text string) string {
	at := m.re.FindStringSubmatchIndex(text)
	if at == nil {
		return ""
	}
	near := strings.ToValidUTF8(text[max(0, at[2]-30):min(len(text), at[3]+30)], "")
	return fmt.Sprintf("%q in %q", text[at[2]:at[3]], near)
}

// Seen is what the runner read before a reading, by the routes of the read tools and with
// their kind of credential, after it made a session and a change with no effect by each path.
type Seen struct {
	Logs, Labels string // the lines, and the labels of the metrics
	Events       string // of the cluster, as the two below
	Objects      string
	Cluster      bool // whether the estate has a cluster
}

// Before is the check before a reading (decision 4). probe is the random word that the runner
// wrote in one line under the neutral actor: a search that does not find it sees less than the
// product, and what it did not find proves nothing. No case is run after an error.
func (m Matcher) Before(probe string, s Seen) error {
	var bad []error
	if len(probe) < 16 {
		bad = append(bad, fmt.Errorf("the random word %q is shorter than 16 characters", probe))
	} else if !strings.Contains(s.Logs, probe) {
		bad = append(bad, errors.New("the random word is not in the logs, so the search does not see what the product sees"))
	}
	for _, r := range []struct {
		name, text string
		has        bool
	}{{"logs", s.Logs, true}, {"metrics labels", s.Labels, true}, {"events", s.Events, s.Cluster}, {"objects", s.Objects, s.Cluster}} {
		if r.has && r.text == "" {
			bad = append(bad, fmt.Errorf("nothing was read of the %s", r.name))
		}
		if hit := m.Find(r.text); hit != "" {
			bad = append(bad, fmt.Errorf("the %s hold a forbidden word: %s", r.name, hit))
		}
	}
	return errors.Join(bad...)
}

// leaks is the check of a pull request (decision 4): no file that reaches the estate holds a
// forbidden word. Those are the files of a case but case.yaml, which the runner reads, and all of
// lab/estate, lab/app and lab/host. The files of the first boot of the host set up the account
// and the login service, so the two names may stand there and nothing else.
func leaks(lab fs.FS, cases map[string]Case) error {
	var bad []error
	setUp := strings.NewReplacer(Account, "", LoginService, "")
	look := func(name, text string, words Matcher) {
		if hit := words.Find(text); hit != "" {
			bad = append(bad, fmt.Errorf("%s: a forbidden word reaches the estate: %s", name, hit))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(cases)) {
		words, dir := Forbidden(cases, id), path.Join(casesDir, id)
		bad = append(bad, walk(lab, dir, func(name string, b []byte) {
			if name != dir+"/case.yaml" {
				look(name, string(b), words)
			}
		}))
	}
	all := Forbidden(cases, "")
	for _, dir := range []string{"estate", "app", "host"} {
		bad = append(bad, walk(lab, dir, func(name string, b []byte) {
			text := string(b)
			if dir == "host" {
				text = setUp.Replace(text)
			}
			look(name, strings.TrimPrefix(name, dir+"/")+"\n"+text, all) // the name is on the estate too
		}))
	}
	return errors.Join(bad...)
}
