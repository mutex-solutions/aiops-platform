// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	plugins = module + "plugins/"
	wrapper = module + kernelPath + ".(*handle).goTracked.func1"
)

// stack is one group of a goroutine profile at debug=1, the innermost frame first.
func stack(count int, labels string, frames ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d @ 0x1 0x2\n", count)
	if labels != "" {
		b.WriteString("# labels: " + labels + "\n")
	}
	for _, f := range frames {
		b.WriteString("#\t0x1\t" + f + "+0x10\tfile.go:1\n")
	}
	return b.String()
}

func labels(owner string, generation int) string {
	return fmt.Sprintf(`{"%s":"%s", "%s":"%d"}`, OwnerLabel, owner, GenerationLabel, generation)
}

func TestParseGoroutinesNamesWhoStartedThem(t *testing.T) {
	groups := []string{
		stack(1, "", "runtime.gopark", "runtime.main"),
		stack(1, "", "os/signal.signal_recv", "os/signal.loop"),
		stack(1, "", module+"sdk/kernel.(*dispatcher).loop", module+"sdk/kernel.(*dispatcher).run"),
		// The kernel starts what a plugin gives to Context.Go: the plugin owns it, whatever it waits in.
		stack(1, "", "net/http.(*Server).Serve", plugins+"http-server/internal/server.(*Row).serve", module+"sdk/kernel.runTracked", wrapper),
		stack(2, "", plugins+"limiter.(*row).renew", module+"sdk/kernel.runTracked", wrapper),
		stack(1, "", "github.com/jackc/pgx/v5/pgxpool.(*Pool).backgroundHealthCheck", "github.com/jackc/pgx/v5/pgxpool.NewWithConfig.func5"),
		stack(1, "", "github.com/jackc/pgx/v5/pgxpool.(*Pool).wait", "github.com/jackc/pgx/v5/pgxpool.NewWithConfig.func5"), // the same, in another place
		stack(1, "", "github.com/riverqueue/river/internal/notifier.(*Notifier).waitOnce.func3", "sync.(*WaitGroup).Go.func1"),
		stack(1, "", "github.com/riverqueue/river.(*Client[...]).Start.func3"),
		stack(1, "", "github.com/riverqueue/river.(*Client[github.com/jackc/pgx/v5.Tx]).logStatsLoop.func1"),
		stack(3, "", "internal/poll.(*FD).Read", "net/http.(*persistConn).readLoop"),
		stack(1, "", "main.wait", "main.main", "runtime.main"),
		stack(1, labels("sql-postgres", 3), "github.com/jackc/pgx/v5/pgxpool.NewWithConfig.func5"),
		stack(1, ""),
	}
	want := []Count{
		{"github.com/jackc/pgx/v5/pgxpool", 0, "github.com/jackc/pgx/v5/pgxpool.NewWithConfig.func5", 2},
		{"github.com/riverqueue/river", 0, "github.com/riverqueue/river.(*Client[...]).Start.func3", 1},
		{"github.com/riverqueue/river", 0, "github.com/riverqueue/river.(*Client[github.com/jackc/pgx/v5.Tx]).logStatsLoop.func1", 1},
		{"github.com/riverqueue/river/internal/notifier", 0, "sync.(*WaitGroup).Go.func1 via github.com/riverqueue/river/internal/notifier.(*Notifier).waitOnce.func3", 1},
		{"main", 0, "runtime.main via main.main", 1},
		{"net/http", 0, "net/http.(*persistConn).readLoop", 3},
		{"os/signal", 0, "os/signal.loop", 1},
		{"plugins/http-server/internal/server", 0, "sdk/kernel.(*handle).goTracked.func1 via plugins/http-server/internal/server.(*Row).serve", 1},
		{"plugins/limiter", 0, "sdk/kernel.(*handle).goTracked.func1 via plugins/limiter.(*row).renew", 2},
		{"runtime", 0, "runtime.main", 1},
		{"sdk/kernel", 0, "sdk/kernel.(*dispatcher).run", 1},
		{"sql-postgres", 3, "github.com/jackc/pgx/v5/pgxpool.NewWithConfig.func5", 1},
		{unclassified, 0, "(empty stack)", 1},
	}
	got, err := ParseGoroutines("goroutine profile: total 17\n" + strings.Join(groups, "\n"))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%v\n got %+v\nwant %+v", err, got, want)
	}
	for name, text := range map[string]string{
		"a total that its groups do not have": "goroutine profile: total 9\n" + stack(1, "", "runtime.main"),
		"no header":                           stack(1, "", "runtime.main"),
		"labels that are not JSON":            "goroutine profile: total 1\n" + stack(1, `{bad`, "runtime.main"),
		"a generation that is no number":      "goroutine profile: total 1\n" + stack(1, `{"`+OwnerLabel+`":"x"}`, "runtime.main"),
		"nothing":                             "",
	} {
		if got, err := ParseGoroutines(text); err == nil {
			t.Errorf("%s: %+v, want an error", name, got)
		}
	}
}

