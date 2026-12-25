// SPDX-License-Identifier: Apache-2.0

package restartgate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
)

// Count is how many of one thing an owner holds.
type Count struct {
	Owner      string `json:"owner,omitempty"`
	Generation int    `json:"generation,omitempty"` // of the owner, one more at each restart; 0 when nothing tells it
	Name       string `json:"name,omitempty"`
	Count      int    `json:"count"`
}

// Resources is what the process owns at one moment (s0-spike-criteria.md section 10).
type Resources struct {
	// Quiet says that the load had stopped and its work was done. What a process owns under
	// load goes up and down, so only a quiet reading is held to the baseline.
	Quiet bool `json:"quiet"`

	Goroutines []Count `json:"goroutines"` // by owner and entry function (ParseGoroutines)
	FDs        []Count `json:"fds"`        // by class (ClassifyFDs)
	// Files are the paths of the class "file", to say which one it is that leaked or is gone.
	// Only their number is judged.
	Files []string `json:"files,omitempty"`
	// Sessions are those of PostgreSQL, every one of the process, by role, generation and
	// state. pg_stat_activity names no generation: a reader takes it from the backend start
	// against the moments at which the owner was ACTIVE again, from an application_name, or
	// from a reading before the restart, which found the ones of the generation that ends. A
	// session of an owner in Live without one fails the reading.
	Sessions []Count `json:"sessions"`
	Entries  []Count `json:"entries"` // what is registered: fibers, provisions, routes, listeners, job handlers
	Heap     uint64  `json:"heap"`    // bytes in use after two collections

	// Live is the generation of each owner that runs. What another generation of it still
	// holds is a leak, whatever the counts are.
	Live map[string]int `json:"live,omitempty"`

	// Varied is of a baseline: the most that was there of each goroutine and entry that came
	// and went while it was taken (Varied).
	Varied []Count `json:"varied,omitempty"`
}

// The states of a session that no quiet process has. The first is the prefix of two states of
// pg_stat_activity; the second is for a statement that has run for more than two seconds.
const (
	idleInTx = "idle in transaction"

	StuckSession = "active for over 2 s"
)

// The labels of runtime/pprof that give the goroutines started under them an owner and a
// generation. With none the owner is read from the stack.
const (
	OwnerLabel      = "restartgate.owner"
	GenerationLabel = "restartgate.generation"
)

const (
	module     = "github.com/mutex-solutions/aiops-platform/"
	kernelPath = "sdk/kernel"

	unclassified = "unclassified"

	postgresPeer = "peer:postgres"
	otherSocket  = "socket-other"
	file         = "file"
)

