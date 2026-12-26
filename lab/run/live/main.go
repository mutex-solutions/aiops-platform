// SPDX-License-Identifier: Apache-2.0

// Command live is the runner of evaluation tier V1 (ADR-027 decisions 3, 4, 7, 10 and 33): it breaks the
// estate of the lab one case at a time, waits for what the product as shipped makes of it, puts the estate
// right and writes what the grader reads. It opens no truth file and calls no route that writes.
//
//	live run <settings> <reading> >records.jsonl   every case three times in each arm, one record to a line
//	live check <settings>                          the check before a reading alone
//	live try <settings> <arm> <case>...            the cases once, for whoever writes one
//
// lab/README.md says what a reading needs.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// lab is the directory of the lab as aiopsctl eval starts the runner, which is in that of eval.yaml.
const lab = "../.."

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, lab, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "live:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, lab string, args []string, out, log io.Writer) error {
	if len(args) < 2 || !(args[0] == "run" && len(args) == 3 || args[0] == "check" && len(args) == 2 || args[0] == "try" && len(args) > 3) {
		return errors.New("usage: live run <settings> <reading> | live check <settings> | live try <settings> <arm> <case>...")
	}
	cases, err := eval.Cases(os.DirFS(lab))
	if err != nil {
		return err
	}
	set, err := read(args[1])
	if err != nil {
		return err
	}
	at, err := set.site()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	r := &reading{settings: set, site: at, estate: &estate{cluster: set.Cluster, host: set.Host, cases: lab + "/eval/cases", log: log}, cases: cases, log: log,
		emit: func(rec eval.Record) error { return enc.Encode(rec) }}
	switch args[0] {
	case "check":
		return r.before(ctx)
	case "try":
		r.name = "try"
		i := slices.IndexFunc(set.Arms, func(a arm) bool { return a.Name == args[2] })
		if i < 0 {
			return fmt.Errorf("there is no arm %q", args[2])
		}
		for _, id := range args[3:] {
			if _, ok := cases[id]; !ok {
				return fmt.Errorf("there is no case %q", id)
			}
		}
		return r.arm(ctx, set.Arms[i], args[3:], 1)
	}
	r.name = args[2]
	return r.all(ctx)
}
