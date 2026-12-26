// SPDX-License-Identifier: Apache-2.0

// Package commandeval is the row command-eval of aiops-cli: the command eval, by which a maintainer
// makes a reading of an evaluation, or makes one again from what was kept of it (ADR-027 decisions 1
// and 26). It takes a directory, reads the file eval.yaml in it, and starts the two programs that the
// file names, the runner of the cases and the grader, each built from the checkout that the directory
// is in. It links neither, and knows no case and no outcome.
package commandeval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-eval"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return commands.Key.Of(c).Register(c, spec(), command{})
	},
})

func spec() commands.Spec {
	return commands.Spec{Path: []string{"eval"}, Summary: "Run the cases of an evaluation, grade each run and print the reading.",
		Args: []string{"<dir>", "<reading>"}, Min: 2, Max: 2,
		Flags: []commands.Flag{{Name: "again", Kind: commands.Bool, Usage: "run no case: grade the records of a reading again, and fail where they give other rows than it has"}}}
}

// The files: what the directory of an evaluation says, and what is kept of a reading.
const (
	settings = "eval.yaml"
	records  = "records.jsonl" // of the runner, a line for each run of a case
	results  = "results.jsonl" // of the grader, a row for each record
	table    = "reading.md"
	accepted = "accepted.md" // of the grader too, where the evaluation has a gate
)

// evaluation is eval.yaml. Each path in it is relative to its directory.
type evaluation struct {
	Version int `yaml:"version"`
	// Cases is the directory that the grader reads the cases and the truth from.
	Cases  string  `yaml:"cases"`
	Runner program `yaml:"runner"`
	Grader program `yaml:"grader"`
	// Accept has the grader say, by its command accept, whether the gate of the release takes the reading.
	Accept bool `yaml:"accept"`
}

// program is a main package of the checkout, and the arguments that it gets before those of the
// command: the runner the name of the reading, and the grader lint, run, table or accept and the cases.
type program struct {
	Package string   `yaml:"package"`
	Args    []string `yaml:"args"`
}

// read reads eval.yaml in dir and refuses a key that it does not have.
func read(dir string) (*evaluation, error) {
	b, err := os.ReadFile(filepath.Join(dir, settings))
	if err != nil {
		return nil, err
	}
	e := &evaluation{}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err = d.Decode(e); err == nil {
		if d.Decode(new(yaml.Node)) != io.EOF {
			err = errors.New("more than one YAML document")
		}
	}
	switch {
	case err != nil:
	case e.Version != 1:
		err = fmt.Errorf("version %d, want 1", e.Version)
	case e.Cases == "":
		err = errors.New("cases names no directory")
	case !local(e.Runner.Package) || !local(e.Grader.Package):
		err = errors.New(`the package of the runner and that of the grader are directories of the checkout, "." or one that begins with ./ or ../`)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, settings), err)
	}
	return e, nil
}

// local reports whether a package is a directory of the checkout, and so no module that go would
// fetch, no pattern and no flag.
func local(p string) bool {
	return (p == "." || strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../")) && !strings.Contains(p, "...")
}

// named reports whether s is the name of a reading, which is that of its directory: letters, digits, and
// behind the first of them dots, hyphens and underscores.
func named(s string) bool {
	const inside = "._-"
	return s != "" && !strings.Contains(inside, s[:1]) && !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune(inside, r)
	})
}

type command struct{}

func (command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, reading := abs(inv, inv.Args[0]), abs(inv, inv.Args[1])
	if !named(filepath.Base(reading)) {
		return fmt.Errorf("%w: the name of a reading, %q, is letters, digits, dots, hyphens and underscores", commands.ErrUsage, filepath.Base(reading))
	}
	e, err := read(dir)
	if err != nil {
		return err
	}
	again := inv.Bool("again")
	// A reading takes hours, so nothing is written over one, and that is said before the build.
	if _, err := os.Stat(reading); again && err != nil {
		return err
	} else if !again && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is there already: a reading has a directory of its own (%w)", reading, errors.Join(fs.ErrExist, err))
	}
	built, err := os.MkdirTemp("", "aiopsctl-eval-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(built) }()
	r := &reader{Invocation: inv, evaluation: e, dir: dir, at: reading, built: built}
	if err := r.build(ctx, "grader", e.Grader); err != nil {
		return err
	}
	// The cases are linted before the first of them breaks anything.
	if err := r.grade(ctx, "lint", nil, inv.Err); err != nil {
		return err
	}
	if again {
		return r.again(ctx)
	}
	return r.first(ctx)
}

