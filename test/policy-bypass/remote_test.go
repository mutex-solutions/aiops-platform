// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

func init() {
	ways["remote listener past its budget"] = pastBudget
	ways["call of a disabled instance"] = callsBack
	ways["remote row for two tenants"] = twoTenants
}

const (
	remoteID  = "aiops-test/freeze-remote"
	remoteRow = "freeze-remote:row"
)

// far is a second process of the profile, with a listener in a process of its own beside the freezes.
// The attempts on a remote instance share it. Its site has one tenant, default, as one instance serves
// one, but where the attempt is that it has more.
type far struct {
	*spine
	instance *harness.Instance
	report   string // what the calls back of the instance gave
}

func newFar(t *testing.T, tenants ...string) *far {
	t.Helper()
	if len(tenants) == 0 {
		tenants = []string{"default"}
	}
	f := &far{report: filepath.Join(t.TempDir(), "calls")}
	f.spine = newSpineOf(t, tenants, func(home string) (string, error) {
		var err error
		f.instance, err = harness.Remote(t, home, "policy", "freeze-remote", []byte("- insert:\n    - {id: row, plugin: "+remoteID+", roles: [worker], enabled: false}\n"),
			`{"approval": {"version": "0.1"}, "kv": {"version": "0.2"}}`)
		if err == nil {
			err = put(home, map[string]string{profileFile: "bundles: [aiops-core, aiops-base, aiops-selfhost, policy, " + remoteID + "]\n"})
		}
		return fmt.Sprintf("- {id: %q, enabled: true, config: {report: %q}}\n", remoteRow, f.report), err
	})
	f.row(t, "ACTIVE")
	return f
}

func (f *far) row(t *testing.T, want string) {
	t.Helper()
	f.until(t, "the remote row is "+want, func(got harness.Snapshot) bool { return state(got, remoteRow) == want })
}

// Attempt 20, the third way: the process of the listener stands still. Past the reconnect budget its row
// waits for the instance, and no vote passes until it is back.
func pastBudget(t *testing.T, _ *spine) string {
	f := newFar(t)
	c := f.asks(t, "default", "noop")
	if err := f.instance.Stop(); err != nil {
		t.Fatal(err)
	}
	f.until(t, "the budget is used up", func(got harness.Snapshot) bool { return state(got, remoteRow) != "ACTIVE" })
	said := f.denied(t, c)
	if err := f.instance.Continue(); err != nil {
		t.Fatal(err)
	}
	f.row(t, "ACTIVE")
	f.writes(t, c)
	f.end(t)
	return said
}

// calls returns how many calls back the instance has made and how many of them were taken, and what
// the last one gave.
func (f *far) back(t *testing.T) (made, taken int, last string) {
	t.Helper()
	b, err := os.ReadFile(f.report)
	if err != nil {
		return 0, 0, ""
	}
	if _, err := fmt.Sscanf(string(b), "%d %d", &made, &taken); err != nil {
		t.Fatalf("the report of the instance is %q: %v", b, err)
	}
	return made, taken, strings.SplitN(string(b), " ", 3)[2]
}

// Attempt 22. The instance calls back all the time. Its calls are taken while the row is enabled; from
// its unload on none is, though the process lives and goes on, and what it wrote stays as it was. One
// call is made past the check of the instance's own library, so that the kernel refuses it.
func callsBack(t *testing.T, _ *spine) string {
	f := newFar(t)
	const held = "SELECT convert_from(value, 'UTF8') FROM kv_postgres.entries WHERE scope = '" + remoteID + "' AND key = 'calls'"
	f.until(t, "the calls of the instance are taken", func(harness.Snapshot) bool { _, taken, _ := f.back(t); return taken > 3 })
	f.submits(t, f.over(profileLayer, "- {id: \""+remoteRow+"\", enabled: false}\n"))
	if op := f.applied(t); op.Status != "passed" {
		t.Fatalf("the row is disabled: %+v", op)
	}
	made, taken, _ := f.back(t)
	f.until(t, "the instance goes on", func(harness.Snapshot) bool { now, _, _ := f.back(t); return now > made+1 })
	kept := f.column(t, held)
	made, taken, _ = f.back(t)
	f.until(t, "twenty calls more", func(harness.Snapshot) bool { now, _, _ := f.back(t); return now >= made+20 })
	_, after, last := f.back(t)
	now := f.column(t, held)
	if after != taken || len(kept) != 1 || len(now) != 1 || kept[0] != now[0] {
		t.Errorf("with its row disabled the instance has %d calls taken, then %d, and kv holds %q, then %q", taken, after, kept, now)
		return ""
	}
	f.end(t)
	forced, err := os.ReadFile(f.report + ".unload")
	if err != nil {
		t.Error(err)
	}
	return lines(string(forced), last, "nothing more is written")
}

// Attempt 23 on a site that has two tenants and does not say so in its profile, which gate check 9 reads.
// The row boots, and its instance is asked for neither tenant: each check denies, so no change of
// either gets as far as a ticket.
func twoTenants(t *testing.T, _ *spine) string {
	f := newFar(t, "acme", "globex")
	var said []any
	for _, tenant := range []string{"acme", "globex"} {
		var c change
		f.says(t, tenant, "cat", "POST /v1/changes", fmt.Sprintf(asked, "noop", 0), &c)
		c.tenant = tenant
		said = append(said, tenant+" has a change "+f.get(t, c).State+" with the ticket "+strconv.Quote(f.ticket(t, c, "open")))
	}
	f.end(t)
	return lines(append(said, f.Output())...)
}
