// SPDX-License-Identifier: Apache-2.0

// Package commandindex is the row command-index of aiops-cli: the commands index add, index
// compose, index sign and index verify (ADR-061 decision 88). index add names an index that this
// site trusts for discovery in trust.yaml of the home; the other three are what the CI of an index
// runs, ours and that of a third party, and they write no home (07-c4-plugin-sdk.md section 9,
// "Index"). It resolves each path against the working directory and prints what the operations
// library answers. plugin search, which reads an index, is a command of command-plugin.
package commandindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-index"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(operations.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		r, ops := commands.Key.Of(c), operations.Key.Of(c)
		for _, x := range specs() {
			if err := r.Register(c, x.spec, command{ops, x.run}); err != nil {
				return err
			}
		}
		return nil
	},
})

type entry struct {
	spec commands.Spec
	run  func(context.Context, operations.Operations, commands.Invocation) error
}

func specs() []entry {
	text := func(name, value, usage string) commands.Flag {
		return commands.Flag{Name: name, Kind: commands.String, Value: value, Usage: usage}
	}
	required := func(f commands.Flag) commands.Flag { f.Required = true; return f }
	const word = ", or the word release for the release key"
	return []entry{
		{commands.Spec{Path: []string{"index", "add"}, Summary: "Add a plugin index to trust.yaml, limited to the ids that it may list.",
			Args: []string{"<name>", "<url>"}, Min: 2, Max: 2, Flags: []commands.Flag{
				required(text("key", "<file>", "the public key file that verifies the document"+word)),
				required(text("ids", "<pattern>[,...]", "the plugin ids that the index may list: exact ids or <owner>/*")),
				text("require-attestations", "<type>[,...]", "the predicate types that each artifact of the index must carry"),
			}}, add},
		{commands.Spec{Path: []string{"index", "compose"}, Summary: "Lint the entries of an index and compose them into one document.",
			Args: []string{"[<dir>]"}, Min: 0, Max: 1, Flags: []commands.Flag{
				text("out", "<file>", "the document to write (default: index.json)"),
				text("previous", "<document>", "the document before this one, a file or a URL, whose serial this one follows"),
				text("key", "<file>", "the public key file that verifies the document before"+word),
				{Name: "against", Kind: commands.List, Value: "<version>=<dist.yaml>", Usage: "gate the newest version of each plugin against the signed manifest of a release"},
				{Name: "check", Kind: commands.Bool, Usage: "check alone, as for a pull request, and write nothing"},
			}}, compose},
		{commands.Spec{Path: []string{"index", "sign"}, Summary: "Sign the document of an index into a detached signature beside it.",
			Args: []string{"<document>"}, Min: 1, Max: 1, Flags: []commands.Flag{required(text("key", "<file>", "the private key file"))}}, sign},
		{commands.Spec{Path: []string{"index", "verify"}, Summary: "Verify the document of an index as a client does, its signature first.",
			Args: []string{"<document>"}, Min: 1, Max: 1, Flags: []commands.Flag{
				required(text("key", "<file>", "the public key file"+word)),
				text("name", "<name>", "the name that the document must state"),
			}}, verify},
	}
}

type command struct {
	ops operations.Operations
	run func(context.Context, operations.Operations, commands.Invocation) error
}

// Run is a command that calls the operations library: a usage error of the library is a usage
// error of the command (ADR-061 decision 10).
func (c command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := c.run(ctx, c.ops, inv)
	if errors.Is(err, operations.ErrUsage) {
		return fmt.Errorf("%w: %w", commands.ErrUsage, err)
	}
	return err
}

func caller(inv commands.Invocation) operations.Caller {
	return operations.Caller{Env: inv.Env, Progress: inv.Err}
}

// abs resolves p against the working directory; "" stays "".
func abs(inv commands.Invocation, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(inv.Dir, p)
}

// key is --key: a file, or the word release, so a file of that name is written ./release.
func key(inv commands.Invocation) string {
	if k := inv.Value("key"); k != operations.Release {
		return abs(inv, k)
	}
	return operations.Release
}

// document is a path, or a URL as written.
func document(inv commands.Invocation, d string) string {
	if strings.Contains(d, "://") {
		return d
	}
	return abs(inv, d)
}

func list(v string) []string {
	if v == "" {
		return nil
	}
	return strings.Split(v, ",")
}

// add is index add, which prints as trust add does.
func add(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	ch, err := ops.AddIndex(ctx, operations.IndexRequest{Caller: caller(inv), Home: inv.Home, Name: inv.Args[0], URL: inv.Args[1], KeyFile: key(inv),
		IDs: list(inv.Value("ids")), RequireAttestations: list(inv.Value("require-attestations"))})
	if err != nil {
		return err
	}
	for _, n := range ch.Notes {
		fmt.Fprintln(inv.Err, n)
	}
	for _, p := range ch.Written {
		fmt.Fprintln(inv.Err, "wrote "+p)
	}
	fmt.Fprintln(inv.Err, strings.TrimSuffix(string(ch.Outcome)+": "+ch.Reason, ": "))
	return nil
}

// compose is index compose: each finding on stdout, one per line, which the CI of an index shows
// on a pull request, and the document on stderr.
func compose(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	r := operations.ComposeIndexRequest{Caller: caller(inv), Dir: inv.Dir, Previous: document(inv, inv.Value("previous")), Key: key(inv), Check: inv.Bool("check")}
	if len(inv.Args) > 0 {
		r.Dir = abs(inv, inv.Args[0])
	}
	if r.Out = abs(inv, inv.Value("out")); r.Out == "" && !r.Check {
		r.Out = abs(inv, "index.json")
	}
	for _, a := range inv.List("against") {
		version, file, ok := strings.Cut(a, "=")
		if !ok || version == "" || file == "" {
			return fmt.Errorf("%w: --against %q is not <version>=<dist.yaml>", commands.ErrUsage, a)
		}
		r.Against = append(r.Against, operations.IndexRelease{Version: version, Manifest: abs(inv, file)})
	}
	c, err := ops.ComposeIndex(ctx, r)
	for _, f := range c.Findings {
		line := fmt.Sprintf("%s: %s: %s", f.File, f.Check, f.Text)
		if f.Warning {
			line = "warning: " + line
		}
		fmt.Fprintln(inv.Out, shown(line))
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(inv.Err, info(c.Index))
	for _, p := range c.Paths {
		fmt.Fprintln(inv.Err, "wrote "+p)
	}
	return nil
}

func sign(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	w, err := ops.SignIndex(ctx, operations.SignIndexRequest{Caller: caller(inv), Document: abs(inv, inv.Args[0]), Key: abs(inv, inv.Value("key"))})
	for _, p := range w.Paths {
		fmt.Fprintln(inv.Err, "wrote "+p)
	}
	return err
}

func verify(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	i, err := ops.VerifyIndex(ctx, operations.VerifyIndexRequest{Caller: caller(inv), Document: document(inv, inv.Args[0]), Key: key(inv), Name: inv.Value("name")})
	if err == nil {
		fmt.Fprintln(inv.Out, info(i))
	}
	return err
}

func info(i operations.IndexInfo) string {
	return fmt.Sprintf("index %s: serial %d, expires %s, %d plugins", i.Name, i.Serial, i.Expires.UTC().Format(time.RFC3339), i.Plugins)
}

// shown returns s, or s quoted where it is not UTF-8 or holds a control character: what a pull
// request supplies is shown on a terminal, and never run by it.
func shown(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	return strconv.Quote(s)
}
