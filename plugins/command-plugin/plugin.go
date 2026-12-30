// SPDX-License-Identifier: Apache-2.0

// Package commandplugin is the row command-plugin of aiops-cli: the commands of the
// authoring path and of the plugins of a profile, plugin new, check, smoke, pack,
// sign, push, search, inspect, verify, gate, install, enable, disable, remove and purge (ADR-061
// decisions 30, 86 and 88; 07-c4-plugin-sdk.md:1565, :1578; 08-profiles-roadmap-adrs.md:373-375).
// pack, sign, push, inspect and verify call the methods of the operations library of
// the same names on the OCI artifact of ADR-047; plugin new and plugin check call New
// and Check and print what was written or the steps of the check (ADR-061 decisions 16
// and 20; ADR-060 decisions 23 and 24); gate, install, enable, disable and remove call
// Gate, Install, Enable, Disable and Remove, which ask the plugin manager of a running process
// within --connect-wait and --wait, and print the outcome (ADR-061 decisions 17 and
// 44). plugin smoke calls Smoke, which builds a throwaway distribution with the builder
// of ADR-044 and boots its test-only profile, and prints each row (ADR-060 decision 58,
// reading 1). plugin purge calls Purge, which asks the running process in the same way
// to drop the durable data of a removed plugin (ADR-042). plugin start and plugin
// renew-kernel call Start and RenewKernel, which start the unit of a remote plugin and
// renew the kernel's key pair through the container runtime of the host, and print
// what each did (ADR-061 decisions 45, 70 and 72). plugin search calls Search, and install, inspect
// and verify take <id>@<version> of an index.
package commandplugin

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-plugin"

// Config is the config of the row, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key), kernel.Need(operations.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		r, ops := commands.Key.Of(c), operations.Key.Of(c)
		runs := map[string]func(context.Context, operations.Operations, commands.Invocation) error{
			"new": newPlugin, "check": check, "smoke": smoke, "pack": pack, "sign": sign, "push": push, "inspect": inspect, "verify": verify,
			"gate": gate, "install": install, "enable": enable, "disable": disable, "remove": remove, "purge": purge, "search": search, "start": start, "renew-kernel": renewKernel}
		for _, s := range specs() {
			if err := r.Register(c, s, library(ops, runs[s.Path[1]])); err != nil {
				return err
			}
		}
		return nil
	},
})

func spec(path, summary string, args []string, min, max int, flags ...commands.Flag) commands.Spec {
	return commands.Spec{Path: []string{"plugin", path}, Summary: summary, Args: args, Min: min, Max: max, Flags: flags}
}

func required(f commands.Flag) commands.Flag {
	f.Required = true
	return f
}

