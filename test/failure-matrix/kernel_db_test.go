// SPDX-License-Identifier: Apache-2.0

package failurematrix

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	sqlpostgres "github.com/mutex-solutions/aiops-platform/plugins/sql-postgres"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	sqlprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/sql-probe"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// The kernel-db cells run the test binary on a real database, which the test takes away and
// gives back: a relay stands between the two (ADR-064 decision 8).

// kernelDB is a throwaway database with the schema of sql-probe applied, behind a relay.
type kernelDB struct {
	env   []string // what the patches kerndb.*.yml refer to
	relay *relay
}

// newKernelDB fails, and does not skip, without AIOPS_TEST_DSN: a cell is never skipped.
func newKernelDB(t testing.TB) *kernelDB {
	t.Helper()
	db := sqlfake.New(t)
	name, err := driver.DerivedName(sqlprobe.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := sqlfake.SchemaRequest{Name: name, Catalog: sqlprobe.Schema.Catalog}
	for _, m := range sqlprobe.Schema.Migrations {
		req.Migrations = append(req.Migrations, driver.Migration{Version: m.Version, Mark: driver.Mark(m.Kind), Name: "probe.sql", SQL: m.SQL})
	}
	if _, _, err := db.ProvisionSchema(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	dsn, err := smokeboot.BootstrapDSN(db.DSN, db.RolePrefix, driver.PrincipalRuntimeLogin)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	host, port := cmp.Or(q.Get("host"), u.Hostname()), cmp.Or(q.Get("port"), u.Port(), "5432")
	network, address := "tcp", net.JoinHostPort(host, port)
	if filepath.IsAbs(host) {
		network, address = "unix", filepath.Join(host, ".s.PGSQL."+port)
	}
	r := &relay{t: t, network: network, address: address, conns: map[net.Conn]bool{}}
	r.open()
	t.Cleanup(r.close)
	q.Del("host")
	q.Del("port")
	u.Host, u.RawQuery = r.at, q.Encode()
	return &kernelDB{relay: r, env: []string{"AIOPS_REF_KERNDB=" + u.String(), "AIOPS_REF_KERNDB_PREFIX=" + db.RolePrefix}}
}

// relay forwards each connection to the server while it is open. Closed, its address
// refuses connections and those that it had are cut, as a server that is down does.
type relay struct {
	t                testing.TB
	network, address string // of the server
	at               string // of the relay, the same each time it opens
	mu               sync.Mutex
	l                net.Listener
	conns            map[net.Conn]bool
	work             sync.WaitGroup
}

func (r *relay) open() {
	r.t.Helper()
	l, err := net.Listen("tcp", cmp.Or(r.at, "127.0.0.1:0"))
	if err != nil {
		r.t.Fatal(err)
	}
	r.at, r.l = l.Addr().String(), l
	r.work.Go(func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial(r.network, r.address)
			if err != nil {
				_ = in.Close()
				continue
			}
			for _, pair := range [][2]net.Conn{{in, out}, {out, in}} {
				r.mu.Lock()
				r.conns[pair[0]] = true
				r.mu.Unlock()
				r.work.Go(func() {
					_, _ = io.Copy(pair[0], pair[1])
					_, _ = pair[0].Close(), pair[1].Close()
					r.mu.Lock()
					delete(r.conns, pair[0])
					r.mu.Unlock()
				})
			}
		}
	})
}

