// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

const decisionsFile = "docs/architecture/00-decisions.md"

// place is a text that the name lint U1 reads (ADR-054 decisions 14 and 22). key is
// what the places of an item of exceptions and the directories of an entry are matched
// against: the repository path of a file, "ids" for an id, "schemas" for the
// configSchema of a row, or a documentation place such as "00 §2.1 row 9".
type place struct{ where, key, text string }

// lint returns one line per name of an entry that a place holds where neither the
// register nor its exceptions give it the place: U1, and U3 in a fake or a suite
// (decision 15).
func lint(r register, places []place) []string {
	var bad []string
	for _, p := range places {
		w := words(p.text)
		for _, e := range r.Entries {
			for _, n := range e.Names {
				if !holds(w, n) || permitted(r, e, n, p) {
					continue
				}
				check := "U1"
				if neutral(p.key) {
					check = "U3"
				}
				bad = append(bad, fmt.Sprintf("%s: %s: %q is a name of the register entry %s", p.where, check, n, e.ID))
			}
		}
	}
	return bad
}

// allowListSuffixPlace is the place of decision 9 that lets a token stand as the
// suffix of a row on the base provider allow-list that wraps it. The register names
// it as prose in the places of an item of exceptions; U1 reads it as the place of an
// id made from a row on the allow-list and of the suffix of that row's name.
const allowListSuffixPlace = "the suffix of a row on the allow-list that wraps it"

// permitted reports whether the name n of the entry e may stand at the place key: where
// an item of exceptions that lists n gives it the place (decision 9), or, outside an
// id, in the directories of e's plugins and importers (decision 17). An id carries a
// name only where an item gives it, or as the suffix of a plugin in e's plugins or of
// its bundle while e's mark is suffix-ok (decision 14; question Q8 (a), decision 24).
func permitted(r register, e entry, n string, p place) bool {
	key := p.key
	for _, x := range r.Exceptions {
		if !slices.Contains(x.Tokens, n) {
			continue
		}
		for _, s := range x.Places {
			if within(key, s) || s == allowListSuffixPlace && allowListSuffix(r, n, p.text) {
				return true
			}
		}
	}
	if key == "ids" || key == "schemas" || key == "commands" {
		return key == "ids" && e.Mark == "suffix-ok" && entrySuffix(e, n, p.text)
	}
	for _, p := range e.Plugins {
		if strings.HasPrefix(key, "plugins/"+path.Base(p)+"/") {
			return true
		}
	}
	// As in U2, only Python source under the SDK's configured tests tree
	// counts, not data files or modules shipped in the wheel.
	pyTest := strings.HasPrefix(key, "python/tests/") && strings.HasSuffix(key, ".py")
	return slices.ContainsFunc(e.Importers, func(i importer) bool {
		return strings.HasPrefix(key, i.Dir+"/") && (!i.Tests || strings.HasSuffix(key, "_test.go") || pyTest)
	})
}

// allowListSuffix reports whether text holds a row of the base provider allow-list
// whose name ends with the token n as a kebab-case suffix, so that n stands as the
// suffix of that allow-list row or of its plugin id.
func allowListSuffix(r register, n, text string) bool {
	for _, row := range r.BaseProviders {
		if row != n && !strings.HasSuffix(row, "-"+n) {
			continue
		}
		for from := 0; ; {
			i := strings.Index(text[from:], row)
			if i < 0 {
				break
			}
			i += from
			end := i + len(row)
			before := i == 0 || !isIDChar(text[i-1])
			after := end == len(text) || !isIDChar(text[end])
			if before && after {
				return true
			}
			from = i + 1
		}
	}
	return false
}

func isIDChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// entrySuffix reports whether id is the suffix of a plugin in e's plugins or of that
// plugin's bundle: its last path segment ends with -n (or is n).
func entrySuffix(e entry, n, id string) bool {
	base := id
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	if base != n && !strings.HasSuffix(base, "-"+n) {
		return false
	}
	for _, p := range e.Plugins {
		pb := p
		if i := strings.LastIndexByte(pb, '/'); i >= 0 {
			pb = pb[i+1:]
		}
		if base == pb {
			return true
		}
	}
	bb := e.Bundle
	if i := strings.LastIndexByte(bb, '/'); i >= 0 {
		bb = bb[i+1:]
	}
	return bb != "" && base == bb
}

// within reports whether the place key sits in the place s of an item of exceptions:
// "every place", a directory written with its trailing slash, or a place named as a
// key is, "ids" or a documentation place. Any other place of an item is prose that no
// check reads before its first case lands.
func within(key, s string) bool {
	return s == "every place" || key == s || strings.HasSuffix(s, "/") && strings.HasPrefix(key, s)
}