func specs() []commands.Spec {
	// The flags that several commands share.
	builder := commands.Flag{Name: "builder", Kind: commands.String, Value: "image|local", Default: "image", Usage: "the builder: the builder image, or the local toolchain"}
	out := commands.Flag{Name: "out", Kind: commands.String, Value: "<dir>", Usage: "the directory of the artifact's layout"}
	profile := commands.Flag{Name: "profile", Kind: commands.String, Value: "<p>", Usage: "the profile to change (default: the one that run/status.json of the home names)"}
	against := commands.Flag{Name: "against", Kind: commands.String, Value: "<dist.yaml>", Usage: "the published signed manifest of the release to check against"}
	// The release artifact and the module source of a build of the builder (ADR-044
	// decisions 1, 7 and 9).
	release := commands.Flag{Name: "against", Kind: commands.String, Value: "<release>", Usage: "the release artifact, by digest, to build against"}
	modcache := commands.Flag{Name: "modcache", Kind: commands.String, Value: "<dir>", Usage: "the module cache the build reads"}
	dsn := commands.Flag{Name: "dsn", Kind: commands.String, Value: "<dsn>", Usage: "the PostgreSQL test-store DSN the suites run against"}
	s3 := commands.Flag{Name: "s3", Kind: commands.String, Value: "<url>", Usage: "the object test store the suites run against, as http://<key id>:<secret>@<host>:<port>/<bucket>"}
	network := commands.Flag{Name: "network", Kind: commands.String, Value: "<network>", Usage: "the run network the builder image joins with --dsn or --s3"}
	mirror := commands.Flag{Name: "mirror", Kind: commands.List, Value: "<prefix>=<site prefix>", Usage: "read the modules under a prefix from the site's mirror"}
	// The bounds of a request to the plugin manager of a running process (ADR-062 decisions 9
	// and 10).
	connect := commands.Flag{Name: "connect-wait", Kind: commands.String, Value: "<duration>", Usage: "how long to try to reach a running process (default: 60s)"}
	wait := commands.Flag{Name: "wait", Kind: commands.String, Value: "<duration>", Usage: "how long to wait for the final result (default: 10m)"}
	// The rows that a generation leaves in the store of a provider that it takes away, whose loss
	// the audit chain records before it happens (ADR-066 decision 17).
	loss := commands.Flag{Name: "accept-loss", Kind: commands.List, Value: "<definition>", Usage: "let a provider of this definition go although its store still holds rows, which are lost; audited"}
	seed := commands.Flag{Name: "seed", Kind: commands.String, Value: "<file>", Usage: "for remote code, the tenant and the secrets of its callbacks, as JSON in a file of mode 0600"}
	packSeed := seed
	packSeed.Usage = "for remote code, the tenant and the secrets that the suites of the pack get, as JSON in a file of mode 0600; the site that boots holds none"
	return []commands.Spec{
		// --runtime is read by the library, whose default is the language's: inproc for go
		// and remote for python (ADR-061 decision 50; G4-D49).
		spec("new", "Write a new plugin from the template of a registry, or a connector pack of a release.", []string{"<registry>", "<id>"}, 2, 2,
			commands.Flag{Name: "lang", Kind: commands.String, Value: "go|python", Usage: "the language of the plugin"},
			commands.Flag{Name: "runtime", Kind: commands.String, Value: "inproc|remote", Usage: "run the plugin in the server's process, or as remote code in a process of its own"},
			commands.Flag{Name: "contrib", Kind: commands.Bool, Usage: "write the plugin under the owner contrib"},
			against, commands.Flag{Name: "plugin", Kind: commands.List, Value: "<id>", Usage: "an instantiable plugin of the release that a connector pack rows"}),
		spec("check", "Run the eight steps of the plugin check on a plugin directory.", []string{"[<dir>]"}, 0, 1,
			commands.Flag{Name: "write", Kind: commands.Bool, Usage: "write the generated half of plugin.yaml and the generated tests"},
			commands.Flag{Name: "json", Kind: commands.Bool, Usage: "print the report as JSON"}, against, seed),
		// The library requires --modcache for in-process code and --repository for remote
		// code, and reads neither for the other (ADR-061 decisions 55, 71 and 74).
		spec("smoke", "Build a throwaway distribution with the plugin and boot its test-only profile.", []string{"<dir>"}, 1, 1,
			required(release), commands.Flag{Name: "repository", Kind: commands.String, Value: "<repository>",
				Usage: "where smoke of remote code pushes its artifact: a registry and a repository, with no tag and no digest"},
			modcache, mirror, dsn, s3, network, builder, packSeed),
		spec("pack", "Pack a plugin directory into the layout of an artifact.", []string{"[<dir>]"}, 0, 1, out, seed),
		spec("sign", "Sign the packed artifact and its attestation.", nil, 0, 0,
			required(commands.Flag{Name: "key", Kind: commands.String, Value: "<file>", Usage: "the private key file"}), out),
		spec("push", "Push the signed artifact to a registry.", []string{"<registry>"}, 1, 1, out),
		searchSpec(),
		spec("inspect", "Show what a spec names, fetching only its manifest and its bundle.", []string{"<spec>"}, 1, 1, indexFlag()),
		spec("verify", "Verify the signer of an artifact and run its suites.", []string{"<spec>"}, 1, 1, builder, release, modcache, mirror, dsn, s3, network, seed, indexFlag()),
		spec("gate", "Run the clauses of the gate on an artifact against a published release.", []string{"<spec>"}, 1, 1, required(against)),
		spec("install", "Install an artifact, or a bundle of the release with its rows off, into a profile of the home.", []string{"<spec>"}, 1, 1, profile, connect, wait, loss, indexFlag()),
		spec("enable", "Enable a row in a profile of the home.", []string{"<row>"}, 1, 1, profile, connect, wait, loss),
		spec("disable", "Disable a row in a profile of the home.", []string{"<row>"}, 1, 1, profile, connect, wait, loss),
		spec("remove", "Remove an installed plugin from a profile of the home.", []string{"<id>"}, 1, 1, profile, connect, wait, loss),
		// The library refuses a purge with no --confirm, since its text names the id (ADR-042
		// decision 8), so the flag is not marked required here.
		spec("purge", "Drop the durable data of a removed plugin or artifact, which cannot be recovered.", []string{"<id>"}, 1, 1,
			commands.Flag{Name: "confirm", Kind: commands.Bool, Usage: "confirm the purge; without it nothing is sent"},
			commands.Flag{Name: "external-cleared", Kind: commands.List, Value: "<name>", Usage: "record that you cleared this external namespace of the plugin by hand; written once for each"},
			commands.Flag{Name: "profile", Kind: commands.String, Value: "<p>", Usage: "the profile whose process holds the stores (default: the one that run/status.json of the home names)"},
			connect, commands.Flag{Name: "wait", Kind: commands.String, Value: "<duration>", Usage: "how long to wait for the answer (default: 10m)"}),
		// A unit and the kernel's pair are of the site, not of a profile, and neither
		// command takes a flag (ADR-061 decisions 45 and 70).
		spec("start", "Start the unit of an installed remote plugin and attach the kernel container to its network.", []string{"<id>"}, 1, 1),
		spec("renew-kernel", "Renew the key pair of the kernel and restart the units of remote plugins that run.", nil, 0, 0),
	}
}

