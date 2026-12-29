// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

const (
	form      = 1 // of the file
	maxFile   = 8 << 10
	maxRounds = 3
	maxSpoilt = 1_000
	alert     = "alert"   // the answer that names what alerts
	unknown   = "unknown" // the answer that names no cause
	harness   = "aiops/harness-native"
	version   = `((?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2})`
)

// file is what a user shares (ADR-070 decision 10). Each text is of a closed list or a strict form.
type file struct {
	Version int    `json:"version"`
	Shared  string `json:"shared"` // the day, UTC
	source
	Model       model `json:"model"`
	NotMeasured int   `json:"notMeasured"` // void, no alert, or not Measured
	Runs        []run `json:"runs"`        // by case
}

// source is what was measured, and with what.
type source struct {
	Commit  string `json:"commit"`
	Digest  string `json:"digest"`
	CaseSet string `json:"caseSet"`
	Grader  string `json:"grader"`
}

type model struct {
	Name         string `json:"name"`
	Server       string `json:"server"` // hosted or own
	Quantisation string `json:"quantisation,omitempty"`
	Thinking     string `json:"thinking,omitempty"`
	// What the site was told of it: what a request may hold, and how it asks for the answer.
	ContextTokens int    `json:"contextTokens"`
	AnswerTokens  int    `json:"answerTokens"`
	AnswerFormat  string `json:"answerFormat"`
	ExtraFields   bool   `json:"extraFields"` // what they are may be private
}

type run struct {
	Case      string       `json:"case"`
	Outcome   eval.Outcome `json:"outcome"`
	Ended     bool         `json:"ended"` // stopped by nothing but itself, so not where it went round in circles
	ToolCalls int          `json:"toolCalls"`
	TokensIn  int          `json:"tokensIn"`
	TokensOut int          `json:"tokensOut"`
}

// release is what the results of a version are held against, whatever main changes later.
type release struct {
	source
	Cases map[string]string `json:"cases"` // the answer that is right and reads nothing: alert, unknown or ""
}

// edition is one version with what was shared of it.
type edition struct {
	version string
	release release
	files   []file
}

var (
	productForm = regexp.MustCompile(`^[0-9a-f]{40} sha256:[0-9a-f]{64}$`)
	versionForm = regexp.MustCompile(`^` + version + `$`)
	pathForm    = regexp.MustCompile(`^(?:releases/` + version + `|results/` + version + `/[a-z0-9][a-z0-9.-]{0,95})\.json$`)
)

func encode(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return append(b, '\n'), err
}

// decode takes the bytes that encode writes and no others, but for the space around. The package json
// reads a key in capitals too and takes the last of two equal ones, so it alone would let both through.
func decode[T any](b []byte) (v T, err error) {
	if json.Unmarshal(b, &v) != nil {
		return v, errors.New("no JSON of this form")
	}
	again, err := encode(v)
	if err != nil || !bytes.Equal(bytes.TrimSpace(b), bytes.TrimSpace(again)) {
		return v, errors.New("not byte for byte what the command writes: take its whole output as it is")
	}
	return v, nil
}

func refuse(broken bool, why string) error {
	if broken {
		return errors.New(why)
	}
	return nil
}

