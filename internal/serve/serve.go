// SPDX-License-Identifier: Apache-2.0

// Package serve is the command line of the server binaries: it parses the flags,
// builds boot.RunOptions from the operating system and runs the launcher. The
// production binary cmd/aiops and the test binary test/dist/cmd/aiops-test both
// call it with their own distribution, so that they differ in the module table and
// in nothing else (07-c4-plugin-sdk.md:47, :564: no fake or test plugin reaches a
// server binary).
//
// The flags are those of 08-profiles-roadmap-adrs.md:1205 and :122-124: --profile,
// --role, --patch (repeatable, layer 4) and the home, --home or $AIOPS_HOME. Two
// more are S1 additions of this package: --bundles, the directory of
// bundles/<name>/bundle.yaml (default: the home) and --limits, a limits.yaml that
// replaces the limits of the distribution (boot.ParseLimits). A third, --refs-dir,
// is the one directory that ${file:} reads (08-profiles-roadmap-adrs.md:162: "one
// directory named by flag"): config-refs reads no other, so a file reference never
// reads the home or the bundles, and without the flag none resolves. It must name an
// absolute directory that exists; anything else is a usage error.
//
// Two flags of the row update-check, update-check and install-method, come from the
// environment alone, so that no layer of a site says the contrary (ADR-069 decision 8).
package serve

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	updatecheck "github.com/mutex-solutions/aiops-platform/plugins/update-check"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Distribution is what a server binary links: the module table as Go values, the
// signed distribution manifest it embeds (ADR-060 decision 20), with the release key
// of a release binary (ADR-020 decision 13), the limits, and the bundles
// and profiles shipped inside the binary ("bundles/<bundle>/bundle.yaml ... embedded
// in the binary", 08-profiles-roadmap-adrs.md:1233; "profiles/<profile>/ shipped
// profile.yaml templates"). Shipped may be nil. A file of the home or of --bundles
// wins over a shipped one of the same path.
type Distribution struct {
	Registry boot.Registry
	Signed   []byte
	Release  *boot.Release
	Limits   boot.Limits
	Shipped  fs.FS
	// Kernel is boot.RunOptions.Kernel with the runtime directory of the home: a seam
	// of the test binary, which returns the stop of what it starts, or nil. Run calls
	// stop once boot has returned and before it returns itself, so that what the seam
	// started writes nothing under a home that the caller removes then. Nil in a
	// release binary.
	Kernel func(root *kernel.Root, runDir string) (stop func())
}

// Env is everything Run takes from the process.
type Env struct {
	Args    []string // program name excluded
	Getenv  func(string) string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Signals <-chan os.Signal
}