type command func(ctx context.Context, inv commands.Invocation) error

func (f command) Run(ctx context.Context, inv commands.Invocation) error { return f(ctx, inv) }

// library is a command that calls the operations library: a usage error of the library
// is a usage error of the command (ADR-061 decision 10).
func library(ops operations.Operations, run func(context.Context, operations.Operations, commands.Invocation) error) commands.Command {
	return command(func(ctx context.Context, inv commands.Invocation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := run(ctx, ops, inv)
		if errors.Is(err, operations.ErrUsage) {
			return fmt.Errorf("%w: %w", commands.ErrUsage, err)
		}
		return err
	})
}

// abs resolves p against the working directory of the invocation; "" stays "".
func abs(inv commands.Invocation, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(inv.Dir, p)
}

func caller(inv commands.Invocation) operations.Caller {
	return operations.Caller{Env: inv.Env, Progress: inv.Err}
}

// accepting is the caller of a command that submits, with the losses that --accept-loss names.
func accepting(inv commands.Invocation) operations.Caller {
	c := caller(inv)
	c.AcceptLoss = inv.List("accept-loss")
	return c
}

// newPlugin is plugin new <registry> <id>: the template written into the directory of
// the plugin's name under the working directory, Go unless --lang names another.
func newPlugin(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	_, name, _ := strings.Cut(inv.Args[1], "/")
	if name == "" {
		return fmt.Errorf("%w: %q is not a plugin id <owner>/<name>", commands.ErrUsage, inv.Args[1])
	}
	w, err := ops.New(ctx, operations.NewRequest{Caller: caller(inv), Registry: inv.Args[0], ID: inv.Args[1],
		Lang: cmp.Or(inv.Value("lang"), "go"), Runtime: inv.Value("runtime"), Contrib: inv.Bool("contrib"), Against: abs(inv, inv.Value("against")),
		Plugins: inv.List("plugin"), Dir: abs(inv, name)})
	if err != nil {
		return err
	}
	for _, p := range w.Paths {
		fmt.Fprintln(inv.Err, "wrote "+p)
	}
	return nil
}