const tcpTable = ` sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:C350 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 1 0 100 0 0
   1: 0100007F:C350 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 112 1 0 100 0 0
   2: 0100007F:9C40 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 113 1 0 100 0 0
   3: 0100007F:A001 0100007F:D8BB 01 00000000:00000000 00:00000000 00000000  1000        0 114 1 0 100 0 0
   4: 0100007F:A002 0100007F:D8BB 08 00000000:00000000 00:00000000 00000000  1000        0 115 1 0 100 0 0
   5: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 116 1 0 100 0 0
   6: 00000000000000000000000001000000:B000 00000000000000000000000001000000:1234 01 00000000:00000000 00:00000000 00000000  1000        0 117 1 0 100 0 0
   7: 0100007F:B001 0100007F:D8BB 06 00000000:00000000 03:00000000 00000000     0        0 0 3 0 100 0 0
`

func TestClassifyFDsByThePortsOfTheRun(t *testing.T) {
	sockets := ParseSockets(tcpTable)
	if len(sockets) != 7 || sockets[111] != (Socket{0xC350, 0, true}) || sockets[112] != (Socket{0xC350, 0x9C40, false}) || sockets[117].Remote != 0x1234 {
		t.Fatalf("sockets %+v", sockets)
	}
	links := []string{"socket:[111]", "socket:[112]", "socket:[113]", "socket:[114]", "socket:[115]", "socket:[116]", "socket:[117]", "socket:[999]",
		"anon_inode:[eventpoll]", "pipe:[5]", "pipe:[6]", "/run/log", "anon_inode:[eventfd]", "weird"}
	got := ClassifyFDs(links, sockets, Ports{Listen: map[int]string{0xC350: "http"}, Peer: map[int]string{0xD8BB: "postgres"}})
	want := []Count{{Name: "accepted:http", Count: 1}, {Name: "anon-inode", Count: 1}, {Name: "dialled:http", Count: 1}, {Name: "epoll", Count: 1}, {Name: "file", Count: 1},
		{Name: "listen:http", Count: 1}, {Name: "listen:unnamed", Count: 1}, {Name: "other", Count: 1},
		{Name: "peer:postgres", Count: 2}, // the one in CLOSE_WAIT is still a descriptor
		{Name: "pipe", Count: 2}, {Name: "socket-other", Count: 1}, {Name: "tcp-other", Count: 1}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

const renewals = "sdk/kernel.(*handle).goTracked.func1 via plugins/limiter.(*row).renew"

// owned is what a clean process owns, read quiet, with the generation of the pool.
func owned(generation int) Resources {
	return Resources{Quiet: true, Live: map[string]int{"sql-postgres": generation, "http-server": generation}, Heap: 40 << 20,
		Goroutines: []Count{{"runtime", 0, "runtime.main", 1}, {"plugins/limiter", 0, renewals, 1}, {"plugins/durable", 0, "plugins/durable.lead", 1},
			{"sql-postgres", generation, "pgxpool.NewWithConfig.func5", 1}, {"net/http", 0, "net/http.(*persistConn).readLoop", 2}},
		FDs:      []Count{{"", 0, "epoll", 1}, {"", 0, "listen:http", 1}, {"", 0, "peer:postgres", 5}, {"", 0, "peer:store", 2}, {"", 0, "file", 2}},
		Sessions: []Count{{"sql-postgres", generation, "idle", 3}, {"sql-postgres", generation, "active", 1}, {"driver", 0, "active", 1}},
		Entries:  []Count{{"http-server", generation, "route", 4}, {"", 0, "fiber", 30}}}
}

// leaks are the faults that Leaks finds in a reading like that of owned, each named alone.
var leaks = map[string]struct {
	want  string
	plant func(*Resources)
}{
	"a goroutine that stays": {"goroutines of plugins/limiter " + renewals + ": want 1, got 2", func(r *Resources) { r.Goroutines[1].Count++ }},
	"a goroutine of nobody":  {"goroutines of unclassified (empty stack): no owner is known", func(r *Resources) { r.Goroutines = append(r.Goroutines, Count{unclassified, 0, "(empty stack)", 1}) }},
	"a worker that is gone":  {"goroutines of plugins/durable plugins/durable.lead: want 1, got 0", func(r *Resources) { r.Goroutines[2].Count = 0 }},
	"a goroutine of an old generation": {"goroutines of sql-postgres pgxpool.NewWithConfig.func5: 1, of generation 1, which is over", func(r *Resources) {
		r.Goroutines = append(r.Goroutines, Count{"sql-postgres", 1, "pgxpool.NewWithConfig.func5", 1})
	}},
	"more pooled connections than before": {"descriptors of peer:store: want 2, got 3", func(r *Resources) { r.FDs[3].Count++ }},
	"a listener more":                     {"descriptors of listen:http: want 1, got 2", func(r *Resources) { r.FDs[1].Count++ }},
	"a listener less":                     {"descriptors of listen:http: want 1, got 0", func(r *Resources) { r.FDs = slices.Delete(r.FDs, 1, 2) }},
	"a listener on another port":          {"descriptors of listen:unnamed: want 0, got 1", func(r *Resources) { r.FDs = append(r.FDs, Count{Name: "listen:unnamed", Count: 1}) }},
	"a file more": {`descriptors of file: want 2, got 3 ([], now ["/data/lost"])`, func(r *Resources) {
		r.FDs[4].Count++
		r.Files = []string{"/data/lost"}
	}},
	"a file less": {"descriptors of file: want 2, got 1", func(r *Resources) { r.FDs[4].Count-- }},
	"a session of an old generation": {"sessions of sql-postgres: 1, of generation 1, which is over", func(r *Resources) {
		r.Sessions = append(r.Sessions, Count{"sql-postgres", 1, "idle", 1})
		r.FDs[2].Count++
	}},
	"more sessions than before": {"sessions of sql-postgres: want 4, got 5", func(r *Resources) {
		r.Sessions[0].Count++
		r.FDs[2].Count++
	}},
	"an open transaction":           {"sessions of sql-postgres: 1 idle in transaction (aborted)", func(r *Resources) { r.Sessions[1].Name = "idle in transaction (aborted)" }},
	"a stuck statement":             {"sessions of sql-postgres: 1 " + StuckSession, func(r *Resources) { r.Sessions[1].Name = StuckSession }},
	"a connection with no session":  {"5 descriptors are connections to PostgreSQL, which has 4 sessions", func(r *Resources) { r.Sessions[0].Count-- }},
	"a session with no connection":  {"4 descriptors are connections to PostgreSQL, which has 5 sessions", func(r *Resources) { r.FDs[2].Count-- }},
	"an entry that stays":           {"entries of http-server route: want 4, got 5", func(r *Resources) { r.Entries[0].Count++ }},
	"an entry of an old generation": {"entries of http-server route: 4, of generation 1, which is over", func(r *Resources) { r.Entries = append(r.Entries, Count{"http-server", 1, "route", 4}) }},
	"a heap that grew":              {"the heap grew from 41943040 to 44040193 bytes, and may grow by 2097152", func(r *Resources) { r.Heap += 2<<20 + 1 }},
	"a reading under load":          {"the reading was taken with work in flight", func(r *Resources) { r.Quiet = false }},
}

func TestLeaksNamesEachFault(t *testing.T) {
	if found := Leaks(owned(1), owned(4)); len(found) != 0 {
		t.Fatalf("a clean restart leaks %v", found)
	}
	for name, l := range leaks {
		now := owned(4)
		l.plant(&now)
		found := Leaks(owned(1), now)
		if !slices.ContainsFunc(found, func(f string) bool { return strings.Contains(f, l.want) }) {
			t.Errorf("%s: found %q, want %q", name, found, l.want)
		}
	}
	unready := owned(1)
	unready.Quiet = false
	if found := Leaks(unready, owned(2)); !slices.Equal(found, []string{"the baseline was taken with work in flight"}) {
		t.Errorf("a baseline under load: %q", found)
	}
}

// A worker that is gone does not make up for one that leaked, and a heap in its tolerance
// excuses neither (s0-spike-criteria.md section 10).
func TestLeaksDoesNotNetOneAgainstAnother(t *testing.T) {
	now := owned(2)
	now.Goroutines[2] = Count{"plugins/reload", 0, "plugins/reload.lost", 1}
	want := []string{"goroutines of plugins/durable plugins/durable.lead: want 1, got 0", "goroutines of plugins/reload plugins/reload.lost: want 0, got 1"}
	if found := Leaks(owned(1), now); total(now.Goroutines) != total(owned(1).Goroutines) || !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
}

// What a pool opens on demand may be fewer after the restart.
func TestLeaksAllowsASmallerPool(t *testing.T) {
	now := owned(2)
	now.Goroutines[4].Count, now.FDs[3].Count = 0, 0
	now.Sessions[0].Count, now.FDs[2].Count = 1, 3
	if found := Leaks(owned(1), now); len(found) != 0 {
		t.Errorf("found %q", found)
	}
	if now.Goroutines[4].Count = 3; len(Leaks(owned(1), now)) != 1 {
		t.Error("a pool that is larger than before is no leak")
	}
	now.Goroutines[4].Count = 0
	// Over a Unix socket the descriptors of the pool are plain sockets.
	socket := func(r Resources) Resources { r.FDs[2].Name = otherSocket; return r }
	if found := Leaks(socket(owned(1)), socket(now)); len(found) != 0 {
		t.Errorf("over a Unix socket: %q", found)
	}
}

// A file that is open for a moment, as one that the process reads, is in one reading of many.
// That one is no baseline, not even as the last: a clean process never has that file again.
func TestUsualIsNotTheReadingThatDiffers(t *testing.T) {
	more := owned(1)
	more.FDs[4].Count++
	readings := []Resources{owned(1), owned(1), owned(1), more}
	usual, times := Usual(readings)
	if found := Leaks(usual, owned(4)); times != 3 || len(found) != 0 {
		t.Errorf("a reading that came %d times, with %q; want the one of the first three", times, found)
	}
}

// A goroutine or an entry that came and went while the baseline was taken may be there or
// not in the reading, up to the most that was seen. One more of it is a leak, and so is any
// change of what stood still.
func TestLeaksAllowsWhatVariedAtTheBaseline(t *testing.T) {
	with := func(generation, timers, waits int) Resources {
		r := owned(generation)
		r.Entries = append(r.Entries, Count{"test-state", 0, "clock timer", timers})
		if waits != 0 {
			r.Goroutines = append(r.Goroutines, Count{"river", 0, "river.waitForTimerLoop", waits})
		}
		return r
	}
	readings := []Resources{with(1, 2, 0), with(1, 1, 1), with(1, 2, 0)}
	base := readings[0]
	if base.Varied = Varied(readings); len(base.Varied) != 2 {
		t.Errorf("%v varied, want the timer and the goroutine", base.Varied)
	}
	for _, now := range []Resources{with(4, 2, 0), with(4, 1, 1), with(4, 0, 0)} {
		if found := Leaks(base, now); len(found) != 0 {
			t.Errorf("found %q", found)
		}
	}
	want := []string{"goroutines of river river.waitForTimerLoop: want at most 1, got 2", "entries of test-state clock timer: want at most 2, got 3"}
	if found := Leaks(base, with(4, 3, 2)); !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
	if still := Varied([]Resources{with(1, 1, 1), with(1, 1, 1)}); len(still) != 0 {
		t.Errorf("%v varied in two equal readings", still)
	}
}

// The producer of a River queue has a goroutine for the cooldown after each fetch and none at
// rest, so a baseline may hold any number of them, and only more than that is a leak.
func TestLeaksAllowsAFetchThatCoolsDown(t *testing.T) {
	cooling := func(n int) Resources {
		r := owned(1)
		r.Goroutines = append(r.Goroutines, Count{"github.com/riverqueue/river/internal/util/chanutil", 0, "github.com/riverqueue/river/internal/util/chanutil.(*DebouncedChan).waitForTimerLoop", n})
		return r
	}
	for n, leaks := range map[int]int{0: 0, 1: 0, 5: 0, 6: 1} {
		if found := Leaks(cooling(5), cooling(n)); len(found) != leaks {
			t.Errorf("five at the baseline and %d now: %q, want %d leaks", n, found, leaks)
		}
	}
}

// After the process has ended nothing of any generation may remain.
func TestLeaksAfterTheEnd(t *testing.T) {
	harness := Resources{Quiet: true, Goroutines: []Count{{"testing", 0, "testing.tRunner", 2}}, Sessions: []Count{{"driver", 0, "active", 1}},
		FDs: []Count{{"", 0, "file", 3}, {"", 0, "peer:postgres", 1}}, Heap: 4 << 20}
	if found := Leaks(harness, harness); len(found) != 0 {
		t.Fatalf("found %q", found)
	}
	after := harness
	after.Sessions = append(slices.Clone(harness.Sessions), Count{"sql-postgres", 11, "idle", 1})
	after.FDs = []Count{{"", 0, "file", 3}, {"", 0, "peer:postgres", 2}}
	want := []string{"descriptors of peer:postgres: want 1, got 2", "sessions of sql-postgres: 1, of generation 11, which is over"}
	if found := Leaks(harness, after); !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
}

func TestHeapMayGrowByOneMiBOrFivePercent(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct{ base, limit uint64 }{{2 * mib, mib}, {20 * mib, mib}, {40 * mib, 2 * mib}, {100 * mib, 5 * mib}} {
		base, now := owned(1), owned(2)
		base.Heap, now.Heap = c.base, c.base+c.limit
		if found := Leaks(base, now); len(found) != 0 {
			t.Errorf("%d and the whole tolerance: %q", c.base, found)
		}
		if now.Heap++; len(Leaks(base, now)) != 1 {
			t.Errorf("%d and one byte more than the tolerance is no leak", c.base)
		}
		if now.Heap = 1; len(Leaks(base, now)) != 0 {
			t.Errorf("a heap below %d leaks", c.base)
		}
	}
}

func TestTrendsGiveTheSlope(t *testing.T) {
	var cycles []Cycle
	for _, n := range []int{10, 15, 20, 30} {
		c := Cycle{N: n, Use: owned(n)}
		c.Use.Heap += uint64(1000 * n)
		c.Use.Quiet = n == 30
		if n == 15 {
			c.Use = Resources{} // not measured
		}
		cycles = append(cycles, c)
	}
	cycles[3].Use.Goroutines[1].Count = 4
	got := Trends(owned(1), cycles)
	for name, slope := range map[string]float64{"heap": 1000, "sessions": 0, "sessions:sql-postgres": 0, "descriptors:peer:postgres": 0, "goroutines:plugins/limiter": 0.09, "goroutines": 0.09} {
		if tr := got[name]; !slices.Equal(tr.Cycles, []int{0, 10, 20, 30}) || len(tr.Values) != 4 || math.Abs(tr.Slope-slope) > 1e-9 {
			t.Errorf("%s: %+v, want a slope of %v", name, tr, slope)
		}
	}
	for want, ys := range map[float64][]float64{1: {40, 50, 60, 70}, -1: {70, 60, 50, 40}, 0.02: {0, 1, 0, 1}} {
		if got := slope([]int{0, 10, 20, 30}, ys); math.Abs(got-want) > 1e-9 {
			t.Errorf("slope of %v is %v, want %v", ys, got, want)
		}
	}
	if slope([]int{5}, []float64{7}) != 0 || slope([]int{3, 3}, []float64{1, 2}) != 0 {
		t.Error("one cycle has a slope")
	}
}

// The reading of this very process: a goroutine, a listener, a connection and a file that are
// left behind are each found, with who started them or the path, and so is a file that is gone.
func TestProcessFindsWhatThisProcessLeaks(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("this system has no /proc")
	}
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ports := Ports{Peer: map[int]string{port(t, server.Addr()): "store"}}
	read := func() Resources {
		t.Helper()
		r, err := Process(ports)
		if err != nil {
			t.Fatal(err)
		}
		r.Quiet = true
		return r
	}
	kept, err := os.Create(filepath.Join(t.TempDir(), "kept"))
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	read() // what the first reading opens and starts stays
	base := read()
	if base.Heap == 0 || total(base.FDs) == 0 {
		t.Fatalf("the reading is empty: %+v", base)
	}
	if found := Leaks(base, read()); len(found) != 0 {
		t.Fatalf("a process that did nothing leaks %q", found)
	}

	stop, started := make(chan struct{}), make(chan struct{}, 2)
	defer close(stop)
	park := func() { started <- struct{}{}; <-stop }
	go park()
	pprof.Do(context.Background(), pprof.Labels(OwnerLabel, "pool", GenerationLabel, "2"), func(context.Context) { go park() })
	<-started
	<-started
	lost, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lost.Close()
	conn, err := net.DialTimeout("tcp", server.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	now := read()
	now.Live = map[string]int{"pool": 3}
	me := "test/internal/restartgate "
	found := Leaks(base, now)
	for _, want := range []string{"goroutines of " + me, "goroutines of pool ", "of generation 2, which is over", "descriptors of listen:unnamed: want 1, got 2", "descriptors of peer:store: want 0, got 1", fmt.Sprintf("descriptors of file: want %d, got %d (", len(base.Files), len(base.Files)+1)} {
		if !slices.ContainsFunc(found, func(f string) bool { return strings.Contains(f, want) }) {
			t.Errorf("found %q, want %q", found, want)
		}
	}

	if err := errors.Join(file.Close(), kept.Close()); err != nil {
		t.Fatal(err)
	}
	found = Leaks(base, read())
	want := fmt.Sprintf("descriptors of file: want %d, got %d (%q, now ", len(base.Files), len(base.Files)-1, base.Files)
	if !slices.Contains(base.Files, kept.Name()) || !slices.ContainsFunc(found, func(f string) bool { return strings.HasPrefix(f, want) }) {
		t.Errorf("found %q, want %q with %s", found, want, kept.Name())
	}
}

func port(t *testing.T, a net.Addr) int {
	t.Helper()
	_, p, err := net.SplitHostPort(a.String())
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