func (r *relay) close() {
	_ = r.l.Close()
	for done := false; !done; { // one that was accepted before the close may still join
		r.mu.Lock()
		for c := range r.conns {
			_ = c.Close()
		}
		r.mu.Unlock()
		ended := make(chan struct{})
		go func() { r.work.Wait(); close(ended) }()
		select {
		case <-ended:
			done = true
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// outage is the fault of a process that runs: the relay closes, and what the process had
// before is what it must still have.
type outage struct {
	relay  *relay
	fibers []teststate.Fiber // of sql-postgres and its consumer
	report sqlprobe.Report
}

// whole says whether both records of the process show the row and its consumer ACTIVE. That
// of the kernel is read every 10 ms, and may be behind the other one.
func whole(s harness.Snapshot) bool {
	n := 0
	for _, f := range s.Kernel {
		if (f.Plugin == sqlpostgres.ID || f.Plugin == sqlprobe.ID) && f.State == "ACTIVE" {
			n++
		}
	}
	return n == 2 && s.RowState("probe") == "ACTIVE"
}

// begin closes the relay under the process that s shows whole.
func (o *outage) begin(proc *harness.Proc, s harness.Snapshot) {
	o.relay.close()
	o.report, o.fibers = report(proc), nil
	for _, f := range s.Kernel {
		if f.Plugin == sqlpostgres.ID || f.Plugin == sqlprobe.ID {
			o.fibers = append(o.fibers, f)
		}
	}
}

// problems says what is missing of the outcome: three more calls of the consumer have
// failed, the last with an error that names the database, and no fiber has left.
func (o *outage) problems(proc *harness.Proc, s harness.Snapshot) (bad []string) {
	if r := report(proc); r.Failed < o.report.Failed+3 || !strings.Contains(r.Error, "kernel-db") {
		bad = append(bad, fmt.Sprintf("the calls of the consumer do not fail with an error of kernel-db: %+v, before %+v", r, o.report))
	}
	return append(bad, o.left(s)...)
}

// left names the fibers that are not what they were before the outage.
func (o *outage) left(s harness.Snapshot) (bad []string) {
	for _, f := range o.fibers {
		if f.State != "ACTIVE" || !slices.Contains(s.Kernel, f) {
			bad = append(bad, fmt.Sprintf("the fiber %+v of before the outage is not there: %+v", f, s.Kernel))
		}
	}
	if len(o.fibers) < 2 {
		bad = append(bad, fmt.Sprintf("sql-postgres and its consumer had the fibers %+v", o.fibers))
	}
	return bad
}

// report is what the consumer of the row probe saw.
func report(proc *harness.Proc) (r sqlprobe.Report) {
	proc.ReadJSON("sql-probe.json", &r)
	return r
}

// runKernelDB runs one cell of "`kernel-db` unreachable". A boot cell first shows its
// profile whole with the database there, so what the second boot shows is the outage.
func runKernelDB(t *testing.T, bin string, e boot.Expect, p plan) result {
	t.Helper()
	db := newKernelDB(t)
	p.env = append(p.env, db.env...)
	if p.outage {
		p.begun = &outage{relay: db.relay}
		return runScenario(t, bin, e, p)
	}
	proc, err := harness.Start(t, bin, harness.Options{Env: p.env, Patches: []string{harness.PatchFile(p.base[0])}})
	if err != nil {
		return result{problems: []string{err.Error()}}
	}
	s, ok := proc.Until(cellBudget, func(s harness.Snapshot) bool { return s.Running() && s.RowState("probe") == "ACTIVE" })
	proc.Release()
	if !ok {
		return result{problems: []string{"the consumer is not ACTIVE while the database is there: " + status(s)}, output: s.Output}
	}
	db.relay.close()
	return runScenario(t, bin, e, p)
}

// TestKernelDBOutage takes the database from one process three times: before it boots, and
// twice under traffic, once with a generation applied meanwhile. The PENDING consumer
// becomes ACTIVE when the database is there with no other event, each call fails while it
// is gone, and the same process, with the same fibers, works again when it is back.
func TestKernelDBOutage(t *testing.T) {
	bin := harness.Binary(t)
	db := newKernelDB(t)
	db.relay.close()
	live := filepath.Join(t.TempDir(), "live.yml")
	write := func(body []byte, err error) {
		t.Helper()
		if err := errors.Join(err, os.WriteFile(live, body, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte(liveBase), nil)
	proc, err := harness.Start(t, bin, harness.Options{Env: db.env, Patches: []string{harness.PatchFile("kerndb.optional.yml"), live}})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Release()
	wait := func(what string, ok func(harness.Snapshot) bool) harness.Snapshot {
		t.Helper()
		s, held := proc.Until(cellBudget, ok)
		if !held || !s.Running() || !s.State.Ready {
			t.Fatalf("not reached: %s: %s, %s, %+v\n%s", what, status(s), reloadText(s), report(proc), s.Output)
		}
		return s
	}
	wait("a consumer that waits for the database", func(s harness.Snapshot) bool {
		return s.Running() && s.State.Ready && s.RowState("sql-postgres") == "ACTIVE" && s.RowState("probe") == "PENDING" && strings.Contains(s.Output, "kernel-db")
	})
	db.relay.open()
	s := wait("the consumer ACTIVE and answered", func(s harness.Snapshot) bool {
		return whole(s) && report(proc).Answered > 0
	})
	o := &outage{relay: db.relay}
	for _, generation := range []bool{true, false} {
		o.begin(proc, s)
		wait("calls that fail one by one", func(s harness.Snapshot) bool { return len(o.problems(proc, s)) == 0 })
		if generation {
			write(os.ReadFile(harness.PatchFile("kerndb.live.yml")))
			if err := proc.Submit("1"); err != nil {
				t.Fatal(err)
			}
			s = wait("a generation while the database is gone", func(s harness.Snapshot) bool { return s.OpDone(1) })
			if s.State.Reload.Status != "passed" || s.RowState("late") != "ACTIVE" || s.RowState("extra") != "ACTIVE" {
				t.Fatalf("the generation: %s, late %s, extra %s\n%s", reloadText(s), s.RowState("late"), s.RowState("extra"), s.Output)
			}
		}
		before := report(proc)
		db.relay.open()
		s = wait("calls that the database answers again", func(harness.Snapshot) bool {
			r := report(proc)
			return r.Answered > before.Answered && r.Error == ""
		})
		if bad := o.left(s); len(bad) > 0 {
			t.Fatal(strings.Join(bad, "\n"))
		}
	}
}
