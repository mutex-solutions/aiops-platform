// SPDX-License-Identifier: Apache-2.0

// Command board makes and checks what users share of a model that they tried, and its page (ADR-070).
//
//	board share <lab> <results.jsonl >file.json        the file to share
//	board open <lab> <version> <commit> <digest>       the record of a release, for its maintainer
//	board page <board>                                 checks every file and writes README.md
package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

func main() {
	if err := do(os.Args[1:], os.Stdin, os.Stdout, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "board:", err)
		os.Exit(1)
	}
}

// do writes to out only what is whole and checked.
func do(args []string, in io.Reader, out io.Writer, now time.Time) error {
	if len(args) == 2 && args[0] == "page" {
		all, err := read(args[1])
		name := args[1] + "/README.md"
		if err == nil {
			err = os.WriteFile(name+".new", []byte(page(all)), 0o644)
		}
		if err == nil {
			err = os.Rename(name+".new", name)
		}
		return err
	}
	open := len(args) == 5 && args[0] == "open" && versionForm.MatchString(args[2])
	if !open && (len(args) != 2 || args[0] != "share") {
		return errors.New("usage: board share <lab> | open <lab> <version, as 1.2.3> <commit> <digest> | page <board>")
	}
	set, err := eval.Load(os.DirFS(args[1]))
	if err != nil {
		return err
	}
	var v any
	if open {
		v, err = releaseOf(set, args[3], args[4])
	} else if rows, bad := eval.Read[eval.Result](in); bad == nil {
		v, err = share(set, rows, now)
	} else {
		err = bad
	}
	b, bad := encode(v)
	if err = cmp.Or(err, bad); err == nil {
		_, err = out.Write(b)
	}
	return err
}

// share takes from the rows what the form has, field by field, so that a new field of a result stays
// at home until somebody adds it here (ADR-070 decision 11).
func share(set *eval.Set, rows []eval.Result, now time.Time) (file, error) {
	if len(rows) == 0 {
		return file{}, errors.New("no row")
	}
	first := rows[0]
	r, err := releaseOf(set, first.Product.Commit, first.Product.Digest)
	if err != nil {
		return file{}, err
	}
	f := file{Version: form, Shared: now.UTC().Format(time.DateOnly), source: source{first.Product.Commit, first.Product.Digest, first.CaseSet, first.Grader}}
	m := first.Model
	f.Model = model{m.Repository, m.Server, m.Quantisation, m.Thinking, m.ContextTokens, m.AnswerTokens, m.AnswerFormat, m.ExtraFields}
	for _, x := range rows {
		_, asked := r.Cases[x.Case]
		if err := cmp.Or(
			refuse(x.Product != first.Product || x.Model != first.Model || x.CaseSet != first.CaseSet || x.Grader != first.Grader, "the rows are of two products, models, case sets or graders"),
			refuse(!x.Model.Unpinned, "the model is pinned, and the board takes a model that its user names"),
			refuse(x.Harness.ID != harness, "the harness is not "+harness),
			refuse(!asked, "a row is of a case without the tag "+eval.Short),
		); err != nil {
			return file{}, err
		}
		if !x.Measured() {
			f.NotMeasured++
			continue
		}
		f.Runs = append(f.Runs, run{x.Case, x.Outcome, x.StoppedBy == "done", x.Usage.ToolCalls, x.Usage.TokensIn, x.Usage.TokensOut})
	}
	slices.SortStableFunc(f.Runs, func(a, b run) int { return strings.Compare(a.Case, b.Case) })
	return f, f.check(r)
}
