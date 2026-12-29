// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"text/template"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// layout is the page. Its text says what no check shows (ADR-070 decision 16). What a user wrote stands in
// a code span, where nothing becomes a link or a mention, and the forms of both texts have no backtick.
//
//go:embed page.md.tmpl
var layout string

var pageOf = template.Must(template.New("page").Funcs(template.FuncMap{"rate": rate}).Parse(layout))

// row is a file with what the page counts of it.
type row struct {
	file
	N, Right, Through, Rounds int
	Hard, Found               int // the runs in which the alert is not the answer, and those of them that are right
	Low, High                 int // the places that it may have
	Calls, In, Out            int // medians
}

// apart says whether a of n runs is clearly above b of m, each of all the cases: the rates differ by
// sqrt(2/cases) or more, two standard errors where they are widest. The cases are the sample, whatever the
// rounds, since another round asks the same again (ADR-070 decision 17). In whole numbers nothing is rounded.
func apart(a, n, b, m, cases int) bool {
	d := a*m - b*n
	return d > 0 && d*d*cases >= 2*n*n*m*m
}

// places has the rows of one table in their order.
func places(e edition) []row {
	rows := make([]row, len(e.files))
	for i, f := range e.files {
		x := &rows[i]
		x.file, x.N, x.Rounds = f, len(f.Runs), len(f.Runs)/len(e.release.Cases)
		var calls, in, out []int
		for _, r := range f.Runs {
			right, hard := r.Outcome == eval.Right, e.release.Cases[r.Case] != alert
			x.Right += one(right)
			x.Hard += one(hard)
			x.Found += one(right && hard)
			x.Through += one(r.Ended && r.Outcome != eval.NoAnswer && r.Outcome != eval.Unread)
			calls, in, out = append(calls, r.ToolCalls), append(in, r.TokensIn), append(out, r.TokensOut)
		}
		x.Calls, x.In, x.Out = median(calls), median(in), median(out)
	}
	for i := range rows {
		x := &rows[i]
		x.Low, x.High = 1, len(rows)
		for _, y := range rows {
			x.Low += one(apart(y.Right, y.N, x.Right, x.N, len(e.release.Cases)))
			x.High -= one(apart(x.Right, x.N, y.Right, y.N, len(e.release.Cases)))
		}
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Or(a.Low-b.Low, a.High-b.High, strings.Compare(a.Model.Name, b.Model.Name), strings.Compare(a.Shared, b.Shared))
	})
	return rows
}

func one(yes bool) int {
	if yes {
		return 1
	}
	return 0
}

// median is of one number or more: check lets no file with no run through.
func median(all []int) int {
	slices.Sort(all)
	return (all[(len(all)-1)/2] + all[len(all)/2]) / 2
}

func rate(n, of int) string {
	return fmt.Sprintf("%d of %d (%.0f %%)", n, of, 100*float64(n)/float64(of))
}

func page(all []edition) string {
	var tables []map[string]any
	for _, e := range all {
		cases, right := len(e.release.Cases), map[string]int{}
		for _, answer := range e.release.Cases {
			right[answer]++
		}
		if len(e.files) > 0 {
			tables = append(tables, map[string]any{"Version": e.version, "Rows": places(e), "Cases": cases, "Alert": right[alert], "Unknown": right[unknown], "Hard": cases - right[alert]})
		}
	}
	var b strings.Builder
	if err := pageOf.Execute(&b, tables); err != nil {
		panic(err) // the layout and what fills it are both ours
	}
	return b.String()
}
