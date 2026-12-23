// SPDX-License-Identifier: Apache-2.0

package onetx

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// The bounds of s0-spike-criteria.md section 5, and those of its section 4.
const (
	jobsRoleP99    = 2.0  // ms, the entry of the jobs role and its restoration
	transactionP99 = 25.0 // ms, the complete caller transaction
	successShare   = 0.999
	maxVariation   = 0.10 // of the throughput of the repetitions of an arm
)

// quantiles are nearest-rank, in milliseconds.
type quantiles struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

func quantilesOf(d []time.Duration) (q quantiles) {
	if q.N = len(d); q.N == 0 {
		return q
	}
	d = slices.Clone(d)
	slices.Sort(d)
	rank := func(p float64) float64 {
		return float64(d[max(0, int(math.Ceil(p*float64(len(d))))-1)]) / float64(time.Millisecond)
	}
	return quantiles{N: q.N, P50: rank(0.50), P95: rank(0.95), P99: rank(0.99), Max: rank(1)}
}

// run is one repetition of one arm, one line of runs.jsonl.
type run struct {
	Arm        string               `json:"arm"`
	Repetition int                  `json:"repetition"`
	Started    time.Time            `json:"started"`
	Scheduled  int                  `json:"scheduled"` // in the window
	Outcomes   map[string]quantiles `json:"outcomes"`  // of the window, by class
	// WarmUp counts what became of the arrivals before the window. No bound holds them, and
	// the ledger holds only those that committed: without this count one that did not would
	// show nowhere.
	WarmUp map[string]int `json:"warm_up"`
	// Over every attempt of the window. One that failed counts as slower than any that did
	// not: with opTimeout, or its own latency when that is more.
	Transaction quantiles `json:"transaction"`
	JobsRole    quantiles `json:"jobs_role_round_trip"` // of the protected arm
	Throughput  float64   `json:"committed_per_second"` // commits that ended in the window

	Ledger    ledger                    `json:"ledger"` // of the warm-up too
	Accounted time.Duration             `json:"accounted_after_ns"`
	Probes    map[string]map[string]int `json:"probes,omitempty"`
	Noise     noise                     `json:"noise"`

	transaction, jobsRole []time.Duration
}

func (r *run) measure(all []attempt, from time.Time, window time.Duration) {
	by, ended := map[string][]time.Duration{}, 0
	r.WarmUp = map[string]int{}
	for _, a := range all {
		if a.acked && !a.finished.Before(from) && a.finished.Before(from.Add(window)) {
			ended++
		}
		if a.scheduled.Before(from) {
			r.WarmUp[a.outcome]++
			continue
		}
		r.Scheduled++
		by[a.outcome] = append(by[a.outcome], a.latency)
		latency, switched := a.latency, a.switched
		if a.outcome != committed {
			latency = max(latency, opTimeout)
		}
		if !a.timed {
			switched = opTimeout
		}
		r.transaction = append(r.transaction, latency)
		if r.Arm == armName(false) {
			r.jobsRole = append(r.jobsRole, switched)
		}
	}
	r.Outcomes = map[string]quantiles{}
	for outcome, d := range by {
		r.Outcomes[outcome] = quantilesOf(d)
	}
	r.Transaction, r.JobsRole = quantilesOf(r.transaction), quantilesOf(r.jobsRole)
	r.Throughput = float64(ended) / window.Seconds()
}

// noise is what the host did during a run (s0-spike-criteria.md:198-202).
type noise struct {
	Throttled  int64   `json:"cpu_throttled_periods"`
	SwappedIn  int64   `json:"pages_swapped_in"`
	SwappedOut int64   `json:"pages_swapped_out"`
	Load       float64 `json:"load_average_1m"` // at the end
}

// field is the number after name in a file of lines "name number", 0 when it is not there.
func field(file, name string) (n int64) {
	raw, _ := os.ReadFile(file)
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == name {
			n, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	return n
}

func cgroupFile(name string) string {
	raw, _ := os.ReadFile("/proc/self/cgroup")
	for line := range strings.Lines(string(raw)) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return filepath.Join("/sys/fs/cgroup", path, name)
		}
	}
	return filepath.Join("/sys/fs/cgroup", name)
}