// unmeasured names what a reading does not hold. Section 10 asks for each kind, and no process
// of the case is without one: the reading of the sessions is a session itself.
func (r Resources) unmeasured() (kinds []string) {
	for _, k := range []struct {
		name   string
		counts []Count
	}{{"goroutines", r.Goroutines}, {"descriptors", r.FDs}, {"sessions", r.Sessions}, {"entries", r.Entries}} {
		if total(k.counts) == 0 {
			kinds = append(kinds, k.name)
		}
	}
	if r.Heap == 0 {
		kinds = append(kinds, "heap")
	}
	// A pool opens fewer sessions after a restart than it had when it was warm. One that the
	// pool before it left would fit under the baseline, and only its generation tells it.
	if len(r.Live) == 0 {
		kinds = append(kinds, "generation of an owner")
	}
	for _, s := range r.Sessions {
		kind := "generation of the sessions of " + s.Owner
		if _, live := r.Live[s.Owner]; live && s.Generation == 0 && s.Count > 0 && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// Leaks says how now differs from the baseline, one line for each owner and name, so that a
// worker that ended never makes up for one that leaked. What comes and goes on demand, as a
// connection of a pool with its goroutines (pooled), may be fewer than at the baseline and not
// more; everything else is the same count, but for what varied at the baseline, which may be
// there up to the most that was seen. The heap may grow by the larger of 1 MiB and 5%.
func Leaks(baseline, now Resources) (found []string) {
	for _, r := range []struct {
		name string
		Resources
	}{{"the baseline", baseline}, {"the reading", now}} {
		if !r.Quiet {
			found = append(found, r.name+" was taken with work in flight")
		}
	}
	byRole := func(counts []Count) []Count { // the state of a session comes and goes
		roles := slices.Clone(counts)
		for i := range roles {
			roles[i].Name = ""
		}
		return roles
	}
	most, _ := baseline.current(baseline.Varied)
	for _, kind := range []struct {
		name      string
		want, got []Count
		pooled    func(Count) bool
	}{
		{"goroutines", baseline.Goroutines, now.Goroutines, pooled},
		{"descriptors", baseline.FDs, now.FDs, pooled},
		{"sessions", byRole(baseline.Sessions), byRole(now.Sessions), func(Count) bool { return true }},
		{"entries", baseline.Entries, now.Entries, func(Count) bool { return false }},
	} {
		want, old := baseline.current(kind.want)
		got, gone := now.current(kind.got)
		var lines []string
		for _, c := range append(old, gone...) {
			lines = append(lines, fmt.Sprintf("%s of %s: %d, of generation %d, which is over", kind.name, c, c.Count, c.Generation))
		}
		all := maps.Clone(want)
		maps.Copy(all, got)
		for c := range all {
			w, g := want[c], got[c]
			if n, varied := most[c]; varied {
				if g > n {
					lines = append(lines, fmt.Sprintf("%s of %s: want at most %d, got %d", kind.name, c, n, g))
				}
			} else if g > w || g < w && !kind.pooled(c) {
				line := fmt.Sprintf("%s of %s: want %d, got %d", kind.name, c, w, g)
				if kind.name == "descriptors" && c.Name == file {
					line += fmt.Sprintf(" (%q, now %q)", baseline.Files, now.Files)
				}
				lines = append(lines, line)
			}
			if c.Owner == unclassified {
				lines = append(lines, fmt.Sprintf("%s of %s: no owner is known", kind.name, c))
			}
		}
		slices.Sort(lines)
		found = append(found, lines...)
	}
	for _, s := range now.Sessions {
		if s.Count > 0 && (strings.HasPrefix(s.Name, idleInTx) || s.Name == StuckSession) {
			found = append(found, fmt.Sprintf("sessions of %s: %d %s", s.Owner, s.Count, s.Name))
		}
	}
	// A connection is one descriptor here and one session there. Over a Unix socket the
	// descriptor cannot be told from another socket.
	var peers, others int
	for _, fd := range now.FDs {
		switch fd.Name {
		case postgresPeer:
			peers += fd.Count
		case otherSocket:
			others += fd.Count
		}
	}
	if n := total(now.Sessions); peers > n || peers+others < n {
		found = append(found, fmt.Sprintf("%d descriptors are connections to PostgreSQL, which has %d sessions of the process", peers, n))
	}
	if limit := max(1<<20, baseline.Heap*5/100); now.Heap > baseline.Heap+limit {
		found = append(found, fmt.Sprintf("the heap grew from %d to %d bytes, and may grow by %d", baseline.Heap, now.Heap, limit))
	}
	return found
}

// Usual returns the reading that came most often, whatever its heap and its paths, and how often it came. Of
// two that came as often it is the later one, and it is always the last of its like.
func Usual(readings []Resources) (usual Resources, times int) {
	seen := map[string]int{}
	for _, r := range readings {
		alike := r
		alike.Heap, alike.Files = 0, nil
		key := fmt.Sprintf("%#v", alike) // Count.String leaves the count out
		if seen[key]++; seen[key] >= times {
			usual, times = r, seen[key]
		}
	}
	return usual, times
}

// Varied returns the goroutines and the entries that readings have a different count of, each
// with the highest: a goroutine of a library or a timer that comes and goes at rest is in one
// reading and not in the next, whichever of them is the baseline.
func Varied(readings []Resources) (varied []Count) {
	least, most := map[Count]int{}, map[Count]int{}
	for i, r := range readings {
		now, _ := r.current(slices.Concat(r.Goroutines, r.Entries))
		for c := range most {
			least[c] = min(least[c], now[c])
		}
		for c, n := range now {
			if _, had := most[c]; !had && i == 0 {
				least[c] = n // and 0 for one that an earlier reading had not
			}
			most[c] = max(most[c], n)
		}
	}
	for c, n := range most {
		if least[c] != n {
			c.Count = n
			varied = append(varied, c)
		}
	}
	return varied
}

// current splits counts into those of owners as they run now, by owner and name alone, and
// those of a generation that is over.
func (r Resources) current(counts []Count) (now map[Count]int, over []Count) {
	now = map[Count]int{}
	for _, c := range counts {
		switch {
		case c.Count == 0:
		case c.Generation != 0 && c.Generation != r.Live[c.Owner]:
			over = append(over, c)
		default:
			now[Count{Owner: c.Owner, Name: c.Name}] += c.Count
		}
	}
	return now, over
}

func (c Count) String() string { return strings.Trim(c.Owner+" "+c.Name, " ") }

// pooled says that c comes and goes on demand: what a connection pool opens, and the goroutine
// that a producer of a River queue has for the cooldown after each fetch.
func pooled(c Count) bool {
	return strings.HasPrefix(c.Name, "github.com/riverqueue/river/internal/util/chanutil.(*DebouncedChan)") ||
		strings.HasPrefix(c.Name, "peer:") || c.Name == otherSocket ||
		strings.HasPrefix(c.Name, "net/http.(*persistConn)") || strings.HasPrefix(c.Name, "net/http.(*http2clientConn")
}

// Process reads the goroutines, the descriptors and the heap of this process. The sessions,
// the entries, the generations and Quiet are for the caller to fill. It needs /proc.
func Process(ports Ports) (Resources, error) {
	runtime.GC()
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	r := Resources{Heap: mem.HeapAlloc}
	var profile bytes.Buffer
	err := pprof.Lookup("goroutine").WriteTo(&profile, 1)
	if err != nil {
		return Resources{}, err
	}
	if r.Goroutines, err = ParseGoroutines(profile.String()); err != nil {
		return Resources{}, err
	}
	const fds = "/proc/self/fd"
	entries, err := os.ReadDir(fds)
	if err != nil {
		return Resources{}, err
	}
	var links []string
	for _, e := range entries {
		if l, err := os.Readlink(filepath.Join(fds, e.Name())); err == nil { // the one of ReadDir itself is closed
			links = append(links, l)
			if strings.HasPrefix(l, "/") {
				r.Files = append(r.Files, l)
			}
		}
	}
	slices.Sort(r.Files)
	sockets := map[uint64]Socket{}
	for _, table := range []string{"tcp", "tcp6"} {
		text, err := os.ReadFile("/proc/self/net/" + table)
		if err != nil && !os.IsNotExist(err) { // a host with no IPv6 has no tcp6
			return Resources{}, err
		}
		maps.Copy(sockets, ParseSockets(string(text)))
	}
	r.FDs = ClassifyFDs(links, sockets, ports)
	return r, nil
}

// ParseGoroutines reads the text of the goroutine profile of runtime/pprof at debug=1.
func ParseGoroutines(text string) ([]Count, error) {
	merged := map[Count]int{}
	total, sum := -1, 0
	for _, block := range strings.Split(text, "\n\n") {
		var c Count
		var frames []string
		n := 0
		for _, line := range strings.Split(strings.Trim(block, "\n"), "\n") {
			var err error
			switch {
			case strings.HasPrefix(line, "goroutine profile: total "):
				total, err = strconv.Atoi(strings.TrimPrefix(line, "goroutine profile: total "))
			case strings.HasPrefix(line, "# labels: "):
				var labels map[string]string
				if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "# labels: ")), &labels); err == nil && labels[OwnerLabel] != "" {
					c.Owner = labels[OwnerLabel]
					c.Generation, err = strconv.Atoi(labels[GenerationLabel])
				}
			case strings.HasPrefix(line, "#"):
				if f := strings.Fields(line[1:]); len(f) >= 2 {
					frames = append(frames, f[1])
				}
			case strings.Contains(line, " @ "):
				n, err = strconv.Atoi(strings.Fields(line)[0])
			}
			if err != nil {
				return nil, fmt.Errorf("goroutine profile, line %q: %w", line, err)
			}
		}
		if n == 0 {
			continue
		}
		owner, name := classify(frames)
		c.Owner, c.Name = cmp.Or(c.Owner, owner), name
		merged[c] += n
		sum += n
	}
	if sum != total {
		return nil, fmt.Errorf("goroutine profile: its groups hold %d goroutines and its header says %d", sum, total)
	}
	return counts(merged), nil
}