// StatusFile is the name, in the runtime directory of the home, of the file that
// holds the launcher's last status as JSON; StoresFile that of the file with
// boot.RunOptions.Stores by profile, which outlives the process; ProcessLock that of the
// file whose flock(2) the server process holds while it runs.
const (
	StatusFile  = "status.json"
	StoresFile  = "stores.json"
	ProcessLock = "process.lock"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

const usage = `usage: %s --profile <name> [flags]

  --profile <name>   profile to run (required)
  --home <dir>       home with profiles/<name>/ and the runtime directory run/ (default $AIOPS_HOME)
  --bundles <dir>    directory with bundles/<name>/bundle.yaml (default: the home; another
                     directory refuses a profile that enables plugin-manager)
  --role <role>      edge, api, worker or all (default: all)
  --patch <file>     layer 4 overlay; repeat for several
  --limits <file>    limits.yaml replacing the limits of the distribution
  --trust <file>     trust.yaml replacing the home's trust.yaml
  --refs-dir <dir>   absolute directory that ${file:} references read (flag "refs-dir")

Exit codes: 0 OK, 1 refused before any row mounted, 2 usage (also a Go panic),
3 required set not met, 4 leak or shutdown overran,
5 restart-policy gave up on an infrastructure provider, 6 launcher failure,
7 restore failed.
`

// Run parses the flags and runs the launcher until it exits, and returns the exit
// code of boot.Run, or boot.ExitUsage for a bad command line.
func Run(ctx context.Context, name string, e Env, d Distribution) int {
	fl := flag.NewFlagSet(name, flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	var patches list
	profile := fl.String("profile", "", "")
	home := fl.String("home", e.Getenv("AIOPS_HOME"), "")
	bundles := fl.String("bundles", "", "")
	role := fl.String("role", "", "")
	limits := fl.String("limits", "", "")
	refsDir := fl.String("refs-dir", "", "")
	var trust string
	fl.Func("trust", "", func(p string) error {
		if p == "" {
			return errors.New("--trust names a file")
		}
		var err error
		trust, err = filepath.Abs(p)
		return err
	})
	fl.Var(&patches, "patch", "")
	if err := fl.Parse(e.Args); err != nil {
		fmt.Fprintf(e.Stderr, "%s: %v\n"+usage, name, err, name)
		return boot.ExitUsage
	}
	if *profile == "" || *home == "" || fl.NArg() > 0 {
		fmt.Fprintf(e.Stderr, "%s: --profile and a home (--home or $AIOPS_HOME) are required, and there are no arguments\n"+usage, name, name)
		return boot.ExitUsage
	}
	if fi, err := os.Stat(*refsDir); *refsDir != "" && (!filepath.IsAbs(*refsDir) || err != nil || !fi.IsDir()) {
		fmt.Fprintf(e.Stderr, "%s: --refs-dir %q is not an absolute path to a directory that exists\n"+usage, name, *refsDir, name)
		return boot.ExitUsage
	}
	// The manager gets absolute paths, without changing the names boot uses for provenance.
	var patchPaths []string
	for _, p := range patches {
		abs, err := filepath.Abs(p)
		if err != nil {
			fmt.Fprintf(e.Stderr, "%s: --patch: %v\n"+usage, name, err, name)
			return boot.ExitUsage
		}
		if strings.ContainsAny(p, "\r\n") || strings.ContainsAny(abs, "\r\n") {
			fmt.Fprintf(e.Stderr, "%s: --patch paths must not contain a line end\n"+usage, name, name)
			return boot.ExitUsage
		}
		patchPaths = append(patchPaths, abs)
	}
	if *bundles == "" {
		*bundles = *home
	}
	// A bad command line writes no status: it may not name the home of this process,
	// and "aiops --help" must not mark a server that runs on $AIOPS_HOME stopped.
	runDir := runfile.Dir(*home)
	if err := os.MkdirAll(runDir, 0o700); err != nil { // only the site user enters run/ (ADR-047 decision 14)
		fmt.Fprintf(e.Stderr, "error: %v\n", err)
		return boot.ExitInternal
	}
	if err := ownRun(*home, runDir, e.Stderr); err != nil {
		fmt.Fprintf(e.Stderr, "error: %v\n", err)
		return boot.ExitRefused
	}
	// One server process runs on a home until S4b (ADR-062 decision 2): a second one
	// refuses before it writes the status that aiopsctl reads of the first. A command of
	// aiopsctl holds a shared lock for an instant to see whether one runs, so the lock is
	// tried for a little while.
	p := filepath.Join(runDir, ProcessLock)
	lock, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		fmt.Fprintf(e.Stderr, "error: %v: the server opens it to hold the home (ADR-062 decision 2); remove it as the user who owns it, as a run as another user leaves it\n", err)
		return boot.ExitRefused
	}
	defer lock.Close() // the system releases the lock with it, and when the process dies
	for i := 0; ; i++ {
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil || !errors.Is(err, syscall.EWOULDBLOCK) || i == 10 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if errors.Is(err, syscall.EWOULDBLOCK) {
		fmt.Fprintf(e.Stderr, "error: another process runs on the home %s: %s is held; one server process runs on a home (ADR-062 decision 2)\n", *home, p)
		return boot.ExitRefused
	} else if err != nil {
		fmt.Fprintf(e.Stderr, "error: lock %s: %v\n", p, err)
		return boot.ExitRefused
	}
	publish := func(s boot.ProcessStatus) {
		if err := runfile.Write(runDir, StatusFile, statusJSON(s)); err != nil {
			fmt.Fprintf(e.Stderr, "warning: status file: %v\n", err)
		}
	}
	// The status of a process that was killed, maybe "ready", must not outlive this start.
	publish(boot.ProcessStatus{Phase: boot.PhaseStarting, Profile: *profile})
	lim := d.Limits
	stores, err := readStores(filepath.Join(runDir, StoresFile))
	var homeFS fs.FS = overlay{os.DirFS(*home), d.Shipped}
	files := os.DirFS("/")
	if err == nil && trust != "" {
		homeFS, err = boot.WithTrust(homeFS, files, trust)
		p := filepath.Join(*home, "trust.yaml")
		if _, stat := os.Lstat(p); stat == nil {
			fmt.Fprintf(e.Stderr, "warning: the home's %s does not count with --trust %s\n", p, trust)
		}
	}
	if err == nil && *limits != "" {
		var data []byte
		if data, err = os.ReadFile(*limits); err == nil {
			lim, err = boot.ParseLimits(*limits, data)
		}
	}
	if err != nil {
		fmt.Fprintf(e.Stderr, "error: %v\n", err)
		publish(boot.ProcessStatus{Phase: boot.PhaseStopped, Profile: *profile, Exit: boot.ExitRefused, Detail: err.Error()})
		return boot.ExitRefused
	}
	opts := boot.RunOptions{
		Profile: *profile, Role: *role,
		Args:  e.Args,
		Flags: map[string]string{"profile": *profile, "home": *home, "bundles": *bundles, "role": *role, "refs-dir": *refsDir, "patch": strings.Join(patchPaths, "\n")},
		Home:  homeFS, Bundles: overlay{os.DirFS(*bundles), d.Shipped},
		Env: e.Getenv, Signals: e.Signals, Stdout: e.Stdout, Stderr: e.Stderr,
		// The streams of the process are the launcher's own; a server fills neither the
		// working directory nor the environment that cmdline serves (ADR-061 decision 13).
		Stdio:    boot.Stdio{In: e.Stdin, Out: e.Stdout, Err: e.Stderr},
		Registry: d.Registry, Signed: d.Signed, Release: d.Release, Limits: lim, Clock: boot.SystemClock(),
		Publish: publish,
		// The toolbox reads the shipped files and the absolute paths of a request; a server
		// carries no Tools, so each answers ErrNotCarried (ADR-061 decision 21).
		Shipped: d.Shipped, Files: files,
	}
	if trust != "" {
		opts.Flags["trust"] = trust
	}
	check, method, why := updatecheck.Flags(e.Getenv)
	if why != "" {
		check = "off: " + why // the row names the variable in its log line
	}
	opts.Flags["update-check"], opts.Flags["install-method"] = check, method
	opts.BuildInfo, _ = debug.ReadBuildInfo()
	opts.Stores = stores[*profile]
	opts.KeepStores = func(m map[string][]string) {
		nameOthers(e.Stderr, stores, *profile, m)
		stores[*profile] = m
		data, _ := json.MarshalIndent(stores, "", "  ") // strings always marshal
		if err := runfile.Write(runDir, StoresFile, append(data, '\n')); err != nil {
			fmt.Fprintf(e.Stderr, "warning: a later boot does not know which plugins keep the data of the profile: %v\n", err)
		}
	}
	if w, err := os.Open(filepath.Join(*home, "write.lock")); err == nil { // a writer holds it exclusively
		opts.WriteHeld = errors.Is(syscall.Flock(int(w.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
		_ = w.Close()
	}
	if d.Kernel != nil {
		var stop func()
		opts.Kernel = func(root *kernel.Root) { stop = d.Kernel(root, runDir) }
		defer func() {
			if stop != nil {
				stop()
			}
		}()
	}
	for _, p := range patches {
		opts.Patches = append(opts.Patches, patchFile(p))
	}
	return bootRun(ctx, opts)
}

// nameOthers says for each key that profile starts to keep, by next, which profile of the home
// keeps it with a plugin that is not in next. The two may have a database each, so this is no
// refusal; where they share one, the data of the other is out of reach (ADR-064 decision 30).
func nameOthers(w io.Writer, stores map[string]map[string][]string, profile string, next map[string][]string) {
	for _, key := range slices.Sorted(maps.Keys(next)) {
		if len(stores[profile][key]) != 0 {
			continue
		}
		for _, other := range slices.Sorted(maps.Keys(stores)) {
			if ids := stores[other][key]; slices.ContainsFunc(ids, func(id string) bool { return !slices.Contains(next[key], id) }) {
				fmt.Fprintf(w, "warning: profile %s keeps %s with %s, and profile %s of this home keeps it with %s: where both use one database, %s does not reach what %s wrote\n",
					profile, key, strings.Join(next[key], ", "), other, strings.Join(ids, ", "), profile, other)
			}
		}
	}
}

// readStores reads StoresFile, by profile and key. One that is there and does not read stops
// the start, since a store that it names could be left behind.
func readStores(p string) (map[string]map[string][]string, error) {
	out := map[string]map[string][]string{}
	data, err := os.ReadFile(p)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s, the record of the plugins that keep the data of each profile: %w", p, err)
	}
	return out, nil
}

// ownRun refuses a home or a run/ that the effective user does not own, so that a run
// as another user, root among them, writes nothing there (ADR-047 decision 14); and sets
// a run/ of another mode, as the S1 server created it with 0755, to 0700, saying so,
// since only the site user enters it (ADR-062 decision 4).
func ownRun(home, runDir string, stderr io.Writer) error {
	for _, p := range []string{home, runDir} {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		if s, ok := st.Sys().(*syscall.Stat_t); ok && int(s.Uid) != os.Geteuid() {
			return fmt.Errorf("%s belongs to uid %d, and this process runs as uid %d: the user who owns the home runs its server (ADR-047 decision 14)", p, s.Uid, os.Geteuid())
		}
		if p == runDir && st.Mode().Perm() != 0o700 {
			if err := os.Chmod(p, 0o700); err != nil {
				return err
			}
			fmt.Fprintf(stderr, "warning: %s had mode %#o; set to 0700, since only the site user enters it (ADR-047 decision 14)\n", p, st.Mode().Perm())
		}
	}
	return nil
}

// bootRun is boot.Run; a test replaces it to see the options and the status file.
var bootRun = boot.Run

// Status is the JSON form of boot.ProcessStatus in the status file.
type Status struct {
	Phase   string `json:"phase"`
	Ready   bool   `json:"ready"`
	Profile string `json:"profile"`
	Role    string `json:"role"`
	Digest  string `json:"digest"`
	Exit    int    `json:"exit"`
	Detail  string `json:"detail"`
	// Rows is each row's state and what it waits for, absent until boot read them
	// (ADR-059 decision 31 as amended).
	Rows []StatusRow `json:"rows,omitempty"`
}

// StatusRow is one row of Status.
type StatusRow struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	WaitsFor []string `json:"waitsFor,omitempty"`
}

func statusJSON(s boot.ProcessStatus) []byte {
	st := Status{string(s.Phase), s.Ready, s.Profile, s.Role, s.Digest, s.Exit, s.Detail, nil}
	for _, r := range s.Rows {
		st.Rows = append(st.Rows, StatusRow{ID: r.ID, State: string(r.State), WaitsFor: r.WaitsFor})
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	return append(b, '\n')
}

// patchFile returns a --patch file. A relative path that stays under the working
// directory is read through it and keeps its relative name in provenance; any other
// is read from the root of the file system.
func patchFile(p string) boot.File {
	if clean := path.Clean(filepath.ToSlash(p)); !filepath.IsAbs(p) && fs.ValidPath(clean) {
		return boot.File{FS: os.DirFS("."), Path: clean}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	vol := filepath.VolumeName(abs)
	return boot.File{FS: os.DirFS(vol + string(filepath.Separator)), Path: filepath.ToSlash(strings.TrimPrefix(abs, vol+string(filepath.Separator)))}
}

// overlay serves the files of first, and those of second where first has none.
type overlay struct{ first, second fs.FS }

func (o overlay) Open(name string) (fs.File, error) {
	f, err := o.first.Open(name)
	if err != nil && o.second != nil && errors.Is(err, fs.ErrNotExist) {
		return o.second.Open(name)
	}
	return f, err
}
