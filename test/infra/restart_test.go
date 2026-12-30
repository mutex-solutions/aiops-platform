// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	loaddriver "github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/internal/restartgate"
)

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

// The two hosts of the case (doc.go).
const (
	onBinary = "binary"
	onSite   = "site"
)

// host is a process that runs the load driver.
type host struct {
	dir      string         // the runtime directory of its home
	peers    map[int]string // its servers beside the database, by their port
	database map[string]string
	binary   string // the file that it runs, "" for a site

	// Of a process that the case started; nil for a site, which its owner watches.
	ended <-chan struct{}
	code  func() int
	stop  func() []string // ends it, and says what it left

	// shared says that the machine has other work: an operation that it starts late is in the
	// report and fails no bound. A late start is of the machine, never of the provider.
	shared bool
}

// limits are those of the release. The host runs with them, and bound 5 is their drain
// deadline.
func limits(t testing.TB) boot.Limits {
	t.Helper()
	l, err := boot.ParseLimits("dist/limits.yaml", []byte(harness.ReleaseLimits))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// objectStore is the port of the object store, by which the driver knows its connections.
func objectStore(t testing.TB) map[int]string {
	t.Helper()
	u, err := url.Parse(os.Getenv("AIOPS_TEST_S3"))
	if err != nil || u.Host == "" {
		t.Fatal("AIOPS_TEST_S3 is no URL of an object store") // its text holds a key
	}
	port, err := strconv.Atoi(cmp.Or(u.Port(), map[string]string{"http": "80", "https": "443"}[u.Scheme]))
	if err != nil {
		t.Fatal("AIOPS_TEST_S3 has no port")
	}
	return map[int]string{port: "s3"}
}

// poolSize pins the runtime and platform logins, not every pool of sql-platform, whose migration
// and role admin pools stay as they are. The pools of a measured site have a fixed size
// (test/dist/plugins/load-driver/internal/run). Eight is that of the ADR-045 measurement; with
// four the load of decision 40 waits for connections, and its last result came after 6 s.
const poolSize = 8

// startBinary runs aiops-test on a fresh home and a fresh database, and returns once every
// row of the suite is ACTIVE.
func startBinary(t *testing.T) *host {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Fatal("AIOPS_TEST_DSN is unset: the case runs on PostgreSQL")
	}
	h := &host{binary: harness.Binary(t), peers: objectStore(t)}
	db := sqlfake.New(t)
	if err := smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	settings, err := smokeboot.Column(t.Context(), db, `SELECT name || '=' || setting FROM pg_settings WHERE name IN
		('server_version', 'fsync', 'synchronous_commit', 'full_page_writes', 'max_connections', 'shared_buffers')`)
	if err != nil {
		t.Fatal(err)
	}
	h.database = map[string]string{}
	for _, s := range settings {
		name, value, _ := strings.Cut(s, "=")
		h.database[name] = value
	}
	// The mount that holds the data, as the server sees it.
	files, err := smokeboot.Column(t.Context(), db, `SELECT split_part(m, ' ', 3) FROM string_to_table(pg_read_file('/proc/self/mounts', true), E'\n') m
		WHERE starts_with(current_setting('data_directory') || '/', rtrim(split_part(m, ' ', 2), '/') || '/') AND m <> ''
		ORDER BY length(split_part(m, ' ', 2)) DESC LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 1 { // none where the server has no such file
		h.database[fileSystem] = files[0]
	}
	if os.Getenv(testDatabaseVar) == inMemory && h.database[fileSystem] != tmpfs {
		t.Fatalf("the database is on %q, with %s=%s", files, testDatabaseVar, inMemory)
	}
	refs, err := smokeboot.Refs(db.DSN, db.RolePrefix, os.Getenv("AIOPS_TEST_S3"))
	if err != nil {
		t.Fatal(err)
	}
	poolRefs(t, refs) // both logins of the load, as X5 and the full shape have them
	h.database["connections of each pool"] = strconv.Itoa(poolSize)
	dir := t.TempDir()
	site := []any{db.RolePrefix}
	for range 3 { // the listeners, which keep their addresses over a restart
		site = append(site, proc.Address(t))
	}
	refs["site.yml"] = fmt.Appendf(nil, `- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]q}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]q}}