// check is plugin check [<dir>]: each step on stderr with its findings, one line per
// failed obligation, and the attestation it would sign, or none where a step did not run
// for want of a container runtime, which is no failed step; with --json the report alone
// on stdout (07-c4-plugin-sdk.md:1565; ADR-061 decisions 11, 53 and 62). A failed step
// is an error.
func check(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	dir := "."
	if len(inv.Args) > 0 {
		dir = inv.Args[0]
	}
	r, err := ops.Check(ctx, operations.CheckRequest{Caller: caller(inv), Dir: abs(inv, dir), Write: inv.Bool("write"),
		Against: abs(inv, inv.Value("against")), Seed: abs(inv, inv.Value("seed"))})
	if err != nil {
		return err
	}
	if inv.Bool("json") {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintf(inv.Out, "%s\n", escapeC1(string(b)))
	}
	var failed string
	for _, s := range r.Steps {
		fmt.Fprintf(inv.Err, "step %d %s: %s\n", s.N, s.Name, s.Outcome)
		for _, d := range s.Diagnostics {
			line := d.Text
			if d.File != "" && d.Line > 0 {
				line = fmt.Sprintf("%s:%d: %s", d.File, d.Line, d.Text)
			} else if d.File != "" {
				line = d.File + ": " + d.Text
			}
			if d.Warning {
				line = "warning: " + line
			}
			fmt.Fprintln(inv.Err, "  "+shown(line))
		}
		if s.Outcome == operations.StepFail && failed == "" {
			failed = fmt.Sprintf("step %d %s failed", s.N, s.Name)
		}
	}
	if failed != "" {
		return errors.New(failed)
	}
	for _, n := range r.NotRun {
		fmt.Fprintf(inv.Err, "no attestation: step %d did not run\n", n)
	}
	if len(r.NotRun) == 0 {
		fmt.Fprintf(inv.Err, "the attestation it would sign: %s\n", r.Attestation)
	}
	return nil
}

// spec resolves an artifact's spec: oci:// and a reference as written, or a layout.
func specOf(inv commands.Invocation, s string) string {
	if strings.HasPrefix(s, "oci://") {
		return s
	}
	return abs(inv, s)
}

// layout is the layout of --out, artifact/ of the working directory by default.
func layout(inv commands.Invocation) string {
	if o := inv.Value("out"); o != "" {
		return abs(inv, o)
	}
	return abs(inv, "artifact")
}

// pack is plugin pack: the directory, the working directory by default, packed into
// --out, or artifact/ beside its plugin.yaml.
func pack(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	dir := inv.Dir
	if len(inv.Args) > 0 {
		dir = abs(inv, inv.Args[0])
	}
	out := filepath.Join(dir, "artifact")
	if o := inv.Value("out"); o != "" {
		out = abs(inv, o)
	}
	w, err := ops.Pack(ctx, operations.PackRequest{Caller: caller(inv), Dir: dir, Out: out, Seed: abs(inv, inv.Value("seed"))})
	for _, p := range w.Paths {
		fmt.Fprintln(inv.Err, "wrote "+p)
	}
	return err
}

// sign is plugin sign: the artifact of the layout signed with the private key file.
func sign(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	key := abs(inv, inv.Value("key"))
	k, err := ops.ShowKey(ctx, operations.KeyShowRequest{Caller: caller(inv), Key: key})
	if err != nil {
		return err
	}
	w, err := ops.Sign(ctx, operations.SignRequest{Caller: caller(inv), Out: layout(inv), Key: key})
	for _, p := range w.Paths {
		fmt.Fprintln(inv.Err, "signed "+p)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(inv.Err, "fingerprint "+k.Fingerprint)
	return nil
}

// push is plugin push: the spec by digest on stdout, which a script reads.
func push(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	p, err := ops.Push(ctx, operations.PushRequest{Caller: caller(inv), Out: layout(inv), Registry: inv.Args[0]})
	if err == nil {
		fmt.Fprintln(inv.Out, p.Spec)
	}
	return err
}

// inspect is plugin inspect: what the manifest and the bundle say, on stdout.
func inspect(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	in, err := ops.Inspect(ctx, operations.SpecRequest{Caller: caller(inv), Home: inv.Home, Spec: indexed(inv, inv.Args[0]), Index: inv.Value("index")})
	if err != nil {
		return err
	}
	fmt.Fprintf(inv.Out, "digest: %s\nid: %s\nversion: %s\nruntimes: [%s]\n", in.Digest, shown(in.ID), shown(in.Version), shown(strings.Join(in.Runtimes, ", ")))
	if in.Image != "" { // remote code: the image reference by digest (ADR-061 decision 56)
		fmt.Fprintln(inv.Out, "image: "+shown(in.Image))
	}
	fmt.Fprintln(inv.Out, "signer: not verified") // install verifies the signature over the digest (ADR-047 decision 2)
	for _, r := range in.Rows {
		config, _ := json.Marshal(r.Config)
		fmt.Fprintf(inv.Out, "row %s: plugin %s, config %s\n", shown(r.ID), shown(r.Plugin), shown(string(config)))
	}
	for _, p := range in.Content {
		fmt.Fprintln(inv.Out, "content: "+shown(p))
	}
	return nil
}

// escapeC1 escapes U+007F and U+0080 to U+009F in s, the range that a terminal reads as a
// control sequence and that encoding/json writes raw, as the JSON string escape of their
// code points, so that the report of plugin check --json prints no such character (the
// paragraph "What a peer supplies never reads as a command" of ADR-061, which names the
// function that quotes a control character).
func escapeC1(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x7f || r > 0x9f {
			b.WriteRune(r)
			continue
		}
		fmt.Fprintf(&b, `\u%04x`, r)
	}
	return b.String()
}

