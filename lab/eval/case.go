// SPDX-License-Identifier: Apache-2.0

// Package eval holds the case file with its lint, the leak rule, and the grader with the row
// that it writes (ADR-027 decisions 4, 7 and 8). Nothing of it ships: no package outside lab/
// imports it. It opens files through the fs.FS that a caller hands it, and has no other input:
// no model, no network and no clock.
package eval

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/sdk/entity"
)

// Case is eval/cases/<id>/case.yaml: how a fault is made, seen and healed. It never says what
// the right answer is, which is in Truth.
type Case struct {
	Version  int      `yaml:"version"`
	ID       string   `yaml:"id"` // the name of the directory
	Target   string   `yaml:"target"`
	Tags     []string `yaml:"tags"`
	Needs    []string `yaml:"needs"` // what the estate must have
	Path     string   `yaml:"path"`  // the path of injection of decision 3
	Inject   Script   `yaml:"inject"`
	TookHold Script   `yaml:"tookHold"` // exit 0 once the fault is there
	Heal     Script   `yaml:"heal"`
	Healed   Script   `yaml:"healed"` // exit 0 once the estate is as before
	Forbid   []string `yaml:"forbid"` // more words for the leak checks of this case
	// Settle is how long the runner waits for another incident of the fault after the last one, where
	// that takes longer than its own wait.
	Settle time.Duration `yaml:"settle"`
}

// Script is a file of the case directory and how long it may run.
type Script struct {
	Run     string        `yaml:"run"`
	Timeout time.Duration `yaml:"timeout"`
}

// Truth is eval/truth/<id>.yaml, which the grader alone opens.
type Truth struct {
	Version    int          `yaml:"version"`
	Case       string       `yaml:"case"`
	RootCause  string       `yaml:"rootCause"` // a reference, or none
	Accept     []entity.Ref `yaml:"accept"`    // a second right name of the same thing
	Rule       string       `yaml:"rule"`      // the rule_id that has to fire
	AlertsOn   entity.Ref   `yaml:"alertsOn"`  // what the alert of the rule names, where that is not the cause
	FirstAlert Window       `yaml:"firstAlert"`
	cause      entity.Ref   // RootCause parsed, the zero value for none
}

// Echoed reports whether an answer is right that reads nothing and names what alerts. Where there is no
// fault it is wrong, as every reference is.
func (t Truth) Echoed() bool { return t.RootCause != none && t.AlertsOn == entity.Ref{} }

// Window is a time after tookHold.
type Window struct {
	From time.Duration `yaml:"from"`
	To   time.Duration `yaml:"to"`
}

// Set is the case set with its truth. A Set exists only when the lint found nothing.
type Set struct {
	Cases map[string]Case
	Truth map[string]Truth
	// Hash is the SHA-256 over one line "<SHA-256 of the file>  <name>\n" for each file under
	// cases and truth, sorted by name, so sha256sum in lab/eval gives it too.
	Hash string
}

// Short is the tag of the cases that a user runs for the board (ADR-070 decision 2).
const Short = "short"

const (
	casesDir = "eval/cases"
	truthDir = "eval/truth"
	none     = "none"
	legA     = "leg-a"
)

var (
	idForm   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)+$`)
	tagForm  = regexp.MustCompile(`^[a-z0-9-]+$`)
	wordForm = regexp.MustCompile(`^[\pL\pN]([^\pC]*[\pL\pN])?$`)
	ruleForm = regexp.MustCompile(`^[^\s\pC]+$`)
	fileForm = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`) // a name that sha256sum writes as it is
	// asks is a script that asks the product, which would then grade itself (decision 7), or
	// would write a change record (decision 3).
	asks = newMatcher("aiopsctl")
	// causes are the kinds that an answer can name (ADR-030 decision 8).
	causes = []entity.Kind{entity.Service, entity.Workload, entity.Host, entity.Namespace, entity.Cluster}
)

// Cases reads the cases below the directory lab/ and opens no truth file, so it is what the
// runner calls.
func Cases(lab fs.FS) (map[string]Case, error) {
	var bad []error
	cases := map[string]Case{}
	dirs, err := entries(lab, casesDir)
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			bad = append(bad, fmt.Errorf("%s/%s: not a directory of a case", casesDir, d.Name()))
			continue
		}
		name := path.Join(casesDir, d.Name(), "case.yaml")
		var c Case
		if err := decode(lab, name, &c); err != nil {
			bad = append(bad, err)
			continue
		}
		if err := c.lint(lab, d.Name()); err != nil {
			bad = append(bad, fmt.Errorf("%s: %w", name, err))
			continue
		}
		cases[c.ID] = c
	}
	if err := errors.Join(bad...); err != nil {
		return nil, err
	}
	return cases, nil
}

