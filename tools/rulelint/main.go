// SPDX-License-Identifier: Apache-2.0

// Command rulelint checks the alert rules of aiops-stack against ADR-026, on every commit (its
// decision 8):
//
//	go run ./tools/rulelint [-promtool file] [-was file] [-write] <root>
//
// It reads the rule files of dist/bundles/aiops-stack/rules and its own data: ids.txt, the ids that
// were ever shipped; cases, one file for each group in the test format of Prometheus, and one for the
// rules of a pack of contrib/, which the checker alone reads; and series, the names that a host and a
// cluster ship. Without -promtool it checks what the files say:
//
//   - the group, the labels and the annotations of each rule, and its source against the upstream
//     register and NOTICE;
//   - its id, entity and signal_type against ids.txt, and ids.txt against the version that -was
//     names, so that no id leaves the list;
//   - that a case fires each rule and expects exactly the labels of its entity, and that one keeps it
//     quiet;
//   - that each series that a rule reads, in its expression or a text, is shipped by its entity.
//
// -promtool names the checker of the pinned Prometheus, unmodified, which then parses each
// expression and runs the cases. So what an alert has for labels is seen on a fired alert, and no
// parser of the query language is in this module. -write puts the digest of each file into the
// annotation rule_digest of its rules and of its cases, and ends.
package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	rulesDir = "dist/bundles/aiops-stack/rules"
	data     = "tools/rulelint"
	register = "tools/upstream-components.yaml"
)

// identity holds the labels that name an entity of each kind (ADR-026 decision 2), and shipped the
// file of series that holds the names of its series.
var (
	identity = map[string][]string{
		"workload": {"cluster", "namespace", "workload_kind", "workload"},
		"node":     {"cluster", "node"},
		"host":     {"fleet_collector_id"},
	}
	shipped     = map[string]string{"workload": "cluster.txt", "node": "cluster.txt", "host": "host.txt"}
	signalTypes = []string{"down", "degraded", "failing", "saturated", "faulty"} // decision 3
)

type ruleFile struct {
	Groups []struct {
		Name  string
		Rules []rule
	}
}

type rule struct {
	Alert, Expr, For    string
	Labels, Annotations map[string]string
}

// caseFile is what the lint reads of a file in the test format of Prometheus.
type caseFile struct {
	RuleFiles []string `yaml:"rule_files"`
	Tests     []struct {
		Name   string
		Input  []struct{ Series string } `yaml:"input_series"`
		Alerts []struct {
			Alertname string
			Exp       []struct {
				Labels map[string]string `yaml:"exp_labels"`
			} `yaml:"exp_alerts"`
		} `yaml:"alert_rule_test"`
	}
}

func main() {
	promtool := flag.String("promtool", "", "the checker of the pinned Prometheus, which parses the expressions and runs the cases")
	was := flag.String("was", "", "the ids.txt of the commit before, no id of which may be gone")
	write := flag.Bool("write", false, "write the digest of each rule file into its rules and its cases, and end")
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *promtool, *was, *write, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "rulelint:", err)
		os.Exit(1)
	}
}

func run(root, promtool, was string, write bool, out io.Writer) error {
	if write {
		return stamp(root)
	}
	var before []byte
	if was != "" {
		var err error
		if before, err = os.ReadFile(was); err != nil {
			return err
		}
	}
	found, err := lint(root, before)
	if err != nil {
		return err
	}
	if len(found) > 0 {
		return errors.New("\n" + strings.Join(found, "\n"))
	}
	if promtool == "" {
		fmt.Fprintln(out, "rulelint: the files hold to ADR-026; without -promtool no expression was parsed and no case ran")
		return nil
	}
	files, err := ruleFiles(root)
	if err != nil {
		return err
	}
	cases, err := filepath.Glob(filepath.Join(root, data, "cases", "*.yaml"))
	if err != nil {
		return err
	}
	for _, args := range [][]string{append([]string{"check", "rules", "--lint=all", "--lint-fatal"}, files...), append([]string{"test", "rules", "--diff"}, cases...)} {
		cmd := exec.Command(promtool, args...)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("promtool %s %s: %w", args[0], args[1], err)
		}
	}
	return nil
}