// shown returns s, or s quoted where it is not UTF-8 or holds a control character: what
// an artifact supplies is shown on a terminal, and never run by it.
func shown(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl) {
		return s
	}
	return strconv.Quote(s)
}

// mirrors reads --mirror, each <prefix>=<site prefix>.
func mirrors(inv commands.Invocation) (map[string]string, error) {
	out := map[string]string{}
	for _, m := range inv.List("mirror") {
		prefix, site, ok := strings.Cut(m, "=")
		if !ok || prefix == "" || site == "" {
			return nil, fmt.Errorf("%w: --mirror %q is not <prefix>=<site prefix>", commands.ErrUsage, m)
		}
		out[prefix] = site
	}
	return out, nil
}

// smoke is plugin smoke <dir>: each row of the test-only profile on stdout, with its
// state and the keys it waits for, "-" for a row with no fiber, and exit 1 unless every
// row is ACTIVE or waits for a key.
func smoke(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	m, err := mirrors(inv)
	if err != nil {
		return err
	}
	b, err := ops.Smoke(ctx, operations.BuildRequest{Caller: caller(inv), BuildRequest: launch.BuildRequest{Plugin: abs(inv, inv.Args[0]),
		Against: inv.Value("against"), ModCache: abs(inv, inv.Value("modcache")), Mirrors: m, Builder: inv.Value("builder"),
		DSN: inv.Value("dsn"), S3: inv.Value("s3"), Network: inv.Value("network")},
		Repository: inv.Value("repository"), Seed: abs(inv, inv.Value("seed"))})
	for _, r := range b.Rows {
		line := fmt.Sprintf("row %s: %s", shown(r.ID), cmp.Or(string(r.State), "-"))
		if len(r.WaitsFor) > 0 {
			line += " and waits for " + shown(strings.Join(r.WaitsFor, ", "))
		}
		fmt.Fprintln(inv.Out, line)
	}
	return err
}

// verify is plugin verify: each step on stdout, and exit 1 naming the steps that did
// not pass.
func verify(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	m, err := mirrors(inv)
	if err != nil {
		return err
	}
	v, err := ops.Verify(ctx, operations.SpecRequest{Caller: caller(inv), Spec: indexed(inv, inv.Args[0]), Index: inv.Value("index"), Home: inv.Home, Builder: inv.Value("builder"),
		Against: inv.Value("against"), ModCache: abs(inv, inv.Value("modcache")), Mirrors: m,
		DSN: inv.Value("dsn"), S3: inv.Value("s3"), Network: inv.Value("network"), Seed: abs(inv, inv.Value("seed"))})
	if err != nil {
		return err
	}
	fmt.Fprintf(inv.Out, "digest: %s\nsigner: %s\n", v.Digest, v.Signer)
	var failed []string
	for _, s := range v.Steps {
		fmt.Fprintf(inv.Out, "step %s: %s: %s\n", s.Name, s.Outcome, shown(s.Reason))
		if s.Outcome != "pass" {
			failed = append(failed, s.Name+" "+s.Outcome)
		}
	}
	if !v.Passed {
		return fmt.Errorf("plugin verify did not pass: %s", strings.Join(failed, ", "))
	}
	return nil
}