- {id: durable, config: {rolePrefix: %[1]q}}
- {id: http-server, config: {listen: {public: "%[2]s", internal: "%[3]s", edge: "%[4]s"}}}
`, site...)
	for name, data := range refs {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sessions := func() (counts []restartgate.Count, err error) {
		roles, err := smokeboot.Column(t.Context(), db, `SELECT usename::text FROM pg_stat_activity
			WHERE datname = current_database() AND starts_with(usename, '`+db.RolePrefix+`')`)
		for _, r := range roles {
			counts = append(counts, restartgate.Count{Owner: r, Count: 1})
		}
		return counts, err
	}

	before := own(t)
	var p *harness.Proc
	// What the start needs, a registry, ends with this test and is none of the process.
	if !t.Run("start", func(t *testing.T) {
		p, err = harness.Start(t, h.binary, harness.Options{Profile: "self-host-full-shape", Role: "all", Limits: harness.ReleaseLimits, RefsDir: dir,
			Env: []string{teststate.LedgerVar + "=1"}, Patches: []string{harness.PatchFile("full-shape.toys.yml"), filepath.Join(dir, "site.yml")}})
		if err != nil {
			t.Fatal(err)
		}
	}) {
		t.FailNow()
	}
	t.Cleanup(func() {
		p.Release()
		if t.Failed() {
			t.Logf("the output of the process:\n%s", tail(p.Output(), 200))
		}
	})
	h.dir, h.ended, h.code = p.RunDir(), p.Exited(), p.Code
	h.stop = func() (left []string) {
		if code := p.Stop(limits(t).ShutdownBound + 10*time.Second); code != boot.ExitOK {
			left = append(left, fmt.Sprintf("the process ended with exit %d after SIGTERM", code))
		}
		var found []string
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			after := own(t)
			if after.Sessions, err = sessions(); err != nil {
				return append(left, "the sessions after the process: "+err.Error())
			}
			if found = restartgate.Leaks(before, after); len(found) == 0 || time.Now().After(end) {
				break
			}
		}
		for _, f := range found {
			left = append(left, "after the end of the process: "+f)
		}
		return left
	}
	rows := append(Providers(), "load", "load-driver")
	if s, ok := p.Until(time.Minute, func(s harness.Snapshot) bool {
		return s.Running() && s.Status.Ready && !slices.ContainsFunc(rows, func(id string) bool { return s.RowState(id) != "ACTIVE" })
	}); !ok {
		t.Fatalf("not every row is ACTIVE: %+v", s.Status)
	}
	time.Sleep(5 * time.Second) // the queue library starts its maintenance some seconds after it leads
	return h
}

// own is what this process owns: the baseline of the harness (s0-spike-criteria.md section
// 10). Its heap holds the report, so it is no part of it.
func own(t testing.TB) restartgate.Resources {
	t.Helper()
	r, err := restartgate.Process(restartgate.Ports{})
	if err != nil {
		t.Fatal(err)
	}
	r.Quiet, r.Heap = true, 0
	return r
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// attach takes the running process whose home AIOPS_RESTART_HOME names.
func attach(t *testing.T) *host {
	t.Helper()
	home := os.Getenv("AIOPS_RESTART_HOME")
	h := &host{dir: runfile.Dir(home), peers: objectStore(t)}
	if _, err := os.Stat(h.dir); home == "" || err != nil {
		t.Fatal("AIOPS_RESTART_HOME names no home of a running process")
	}
	return h
}

// record is the report of one run, as its lines have it.
type record struct {
	provider string
	begun    time.Time // the command was given
	baseline restartgate.Resources
	cycles   []cycle
	problems []string // what else fails the run
}

// cycle is one line of the driver with what the kernel says of it.
type cycle struct {
	loaddriver.Line
	Unload  []span         `json:"unload,omitempty"`
	LeftOut map[string]int `json:"idsLeftOut,omitempty"` // of each list of ids, beyond maxIDs
}

// maxIDs is how many ids of each list a line of the report names. A run that fails may have
// all 6,000 of each cycle, and its report is committed too.
const maxIDs = 100

// span is how long one fiber took to unload, and with the ledger of the kernel the two parts
// of it: until its first effect was disposed, which waits for its leases and for the fibers
// that need it, and from there to the end.
type span struct {
	Plugin  string        `json:"plugin"`
	Unload  time.Duration `json:"unload"`
	Drain   time.Duration `json:"drain,omitempty"`
	Dispose time.Duration `json:"dispose,omitempty"`
}

// run gives cmd to the driver of h and reads its report until the end of the run, or of the
// process.
func (h *host) run(t testing.TB, cmd loaddriver.Command) *record {
	t.Helper()
	var last loaddriver.Command
	if data, err := os.ReadFile(filepath.Join(h.dir, loaddriver.Control)); err == nil {
		_ = json.Unmarshal(data, &last)
	}
	cmd.Seq, cmd.Peers = last.Seq+1, h.peers
	body, err := json.Marshal(cmd)
	if err == nil {
		err = runfile.Write(h.dir, loaddriver.Control, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	r := &record{provider: cmd.Provider, begun: time.Now()}
	settle := cmp.Or(cmd.Settle, 2*time.Minute)
	bound := cmd.Before + time.Duration(cmd.Cycles)*(cmd.Before+cmd.After) + 2*cmd.Complete + 3*cmd.OpTimeout + settle + time.Minute
	var first string
	for end, over := time.Now().Add(bound), false; ; time.Sleep(100 * time.Millisecond) {
		select {
		case <-h.ended:
			over = true // what it wrote is read once more
		default:
		}
		data, _ := os.ReadFile(filepath.Join(h.dir, loaddriver.Report))
		lines := decode[cycle](data)
		if len(lines) > 0 && lines[0].Seq == cmd.Seq {
			// The driver of another process finds the command too, and begins the report anew.
			line, _, _ := strings.Cut(string(data), "\n")
			if first = cmp.Or(first, line); line != first {
				r.problems = append(r.problems, "the run began anew: the process was replaced")
				over = true
			}
			if over = over || lines[len(lines)-1].Done; over {
				r.take(lines)
			}
		}
		if over {
			break
		}
		if time.Now().After(end) {
			r.take(lines)
			r.problems = append(r.problems, fmt.Sprintf("the run did not end within %s", bound))
			break
		}
	}
	h.kernel(r, cmd)
	return r
}

func (r *record) take(lines []cycle) {
	for _, l := range lines {
		r.problems = append(r.problems, l.Notes...)
		if l.Error != "" {
			r.problems = append(r.problems, l.Error)
		}
		if l.Baseline != nil {
			r.baseline = *l.Baseline
		}
		if l.Cycle != nil {
			r.cycles = append(r.cycles, l)
		}
	}
}

// decode reads JSON values up to the end, or to one that is not whole yet.
func decode[T any](data []byte) (out []T) {
	for dec := json.NewDecoder(bytes.NewReader(data)); ; {
		var v T
		if dec.Decode(&v) != nil {
			return out
		}
		out = append(out, v)
	}
}

// kernel holds the cycles of r against the ledger of the kernel, where the process of h
// writes one: the fibers have to be the same, and it alone says which of them leaked and when
// each was drained. Of a process that ended in a cycle it makes what it has of that cycle.
func (h *host) kernel(r *record, cmd loaddriver.Command) {
	var events []restartgate.Event
	if h.ended != nil {
		data, _ := os.ReadFile(filepath.Join(h.dir, teststate.LedgerFile))
		events = decode[restartgate.Event](data)
		if len(events) == 0 {
			r.problems = append(r.problems, "the process wrote no ledger of the kernel")
		}
		if slices.ContainsFunc(events, func(e restartgate.Event) bool { return e.Kind == "overflow" }) {
			r.problems = append(r.problems, "the ledger of the kernel is not whole")
		}
		select {
		case <-h.ended:
			r.problems = append(r.problems, fmt.Sprintf("the process ended with exit %d", h.code()))
			if len(r.cycles) < cmd.Cycles {
				if c, ok := cut(events, r, cmd); ok {
					r.cycles = append(r.cycles, cycle{Line: loaddriver.Line{Seq: cmd.Seq, Cycle: &c}})
				}
			}
		default:
		}
	}
	for i := range r.cycles {
		c := r.cycles[i].Cycle
		end := c.Requested.Add(cmd.After)
		var known map[uint64]restartgate.Fiber
		if len(events) > 0 {
			known = map[uint64]restartgate.Fiber{}
			within := slices.DeleteFunc(slices.Clone(events), func(e restartgate.Event) bool { return e.At.After(end) })
			for _, f := range restartgate.Fibers(within, c.Requested) {
				known[f.ID] = f
			}
			if len(known) != len(c.Fibers) {
				r.problems = append(r.problems, fmt.Sprintf("cycle %d: the ledger of the kernel holds the unload of %d fibers, and the driver saw %d", c.N, len(known), len(c.Fibers)))
			}
		}
		for j := range c.Fibers {
			f := &c.Fibers[j]
			s := span{Plugin: f.Plugin, Unload: f.Unloaded.Sub(f.Unloading)}
			k, ok := known[f.ID]
			switch {
			case known == nil:
			case !ok:
				r.problems = append(r.problems, fmt.Sprintf("cycle %d: the ledger of the kernel holds no unload of %s", c.N, f))
			default:
				f.Leaked = k.Leaked
				if f.Drained.IsZero() {
					f.Drained = k.Drained
				}
				if k.Drained.IsZero() { // it had no effect
					k.Drained = k.Unloaded
				}
				s.Drain, s.Dispose = k.Drained.Sub(k.Unloading), k.Unloaded.Sub(k.Drained)
			}
			if !f.Unloading.IsZero() && !f.Unloaded.IsZero() {
				r.cycles[i].Unload = append(r.cycles[i].Unload, s)
			}
		}
	}
}

// cut is the cycle in which the process ended, from the ledger alone: what unloaded since the
// provider did, up to the deadline that a fiber passed, since a process that leaked a fiber
// takes the rest of its tree down. It has no process id: bound 1 is that the process stays.
func cut(events []restartgate.Event, r *record, cmd loaddriver.Command) (c restartgate.Cycle, ok bool) {
	after := r.begun
	if n := len(r.cycles); n > 0 {
		after = r.cycles[n-1].Cycle.Requested.Add(cmd.After)
	}
	i := slices.IndexFunc(events, func(e restartgate.Event) bool {
		return e.At.After(after) && e.Kind == "state" && e.State == kernel.Unloading && path.Base(e.Plugin) == cmd.Provider
	})
	if i < 0 || r.baseline.Heap == 0 {
		return c, false
	}
	c = restartgate.Cycle{Provider: cmd.Provider, N: len(r.cycles) + 1, Requested: events[i].At}
	last := slices.IndexFunc(events[i:], func(e restartgate.Event) bool {
		return e.Kind == "deadline" && (e.Label == "drain" || e.Label == "dispose")
	})
	if last < 0 {
		last = len(events[i:]) - 1
	}
	c.Fibers = restartgate.Fibers(events[i:i+last+1], c.Requested)
	return c, true
}

// hostNote is the variable that says of the host what none of its files does, as that others
// share it. It is in the report of each provider, which may be read alone.
const hostNote = "AIOPS_RESTART_HOST_NOTE"

// verdict is the last line of the report of a provider.
type verdict struct {
	Provider   string                       `json:"provider"`
	Host       string                       `json:"host,omitempty"`                // AIOPS_RESTART_HOST_NOTE
	LateIsFree bool                         `json:"lateStartsNotJudged,omitempty"` // host.shared
	Config     restartgate.Config           `json:"config"`
	Fault      string                       `json:"fault,omitempty"`
	Acceptance bool                         `json:"acceptance"` // the run has the scale of decision 40
	Verdict    string                       `json:"verdict"`
	Bounds     []restartgate.Bound          `json:"bounds"`
	Problems   []string                     `json:"problems,omitempty"`
	Unload     map[string]map[string]spread `json:"unload"`    // by plugin: unload, drain and dispose
	LeaseCost  spread                       `json:"leaseCost"` // the worst of the cycles
	Trends     map[string]restartgate.Trend `json:"trends"`
}

// spread is a time over the cycles of a run.
type spread struct {
	N   int           `json:"n"`
	P50 time.Duration `json:"p50"`
	P99 time.Duration `json:"p99"`
	Max time.Duration `json:"max"`
}

func spreadOf(d []time.Duration) spread {
	return spread{N: len(d), P50: restartgate.Quantile(d, 0.5), P99: restartgate.Quantile(d, 0.99), Max: restartgate.Quantile(d, 1)}
}

func (r *record) judge(cmd loaddriver.Command, shared bool) verdict {
	var cycles []restartgate.Cycle
	parts := map[string]map[string][]time.Duration{}
	v := verdict{Provider: cmd.Provider, Host: redact([]string{os.Getenv(hostNote)})[0], LateIsFree: shared, Config: cmd.Config, Fault: cmd.Fault, Acceptance: cmd.Acceptance() && cmd.Fault == "" && !shared, Unload: map[string]map[string]spread{}}
	for _, c := range r.cycles {
		one := *c.Cycle
		if shared {
			one.Ops.Late, one.After.Late = 0, 0
		}
		cycles = append(cycles, one)
		for _, s := range c.Unload {
			if parts[s.Plugin] == nil {
				parts[s.Plugin] = map[string][]time.Duration{}
			}
			p := parts[s.Plugin]
			p["unload"] = append(p["unload"], s.Unload)
			if s.Drain+s.Dispose > 0 {
				p["drain"], p["dispose"] = append(p["drain"], s.Drain), append(p["dispose"], s.Dispose)
			}
		}
		if l := c.LeaseCost; l != nil {
			v.LeaseCost = spread{N: v.LeaseCost.N + l.Samples, P50: max(v.LeaseCost.P50, l.P50), P99: max(v.LeaseCost.P99, l.P99), Max: max(v.LeaseCost.Max, l.Max)}
		}
	}
	for plugin, p := range parts {
		v.Unload[plugin] = map[string]spread{}
		for name, d := range p {
			v.Unload[plugin][name] = spreadOf(d)
		}
	}
	v.Bounds = restartgate.Evaluate(cmd.Config, cycles, r.baseline)
	v.Trends = restartgate.Trends(r.baseline, cycles)
	v.Problems = r.problems
	if v.Verdict = restartgate.Verdict(cmd.Config, v.Bounds); len(v.Problems) > 0 {
		v.Verdict = "failed"
	}
	return v
}

// report writes the lines of a run, without the paths and the addresses that an error or a
// stack has. The files of a reading keep their names alone: the log of the run has the paths.
func (r *record) report(w io.Writer, v verdict) error {
	type line struct {
		Provider string `json:"provider"`
		cycle
	}
	enc := json.NewEncoder(w)
	names := func(paths []string) (names []string) {
		for _, p := range paths {
			names = append(names, filepath.Base(p))
		}
		return names
	}
	baseline := r.baseline
	baseline.Files = names(baseline.Files)
	err := enc.Encode(line{r.provider, cycle{Line: loaddriver.Line{Baseline: &baseline}}})
	for _, c := range r.cycles {
		c.Notes = redact(c.Notes)
		one := *c.Cycle // it was judged with every id
		c.Cycle, c.LeftOut = &one, map[string]int{}
		one.Use.Files = names(one.Use.Files)
		for name, ids := range map[string]*[]string{"lost": &one.Ops.Lost, "falseAcks": &one.Ops.FalseAcks, "slow": &one.Ops.Slow, "unserved": &one.Ops.Unserved,
			"reordered": &one.Ops.Reordered, "duplicates": &one.Ops.Duplicates} {
			if n := len(*ids) - maxIDs; n > 0 {
				c.LeftOut[name], *ids = n, (*ids)[:maxIDs]
			}
		}
		err = errors.Join(err, enc.Encode(line{r.provider, c}))
	}
	v.Problems, v.Bounds = redact(v.Problems), slices.Clone(v.Bounds)
	for i := range v.Bounds {
		v.Bounds[i].Observed = redact([]string{v.Bounds[i].Observed})[0]
	}
	return errors.Join(err, enc.Encode(v))
}

var (
	address  = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b|\[[0-9a-fA-F:]+\]:\d+`)
	filePath = regexp.MustCompile(`(^|[^\w.])(?:/[^\n":]*?\.s\.PGSQL\.\d+(?: \([^)\n]*\))?|/[\w.@+~-]+(?:/[\w.@+~-]+)+)`)
)