func noiseNow() (n noise) {
	n.Throttled = field(cgroupFile("cpu.stat"), "nr_throttled")
	n.SwappedIn, n.SwappedOut = field("/proc/vmstat", "pswpin"), field("/proc/vmstat", "pswpout")
	n.Load, _ = strconv.ParseFloat(strings.Split(text("/proc/loadavg"), " ")[0], 64)
	return n
}

func (n noise) since(b noise) noise {
	n.Throttled, n.SwappedIn, n.SwappedOut = n.Throttled-b.Throttled, n.SwappedIn-b.SwappedIn, n.SwappedOut-b.SwappedOut
	return n
}

// text is a file of one value, or "not exposed".
func text(file string) string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "not exposed"
	}
	return strings.TrimSpace(string(raw))
}

// record is record.json: the preflight of s0-spike-criteria.md section 3 and what was run.
// It names no host, user, path or address, since it is committed.
type record struct {
	Command    string    `json:"command"`
	Settings   settings  `json:"settings"`
	Started    time.Time `json:"started"`
	Revision   string    `json:"revision"`
	Modified   bool      `json:"modified"`
	Executable string    `json:"executable_sha256"`
	Race       bool      `json:"race_detector"`
	Host       struct {
		Platform   string  `json:"platform"`
		Kernel     string  `json:"kernel"`
		CPU        string  `json:"cpu"`
		CPUs       int     `json:"logical_cpus"`
		Affinity   string  `json:"cpu_affinity"`
		MemoryKiB  int64   `json:"memory_total_kib"`
		FreeKiB    int64   `json:"memory_available_kib"`
		SwapKiB    int64   `json:"swap_total_kib"`
		SwapFree   int64   `json:"swap_free_kib"`
		CPUMax     string  `json:"cgroup_cpu_max"`
		MemoryMax  string  `json:"cgroup_memory_max"`
		Load       float64 `json:"load_average_1m"`
		Go         string  `json:"go"`
		GOMAXPROCS int     `json:"gomaxprocs"`
	} `json:"host"`
	Workload struct {
		Pool        int    `json:"caller_pool_connections"`
		Concurrency int    `json:"concurrent_transactions"`
		Tenants     int    `json:"tenants"`
		JobWorkers  int    `json:"job_workers"`
		Timeout     string `json:"timeout_from_the_schedule"`
		Writes      string `json:"writes"`
	} `json:"workload"`
	// Database holds the settings of the server, its version, the filesystem of its data as
	// this host sees that path, and the sessions of other clients at the start.
	Database map[string]string `json:"database"`
	Bounds   map[string]any    `json:"bounds"`
	Refusals []string          `json:"why_this_is_no_evidence,omitempty"`
}

// refusals are the reasons for which a run could not be the evidence of the ADR.
func (r record) refusals() (why []string) {
	add := func(bad bool, format string, args ...any) {
		if bad {
			why = append(why, fmt.Sprintf(format, args...))
		}
	}
	add(r.Race, "the binary has the race detector")
	add(r.Host.GOMAXPROCS != frozenProcs, "GOMAXPROCS is %d and not %d", r.Host.GOMAXPROCS, frozenProcs)
	add(r.Settings.Repetitions < frozenRepetitions, "%d repetitions, fewer than %d", r.Settings.Repetitions, frozenRepetitions)
	add(r.Settings.Warmup < frozenWarmup, "a warm-up of %s, shorter than %s", r.Settings.Warmup, frozenWarmup)
	add(r.Settings.Window < frozenWindow, "a window of %s, shorter than %s", r.Settings.Window, frozenWindow)
	add(r.Settings.Rate != frozenRate, "%d transactions a second and not %d", r.Settings.Rate, frozenRate)
	for _, name := range []string{"fsync", "synchronous_commit", "full_page_writes"} {
		add(r.Database[name] != "on", "%s is %q", name, r.Database[name])
	}
	add(r.Database["data_filesystem"] == "tmpfs", "the data of the server is in memory")
	return why
}