// gate is plugin gate <spec> --against <dist.yaml>: each clause on stdout, and exit 1
// when one denies (08:493).
func gate(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	v, err := ops.Gate(ctx, operations.GateRequest{Caller: caller(inv), Spec: specOf(inv, inv.Args[0]), Against: abs(inv, inv.Value("against"))})
	if err != nil {
		return err
	}
	var denied []string
	for _, c := range v.Clauses {
		line := clauseLine(c)
		fmt.Fprintln(inv.Out, line)
		if c.Outcome == launch.OutcomeDeny {
			denied = append(denied, line)
		}
	}
	if len(denied) > 0 {
		return fmt.Errorf("the gate at plugin gate --against denies: %s", strings.Join(denied, "; "))
	}
	return nil
}

// clauseLine is a clause of a verdict as plugin gate and plugin install print it.
func clauseLine(c launch.Clause) string {
	line := fmt.Sprintf("check %d", c.Check)
	if c.Clause != "" {
		line += " " + c.Clause
	}
	line += ": " + c.Outcome
	if c.Reason != "" {
		line += ": " + shown(c.Reason)
	}
	return line
}

// waits returns the bounds of --connect-wait and --wait, zero for the library's
// defaults.
func waits(inv commands.Invocation) (connect, wait time.Duration, err error) {
	for _, f := range []struct {
		name string
		d    *time.Duration
	}{{"connect-wait", &connect}, {"wait", &wait}} {
		if v := inv.Value(f.name); v != "" && err == nil {
			*f.d, err = time.ParseDuration(v)
		}
	}
	if err != nil {
		err = fmt.Errorf("%w: --connect-wait and --wait take a duration, 60s or 10m: %v", commands.ErrUsage, err)
	}
	return connect, wait, err
}

func install(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	c, w, err := waits(inv)
	if err != nil {
		return err
	}
	what := indexed(inv, inv.Args[0])
	if _, err := os.Stat(what); err != nil && operations.BundleName(inv.Args[0]) {
		what = inv.Args[0] // one word that is no layout here is the name of a bundle of the release
	}
	return changed(inv)(ops.Install(ctx, operations.InstallRequest{Caller: accepting(inv), Home: inv.Home, Profile: inv.Value("profile"),
		Spec: what, Index: inv.Value("index"), ConnectWait: c, Wait: w}))
}

func enable(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	return row(ctx, inv, ops.Enable)
}

func disable(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	return row(ctx, inv, ops.Disable)
}

func row(ctx context.Context, inv commands.Invocation, m func(context.Context, operations.RowRequest) (operations.Change, error)) error {
	c, w, err := waits(inv)
	if err != nil {
		return err
	}
	return changed(inv)(m(ctx, operations.RowRequest{Caller: accepting(inv), Home: inv.Home, Profile: inv.Value("profile"), Row: inv.Args[0],
		ConnectWait: c, Wait: w}))
}

func remove(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	c, w, err := waits(inv)
	if err != nil {
		return err
	}
	return changed(inv)(ops.Remove(ctx, operations.RemoveRequest{Caller: accepting(inv), Home: inv.Home, Profile: inv.Value("profile"), ID: inv.Args[0],
		ConnectWait: c, Wait: w}))
}

// purge is plugin purge <id>: one line on stderr for each namespace that was dropped.
func purge(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	c, w, err := waits(inv)
	if err != nil {
		return err
	}
	p, err := ops.Purge(ctx, operations.PurgeRequest{Caller: caller(inv), Home: inv.Home, Profile: inv.Value("profile"), Scope: inv.Args[0],
		Confirm: inv.Bool("confirm"), ExternalCleared: inv.List("external-cleared"), ConnectWait: c, Wait: w})
	for _, n := range p.Namespaces {
		fmt.Fprintf(inv.Err, "purged %s %s\n", shown(n.Kind), shown(n.Name))
	}
	return err
}