func redact(text []string) (out []string) {
	for _, s := range text {
		out = append(out, address.ReplaceAllString(filePath.ReplaceAllString(s, "${1}<path>"), "<address>"))
	}
	return out
}

// arm is what one provider gave, in invocation.json.
type arm struct {
	Verdict         string           `json:"verdict"`
	Cycles          int              `json:"cycles"`
	Scheduled       int              `json:"scheduled"`
	Acknowledged    int              `json:"acknowledged"`
	Completed       int              `json:"completed"`
	Late            int              `json:"startedLate"`
	Retries         int              `json:"retries"`
	Redelivered     int              `json:"redelivered"`
	RecoveryMaxMs   float64          `json:"recoveryMaxMs"`
	CompletionMaxMs float64          `json:"completionMaxMs"` // after the recovery or the acknowledgement
	UnloadMaxMs     float64          `json:"unloadMaxMs"`
	StartedUTC      time.Time        `json:"startedUTC"`
	EndedUTC        time.Time        `json:"endedUTC"`
	Argv            []string         `json:"argv"`
	Host            map[string]any   `json:"host"`      // as it was when this one began: its preflight
	Noise           map[string]int64 `json:"hostNoise"` // while it ran (s0-spike-criteria.md section 4)
	ReportSHA256    string           `json:"reportSHA256"`
}