// Load reads and lints everything below the directory lab/ that decides a reading: each case
// with its truth, and the files that reach the estate. A directory that is not there yet holds
// nothing.
func Load(lab fs.FS) (*Set, error) {
	cases, err := Cases(lab)
	if err != nil {
		return nil, err
	}
	s := &Set{Cases: cases, Truth: map[string]Truth{}}
	var bad []error
	add := func(format string, a ...any) { bad = append(bad, fmt.Errorf(format, a...)) }
	files, err := entries(lab, truthDir)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		name := path.Join(truthDir, f.Name())
		id, ok := strings.CutSuffix(f.Name(), ".yaml")
		if !ok || f.IsDir() {
			add("%s: not a truth file <case>.yaml", name)
			continue
		}
		c, ok := cases[id]
		if !ok {
			add("%s: a truth with no case", name)
			continue
		}
		var t Truth
		if err := decode(lab, name, &t); err != nil {
			bad = append(bad, err)
			continue
		}
		if err := t.lint(c); err != nil {
			add("%s: %w", name, err)
			continue
		}
		s.Truth[id] = t
	}
	demo := ""
	for _, id := range slices.Sorted(maps.Keys(cases)) {
		if t, ok := s.Truth[id]; ok {
			// What the truth names is on the estate, so every run would be void.
			if hit := Forbidden(cases, id).Find(fmt.Sprint(t.RootCause, " ", t.Accept, " ", t.Rule)); hit != "" {
				add("%s/%s.yaml: the estate would show a forbidden word: %s", truthDir, id, hit)
			}
		} else if !slices.ContainsFunc(files, func(f fs.DirEntry) bool { return f.Name() == id+".yaml" }) {
			add("%s/%s: a case with no truth", casesDir, id)
		}
		if slices.Contains(cases[id].Tags, legA) {
			if demo != "" {
				add("%s/%s: the tag %s is on %s too", casesDir, id, legA, demo)
			}
			demo = id
		}
	}
	sum := sha256.New()
	for _, dir := range []string{casesDir, truthDir} { // in the order of their names
		bad = append(bad, walk(lab, dir, func(name string, b []byte) {
			fmt.Fprintf(sum, "%x  %s\n", sha256.Sum256(b), strings.TrimPrefix(name, "eval/"))
		}))
	}
	s.Hash = fmt.Sprintf("%x", sum.Sum(nil))
	bad = append(bad, leaks(lab, cases))
	if err := errors.Join(bad...); err != nil {
		return nil, err
	}
	return s, nil
}

func (c Case) lint(lab fs.FS, dir string) error {
	var bad []error
	add := func(format string, a ...any) { bad = append(bad, fmt.Errorf(format, a...)) }
	if c.Version != 1 {
		add("version %d, want 1", c.Version)
	}
	if c.ID != dir {
		add("id %q is not the name of the directory", c.ID)
	}
	// Each id is a forbidden word, and one plain word is on ordinary lines.
	if len(c.ID) > 40 || !idForm.MatchString(c.ID) {
		add("id %q is not two or more words of [a-z0-9] joined by -, at most 40 characters", c.ID)
	}
	if !slices.Contains([]string{"workload", "host", none}, c.Target) {
		add("target %q is not workload, host or none", c.Target)
	}
	if !slices.Contains([]string{"git", "app", "host"}, c.Path) {
		add("path %q is not git, app or host", c.Path)
	}
	if len(c.Needs) == 0 {
		add("needs is empty: name cluster, host or both")
	}
	for i, n := range c.Needs {
		if n != "cluster" && n != "host" || slices.Contains(c.Needs[:i], n) {
			add("needs: %q is not cluster or host, once each", n)
		}
	}
	if (c.Target == "workload" || c.Path == "git" || c.Path == "app") && !slices.Contains(c.Needs, "cluster") {
		add("target %s by the path %s needs the cluster", c.Target, c.Path)
	}
	if c.Target == "host" && !slices.Contains(c.Needs, "host") {
		add("target host needs the host")
	}
	for i, t := range c.Tags {
		if !tagForm.MatchString(t) || slices.Contains(c.Tags[:i], t) {
			add("tags: %q is not one word of [a-z0-9-], once", t)
		}
	}
	if c.Settle < 0 || c.Settle.Hours() > 1 {
		add("settle: %s is not from 0s to 1h", c.Settle)
	}
	for _, w := range c.Forbid {
		if !wordForm.MatchString(w) {
			add("forbid: %q does not begin and end with a letter or a digit", w)
		}
	}
	for _, s := range []struct {
		key string
		Script
	}{{"inject", c.Inject}, {"tookHold", c.TookHold}, {"heal", c.Heal}, {"healed", c.Healed}} {
		if s.Timeout <= 0 {
			add("%s: the timeout is not above zero", s.key)
		}
		name := path.Join(casesDir, dir, s.Run)
		if !fs.ValidPath(s.Run) || s.Run == "." || s.Run == "case.yaml" {
			add("%s: %q is no script of the case directory", s.key, s.Run)
		} else if b, err := fs.ReadFile(lab, name); err != nil {
			add("%s: %w", s.key, err)
		} else if hit := asks.Find(string(b)); hit != "" {
			add("%s: %s asks the product: %s", s.key, s.Run, hit)
		}
	}
	return errors.Join(bad...)
}