// classify names who started a goroutine from its stack, the innermost frame first: the
// package of the first frame from the entry function up that is neither of the standard
// library nor of the kernel, whose wrapper starts the goroutines of every plugin. It is not
// what the goroutine happens to wait in. The name is the entry function, with that frame when
// it is another.
func classify(frames []string) (owner, name string) {
	if len(frames) == 0 {
		return unclassified, "(empty stack)"
	}
	short := func(s string) string { return strings.TrimPrefix(s, module) }
	last := len(frames) - 1
	entry := short(functionOf(frames[last]))
	for i := last; i >= 0; i-- {
		fn := functionOf(frames[i])
		pkg := packageOf(fn)
		first, _, _ := strings.Cut(pkg, "/")
		switch {
		case pkg == module+kernelPath:
			owner = kernelPath
		case !strings.Contains(first, ".") && pkg != "main": // the standard library
			owner = cmp.Or(owner, pkg)
		case i == last:
			return short(pkg), entry
		default:
			return short(pkg), entry + " via " + short(fn)
		}
	}
	return owner, entry
}

// functionOf is the function of a frame, "path/pkg.(*T).f.func1+0x1f".
func functionOf(frame string) string {
	if i := strings.LastIndex(frame, "+0x"); i >= 0 {
		return frame[:i]
	}
	return frame
}