// changed prints a change of the home: the paths written, the notes, each clause of the
// gate at install, as plugin gate prints them, the final result, or with none the
// operation ids and the last status, and the outcome, on stderr; on stdout only the
// dist.yaml lines of rebuild-required (ADR-061 decisions 10, 11 and 44; ADR-060
// decisions 9 and 17). The library's error decides the exit. The paths, the notes and
// the dist.yaml lines carry what an artifact supplies, so they are shown as inspect
// shows it.
func changed(inv commands.Invocation) func(operations.Change, error) error {
	return func(ch operations.Change, err error) error {
		for _, p := range ch.Written {
			fmt.Fprintln(inv.Err, "wrote "+shown(p))
		}
		for _, n := range ch.Notes {
			fmt.Fprintln(inv.Err, shown(n))
		}
		for _, c := range ch.Verdict.Clauses {
			fmt.Fprintln(inv.Err, clauseLine(c))
		}
		for _, l := range ch.DistLines {
			fmt.Fprintln(inv.Out, shown(l))
		}
		switch r := ch.Result; {
		case r != nil:
			fmt.Fprintf(inv.Err, "result %s, generation %d, digest %s\n", r.Status, r.Generation, r.Digest)
			// Keep the state separate: the text after "fail:" belongs to
			// the server, down to the last word (ADR-061 decision 61).
			if len(inv.Path) == 2 && inv.Path[1] == "enable" {
				for _, row := range r.Report.Rows {
					if row.ID == inv.Args[0] && row.Outcome == "fail" && row.State != "" && row.State != string(kernel.Active) {
						fmt.Fprintf(inv.Err, "row %s: not ACTIVE (%s)\n", shown(row.ID), shown(row.State))
					}
				}
			}
		case len(ch.IDs) > 0:
			ids := make([]string, len(ch.IDs))
			for i, id := range ch.IDs {
				ids[i] = fmt.Sprint(id)
			}
			fmt.Fprintf(inv.Err, "operations %s; last status %s\n", strings.Join(ids, ", "), ch.Last)
		}
		if ch.Outcome != "" {
			fmt.Fprintln(inv.Err, strings.TrimSuffix(string(ch.Outcome)+": "+ch.Reason, ": "))
		}
		return err
	}
}

// start is plugin start <id>, on stderr alone: the paths and the notes of the write
// phase, the instance, started, running or restarted, with the image reference that the
// running container has, the progress lines of the run, and the kernel container
// (ADR-061 decision 45, its notes of 2026-11-28 and 2026-12-07; ADR-047 decision 44). The
// library writes the line of the 5 s wait after a first attach through the progress
// writer, and the command holds those lines until the line of the instance, so the lines
// keep the order of decision 45. A refusal prints what the write phase kept, and neither
// the instance, nor those lines, nor the kernel container.
func start(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	var progress bytes.Buffer
	c, id := caller(inv), inv.Args[0]
	c.Progress = &progress
	s, err := ops.Start(ctx, operations.StartRequest{Caller: c, Home: inv.Home, ID: id})
	changed(inv)(s.Change, nil)
	if err == nil {
		fmt.Fprintf(inv.Err, "%s %s: %s\n", s.Outcome, shown(id), shown(s.Image))
		_, _ = inv.Err.Write(progress.Bytes())
	}
	switch {
	case err != nil:
	case s.Kernel == "none":
		fmt.Fprintf(inv.Err, "no kernel container of %s runs on this container runtime: run \"aiopsctl plugin start %s\" again once it runs; "+
			"a kernel that runs on the host does not reach the network of a unit\n", inv.Home, shown(id))
	default: // attached, already-attached
		fmt.Fprintf(inv.Err, "kernel container %s: %s\n", shown(s.KernelContainer), strings.ReplaceAll(s.Kernel, "-", " "))
	}
	return err
}