func ruleFiles(root string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(root, rulesDir, "*.yaml"))
	if err == nil && len(files) == 0 {
		err = fmt.Errorf("no rule file in %s", rulesDir)
	}
	return files, err
}

var digestLine = regexp.MustCompile(`(?m)^( *rule_digest: )(.*)$`)

// digest is that of a rule file, the digests in it left out.
func digest(file []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(digestLine.ReplaceAll(file, []byte("${1}"))))
}

func stamp(root string) error {
	files, err := ruleFiles(root)
	if err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		sum := []byte("${1}" + digest(b))
		c := filepath.Join(root, data, "cases", filepath.Base(f))
		cases, err := os.ReadFile(c)
		if err != nil {
			return err
		}
		if err := errors.Join(os.WriteFile(f, digestLine.ReplaceAll(b, sum), 0o644), os.WriteFile(c, digestLine.ReplaceAll(cases, sum), 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// id is a line of ids.txt.
type id struct {
	entity, signal string
	retired        bool
}

func readIDs(b []byte) (map[string]id, error) {
	ids := map[string]id{}
	for line := range strings.Lines(string(b)) {
		w := strings.Fields(line)
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		if len(w) != 3 && (len(w) != 4 || w[3] != "retired") {
			return nil, fmt.Errorf("ids.txt: %q is no id, entity and signal_type", strings.TrimSpace(line))
		}
		if _, twice := ids[w[0]]; twice {
			return nil, fmt.Errorf("ids.txt: %s is there twice", w[0])
		}
		ids[w[0]] = id{entity: w[1], signal: w[2], retired: len(w) == 4}
	}
	return ids, nil
}

// linter collects what it finds.
type linter struct {
	root     string
	found    []string
	ids      map[string]id
	series   map[string][]*regexp.Regexp // by the file of series
	upstream map[string]upstream
	notice   string
}

type upstream struct{ ID, Pin, Licence, Verdict string }

func (l *linter) add(format string, args ...any) {
	l.found = append(l.found, fmt.Sprintf(format, args...))
}

// lint returns what the files hold against ADR-026, with before as the ids.txt of the commit before,
// or nil. An error is a file that it cannot read.
func lint(root string, before []byte) ([]string, error) {
	l := &linter{root: root, series: map[string][]*regexp.Regexp{}, upstream: map[string]upstream{}}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			l.add("%v", err)
		}
		return b
	}
	var err error
	if l.ids, err = readIDs(read(data + "/ids.txt")); err != nil {
		return nil, err
	}
	old, err := readIDs(before)
	if err != nil {
		return nil, fmt.Errorf("before: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(old)) {
		now, is := l.ids[name]
		if was := old[name]; !is || now.entity != was.entity || now.signal != was.signal || was.retired && !now.retired {
			l.add("ids.txt: %s was shipped as %s, %s, and is changed or gone; an id stays, and a rule that is no more is retired", name, was.entity, was.signal)
		}
	}
	for _, name := range shipped {
		if l.series[name] != nil {
			continue
		}
		for line := range strings.Lines(string(read(data + "/series/" + name))) {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
				p, err := regexp.Compile("^(?:" + line + ")$")
				if err != nil {
					return nil, fmt.Errorf("series/%s: %w", name, err)
				}
				l.series[name] = append(l.series[name], p)
			}
		}
	}
	var reg struct{ Entries []upstream }
	if err := yaml.Unmarshal(read(register), &reg); err != nil {
		return nil, err
	}
	for _, u := range reg.Entries {
		l.upstream[u.ID] = u
	}
	l.notice = string(read("NOTICE"))

	files, err := ruleFiles(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{} // each rule_id and each alert name
	for _, f := range files {
		if err := l.file(f, seen); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(l.ids)) {
		if l.ids[name].retired == seen[name] {
			l.add("ids.txt: %s has a rule: %t, retired: %t", name, seen[name], l.ids[name].retired)
		}
	}
	return l.found, nil
}

func strict(b []byte, into any) error {
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	return d.Decode(into)
}

func (l *linter) file(path string, seen map[string]bool) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var f ruleFile
	base := filepath.Base(path)
	if err := strict(b, &f); err != nil {
		l.add("%s: %v", base, err)
		return nil
	}
	name := strings.TrimSuffix(base, ".yaml")
	if len(f.Groups) != 1 || f.Groups[0].Name != name {
		l.add("%s: a file holds one group, of its name", base)
		return nil
	}
	cb, err := os.ReadFile(filepath.Join(l.root, data, "cases", base))
	if err != nil {
		l.add("%s has no cases: %v", base, err)
		return nil
	}
	var c caseFile
	if err := yaml.Unmarshal(cb, &c); err != nil {
		l.add("cases/%s: %v", base, err)
		return nil
	}
	if want := []string{"../../../" + rulesDir + "/" + base}; !slices.Equal(c.RuleFiles, want) {
		l.add("cases/%s: it runs %q and not %q", base, c.RuleFiles, want)
	}
	header, _, _ := strings.Cut(string(b), "\ngroups:")
	for _, r := range f.Groups[0].Rules {
		l.rule(r, name, digest(b), header, seen)
		l.cases(r, c)
	}
	return nil
}

var (
	source      = regexp.MustCompile(`^(\S+) (\S+) (\S+) \w+(?:, \w+)*, changed$`)
	annotations = []string{"description", "rule_digest", "source", "summary"} // decision 6, but for worst
)

func (l *linter) rule(r rule, group, sum, header string, seen map[string]bool) {
	rid := r.Labels["rule_id"]
	add := func(format string, args ...any) { l.add("%s: %s: %s", group, r.Alert, fmt.Sprintf(format, args...)) }
	if r.Alert == "" || r.Expr == "" || r.For == "" {
		add("a rule here is an alert with an expression and a time that it holds for")
	}
	if seen[rid] || seen[r.Alert] {
		add("its rule_id %s or its name is there twice", rid)
	}
	seen[rid], seen[r.Alert] = true, true

	severity := "warning"
	if r.Labels["signal_type"] == "down" {
		severity = "critical"
	}
	want := map[string]string{"rule_id": rid, "rule_pack": group, "signal_type": r.Labels["signal_type"], "severity": severity}
	if rid == "" || !maps.Equal(r.Labels, want) {
		add("its labels are %v, want %v and no other", r.Labels, want)
	}
	if !slices.Contains(signalTypes, r.Labels["signal_type"]) {
		add("its signal_type %q is none of %v", r.Labels["signal_type"], signalTypes)
	}
	is, listed := l.ids[rid]
	switch {
	case !listed:
		add("its rule_id %q is not in ids.txt", rid)
	case identity[is.entity] == nil:
		add("ids.txt gives it the entity %q", is.entity)
	case is.signal != r.Labels["signal_type"]:
		add("its signal_type is %s and was shipped as %s; that would be a new rule", r.Labels["signal_type"], is.signal)
	}

	keys := slices.DeleteFunc(slices.Sorted(maps.Keys(r.Annotations)), func(k string) bool { return k == "worst" })
	if !slices.Equal(keys, annotations) {
		add("its annotations are %v, want %v, and worst where it takes the worst of several", keys, annotations)
	}
	for k, v := range r.Annotations {
		if v == "" || strings.Contains(v, "://") {
			add("its annotation %s is empty or has a link", k)
		}
	}
	if r.Annotations["rule_digest"] != sum {
		add("its rule_digest is not that of the file; run go run ./tools/rulelint -write .")
	}
	if s := r.Annotations["source"]; s != "ours" {
		m := source.FindStringSubmatch(s)
		switch {
		case m == nil:
			add(`its source %q is neither "ours" nor "<register id> <version> <licence> <rules>, changed"`, s)
		case l.upstream[m[1]] != upstream{ID: m[1], Pin: m[2], Licence: m[3], Verdict: l.upstream[m[1]].Verdict}:
			add("its source %s %s %s is no entry of the register", m[1], m[2], m[3])
		case !strings.HasPrefix(l.upstream[m[1]].Verdict, "ok"):
			add("the register has the verdict %s for its source %s", l.upstream[m[1]].Verdict, m[1])
		case !strings.Contains(header, m[1]+" "+m[2]) || !strings.Contains(header, "changed"):
			add("the head of the file does not say that it starts from %s %s and was changed", m[1], m[2])
		case !strings.Contains(l.notice, m[1]+" "+m[2]):
			add("NOTICE holds no text of %s %s", m[1], m[2])
		}
	}
	if listed && identity[is.entity] != nil {
		for _, name := range reads(r) {
			if !slices.ContainsFunc(l.series[shipped[is.entity]], func(p *regexp.Regexp) bool { return p.MatchString(name) }) {
				add("it reads %s, which series/%s does not hold: a %s does not ship it", name, shipped[is.entity], is.entity)
			}
		}
	}
}

var (
	quoted     = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|'(?:[^'\\\\]|\\\\.)*'|`[^`]*`|(?m:#.*$)")
	notSeries  = regexp.MustCompile(`\{[^}]*\}|\[[^\]]*\]|\b(?:by|without|on|ignoring|group_left|group_right)\s*\([^)]*\)`)
	word       = regexp.MustCompile(`\b([a-zA-Z_:][\w:]*)(\s*\()?`)
	inTemplate = regexp.MustCompile(`([a-zA-Z_:][\w:]*)\{[^{]`)
	keywords   = []string{"and", "or", "unless", "bool", "offset", "by", "without", "on", "ignoring", "group_left", "group_right", "inf", "nan", "start", "end"}
)