// invocation is invocation.json, in the form of the results of S0.
type invocation struct {
	Classification string            `json:"classification"`
	Status         string            `json:"status"`
	Commit         string            `json:"commit"`
	Environment    map[string]string `json:"environment"`
	Database       map[string]string `json:"database,omitempty"`
	Executable     string            `json:"executableSHA256,omitempty"`
	Host           map[string]any    `json:"host"`
	Arms           map[string]arm    `json:"arms"`
	Limits         []string          `json:"limits"` // why the results are no more than they are
}

// fileSystem is the entry of host.database that says what its data are on, and tmpfs what it
// says of one that keeps them in memory. testDatabaseVar asks tools/teststores for such a one.
const (
	fileSystem = "file system of the data"
	tmpfs      = "tmpfs"

	testDatabaseVar = "AIOPS_TEST_DATABASE"
)

func newInvocation(h *host) (inv invocation, err error) {
	inv = invocation{Classification: "restart of the infrastructure providers in place under load, host " + map[bool]string{true: onSite, false: onBinary}[h.binary == ""],
		Environment: map[string]string{}, Database: h.database, Arms: map[string]arm{}}
	commit, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if inv.Commit = strings.TrimSpace(string(commit)); err != nil {
		inv.Commit = "unknown"
	}
	// The results are new files; a source that differs is a tracked one.
	if changed, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output(); err != nil || len(changed) > 0 {
		inv.Limits = append(inv.Limits, "The sources are not those of the commit, or git cannot tell.")
	}
	if h.database[fileSystem] == tmpfs {
		inv.Limits = append(inv.Limits, "The database keeps its data in memory, so a flush of its log costs nothing: the run says nothing of a disk.")
	}
	for _, name := range []string{"GOMAXPROCS", "GOTOOLCHAIN", "GOFLAGS"} {
		if v := os.Getenv(name); v != "" {
			inv.Environment[name] = v
		}
	}
	for _, kv := range os.Environ() {
		if name, v, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "AIOPS_RESTART_") && !slices.Contains([]string{"AIOPS_RESTART_REPORT", "AIOPS_RESTART_HOME", "AIOPS_RESTART_PROVIDER", hostNote}, name) {
			inv.Environment[name] = v
		}
	}
	if h.binary != "" {
		b, err := os.ReadFile(h.binary)
		if err != nil {
			return inv, err
		}
		sum := sha256.Sum256(b)
		inv.Executable = hex.EncodeToString(sum[:])
		info, err := buildinfo.ReadFile(h.binary)
		if err != nil {
			return inv, err
		}
		for _, s := range info.Settings {
			if s.Key == "-race" && s.Value == "true" {
				inv.Limits = append(inv.Limits, "The binary has the race detector, so no time in it is that of a release.")
			}
		}
	}
	load, _, _ := strings.Cut(first("/proc/loadavg", ""), " ")
	inv.Host = map[string]any{"platform": runtime.GOOS + "/" + runtime.GOARCH, "kernel": first("/proc/sys/kernel/osrelease", ""), "cpu": first("/proc/cpuinfo", "model name"),
		"logicalCPUs": runtime.NumCPU(), "cpuAffinity": first("/proc/self/status", "Cpus_allowed_list"), "gomaxprocs": runtime.GOMAXPROCS(0),
		"memoryTotal": first("/proc/meminfo", "MemTotal"), "memoryAvailable": first("/proc/meminfo", "MemAvailable"), "swapTotal": first("/proc/meminfo", "SwapTotal"),
		"swapFree": first("/proc/meminfo", "SwapFree"), "loadAverage1m": load, "go": runtime.Version(),
		"cgroupCPUMax": first("/sys/fs/cgroup/cpu.max", ""), "cgroupMemoryMax": first("/sys/fs/cgroup/memory.max", "")}
	if note := redact([]string{os.Getenv(hostNote)})[0]; note != "" {
		inv.Host["note"] = note
	}
	return inv, nil
}

