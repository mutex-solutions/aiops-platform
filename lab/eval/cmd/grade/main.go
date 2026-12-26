// SPDX-License-Identifier: Apache-2.0

// Command grade is the grader of the lab, the program that eval.yaml names beside the runner
// (ADR-027 decision 1). It writes a row only when it can grade every record.
//
//	grade lint <lab>                              the lint, and the hash of the case set
//	grade run <lab> <records.jsonl >results.jsonl one row for each case-run
//	grade table <lab> <results.jsonl              the reading
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "grade:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || args[0] != "lint" && args[0] != "run" && args[0] != "table" {
		return errors.New("usage: grade lint <lab> | grade run <lab> | grade table <lab>")
	}
	set, err := eval.Load(os.DirFS(args[1]))
	if err != nil {
		return err
	}
	if len(set.Cases) == 0 {
		return fmt.Errorf("%s holds no case", args[1])
	}
	switch args[0] {
	case "lint":
		_, err = fmt.Fprintf(out, "%d cases, case set %s\n", len(set.Cases), set.Hash)
		return err
	case "table":
		rows, err := eval.Read[eval.Result](in)
		if err != nil {
			return err
		}
		text, err := eval.Table(set, rows)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, text)
		return err
	}
	records, err := eval.Read[eval.Record](in)
	if err != nil {
		return err
	}
	rows := make([]eval.Result, len(records))
	var bad []error
	for i, r := range records {
		rows[i], err = set.Row(r)
		bad = append(bad, err)
	}
	if err := errors.Join(bad...); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}