// command is the run as a user types it, without the directory of the results.
func (q settings) command() string {
	timeout := (planned(q) + 30*time.Minute).Round(time.Minute)
	c := fmt.Sprintf("GOMAXPROCS=%d go test -count=1 -timeout %dm -run '^TestMeasureS3$' ./test/spike/s3/onetx -args -repetitions %d -warmup %s -window %s -rate %d",
		runtime.GOMAXPROCS(0), int(timeout.Minutes()), q.Repetitions, q.Warmup, q.Window, q.Rate)
	if q.Rehearsal {
		c += " -rehearsal"
	}
	return c + " -out <dir>"
}

func preflight(t *testing.T, q settings) (r record) {
	t.Helper()
	r.Command, r.Settings, r.Started = q.command(), q, time.Now().UTC()
	if out, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
		r.Revision = strings.TrimSpace(string(out))
		// The files of the results are new ones; a source that differs is a tracked one.
		changed, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output()
		r.Modified = err != nil || len(changed) != 0
	}
	if self, err := os.Open("/proc/self/exe"); err == nil {
		h := sha256.New()
		if _, err := io.Copy(h, self); err == nil {
			r.Executable = hex.EncodeToString(h.Sum(nil))
		}
		self.Close()
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		r.Race = slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"})
	}

	h := &r.Host
	h.Platform, h.Kernel, h.CPUs = runtime.GOOS+"/"+runtime.GOARCH, text("/proc/sys/kernel/osrelease"), runtime.NumCPU()
	h.CPU, h.Affinity = after("/proc/cpuinfo", "model name"), after("/proc/self/status", "Cpus_allowed_list")
	h.MemoryKiB, h.FreeKiB = field("/proc/meminfo", "MemTotal:"), field("/proc/meminfo", "MemAvailable:")
	h.SwapKiB, h.SwapFree = field("/proc/meminfo", "SwapTotal:"), field("/proc/meminfo", "SwapFree:")
	h.CPUMax, h.MemoryMax, h.Load = text(cgroupFile("cpu.max")), text(cgroupFile("memory.max")), noiseNow().Load
	h.Go, h.GOMAXPROCS = runtime.Version(), runtime.GOMAXPROCS(0)

	w := &r.Workload
	w.Pool, w.Concurrency, w.Tenants, w.JobWorkers, w.Timeout = poolConns, concurrency, len(tenantNames), jobWorkers, opTimeout.String()
	w.Writes = "state, job (InsertTx), event, kv, audit stand-in"

	db := sqlfake.New(t) // of the preflight alone
	rows, err := smokeboot.Column(t.Context(), db, `SELECT json_object_agg(name, setting)::text FROM (
		SELECT name, current_setting(name) AS setting FROM pg_settings WHERE name IN ('server_version', 'fsync', 'synchronous_commit', 'full_page_writes',
			'wal_level', 'wal_sync_method', 'shared_buffers', 'max_wal_size', 'max_connections', 'commit_delay', 'autovacuum', 'effective_cache_size', 'data_directory')
		UNION ALL SELECT 'sessions_of_other_clients', count(*)::text FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid()) s`)
	if err != nil {
		t.Fatalf("read the settings of the server: %v", err)
	}
	if err := json.Unmarshal([]byte(rows[0]), &r.Database); err != nil {
		t.Fatal(err)
	}
	r.Database["data_filesystem"] = filesystemOf(r.Database["data_directory"])
	delete(r.Database, "data_directory")
	r.Bounds = map[string]any{"jobs_role_round_trip_p99_ms": jobsRoleP99, "transaction_p99_ms": transactionP99, "committed_share": successShare,
		"accounted_within": accountLimit.String(), "throughput_variation": maxVariation, "partial_or_crossed_or_leaked": 0}
	r.Refusals = r.refusals()
	return r
}

// after is the rest of the first line of file that starts with name and a colon.
func after(file, name string) string {
	raw, _ := os.ReadFile(file)
	for line := range strings.Lines(string(raw)) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == name {
			return strings.TrimSpace(v)
		}
	}
	return "not exposed"
}