// neutral reports whether the repository path is in a fake or a suite of a definition,
// in sdk/testkit/sqlfake, or from the commit that creates it in python/, whose fake or
// conformance directory is read as one under sdk/def/ (decisions 15 and 37;
// 07-c4-plugin-sdk.md:28). Its other clause, no import of an entry's module there, is
// the import analyzer's: the rule on the definitions refuses any module outside the
// repository, and U2 any module whose entry does not list sdk/testkit. Its clause on
// cassettes is lintCassettes.
func neutral(key string) bool {
	seg := strings.Split(key, "/")
	sdk := strings.HasPrefix(key, "sdk/def/") || strings.HasPrefix(key, "python/")
	return sdk && (slices.Contains(seg, "fake") || slices.Contains(seg, "conformance")) ||
		strings.HasPrefix(key, "sdk/testkit/sqlfake/")
}

var wordRun = regexp.MustCompile(`[A-Za-z0-9]+`)

// words returns the words of text, lower-cased, twice: each run of letters and digits
// whole, and each split at its case changes and digits.
func words(text string) [2][]string {
	var w [2][]string
	for _, run := range wordRun.FindAllString(text, -1) {
		w[0] = append(w[0], strings.ToLower(run))
		for _, part := range splitCamel(run) {
			w[1] = append(w[1], strings.ToLower(part))
		}
	}
	return w
}

// holds reports whether w holds the name as a whole word, a kebab-case or snake-case
// segment or a camel-case part: its parts, split at "-", "." and "_", as consecutive
// words of one list.
func holds(w [2][]string, name string) bool {
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '.' || r == '_' })
	for _, seq := range w {
		for i := 0; i+len(parts) <= len(seq); i++ {
			if slices.Equal(seq[i:i+len(parts)], parts) {
				return true
			}
		}
	}
	return false
}

// splitCamel splits "riverQueue" into "river", "Queue", "HTTPServer" into "HTTP",
// "Server" and "Kafka3" into "Kafka", "3", as the vocabulary check of
// tools/kernelcheck does.
func splitCamel(s string) []string {
	r := []rune(s)
	var parts []string
	start := 0
	for i := 1; i < len(r); i++ {
		prev, cur := r[i-1], r[i]
		boundary := unicode.IsLower(prev) && unicode.IsUpper(cur) || unicode.IsDigit(prev) != unicode.IsDigit(cur) ||
			unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(r) && unicode.IsLower(r[i+1])
		if boundary {
			parts = append(parts, string(r[start:i]))
			start = i
		}
	}
	return append(parts, string(r[start:]))
}

// places returns what U1 reads at S2a (decisions 14 and 22) and, from the commit that
// creates it, python/ (decisions 37 and 44): every file and its path under sdk/, boot/,
// loader/ and python/, the SDK tree holding every definition, hook, fake and suite; the
// id and the configSchema of every plugin under plugins/, which at S2a are
// the rows of aiops-core and aiops-cli, the schema read as JSON, its property names,
// keywords and string values; each command path that a command row lists in
// fixtures/commands/paths.json (ADR-061 decision 5), read as an id is; the row ids and
// the golden dumps of the shipped profiles (shippedPlaces); the names that a deployment
// gives (deploymentPlaces); and the documentation places of 00-decisions.md.
func places(root string) ([]place, error) {
	var out []place
	for _, d := range []string{"sdk", "boot", "loader", "python"} {
		ls, err := lines(root, d)
		if err != nil {
			return nil, err
		}
		out = append(out, ls...)
	}
	manifests, _ := filepath.Glob(filepath.Join(root, "plugins", "*", "plugin.yaml"))
	for _, m := range manifests {
		b, err := os.ReadFile(m)
		if err != nil {
			return nil, err
		}
		var man struct {
			ID           string `yaml:"id"`
			ConfigSchema any    `yaml:"configSchema"`
		}
		if err := yaml.Unmarshal(b, &man); err != nil {
			return nil, fmt.Errorf("%s: %w", repoPath(root, m), err)
		}
		schema, err := json.Marshal(man.ConfigSchema)
		if err != nil {
			return nil, fmt.Errorf("%s: configSchema: %w", repoPath(root, m), err)
		}
		out = append(out, place{repoPath(root, m) + ": id", "ids", man.ID},
			place{repoPath(root, m) + ": configSchema", "schemas", string(schema)})
		// Each path that a command row registers, as its suite holds it (ADR-061
		// decision 5), is read as an id is.
		f := filepath.Join(filepath.Dir(m), "fixtures", "commands", "paths.json")
		b, err = os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var paths []struct{ Path string }
		if err == nil {
			err = json.Unmarshal(b, &paths)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", repoPath(root, f), err)
		}
		for _, p := range paths {
			out = append(out, place{repoPath(root, f) + ": " + p.Path, "commands", p.Path})
		}
	}
	shipped, err := shippedPlaces(root)
	if err != nil {
		return nil, err
	}
	doc, err := os.ReadFile(filepath.Join(root, decisionsFile))
	if err != nil {
		return nil, err
	}
	deployment, err := deploymentPlaces(root, string(doc))
	if err != nil {
		return nil, err
	}
	return slices.Concat(out, shipped, docPlaces(string(doc)), deployment), nil
}