func (t *Truth) lint(c Case) error {
	var bad []error
	add := func(format string, a ...any) { bad = append(bad, fmt.Errorf(format, a...)) }
	if t.Version != 1 {
		add("version %d, want 1", t.Version)
	}
	if t.Case != c.ID {
		add("case %q is not the name of the file", t.Case)
	}
	if (t.RootCause == none) != (c.Target == none) {
		add("rootCause %q for the target %s: none goes with none", t.RootCause, c.Target)
	}
	if t.RootCause == none {
		if len(t.Accept) > 0 {
			add("accept: a case with no cause accepts no reference")
		}
		if t.AlertsOn != (entity.Ref{}) {
			add("alertsOn: a case with no cause has none that alerts elsewhere")
		}
	} else {
		var err error
		if t.cause, err = entity.Parse(t.RootCause); err != nil {
			add("rootCause: %w", err)
		} else if (t.cause.Kind() == entity.Host) != (c.Target == "host") {
			add("rootCause %s is not of the target %s", t.cause, c.Target)
		}
		for _, r := range append([]entity.Ref{t.cause}, t.Accept...) {
			if err == nil && !slices.Contains(causes, r.Kind()) {
				add("%q: no answer names a reference of the kind %q", r, r.Kind())
			}
			if r == t.AlertsOn && r != (entity.Ref{}) {
				add("alertsOn %s is the cause, which goes without saying", r)
			}
		}
	}
	if !ruleForm.MatchString(t.Rule) {
		add("rule %q is no rule_id", t.Rule)
	}
	if t.FirstAlert.From < 0 || t.FirstAlert.To <= t.FirstAlert.From {
		add("firstAlert: from %s to %s is no window", t.FirstAlert.From, t.FirstAlert.To)
	}
	return errors.Join(bad...)
}

// entries lists dir, which may not be there yet.
func entries(lab fs.FS, dir string) ([]fs.DirEntry, error) {
	es, err := fs.ReadDir(lab, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return es, err
}

// walk calls fn with each file under dir, sorted by name.
func walk(lab fs.FS, dir string, fn func(name string, b []byte)) error {
	type file struct {
		name string
		b    []byte
	}
	var files []file
	err := fs.WalkDir(lab, dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() || !fileForm.MatchString(name) {
			return fmt.Errorf("%s: not a plain file with a name of [A-Za-z0-9._-]", name)
		}
		b, err := fs.ReadFile(lab, name)
		files = append(files, file{name, b})
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The order of a walk is by directory, and a/b.x then comes after a.x.
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.name, b.name) })
	for _, f := range files {
		fn(f.name, f.b)
	}
	return nil
}

// decode reads the one YAML document of the file and refuses a key that v does not have.
func decode(lab fs.FS, name string, v any) error {
	b, err := fs.ReadFile(lab, name)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := dec.Decode(new(yaml.Node)); err != io.EOF {
		return fmt.Errorf("%s: more than one YAML document", name)
	}
	return nil
}