// filesystemOf is the type of the mount that holds dir on this host.
func filesystemOf(dir string) (kind string) {
	kind = "not exposed"
	raw, _ := os.ReadFile("/proc/mounts")
	longest := -1
	for line := range strings.Lines(string(raw)) {
		f := strings.Fields(line)
		if len(f) < 3 || len(f[1]) < longest {
			continue
		}
		if at := strings.TrimSuffix(f[1], "/"); dir == at || strings.HasPrefix(dir, at+"/") {
			kind, longest = f[2], len(f[1])
		}
	}
	return kind
}

// arm is what the repetitions of one arm give together.
type arm struct {
	Runs        int       `json:"runs"`
	Scheduled   int       `json:"scheduled"`
	Committed   int       `json:"committed"`
	WarmUpLost  int       `json:"warm_up_not_committed_in_time"`
	Transaction quantiles `json:"transaction"`
	JobsRole    quantiles `json:"jobs_role_round_trip"`
	Throughput  float64   `json:"committed_per_second"`
	Variation   float64   `json:"throughput_variation"`
}

const (
	verdictPass      = "pass"
	verdictFail      = "fail"
	verdictRepeat    = "repeat" // the noise rule: the same protocol again, and this result is kept
	verdictRehearsal = "rehearsal"
)

// summary is summary.json.
type summary struct {
	Verdict string `json:"verdict"`
	// Failures are wrong on any host: a partial commit, a way out of a scope, a lost id.
	Failures []string `json:"failures"`
	// Misses are the bounds of time, share and noise that the run did not keep.
	Misses     []string            `json:"misses"`
	Protected  arm                 `json:"protected"`
	Control    arm                 `json:"cost_control"`
	Overhead   map[string]overhead `json:"overhead_of_the_role_switches"`
	Ledger     map[string]ledger   `json:"ledger"`
	Probes     map[string]int      `json:"probes_held"`
	RoleTrips  int                 `json:"role_round_trips_of_a_protected_transaction"`
	Conclusion string              `json:"note"`
}

type overhead struct {
	Absolute float64 `json:"ms"`
	Relative float64 `json:"share"`
}