func packageOf(fn string) string {
	fn, _, _ = strings.Cut(fn, "[") // type arguments may hold a path
	slash := strings.LastIndex(fn, "/") + 1
	name, _, _ := strings.Cut(fn[slash:], ".")
	return fn[:slash] + name
}

// Socket is one line of /proc/net/tcp or tcp6.
type Socket struct {
	Local, Remote int // ports
	Listen        bool
}

// ParseSockets reads the text of /proc/net/tcp or tcp6 into the sockets by their inode.
func ParseSockets(text string) map[uint64]Socket {
	const listen = "0A"
	port := func(address string) int {
		_, hex, _ := strings.Cut(address, ":")
		if p, err := strconv.ParseUint(hex, 16, 16); err == nil {
			return int(p)
		}
		return -1
	}
	out := map[uint64]Socket{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 10 || f[0] == "sl" {
			continue
		}
		if inode, err := strconv.ParseUint(f[9], 10, 64); err == nil && inode != 0 { // 0 once no process holds it
			out[inode] = Socket{Local: port(f[1]), Remote: port(f[2]), Listen: f[3] == listen}
		}
	}
	return out
}

// Ports names the ports by which the sockets of the process are told apart: those that it
// listens on, and those of the servers that it connects to. The one of the database is
// "postgres".
type Ports struct {
	Listen, Peer map[int]string
}

