// SPDX-License-Identifier: Apache-2.0

// Command replay is the runner of evaluation tier V0 (ADR-027 decisions 9 and 28): it runs the loop of
// the product on transcripts, with a replay in the place of the model, and writes what the grader
// reads. It asks no model, no network and no database.
//
//	replay run <transcripts> <reading> >records.jsonl  each transcript, one record to a line
//	replay record <transcripts>                        writes the requests of each cassette again
//
// A run whose loop sends another request than its cassette holds, or fewer, ends the program with an
// error: a change of the loop, of a row or of a text that a model reads shows there. Whoever means the
// change runs record, which keeps what the model answered and takes each request from the loop, and
// reads the difference.
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	harnessnative "github.com/mutex-solutions/aiops-platform/plugins/harness-native"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
	"github.com/mutex-solutions/aiops-platform/lab/run/collect"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
)

// arm is the one arm of a reading of tier V0.
const arm = "replay"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "replay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	switch {
	case len(args) == 3 && args[0] == "run":
		is, err := product(ctx)
		if err != nil {
			return err
		}
		records, err := reading(ctx, args[1], args[2], is)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		for _, r := range records {
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return nil
	case len(args) == 2 && args[0] == "record":
		return record(ctx, args[1])
	}
	return errors.New("usage: replay run <transcripts> <reading> | replay record <transcripts>")
}

// product is what is measured: this program, which holds the loop, and the commit of the checkout that
// it was built from.
func product(ctx context.Context) (eval.Product, error) {
	commit, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return eval.Product{}, fmt.Errorf("the commit of the checkout: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return eval.Product{}, err
	}
	f, err := os.Open(self)
	if err != nil {
		return eval.Product{}, err
	}
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return eval.Product{Commit: strings.TrimSpace(string(commit)), Digest: fmt.Sprintf("sha256:%x", sum.Sum(nil))}, err
}

// reading runs every transcript, and returns no record unless each one is a run that ended as its
// transcript has it.
func reading(ctx context.Context, dir, name string, of eval.Product) ([]eval.Record, error) {
	p, all, err := load(dir)
	if err != nil {
		return nil, err
	}
	var out []eval.Record
	var bad []error
	for _, t := range all {
		r := eval.Record{Run: eval.Run{Reading: name, Case: t.Case, Run: t.Run, Arm: arm, Product: of, Model: p.Model.weights()}, Agents: t.Agents, Signals: t.Signals}
		for _, a := range t.Alerts {
			r.Alerts = append(r.Alerts, eval.Alert{Rule: a.Rule, After: a.After.Seconds()})
		}
		if err := t.into(ctx, &r); err != nil {
			bad = append(bad, fmt.Errorf("%s: %w", filepath.Base(t.dir), err))
		}
		out = append(out, r)
	}
	return out, errors.Join(bad...)
}

// into plays the transcript and fills the record with the run.
func (t *transcript) into(ctx context.Context, r *eval.Record) error {
	c, err := t.tape()
	if err != nil {
		return err
	}
	for i, x := range c.Interactions { // the replay would answer whatever is asked with one that has no request
		if x.Completion == nil || x.Completion.Request == nil {
			return fmt.Errorf("line %d of the cassette holds no request: replay record writes it", i+2)
		}
	}
	run, steps, asked, offered, err := t.play(ctx, c)
	if err != nil {
		return err
	}
	if res := run.Result; res.StoppedBy == harnesses.Failed || res.StoppedBy == harnesses.Cancelled {
		return fmt.Errorf("the run ended as %s: %s", res.StoppedBy, res.Failure)
	}
	if len(asked) != len(c.Interactions) {
		return fmt.Errorf("the loop made %d requests, and the cassette holds %d", len(asked), len(c.Interactions))
	}
	return collect.Run{Record: run, Steps: steps, Tools: offered, Harness: harnessnative.ID, Alerting: t.alerting()}.Into(r)
}

// play runs the transcript on a site of its own, with the replay of c. The row reads a copy: its config
// is one of the product, which holds the name of no case (ADR-027 decision 4).
func (t *transcript) play(ctx context.Context, c *llmproviders.Cassette) (run *harnesses.Record, steps []*harnesses.Written, asked []request, offered []tools.ToolSpec, err error) {
	dir, err := os.MkdirTemp("", "replay-")
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	at := filepath.Join(dir, tapeFile)
	if err := write(at, c); err != nil {
		return nil, nil, nil, nil, err
	}
	s, err := newSite(ctx, t, at)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	run, steps, asked, offered, err = s.play(ctx, t)
	for i, r := range asked {
		if want := cmp.Or(t.Tier, llm.Standard); err == nil && r.tier != want {
			err = fmt.Errorf("the request %d goes to the tier %s, and the transcript has %s", i+1, r.tier, want)
		}
	}
	return run, steps, asked, offered, errors.Join(err, s.close(ctx))
}

func write(name string, c *llmproviders.Cassette) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	return errors.Join(c.Write(f), f.Close())
}

// record plays each transcript with the answers of its cassette in their order, whatever is asked, and
// writes the cassette with what was.
func record(ctx context.Context, dir string) error {
	_, all, err := load(dir)
	if err != nil {
		return err
	}
	for _, t := range all {
		c, err := t.tape()
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(t.dir), err)
		}
		for i := range c.Interactions {
			if c.Interactions[i].Completion == nil {
				return fmt.Errorf("%s: line %d of the cassette is no completion", filepath.Base(t.dir), i+2)
			}
			c.Interactions[i].Completion.Request = nil
		}
		run, _, asked, _, err := t.play(ctx, c)
		if err == nil && (len(asked) != len(c.Interactions) || run.Result.StoppedBy == harnesses.Failed) {
			err = fmt.Errorf("the loop made %d requests of the %d that the cassette answers, and the run ended as %s: %s", len(asked), len(c.Interactions), run.Result.StoppedBy, run.Result.Failure)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(t.dir), err)
		}
		for i := range asked {
			c.Interactions[i].Completion.Request = asked[i].is
		}
		if err := write(filepath.Join(t.dir, tapeFile), c); err != nil {
			return err
		}
	}
	return nil
}