// renewKernel is plugin renew-kernel, on stderr alone: the paths and the note of the
// write phase, then the restart waits and one line per id. Where a unit that ran was
// not restarted, the new pair stays and the command exits 1, naming the home and those
// units (ADR-061 decisions 70 and 73). A line names the command that restarts a unit,
// and, where its container was not stopped, that it trusts the old certificate till then.
func renewKernel(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	var progress bytes.Buffer
	c := caller(inv)
	c.Progress = &progress
	r, err := ops.RenewKernel(ctx, operations.RenewKernelRequest{Caller: c, Home: inv.Home})
	changed(inv)(r.Change, nil)
	_, _ = inv.Err.Write(progress.Bytes())
	var failed []string
	for _, u := range r.Units {
		id := shown(u.ID)
		switch u.Outcome {
		case operations.UnitRestarted:
			fmt.Fprintf(inv.Err, "restarted %s: %s\n", id, shown(u.Image))
		case operations.UnitNotRunning:
			fmt.Fprintf(inv.Err, "not running %s: the instance reads the new certificate at its next start\n", id)
		default:
			failed = append(failed, id)
			old := ""
			if !strings.HasPrefix(u.Command, "aiopsctl ") { // a restart of the target: the container runs
				old = ": the instance trusts the old certificate until it restarts"
			}
			fmt.Fprintf(inv.Err, "not restarted %s: %s%s: run %q\n", id, shown(u.Reason), old, u.Command)
		}
	}
	if errors.Is(err, operations.ErrNotRestarted) && len(failed) > 0 {
		return fmt.Errorf("the new kernel pair of %s is kept, and these units were not restarted: %s", inv.Home, strings.Join(failed, ", "))
	}
	return err
}

// The specs of an index (ADR-061 decision 88; ADR-067 decision 14): plugin search, and
// <id>@<version> as the spec of plugin install, plugin inspect and plugin verify.

// indexFlag is --index of the three commands that take a spec of an index.
func indexFlag() commands.Flag {
	return commands.Flag{Name: "index", Kind: commands.String, Value: "<name>", Usage: "the index of trust.yaml that resolves <id>@<version>, or <id> for its newest version"}
}

func searchSpec() commands.Spec {
	return spec("search", "Find plugins in the indexes of trust.yaml, whose signature is verified first.", []string{"[<query>]"}, 0, 1,
		commands.Flag{Name: "index", Kind: commands.String, Value: "<name>", Usage: "the one index to search (default: every index of trust.yaml)"})
}

// indexed returns the spec s as the library reads it: <id>@<version> as written, and with --index
// <id> alone too, which is its newest version; else what specOf returns. A layout under a relative
// path of either form is written with ./ before it.
func indexed(inv commands.Invocation, s string) string {
	if _, version, ok := operations.IndexSpec(s); ok && (version != "" || inv.Value("index") != "") {
		return s
	}
	return specOf(inv, s)
}

// search is plugin search: each plugin on stdout with the index that lists it, and what its line
// does not say below it. What the other indexes list is printed before the error of one that does
// not answer or does not verify. An index says what its publisher states, so it is shown and never
// run by a terminal.
func search(ctx context.Context, ops operations.Operations, inv commands.Invocation) error {
	query := ""
	if len(inv.Args) > 0 {
		query = inv.Args[0]
	}
	fs, err := ops.Search(ctx, operations.SearchRequest{Caller: caller(inv), Home: inv.Home, Index: inv.Value("index"), Query: query})
	for _, f := range fs {
		id := f.ID
		if f.Version != "" {
			id += "@" + f.Version
		}
		fmt.Fprintf(inv.Out, "%s: %s (index %s)\n", shown(id), shown(f.Title), shown(f.Index))
		checked := strings.TrimSpace(f.Release + " " + f.Status)
		for _, x := range [][2]string{{"renamed to", f.RenamedTo}, {"description", f.Description}, {"systems", strings.Join(f.Systems, ", ")},
			{"license", f.License}, {"conformance level", f.Level}, {"checked against", checked}, {"spec", f.Spec}} {
			if x[1] != "" {
				fmt.Fprintf(inv.Out, "  %s: %s\n", x[0], shown(x[1]))
			}
		}
	}
	if err == nil && len(fs) == 0 {
		fmt.Fprintln(inv.Err, "no index lists a plugin that matches")
	}
	return err
}