// ClassifyFDs counts the link targets of /proc/self/fd by class. Of a named port they are
// "listen:NAME", "accepted:NAME" and "dialled:NAME" for one that the process listens on, and
// "peer:NAME" for a connection to a server.
func ClassifyFDs(links []string, sockets map[uint64]Socket, ports Ports) []Count {
	classes := map[Count]int{}
	for _, l := range links {
		class := "other"
		switch {
		case strings.HasPrefix(l, "socket:["):
			inode, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]"), 10, 64)
			s, tcp := sockets[inode]
			if class = otherSocket; err == nil && tcp {
				class = s.class(ports)
			}
		case l == "anon_inode:[eventpoll]":
			class = "epoll"
		case strings.HasPrefix(l, "pipe:["):
			class = "pipe"
		case strings.HasPrefix(l, "anon_inode:"):
			class = "anon-inode"
		case strings.HasPrefix(l, "/"):
			class = file
		}
		classes[Count{Name: class}]++
	}
	return counts(classes)
}

func (s Socket) class(ports Ports) string {
	local, listens := ports.Listen[s.Local]
	switch peer, dials := ports.Peer[s.Remote]; {
	case s.Listen && listens:
		return "listen:" + local
	case s.Listen:
		return "listen:unnamed"
	case dials:
		return "peer:" + peer
	case listens:
		return "accepted:" + local
	}
	if name, own := ports.Listen[s.Remote]; own {
		return "dialled:" + name
	}
	return "tcp-other"
}

// Trend is one number over the cycles of a run, for the report: the least-squares slope says
// how much it grows with each.
type Trend struct {
	Cycles []int     `json:"cycles"`
	Values []float64 `json:"values"`
	Slope  float64   `json:"slope"`
}

// Trends gives what the process owned at the baseline, as cycle 0, and after each cycle that
// was measured, by kind and owner or class.
func Trends(baseline Resources, cycles []Cycle) map[string]Trend {
	at := []int{0}
	read := []map[string]float64{baseline.numbers()}
	names := maps.Clone(read[0])
	for _, c := range cycles {
		if c.Use.Heap == 0 {
			continue
		}
		at, read = append(at, c.N), append(read, c.Use.numbers())
		maps.Copy(names, read[len(read)-1])
	}
	out := map[string]Trend{}
	for name := range names {
		t := Trend{Cycles: at}
		for _, r := range read {
			t.Values = append(t.Values, r[name])
		}
		t.Slope = slope(at, t.Values)
		out[name] = t
	}
	return out
}

func (r Resources) numbers() map[string]float64 {
	out := map[string]float64{"heap": float64(r.Heap), "goroutines": float64(total(r.Goroutines)),
		"descriptors": float64(total(r.FDs)), "sessions": float64(total(r.Sessions)), "entries": float64(total(r.Entries))}
	for _, c := range r.Goroutines {
		out["goroutines:"+c.Owner] += float64(c.Count)
	}
	for _, c := range r.FDs {
		out["descriptors:"+c.Name] += float64(c.Count)
	}
	for _, c := range r.Sessions {
		out["sessions:"+c.Owner] += float64(c.Count)
	}
	return out
}

// slope is the least-squares slope of ys over xs, 0 for fewer than two different xs.
func slope(xs []int, ys []float64) float64 {
	n := float64(len(xs))
	var sx, sy, sxx, sxy float64
	for i := range xs {
		x := float64(xs[i])
		sx, sy, sxx, sxy = sx+x, sy+ys[i], sxx+x*x, sxy+x*ys[i]
	}
	if den := n*sxx - sx*sx; den != 0 {
		return (n*sxy - sx*sy) / den
	}
	return 0
}

func total(counts []Count) (n int) {
	for _, c := range counts {
		n += c.Count
	}
	return n
}

// counts lists m in a fixed order.
func counts(m map[Count]int) []Count {
	out := make([]Count, 0, len(m))
	for c, n := range m {
		c.Count = n
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Count) int {
		return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.Generation, b.Generation), cmp.Compare(a.Name, b.Name))
	})
	return out
}