// check holds the content to the version that it is of, for share and for CI alike (ADR-070 decision 13).
// An error quotes nothing of f.
func (f file) check(r release) error {
	n, most := map[string]int{}, 0
	for i, x := range f.Runs {
		_, asked := r.Cases[x.Case]
		if err := cmp.Or(
			refuse(!asked || i > 0 && x.Case < f.Runs[i-1].Case, "the runs are not of the cases of the board, in the order of their names"),
			refuse(!x.Outcome.Rated(), "a run has an outcome that is in no rate"),
			refuse(min(x.ToolCalls, x.TokensIn, x.TokensOut) < 0 || x.ToolCalls > 1_000 || max(x.TokensIn, x.TokensOut) > 10_000_000, "a run has a number that is out of its range"),
		); err != nil {
			return err
		}
		n[x.Case]++
		most = max(most, n[x.Case])
	}
	var short error
	for _, id := range slices.Sorted(maps.Keys(r.Cases)) {
		if n[id] < most {
			short = cmp.Or(short, fmt.Errorf("%s was measured %d times and another case %d: run it again", id, n[id], most))
		}
	}
	day, err := time.Parse(time.DateOnly, f.Shared)
	return cmp.Or(
		refuse(f.Version != form, "the version of the form is another one"),
		refuse(err != nil || day.Format(time.DateOnly) != f.Shared, "shared is no day"),
		refuse(f.source != r.source, "the commit, digest, case set or grader is not that of the release"),
		eval.Model{Unpinned: true, Repository: f.Model.Name, Server: f.Model.Server, Quantisation: f.Model.Quantisation, Thinking: f.Model.Thinking,
			ContextTokens: f.Model.ContextTokens, AnswerTokens: f.Model.AnswerTokens, AnswerFormat: f.Model.AnswerFormat, ExtraFields: f.Model.ExtraFields}.Check(),
		refuse(most == 0, "no case was measured: run it again"),
		refuse(most > maxRounds, "a case was measured too often"),
		short,
		refuse(f.NotMeasured < 0 || f.NotMeasured > maxSpoilt, "the runs that were not measured are fewer than none or more than 1000"),
	)
}

// read reads the releases and the results below dir, the newest version first. An error quotes the name
// of a file and nothing else of it.
func read(dir string) ([]edition, error) {
	open := map[string]edition{}
	// A walk goes by the order of the names, so the releases come before the results.
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, name) // both begin with dir
		if err != nil || d.IsDir() || !strings.HasPrefix(rel, "releases") && !strings.HasPrefix(rel, "results") {
			return err
		}
		if err = take(open, name, filepath.ToSlash(rel), d); err != nil {
			err = fmt.Errorf("%q: %w", name, err)
		}
		return err
	})
	newest := func(a, b edition) int { return semver.Compare("v"+b.version, "v"+a.version) }
	return slices.SortedFunc(maps.Values(open), newest), err
}

// take adds one file to its version. A link or a large file is refused before it is opened.
func take(open map[string]edition, name, rel string, d fs.DirEntry) error {
	at := pathForm.FindStringSubmatch(rel)
	i, err := d.Info() // of the entry itself, and not of what a link points to
	if err != nil || at == nil || !d.Type().IsRegular() || i.Size() > maxFile {
		return errors.New("no plain file of 8 KiB or less with a name of the board")
	}
	b, bad := os.ReadFile(name)
	if at[1] != "" {
		r, err := decode[release](b)
		open[at[1]] = edition{version: at[1], release: r}
		return cmp.Or(bad, err)
	}
	e, ok := open[at[2]]
	f, err := decode[file](b)
	e.files = append(e.files, f)
	open[at[2]] = e
	return cmp.Or(bad, refuse(!ok, "the version is not open"), err, f.check(e.release))
}

func releaseOf(set *eval.Set, commit, digest string) (release, error) {
	r := release{source{commit, digest, set.Hash, eval.GraderVersion}, map[string]string{}}
	for id, c := range set.Cases {
		if slices.Contains(c.Tags, eval.Short) {
			r.Cases[id] = ""
			if set.Truth[id].Echoed() {
				r.Cases[id] = alert
			} else if eval.Grade(set.Truth[id], &eval.Answer{Kind: unknown}) == eval.Right {
				r.Cases[id] = unknown
			}
		}
	}
	return r, cmp.Or(
		refuse(!productForm.MatchString(commit+" "+digest), "the product has no full commit, or no digest sha256:<hex>"),
		refuse(len(r.Cases) == 0, "no case has the tag "+eval.Short),
	)
}
