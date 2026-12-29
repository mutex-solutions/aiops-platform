// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

// withProcessorAllowance keeps the bound d on eight processors and more, and gives a machine with fewer the
// time in proportion, twice d at most (ADR-064, the note of 2026-12-29).
func withProcessorAllowance(d time.Duration) time.Duration {
	return max(d, min(2*d, 8*d/time.Duration(runtime.GOMAXPROCS(0))))
}

// tells writes with a failed case what sets a site that stands still apart from one on a machine that is slow
// (ADR-064, the note of 2026-12-27): when jobs were taken and what became of them, what each session of the
// server waits for, and how short the machine is of processors.
func (s *pgSite) tells() {
	if !s.Failed() {
		return
	}
	var b strings.Builder
	for _, q := range [][2]string{
		{"jobs", `SELECT kind, state, priority, count(*), max(attempt), now() - max(attempted_at) FROM jobs_queue.river_job GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`},
		{"jobs last taken, by second", `SELECT date_trunc('second', attempted_at), count(*) FROM jobs_queue.river_job WHERE attempted_at > now() - interval '60 s' GROUP BY 1 ORDER BY 1`},
		{"errors of jobs", `SELECT id, kind, attempt, scheduled_at - now(), left(errors[cardinality(errors)]::text, 300) FROM jobs_queue.river_job WHERE cardinality(errors) > 0 ORDER BY id DESC LIMIT 10`},
		{"sessions of the server", `SELECT datname, state, wait_event_type, wait_event, now() - xact_start, pg_blocking_pids(pid), left(query, 100) FROM pg_stat_activity
			WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND state <> 'idle' ORDER BY xact_start LIMIT 40`},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var rows string
		if err := s.admin.QueryRow(ctx, "SELECT coalesce(string_agg(t::text, E'\\n'), 'none') FROM ("+q[1]+") t").Scan(&rows); err != nil {
			rows = err.Error() // a site with no queue has no such table
		}
		cancel()
		fmt.Fprintf(&b, "%s:\n%s\n", q[0], rows)
	}
	for _, name := range []string{"/proc/loadavg", "/proc/pressure/cpu", "/proc/pressure/memory"} {
		said, _ := os.ReadFile(name)
		fmt.Fprintf(&b, "%s: %s", name, said)
	}
	s.Logf("the site at the end of the case, on %d processors:\n%s", runtime.NumCPU(), &b)
}