// lines returns every file under the directory dir and its path, line by line.
func lines(root, dir string) (out []place, err error) {
	err = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel := repoPath(root, p)
		out = append(out, place{rel, rel, rel})
		if bytes.IndexByte(b, 0) >= 0 {
			return nil // a binary file is read by its path only
		}
		for i, l := range strings.Split(string(b), "\n") {
			out = append(out, place{fmt.Sprintf("%s:%d", rel, i+1), rel, l})
		}
		return nil
	})
	return out, err
}

// shippedPlaces returns, for each shipped profile dist/profiles/<p>/profile.yaml, the id
// of each row of each bundle under dist/bundles/ that it lists, those of a group among
// them, read as an id is, and
// each line of its golden dumps, cmd/*/testdata/<p>/*.golden, keyed by the dump's path
// (decision 14; 00-decisions.md:651; 08-profiles-roadmap-adrs.md:1266).
func shippedPlaces(root string) ([]place, error) {
	var out []place
	profiles, _ := filepath.Glob(filepath.Join(root, "dist", "profiles", "*", "profile.yaml"))
	for _, pf := range profiles {
		var prof struct{ Bundles []string }
		b, err := os.ReadFile(pf)
		if err == nil {
			err = yaml.Unmarshal(b, &prof)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", repoPath(root, pf), err)
		}
		for _, name := range prof.Bundles {
			f := "dist/bundles/" + name + "/bundle.yaml"
			var v any
			if err := readYAML(root, f, &v); err != nil {
				return nil, err
			}
			for _, r := range rowsOf(v) {
				out = append(out, place{f + ": row " + r.id, "ids", r.id})
			}
		}
		dumps, _ := filepath.Glob(filepath.Join(root, "cmd", "*", "testdata", filepath.Base(filepath.Dir(pf)), "*.golden"))
		for _, d := range dumps {
			b, err := os.ReadFile(d)
			if err != nil {
				return nil, err
			}
			rel := repoPath(root, d)
			for i, l := range strings.Split(string(b), "\n") {
				out = append(out, place{fmt.Sprintf("%s:%d", rel, i+1), rel, l})
			}
		}
	}
	return out, nil
}

func repoPath(root, p string) string {
	rel, _ := filepath.Rel(root, p)
	return filepath.ToSlash(rel)
}

var (
	afterDefault = regexp.MustCompile(`(?i)default:[^)]*`)
	stage        = regexp.MustCompile(`^\s+[0-9]+\. `)
)

// docPlaces returns the documentation places of decision 22 in 00-decisions.md: the
// Decision column of §2.1, without the text after "default:" up to the parenthesis
// that closes it; the classes of the credential table of §5.4; and the stages of §5.6.
// The Rationale column is not read.
func docPlaces(doc string) []place {
	var out []place
	sec := ""
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		if s, ok := strings.CutPrefix(l, "### "); ok {
			sec, _, _ = strings.Cut(s, " ")
		}
		cells := strings.Split(l, "|")
		row := strings.HasPrefix(l, "|") && !separator(l) && (i+1 == len(lines) || !separator(lines[i+1]))
		at := fmt.Sprintf("%s:%d", decisionsFile, i+1)
		switch {
		case sec == "2.1" && row && len(cells) > 3:
			key := "00 §2.1 row " + strings.TrimSpace(cells[1])
			out = append(out, place{at + " (" + key + ")", key, afterDefault.ReplaceAllString(cells[3], "")})
		case sec == "5.4" && row:
			out = append(out, place{at + " (00 §5.4)", "00 §5.4", cells[1]})
		case sec == "5.6" && stage.MatchString(l):
			out = append(out, place{at + " (00 §5.6)", "00 §5.6", l})
		}
	}
	return out
}

// separator reports whether l is the line under the header of a Markdown table.
func separator(l string) bool { return strings.HasPrefix(l, "|") && strings.Trim(l, "|-: ") == "" }