// reads returns the names of the series that the rule r reads. An expression is taken without its
// strings, selectors, ranges and lists of labels, so what is left and is neither called nor a
// keyword is a series. A query in a text names a series before a selector.
// ponytail: names alone; a selector by __name__ is one "series" that no list holds, and so refused.
func reads(r rule) []string {
	names := map[string]bool{}
	if strings.Contains(r.Expr, "__name__") {
		names["__name__"] = true
	}
	for _, m := range word.FindAllStringSubmatch(notSeries.ReplaceAllString(quoted.ReplaceAllString(r.Expr, " "), " "), -1) {
		if m[2] == "" && !slices.Contains(keywords, strings.ToLower(m[1])) {
			names[m[1]] = true
		}
	}
	for _, text := range r.Annotations {
		for _, m := range inTemplate.FindAllStringSubmatch(text, -1) {
			names[m[1]] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// cases checks that the cases c fire the rule r with the labels of its entity, and keep it quiet on
// input that it reads.
func (l *linter) cases(r rule, c caseFile) {
	want := slices.Concat(identity[l.ids[r.Labels["rule_id"]].entity], slices.Collect(maps.Keys(r.Labels)))
	slices.Sort(want)
	names := reads(r)
	var fires, quiet bool
	for _, t := range c.Tests {
		read := slices.ContainsFunc(t.Input, func(s struct{ Series string }) bool {
			name, _, _ := strings.Cut(s.Series, "{")
			return slices.Contains(names, name)
		})
		for _, a := range t.Alerts {
			if a.Alertname != r.Alert {
				continue
			}
			quiet = quiet || len(a.Exp) == 0 && read
			for _, e := range a.Exp {
				fires = true
				if have := slices.Sorted(maps.Keys(e.Labels)); !slices.Equal(have, want) {
					l.add("cases: %s: %s has the labels %v, want %v", t.Name, r.Alert, have, want)
				}
			}
		}
	}
	if !fires {
		l.add("cases: no case fires %s", r.Alert)
	}
	if !quiet {
		l.add("cases: none keeps %s quiet on series that it reads", r.Alert)
	}
}