// judge puts the runs beside the bounds.
func judge(q settings, runs []run) (s summary) {
	s.Failures, s.Misses, s.Ledger, s.Probes = []string{}, []string{}, map[string]ledger{}, map[string]int{}
	s.RoleTrips = 4 * 2 // each of the four participants enters its role and gives the caller's back
	wrong := func(bad bool, format string, args ...any) {
		if bad {
			s.Failures = append(s.Failures, fmt.Sprintf(format, args...))
		}
	}
	miss := func(bad bool, format string, args ...any) {
		if bad {
			s.Misses = append(s.Misses, fmt.Sprintf(format, args...))
		}
	}
	noisy := false
	for _, control := range []bool{false, true} {
		name, a := armName(control), &s.Protected
		if control {
			a = &s.Control
		}
		var transaction, jobsRole []time.Duration
		var throughput []float64
		total := ledger{}
		for _, r := range runs {
			if r.Arm != name {
				continue
			}
			where := fmt.Sprintf("%s, repetition %d", name, r.Repetition)
			a.Runs++
			a.Scheduled += r.Scheduled
			a.Committed += r.Outcomes[committed].N
			for outcome, n := range r.WarmUp {
				if outcome != committed {
					a.WarmUpLost += n
				}
			}
			transaction, jobsRole = append(transaction, r.transaction...), append(jobsRole, r.jobsRole...)
			throughput = append(throughput, r.Throughput)
			l := r.Ledger
			total.Whole, total.Partial, total.Crossed = total.Whole+l.Whole, total.Partial+l.Partial, total.Crossed+l.Crossed
			total.Lost, total.Unreported, total.Unworked = total.Lost+l.Lost, total.Unreported+l.Unreported, total.Unworked+l.Unworked
			wrong(l.Partial != 0, "%s: %d partial commits", where, l.Partial)
			wrong(l.Crossed != 0, "%s: %d ids with a row of another tenant", where, l.Crossed)
			wrong(l.Lost != 0, "%s: %d acknowledged commits are not there", where, l.Lost)
			miss(l.Unworked != 0 || r.Accounted > accountLimit, "%s: %d jobs not completed %s after the window", where, l.Unworked, r.Accounted.Round(time.Millisecond))
			miss(float64(r.Outcomes[committed].N) < successShare*float64(r.Scheduled), "%s: %d of %d committed in time", where, r.Outcomes[committed].N, r.Scheduled)
			miss(r.Outcomes[dropped].N != 0, "%s: %d arrivals found no room, so the rate was not sustained", where, r.Outcomes[dropped].N)
			for _, p := range probes {
				got := r.Probes[p.name]
				s.Probes[p.name] += got[held]
				wrong(got[escaped] != 0, "%s: %d times %s", where, got[escaped], p.name)
				wrong(!control && got[held] == 0, "%s: the probe %s never got its refusal", where, p.name)
			}
			if n := r.Noise; n.Throttled+n.SwappedIn+n.SwappedOut != 0 {
				noisy = true
				miss(true, "%s: %d throttled periods, %d pages swapped in and %d out", where, n.Throttled, n.SwappedIn, n.SwappedOut)
			}
		}
		s.Ledger[name] = total
		a.Transaction, a.JobsRole = quantilesOf(transaction), quantilesOf(jobsRole)
		a.Throughput, a.Variation = variation(throughput)
		wrong(a.Runs < q.Repetitions, "%s: %d of %d repetitions ran", name, a.Runs, q.Repetitions)
		if a.Variation > maxVariation {
			noisy = true
			miss(true, "%s: the throughput varies by %.1f%%", name, 100*a.Variation)
		}
	}
	late := s.Protected.Transaction.P99 > transactionP99 || s.Protected.JobsRole.P99 > jobsRoleP99
	miss(s.Protected.Transaction.P99 > transactionP99, "p99 of the transaction is %.2f ms, over %g", s.Protected.Transaction.P99, transactionP99)
	miss(s.Protected.JobsRole.P99 > jobsRoleP99, "p99 of the jobs role is %.2f ms, over %g", s.Protected.JobsRole.P99, jobsRoleP99)
	s.Overhead = map[string]overhead{}
	for name, of := range map[string]func(quantiles) float64{"p50": func(q quantiles) float64 { return q.P50 }, "p95": func(q quantiles) float64 { return q.P95 },
		"p99": func(q quantiles) float64 { return q.P99 }, "max": func(q quantiles) float64 { return q.Max }} {
		d, c := of(s.Protected.Transaction)-of(s.Control.Transaction), of(s.Control.Transaction)
		o := overhead{Absolute: d}
		if c > 0 {
			o.Relative = d / c
		}
		s.Overhead[name] = o
	}
	switch {
	case len(s.Failures) != 0:
		s.Verdict = verdictFail
	case q.Rehearsal:
		s.Verdict = verdictRehearsal
	case noisy:
		s.Verdict = verdictRepeat
	case late || len(s.Misses) != 0:
		s.Verdict = verdictFail
	default:
		s.Verdict = verdictPass
	}
	s.Conclusion = map[string]string{
		verdictPass:      "every bound of ADR-064 decision 25 was kept",
		verdictFail:      "a bound was missed, which is a design change by ADR and not a note",
		verdictRepeat:    "the host was not quiet: the same protocol has to run again, and this result is kept with its reason",
		verdictRehearsal: "a rehearsal shows that the command runs; it is no evidence for ADR-045",
	}[s.Verdict]
	return s
}

// variation is the mean, and the standard deviation as a share of it.
func variation(v []float64) (mean, cv float64) {
	if len(v) == 0 {
		return 0, 0
	}
	for _, x := range v {
		mean += x / float64(len(v))
	}
	if len(v) < 2 || mean == 0 {
		return mean, 0
	}
	for _, x := range v {
		cv += (x - mean) * (x - mean) / float64(len(v)-1)
	}
	return mean, math.Sqrt(cv) / mean
}