// first is the value of the first line of file that starts with name, or its first line.
func first(file, name string) string {
	data, _ := os.ReadFile(file)
	for line := range strings.Lines(string(data)) {
		if name == "" {
			return strings.TrimSpace(line)
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == name {
			return strings.TrimSpace(v)
		}
	}
	return "not exposed"
}

// noise counts what the host does that disturbs a run, from its start. The load of decision 40
// needs about two processors with the race detector: where others leave it less, operations wait
// for one, and bounds 3 and 4 fail with no fault of the provider. The kernel gives the wait as a
// part of all processors of the host.
func noise() map[string]int64 {
	n := map[string]int64{}
	if _, total, ok := strings.Cut(first("/proc/pressure/cpu", ""), "total="); ok { // some task of the host waited
		n["cpu_waited_us"], _ = strconv.ParseInt(total, 10, 64)
	}
	for file, names := range map[string][]string{"/proc/vmstat": {"pswpin", "pswpout"}, "/sys/fs/cgroup/cpu.stat": {"nr_throttled"}} {
		data, _ := os.ReadFile(file)
		for line := range strings.Lines(string(data)) {
			if f := strings.Fields(line); len(f) == 2 && slices.Contains(names, f[0]) {
				n[f[0]], _ = strconv.ParseInt(f[1], 10, 64)
			}
		}
	}
	return n
}

// invocationFile is beside each report of a directory of results.
const invocationFile = "invocation.json"

// add puts the arm of v into the invocation beside the report. The arms of one invocation are
// of one commit and one kind of host: results of two are no one run. Runs that end at the
// same time add theirs one after the other.
func (inv invocation) add(report string, a arm, v verdict) error {
	dir, err := os.Open(filepath.Dir(report))
	if err != nil {
		return err
	}
	defer dir.Close() // with its lock
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	file := filepath.Join(dir.Name(), invocationFile)
	if data, err := os.ReadFile(file); err == nil {
		var old invocation
		if err := json.Unmarshal(data, &old); err != nil {
			return err
		}
		if old.Commit != inv.Commit || old.Classification != inv.Classification || old.Executable != inv.Executable {
			return fmt.Errorf("%s beside the report is of another commit, binary or host", invocationFile)
		}
		old.Limits = append(old.Limits, inv.Limits...)
		inv = old
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, c := range []struct {
		is   bool
		text string
	}{
		{!v.Acceptance, "A run at a smaller scale than that of decision 40, or with a fault, is no acceptance."},
		{v.Config.Cycles < restartgate.FullCycles, fmt.Sprintf("Fewer than the %d cycles of the full run.", restartgate.FullCycles)},
		{true, "Candidate evidence only; acceptance is the decision of a reviewer."},
	} {
		if c.is && !slices.Contains(inv.Limits, c.text) {
			inv.Limits = append(inv.Limits, c.text)
		}
	}
	slices.Sort(inv.Limits)
	inv.Limits = slices.Compact(inv.Limits)
	inv.Arms[v.Provider] = a
	passed := 0
	for _, a := range inv.Arms {
		if strings.HasPrefix(a.Verdict, "passed") {
			passed++
		}
	}
	inv.Status = fmt.Sprintf("%d of %d providers passed, of %d", passed, len(inv.Arms), len(Providers()))
	body, err := json.MarshalIndent(inv, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(body, '\n'), 0o644)
}

// restart is the case for one provider: it runs cmd on the host that start gives, ends the
// process where it is one of the case, writes the report, and returns the verdict.
func restart(t *testing.T, start func(*testing.T) *host, cmd loaddriver.Command, report string) verdict {
	t.Helper()
	cmd.Drain = limits(t).DrainDeadline
	var out io.Writer = io.Discard
	if report != "" {
		// The files of a run stay: they may be evidence.
		f, err := os.OpenFile(report, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if st, err := f.Stat(); err == nil && st.Size() == 0 { // no run began
				_ = os.Remove(report)
			}
			_ = f.Close()
		})
		out = f
	}
	h := start(t)
	inv, err := newInvocation(h)
	if err != nil {
		t.Fatal(err)
	}
	a := arm{StartedUTC: time.Now().UTC(), Argv: []string{"go", "test", "-count=1", "-timeout", flag.Lookup("test.timeout").Value.String(), "-v",
		"-run", flag.Lookup("test.run").Value.String(), "./test/infra"}, Host: inv.Host, Noise: noise()}
	r := h.run(t, cmd)
	if h.stop != nil && !closed(h.ended) {
		r.problems = append(r.problems, h.stop()...)
	}
	for name, n := range noise() {
		a.Noise[name] = n - a.Noise[name]
	}
	a.EndedUTC = time.Now().UTC()
	v := r.judge(cmd, h.shared)
	sum := sha256.New()
	if err := r.report(io.MultiWriter(out, sum), v); err != nil {
		t.Fatal(err)
	}
	a.Verdict, a.Cycles, a.ReportSHA256 = v.Verdict, len(r.cycles), hex.EncodeToString(sum.Sum(nil))
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	for _, c := range r.cycles {
		o := c.Cycle.Ops
		a.Scheduled, a.Acknowledged, a.Completed = a.Scheduled+o.Scheduled, a.Acknowledged+o.Acked, a.Completed+o.Completed
		a.Late, a.Retries, a.Redelivered = a.Late+o.Late, a.Retries+o.Retries, a.Redelivered+o.Redelivered
		a.RecoveryMaxMs, a.CompletionMaxMs = max(a.RecoveryMaxMs, ms(c.Cycle.Settled), ms(c.Cycle.Ready)), max(a.CompletionMaxMs, ms(o.Latest))
		for _, s := range c.Unload {
			a.UnloadMaxMs = max(a.UnloadMaxMs, ms(s.Unload))
		}
	}
	if report != "" {
		if err := inv.add(report, a, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range v.Bounds {
		t.Logf("%s: bound %d, %s: pass %t: %s", v.Provider, b.ID, b.Name, b.Pass, b.Observed)
	}
	for plugin, u := range v.Unload {
		if path.Base(plugin) == v.Provider {
			t.Logf("%s: its unload: %+v", v.Provider, u)
		}
	}
	t.Logf("%s: %s, a lease costs %+v; in %s the host had %v", v.Provider, v.Verdict, v.LeaseCost, a.EndedUTC.Sub(a.StartedUTC).Round(time.Second), a.Noise)
	return v
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// hold fails t for each bound that v fails, and for whatever else is wrong with the run.
func (v verdict) hold(t testing.TB) {
	t.Helper()
	for _, b := range v.Bounds {
		if !b.Pass {
			t.Errorf("%s: bound %d, %s: %s; want %s", v.Provider, b.ID, b.Name, b.Observed, b.Limit)
		}
	}
	for _, p := range v.Problems {
		t.Errorf("%s: %s", v.Provider, p)
	}
}

// TestRestart is the restart case (ADR-064 decision 40; doc.go has its variables).
func TestRestart(t *testing.T) {
	where := os.Getenv("AIOPS_RESTART_HOST")
	if where == "" {
		t.Skip("AIOPS_RESTART_HOST is unset: the case takes ten minutes and more for each provider")
	}
	if where != onBinary && where != onSite {
		t.Fatalf("AIOPS_RESTART_HOST is %s or %s, got %q", onBinary, onSite, where)
	}
	cfg, err := restartgate.FromEnv(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	providers := Providers()
	if cfg.Provider != "" {
		if !slices.Contains(providers, cfg.Provider) {
			t.Fatalf("AIOPS_RESTART_PROVIDER is one of %q, got %q", providers, cfg.Provider)
		}
		providers = []string{cfg.Provider}
	}
	report := os.Getenv("AIOPS_RESTART_REPORT")
	if report != "" && len(providers) > 1 {
		t.Fatal("AIOPS_RESTART_REPORT is the report of one provider: name it with AIOPS_RESTART_PROVIDER")
	}
	for _, provider := range providers {
		t.Run(provider, func(t *testing.T) {
			cmd := loaddriver.Command{Config: cfg, Fault: os.Getenv("AIOPS_RESTART_FAULT")}
			cmd.Provider = provider
			restart(t, map[string]func(*testing.T) *host{onBinary: startBinary, onSite: attach}[where], cmd, report).hold(t)
		})
	}
}

// short is a run of one cycle that a suite of cases has the time for, at a fifth of the rate of
// decision 40: whether a shared machine carries the whole of it says nothing of the provider.
// Of the time after the request bounds 2 and 4 need 10 s. The rest is for a request that comes
// late, since the work in flight opens late on a slow machine: with little of it, ids of bound 4
// fell past the end.
func short(t testing.TB, provider string) loaddriver.Command {
	t.Helper()
	reduced := map[string]string{"AIOPS_RESTART_PROVIDER": provider, "AIOPS_RESTART_CYCLES": "1", "AIOPS_RESTART_BEFORE": "5s", "AIOPS_RESTART_AFTER": "25s",
		"AIOPS_RESTART_RATE": "20", "AIOPS_RESTART_RECOVERY_IDS": "100"}
	cfg, err := restartgate.FromEnv(func(name string) string { return reduced[name] })
	if err != nil {
		t.Fatal(err)
	}
	return loaddriver.Command{Config: cfg}
}

func needStores(t testing.TB) {
	t.Helper()
	if testing.Short() || os.Getenv("AIOPS_TEST_DSN") == "" || os.Getenv("AIOPS_TEST_S3") == "" {
		t.Skip("it takes minutes and both test stores, and infra-suites runs it")
	}
}

// busy is startBinary on a machine that runs other cases too.
func busy(t *testing.T) *host {
	t.Helper()
	h := startBinary(t)
	h.shared = true
	return h
}

// TestRestartShort runs the command of the restart case for one cycle, on the provider that every
// other one needs and on the one whose operations are its requests, and holds it to every bound.
// Its report says that it is no acceptance. TestRestart and X5 have the rate of decision 40. Each
// operation waits for a flush of the log of the database, so infra-suites keeps that in memory in CI
// (testDatabaseVar), as X5 does.
func TestRestartShort(t *testing.T) {
	needStores(t)
	for _, provider := range []string{"sql-postgres", restartgate.HTTPServer} {
		t.Run(provider, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), provider+".jsonl")
			v := restart(t, busy, short(t, provider), report)
			v.hold(t)
			if v.Acceptance || v.Verdict != "passed at a reduced scale: no acceptance" {
				t.Errorf("the verdict is %q, acceptance %t", v.Verdict, v.Acceptance)
			}
			for _, part := range []string{"unload", "drain", "dispose"} {
				if u := v.Unload["aiops/"+provider][part]; u.N != 1 || u.Max <= 0 {
					t.Errorf("the report has the %s of %s as %+v", part, provider, u)
				}
			}
			checkReport(t, report, v)
		})
	}
}

// checkReport reads the two files of a run as a reader of the results does.
func checkReport(t *testing.T, report string, v verdict) {
	t.Helper()
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	lines := decode[struct {
		Provider        string
		Baseline, Cycle json.RawMessage
		Verdict         string
	}](data)
	if len(lines) != 3 || lines[0].Baseline == nil || lines[1].Cycle == nil || lines[2].Verdict != v.Verdict {
		t.Errorf("the report has %d lines, want the baseline, the cycle and the verdict:\n%s", len(lines), data)
	}
	for _, l := range lines {
		if l.Provider != v.Provider {
			t.Errorf("a line of the report is of the provider %q", l.Provider)
		}
	}
	body, err := os.ReadFile(filepath.Join(filepath.Dir(report), invocationFile))
	if err != nil {
		t.Fatal(err)
	}
	var inv invocation
	if err := json.Unmarshal(body, &inv); err != nil {
		t.Fatal(err)
	}
	a, sum := inv.Arms[v.Provider], sha256.Sum256(data)
	if a.Verdict != v.Verdict || a.Cycles != 1 || a.Scheduled != v.Config.Arrivals() || a.ReportSHA256 != hex.EncodeToString(sum[:]) || inv.Database["server_version"] == "" || inv.Executable == "" || a.Host["loadAverage1m"] == nil {
		t.Errorf("%s does not say what ran: %s", invocationFile, body)
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string][]byte{"the report": data, invocationFile: body} {
		if found := address.Find(text); found != nil {
			t.Errorf("%s holds the address %s", name, found)
		}
		for _, private := range []string{root, os.TempDir(), "secret@", "postgres://"} {
			if bytes.Contains(text, []byte(private)) {
				t.Errorf("%s holds %q", name, private)
			}
		}
	}
}

// Each fault that the driver plants fails its bound on the real process, and says what was
// planted. The first three leave the process as it is, so they run on it as on a site; the last
// one passes the drain deadline, for which the launcher replaces the process.
func TestRestartFaults(t *testing.T) {
	needStores(t)
	h := busy(t)
	t.Setenv("AIOPS_RESTART_HOME", filepath.Dir(h.dir))
	for _, c := range []struct {
		fault string
		bound int
		says  string
		start func(*testing.T) *host
	}{
		{loaddriver.DropAck, 3, "1 acknowledged with no write", attach},
		{loaddriver.StopLater, 3, "given up while the provider was there", attach},
		{loaddriver.LeakConn, 6, "descriptors of dialled:public: want 0, got 1", attach},
		{loaddriver.SlowDispose, 5, "leaked", func(*testing.T) *host { return h }},
	} {
		t.Run(c.fault, func(t *testing.T) {
			cmd := short(t, "kv-postgres")
			cmd.Fault, cmd.Rate, cmd.RecoveryIDs, cmd.Before = c.fault, 20, 20, time.Second
			if c.fault != loaddriver.SlowDispose {
				cmd.After = 7 * time.Second
				cmd.Settle = 5 * time.Second    // what is leaked stays for good
				cmd.Complete = 10 * time.Second // and what never ran is waited for
			}
			v := restart(t, func(t *testing.T) *host { h := c.start(t); h.shared = true; return h }, cmd, "")
			for _, b := range v.Bounds {
				switch {
				case b.ID == c.bound:
					if b.Pass || !strings.Contains(b.Observed, c.says) {
						t.Errorf("bound %d: pass %t: %s; want it to say %q", b.ID, b.Pass, b.Observed, c.says)
					}
				case b.ID == 6: // in five seconds no client of HTTP closes a connection at rest
				case !b.Pass && c.fault != loaddriver.SlowDispose:
					t.Errorf("bound %d fails too: %s", b.ID, b.Observed)
				}
			}
			if v.Verdict != "failed" || v.Acceptance {
				t.Errorf("the verdict is %q, acceptance %t", v.Verdict, v.Acceptance)
			}
			replaced := slices.Contains(v.Problems, fmt.Sprintf("the process ended with exit %d", boot.ExitLeak))
			if want := c.fault == loaddriver.SlowDispose; replaced != want || !want && len(v.Problems) > 0 {
				t.Errorf("the problems are %q", v.Problems)
			}
		})
	}
}

// The ledger of the kernel is the second witness of each cycle: it alone knows a leak and the
// drain, and a fiber that it does not have, or that the driver did not see, fails the run.
func TestTheLedgerIsHeldAgainstTheDriver(t *testing.T) {
	start := time.Now()
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	state := func(ms int, fiber uint64, plugin string, from, to kernel.State) restartgate.Event {
		return restartgate.Event{Fiber: fiber, Plugin: plugin, Kind: "state", From: from, State: to, At: at(ms)}
	}
	events := []restartgate.Event{
		state(10, 1, "aiops/kek-local-file", kernel.Active, kernel.Unloading),
		{Fiber: 1, Plugin: "aiops/kek-local-file", Kind: "deadline", Label: "drain", At: at(20)},
		{Fiber: 1, Plugin: "aiops/kek-local-file", Kind: "dispose-effect", Label: "key", At: at(30)},
		state(35, 1, "aiops/kek-local-file", kernel.Unloading, kernel.Pending),
		state(40, 1, "aiops/kek-local-file", kernel.Loading, kernel.Active),
		state(50, 2, "aiops/secrets", kernel.Active, kernel.Unloading),
		state(5000, 3, "aiops/later", kernel.Active, kernel.Unloading), // after the cycle
	}
	h := &host{dir: t.TempDir(), ended: make(chan struct{})}
	r := &record{cycles: []cycle{{Line: loaddriver.Line{Cycle: &restartgate.Cycle{N: 1, Requested: at(5), Fibers: []restartgate.Fiber{
		{ID: 1, Plugin: "aiops/kek-local-file", Unloading: at(10), Unloaded: at(35)}, {ID: 9, Plugin: "aiops-test/load", Unloading: at(10), Unloaded: at(12)}, {ID: 2, Plugin: "aiops/secrets"}}}}}}}
	cmd := loaddriver.Command{Config: restartgate.Config{Provider: "kek-local-file", Cycles: 1, After: time.Second}}
	h.kernel(r, cmd)
	if want := []string{"the process wrote no ledger of the kernel"}; !slices.Equal(r.problems, want) {
		t.Errorf("with no ledger the problems are %q, want %q", r.problems, want)
	}
	r.problems, r.cycles[0].Unload = nil, nil
	var file bytes.Buffer
	for _, e := range events {
		if err := json.NewEncoder(&file).Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(h.dir, teststate.LedgerFile), file.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	h.kernel(r, cmd)
	if want := []string{"cycle 1: the ledger of the kernel holds the unload of 2 fibers, and the driver saw 3",
		"cycle 1: the ledger of the kernel holds no unload of aiops-test/load (fiber 9)"}; !slices.Equal(r.problems, want) {
		t.Errorf("the problems are %q, want %q", r.problems, want)
	}
	if f := r.cycles[0].Cycle.Fibers[0]; !f.Leaked || !f.Drained.Equal(at(30)) {
		t.Errorf("the fiber reads %+v, want it leaked and drained after 30ms", f)
	}
	want := span{Plugin: "aiops/kek-local-file", Unload: 25 * time.Millisecond, Drain: 20 * time.Millisecond, Dispose: 5 * time.Millisecond}
	if got := r.cycles[0].Unload; len(got) != 2 || got[0] != want {
		t.Errorf("the times are %+v, want first %+v", got, want)
	}
}

// A process that takes the place of the one under test finds the command in the home that they
// share and runs it again. Its report is whole, and no run of the case.
func TestARunThatBeginsAnewFails(t *testing.T) {
	h := &host{dir: t.TempDir()}
	go func() {
		for _, heap := range []uint64{1, 2} {
			for { // the command, and the reading of the first report
				time.Sleep(300 * time.Millisecond)
				if _, err := os.Stat(filepath.Join(h.dir, loaddriver.Control)); err == nil {
					break
				}
			}
			line, _ := json.Marshal(loaddriver.Line{Seq: 1, Baseline: &restartgate.Resources{Heap: heap}})
			_ = os.WriteFile(filepath.Join(h.dir, loaddriver.Report), append(line, '\n'), 0o600)
		}
	}()
	r := h.run(t, loaddriver.Command{Config: restartgate.Config{Provider: "kek-local-file", Cycles: 1}})
	if want := []string{"the run began anew: the process was replaced"}; !slices.Equal(r.problems, want) {
		t.Errorf("the problems are %q, want %q", r.problems, want)
	}
}

// The results are committed, so what an error or a stack says of the machine is taken out.
func TestTheReportHoldsNoAddressAndNoPath(t *testing.T) {
	files := func(paths ...string) restartgate.Resources {
		return restartgate.Resources{FDs: []restartgate.Count{{Name: "file", Count: len(paths)}}, Files: paths}
	}
	r := &record{baseline: files("/src/data/kept"), provider: "kek-local-file", problems: []string{"dial tcp 192.0.2.3:5432: refused"}, cycles: []cycle{{Line: loaddriver.Line{
		Cycle: &restartgate.Cycle{Use: files("/src/data/kept", "/src/data/lost")}, Notes: []string{"a worker: github.com/acme/x.run()\n\t/src/build/x/y.go:12 +0x1", "dial unix /run/pg/.s.PGSQL.5432", "dial unix /tmp/pg cluster/.s.PGSQL.5432 (/tmp/pg cluster): refused", "http://[::1]:80 answers"}}}}}
	var out bytes.Buffer
	if err := r.report(&out, r.judge(loaddriver.Command{Config: restartgate.Config{Rate: 1}}, false)); err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"192.0.2.3", "5432", "/src", "/run/pg", "::1", "cluster"} {
		if strings.Contains(out.String(), private) {
			t.Errorf("the report holds %s:\n%s", private, out.String())
		}
	}
	for _, kept := range []string{"github.com/acme/x.run()", "refused", "answers", `"kept","lost"`, "descriptors of file: want 1, got 2"} {
		if !strings.Contains(out.String(), kept) {
			t.Errorf("the report lost %q", kept)
		}
	}
}

// The report of a run that lost every operation of thirty cycles is one that can be committed.
// It says how many ids it leaves out, and the bounds have counted them all.
func TestTheReportOfAFailureIsSmall(t *testing.T) {
	r := &record{provider: "kek-local-file"}
	cmd := loaddriver.Command{Config: restartgate.Config{Rate: 100, Before: 15 * time.Second, After: 45 * time.Second, Cycles: restartgate.FullCycles}}
	for n := range cmd.Cycles {
		c := &restartgate.Cycle{N: n + 1, Ops: restartgate.Ops{Acked: cmd.Arrivals()}}
		for i := range cmd.Arrivals() {
			c.Ops.Lost = append(c.Ops.Lost, fmt.Sprintf("1-1797997520115322736-op-%08d", i))
		}
		r.cycles = append(r.cycles, cycle{Line: loaddriver.Line{Cycle: c}})
	}
	var out bytes.Buffer
	v := r.judge(cmd, false)
	if err := r.report(&out, v); err != nil {
		t.Fatal(err)
	}
	if out.Len() > 1<<20 || !strings.Contains(out.String(), `"idsLeftOut":{"lost":5900}`) {
		t.Errorf("the report has %d bytes, and begins\n%.2000s", out.Len(), out.String())
	}
	if !strings.Contains(v.Bounds[3].Observed, "6000 acknowledged and lost") || len(r.cycles[0].Cycle.Ops.Lost) != 6000 {
		t.Errorf("bound 3 observed %s, with %d ids kept", v.Bounds[3].Observed, len(r.cycles[0].Cycle.Ops.Lost))
	}
}

// Every list of ids of an account is cut in the report, also one that is added to it.
func TestTheReportCutsEveryListOfIDs(t *testing.T) {
	c := &restartgate.Cycle{N: 1}
	want := map[string]int{}
	for i, ops := 0, reflect.ValueOf(&c.Ops).Elem(); i < ops.NumField(); i++ {
		if f := ops.Field(i); f.Type() == reflect.TypeFor[[]string]() {
			f.Set(reflect.ValueOf(make([]string, maxIDs+7)))
			name, _, _ := strings.Cut(ops.Type().Field(i).Tag.Get("json"), ",")
			want[name] = 7
		}
	}
	var out bytes.Buffer
	if err := (&record{cycles: []cycle{{Line: loaddriver.Line{Cycle: c}}}}).report(&out, verdict{}); err != nil {
		t.Fatal(err)
	}
	if lines := decode[cycle](out.Bytes()); len(want) == 0 || len(lines) != 3 || !maps.Equal(lines[1].LeftOut, want) {
		t.Errorf("the report leaves out %v, want %v", lines[1].LeftOut, want)
	}
}

// One invocation.json is of one commit. It adds up the providers that ran, and says why they
// are no more than they are.
func TestAnInvocationIsOfOneCommit(t *testing.T) {
	report := filepath.Join(t.TempDir(), "kek-local-file.jsonl")
	inv := invocation{Commit: "one", Arms: map[string]arm{}}
	full := restartgate.Config{Cycles: restartgate.FullCycles}
	for i, a := range []string{"passed", "failed"} {
		if err := inv.add(report, arm{Verdict: a}, verdict{Provider: Providers()[i], Config: full, Acceptance: true}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(report), invocationFile))
	if err != nil {
		t.Fatal(err)
	}
	var got invocation
	if err := json.Unmarshal(data, &got); err != nil || got.Status != "1 of 2 providers passed, of 13" || len(got.Limits) != 1 {
		t.Errorf("the invocation is %+v, %v", got, err)
	}
	other := invocation{Commit: "two", Arms: map[string]arm{}}
	if err := other.add(report, arm{}, verdict{}); err == nil {
		t.Error("an arm of another commit joins the results")
	}
}

// Providers that run at the same time write into one directory of results, and none loses the
// arm of another one.
func TestArmsThatEndTogetherAreAllThere(t *testing.T) {
	dir := t.TempDir()
	var ends sync.WaitGroup
	for range 20 {
		for _, p := range Providers() {
			ends.Go(func() {
				inv := invocation{Commit: "one", Arms: map[string]arm{}}
				if err := inv.add(filepath.Join(dir, p+".jsonl"), arm{Verdict: "passed"}, verdict{Provider: p}); err != nil {
					t.Error(err)
				}
			})
		}
		ends.Wait()
		data, err := os.ReadFile(filepath.Join(dir, invocationFile))
		var got invocation
		if err = errors.Join(err, json.Unmarshal(data, &got)); err != nil || len(got.Arms) != len(Providers()) {
			t.Fatalf("%d arms, %v", len(got.Arms), err)
		}
		if err := os.Remove(filepath.Join(dir, invocationFile)); err != nil {
			t.Fatal(err)
		}
	}
}

// What no file of a host says of it, as that others share it, is in the report of each
// provider: one that is read alone says so too.
func TestTheReportStatesItsHost(t *testing.T) {
	const note = "a shared host"
	t.Setenv("AIOPS_RESTART_HOST_NOTE", note+" at 192.0.2.3")
	r := &record{provider: "kek-local-file"}
	var out bytes.Buffer
	if err := r.report(&out, r.judge(loaddriver.Command{Config: restartgate.Config{Rate: 1}}, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), note) || strings.Contains(out.String(), "192.0.2.3") {
		t.Errorf("the report has no %q, or the address with it:\n%s", note, out.String())
	}
}