// abs resolves p against the working directory of the invocation.
func abs(inv commands.Invocation, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(inv.Dir, p)
}

// reader makes one reading.
type reader struct {
	commands.Invocation
	*evaluation
	dir, at, built string
}

// first runs the cases and keeps the records, the rows and the table. What was written stays there
// after an error, for the runs that ended.
func (r *reader) first(ctx context.Context) error {
	if err := r.build(ctx, "runner", r.Runner); err != nil {
		return err
	}
	if err := os.Mkdir(r.at, 0o755); err != nil {
		return err
	}
	err := r.write(records, func(out io.Writer) error {
		return r.start(ctx, "runner", append(append([]string{}, r.Runner.Args...), filepath.Base(r.at)), nil, out)
	})
	if err != nil {
		return err
	}
	if err := r.write(results, func(out io.Writer) error { return r.from(ctx, "run", records, out) }); err != nil {
		return err
	}
	for _, say := range r.says() {
		if err := r.write(say[1], func(out io.Writer) error { return r.from(ctx, say[0], results, io.MultiWriter(out, r.Out)) }); err != nil {
			return err
		}
	}
	return nil
}

// says are the commands of the grader over the rows of a reading, each with the file that keeps its text.
func (r *reader) says() [][2]string {
	all := [][2]string{{"table", table}, {"accept", accepted}}
	if !r.Accept {
		all = all[:1]
	}
	return all
}

// again grades the records that were kept, and prints the table when they give the rows that were
// kept too: the case set and the grader are then those of the reading.
func (r *reader) again(ctx context.Context) error {
	kept, err := os.ReadFile(filepath.Join(r.at, results))
	if err != nil {
		return err
	}
	var rows bytes.Buffer
	if err := r.from(ctx, "run", records, &rows); err != nil {
		return err
	}
	if !bytes.Equal(rows.Bytes(), kept) {
		return fmt.Errorf("the records of %s give other rows than its %s has: the case set or the grader is another one than that of the reading", r.at, results)
	}
	for _, say := range r.says() {
		if err := r.grade(ctx, say[0], bytes.NewReader(kept), r.Out); err != nil {
			return err
		}
	}
	return nil
}

// write writes a new file of the reading.
func (r *reader) write(name string, from func(io.Writer) error) error {
	f, err := os.OpenFile(filepath.Join(r.at, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	return errors.Join(from(f), f.Close())
}

// from has the grader do what on a file of the reading.
func (r *reader) from(ctx context.Context, what, name string, out io.Writer) error {
	f, err := os.Open(filepath.Join(r.at, name))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return r.grade(ctx, what, f, out)
}

func (r *reader) grade(ctx context.Context, what string, in io.Reader, out io.Writer) error {
	return r.start(ctx, "grader", append(append([]string{}, r.Grader.Args...), what, r.Cases), in, out)
}

func (r *reader) build(ctx context.Context, name string, p program) error {
	fmt.Fprintf(r.Err, "eval: build the %s, %s\n", name, p.Package)
	return r.exec(ctx, "the build of the "+name, "go", []string{"build", "-o", filepath.Join(r.built, name), p.Package}, nil, r.Err)
}

func (r *reader) start(ctx context.Context, name string, args []string, in io.Reader, out io.Writer) error {
	return r.exec(ctx, "the "+name, filepath.Join(r.built, name), args, in, out)
}

// stops is how long a program has to end by itself once the command is interrupted. The command has
// five seconds (ADR-061 decision 5).
const stops = 4 * time.Second

// exec runs a program in the directory of the evaluation, with the environment of this process: go
// needs its caches, and a runner reaches an estate.
func (r *reader) exec(ctx context.Context, what, program string, args []string, in io.Reader, out io.Writer) error {
	c := exec.CommandContext(ctx, program, args...)
	c.Dir, c.Stdin, c.Stdout, c.Stderr = r.dir, in, out, r.Err
	c.Cancel = func() error { return c.Process.Signal(os.Interrupt) }
	c.WaitDelay = stops
	err := c.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
