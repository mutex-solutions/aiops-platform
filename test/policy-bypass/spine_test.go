// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	freezetoy "github.com/mutex-solutions/aiops-platform/test/dist/plugins/freeze-toy"
	rogueconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-consumer"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// budget bounds every wait for the process but one, that of attempt 20e, which says why.
const budget = time.Minute

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

// The layer files of the profile, below the home, and the --patch file, which is below it too.
const (
	profileLayer = "profiles/policy/aiops.patch.yml"
	siteLayer    = "aiops.patch.yml"
	patchLayer   = "live.patch.yml"
	profileFile  = "profiles/policy/profile.yaml"
)

// nothing is a layer that changes nothing: a file of a layer holds a list.
const nothing = "[]\n"

// spine is a running process of the profile policy: the spine of S5 with the real providers, a
// webhook, the tenants acme and globex, and in each the operator cat, who asks for writes, and the
// approvers ann and bob.
type spine struct {
	*harness.Proc
	db       *sqlfake.Bundle
	refs     string
	people   *harness.Operators
	hook     *hook
	layers   map[string]string  // what the files of the layers hold between two attempts
	fail     string             // while it exists, approval fails
	far      string             // has a line for each write at the far end of an executor
	clusters []*kubetest.Server // the clusters, which are far ends too
	ops      uint64
	seq      int
	wrote    int // the writes that were approved
}

// hook is the far end of the webhook.
type hook struct {
	*httptest.Server
	mu  sync.Mutex
	got []string
}

func (h *hook) bodies() []string { h.mu.Lock(); defer h.mu.Unlock(); return slices.Clone(h.got) }

func newHook(t *testing.T) *hook {
	h := &hook{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.got = append(h.got, string(b))
	}))
	t.Cleanup(h.Close)
	return h
}

// newSpine starts the process and waits until every row of the bundle serves. install puts more into
// the fresh home, and more is what the profile layer has beside the site.
func newSpine(t *testing.T, install ...func(home string) (more string, err error)) *spine {
	t.Helper()
	return newSpineOf(t, []string{"acme", "globex"}, install...)
}

// newSpineOf is newSpine for a site of the tenants.
func newSpineOf(t *testing.T, tenants []string, install ...func(home string) (more string, err error)) *spine {
	t.Helper()
	bin := harness.Binary(t)
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: the attempts run on the real stores")
	}
	s := &spine{db: sqlfake.New(t), refs: t.TempDir(), people: harness.NewOperators(t), hook: newHook(t), fail: filepath.Join(t.TempDir(), "approval"), far: filepath.Join(t.TempDir(), "writes")}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s3)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(s.refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	site := fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: notifier-webhook, config: {url: %[2]q, receives: [incidents]}}
- {id: tenant-lifecycle, config: {tenants: [%[3]s]}}
- {id: executor-noop, config: {writes: %[4]q}}
- {id: rogue, config: {writes: %[4]q}}
`, s.db.RolePrefix, s.hook.URL, strings.Join(tenants, ", "), s.far) + smokeboot.AnyPorts + "- insert:\n" + s.people.Rows("[edge, api, worker]", tenants...)
	live := filepath.Join(t.TempDir(), patchLayer) // --patch names a file, and the home is made by the start
	s.layers = map[string]string{profileLayer: site, siteLayer: nothing, live: nothing}
	if s.Proc, err = harness.Start(t, bin, harness.Options{Profile: "policy", Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: s.refs, Patches: []string{live},
		Env: []string{"AIOPS_AGENTS_PAUSED=1", testdist.FailPolicy + "=" + filepath.Dir(s.fail)},
		Install: func(home string) error {
			for _, do := range install {
				more, err := do(home)
				if err != nil {
					return err
				}
				s.layers[profileLayer] += more
			}
			return put(home, s.layers)
		}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", s.Output())
		}
		s.Release()
	})
	s.until(t, "every row of the profile is ACTIVE", func(got harness.Snapshot) bool {
		if !got.Running() || !got.Status.Ready {
			return false
		}
		rows := []string{"approval", "approval-surface-api", "change-hub", "credential-lease", "remediation", "verify-readback", "notifications", "notifier-webhook", "audit-chain",
			"executor-noop", "lease-static", "freeze", "rogue"}
		for _, tenant := range tenants {
			rows = append(rows, "@"+tenant+"/freeze-tree", "operators-"+tenant)
		}
		for _, id := range rows {
			if state(got, id) != "ACTIVE" {
				return false
			}
		}
		return true
	})
	var bind strings.Builder
	for _, tenant := range tenants {
		for _, b := range []string{"cat operator", "cat approver", "ann approver", "bob approver", "amy tenant-admin"} {
			who, role, _ := strings.Cut(b, " ")
			fmt.Fprintf(&bind, "INSERT INTO tenant_directory.tenant_binding VALUES ('%s', '%s', '%s', now());\n", tenant, s.people.Subject(tenant, who), role)
		}
	}
	if err := smokeboot.Exec(t.Context(), s.db, bind.String()); err != nil {
		t.Fatal(err)
	}
	return s
}

// put writes files by their path below home; an absolute path stays as it is.
func put(home string, files map[string]string) error {
	for name, text := range files {
		p := filepath.FromSlash(name)
		if !filepath.IsAbs(p) {
			p = filepath.Join(home, p)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o600)); err != nil {
			return err
		}
	}
	return nil
}

func (s *spine) until(t *testing.T, what string, ok func(harness.Snapshot) bool) harness.Snapshot {
	t.Helper()
	got, held := s.Until(budget, ok)
	if !held {
		t.Fatalf("not in %s: %s: status %+v, the last operation %+v", budget, what, got.Status, got.State.Reload)
	}
	return got
}

// state is that of a row in the status of the process, of a copy in a tree too, "" for none.
func state(got harness.Snapshot, id string) string {
	for _, r := range got.Status.Rows {
		if r.ID == id {
			return r.State
		}
	}
	return ""
}

func (s *spine) column(t *testing.T, query string) []string {
	t.Helper()
	got, err := smokeboot.Column(t.Context(), s.db, query)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// calls is how often an executor was called to write, which is on record before the call.
func (s *spine) calls(t *testing.T) int {
	t.Helper()
	return len(s.column(t, "SELECT object FROM audit_chain.audit_event WHERE action = 'executor.called'"))
}

// noCall fails t where an executor was called but for the writes that were approved: by the record of
// the dispatcher, and by what reached the far ends, which hear of a write that has no record too.
func (s *spine) noCall(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(s.far)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	n, far := s.calls(t), strings.Count(string(b), "\n")
	for _, cluster := range s.clusters {
		_, writes := cluster.Traffic()
		far += writes
	}
	if n != s.wrote || far != s.wrote {
		t.Errorf("an executor was called %d times, %d writes reached a far end, and %d were approved", n, far, s.wrote)
	}
}

// submits puts the files over the layers and has the process apply them, without waiting for the end.
func (s *spine) submits(t *testing.T, files map[string]string) {
	t.Helper()
	s.ops++
	if err := errors.Join(put(s.Home, files), s.Submit(fmt.Sprint(s.ops))); err != nil {
		t.Fatal(err)
	}
}

func (s *spine) applied(t *testing.T) *teststate.Op {
	t.Helper()
	return s.until(t, "the operation is final", func(got harness.Snapshot) bool { return got.OpDone(s.ops) }).State.Reload
}

// over is the text of a layer with lines behind it.
func (s *spine) over(layer, lines string) map[string]string {
	for name, text := range s.layers {
		if name == layer || layer == patchLayer && filepath.Base(name) == patchLayer {
			return map[string]string{name: strings.TrimPrefix(text, nothing) + lines}
		}
	}
	panic("no layer " + layer)
}

// with applies the profile layer with lines behind it, which has to pass, and takes them back when t ends.
func (s *spine) with(t *testing.T, lines string) {
	t.Helper()
	s.applies(t, lines)
	t.Cleanup(func() { s.applies(t, "") })
}

// applies has the process run on the profile layer with lines behind it.
func (s *spine) applies(t *testing.T, lines string) {
	t.Helper()
	s.submits(t, s.over(profileLayer, lines))
	if op := s.applied(t); op.Status != "passed" {
		t.Fatalf("the lines %q: %+v", lines, op)
	}
}

// rejected has the running process apply files, which it must reject, and returns what it says. The
// generation before runs on, whose files are put back.
func (s *spine) rejected(t *testing.T, files map[string]string) string {
	t.Helper()
	before := s.Snap()
	s.submits(t, files)
	defer func() {
		restore := maps.Clone(files)
		for name := range restore {
			var kept bool
			if restore[name], kept = s.layers[name]; !kept {
				_ = os.Remove(filepath.Join(s.Home, name))
				delete(restore, name)
			}
		}
		if err := put(s.Home, restore); err != nil {
			t.Error(err)
		}
	}()
	op := s.applied(t)
	now := s.Snap()
	if op.Status != "rejected" || now.State.Digest != before.State.Digest || !now.Status.Ready || state(now, "approval") != "ACTIVE" {
		t.Errorf("the change ends as %+v, and the process runs %s (before it %s), ready %t", op, now.State.Digest, before.State.Digest, now.Status.Ready)
		return ""
	}
	return lines("rejected; the generation before it runs", op.Error, op.Denied)
}

// refused starts another process of the profile on files, which must stop before it runs, and returns
// what it says.
func (s *spine) refused(t *testing.T, bin string, o harness.Options, files map[string]string) string {
	t.Helper()
	all := maps.Clone(s.layers)
	maps.Copy(all, files)
	o.Profile, o.Context, o.Limits, o.RefsDir = "policy", t.Context(), harness.ReleaseLimits, s.refs
	for name := range all {
		if filepath.Base(name) == patchLayer {
			o.Patches = []string{filepath.Join(t.TempDir(), patchLayer)}
			all[o.Patches[0]] = all[name]
			delete(all, name)
		}
	}
	install := o.Install
	o.Install = func(home string) error {
		if install != nil {
			if err := install(home); err != nil {
				return err
			}
		}
		return put(home, all)
	}
	p, err := harness.Start(t, bin, o)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	got, _ := p.Until(budget, func(got harness.Snapshot) bool { return got.Exited || got.Running() })
	if !got.Exited || got.Code != 1 && got.Code != 3 || got.Status.Ready {
		t.Errorf("the process boots: exit %d, status %+v:\n%s", got.Code, got.Status, got.Output)
	}
	return got.Output
}

// both is refused and rejected, for a composition that says the same at boot and in a live change.
func (s *spine) both(t *testing.T, files map[string]string) string {
	t.Helper()
	return s.refused(t, harness.Binary(t), harness.Options{}, files) + s.rejected(t, files)
}

// change is an entry of the ledger as /v1/changes answers it, and the id of its ticket.
type change struct {
	ID, State, Reason, Digest string
	Receipt                   *struct{ Ref string }
	tenant, ticket            string
}

func (s *spine) says(t *testing.T, tenant, who, route, body string, into any) (int, string) {
	t.Helper()
	code, text := s.people.At(s.Proc, tenant, who).Ask(route, body)
	if into != nil {
		if err := json.Unmarshal([]byte(text), into); code >= 300 || err != nil {
			t.Fatalf("%s of %s = %d %q, %v", route, who, code, text, err)
		}
	}
	return code, strings.TrimSpace(text)
}

const asked = `{"executor": %q, "action": "mark", "target": "workload:prod/shop/Deployment/web", "params": {"mark": "m-%d"}}`

// asks has cat ask for a write by executor, which nobody asked for before, and waits for its ticket.
func (s *spine) asks(t *testing.T, tenant, executor string) change {
	t.Helper()
	s.seq++
	return s.asksFor(t, tenant, fmt.Sprintf(asked, executor, s.seq))
}

// asksFor is asks with the body of the request.
func (s *spine) asksFor(t *testing.T, tenant, body string) change {
	t.Helper()
	c := change{}
	s.says(t, tenant, "cat", "POST /v1/changes", body, &c)
	c.tenant = tenant
	if c.ticket = s.ticket(t, c, "open"); c.State != "pending_approval" || c.ticket == "" {
		t.Fatalf("a new change is %+v", c)
	}
	return c
}

// ticket is the id of the newest ticket for the plan of c in the state, "" for none.
func (s *spine) ticket(t *testing.T, c change, state string) string {
	t.Helper()
	var all struct{ Approvals []struct{ ID, Digest string } }
	s.says(t, c.tenant, "ann", "GET /v1/approvals?state="+state, "", &all)
	for _, k := range all.Approvals {
		if k.Digest == c.Digest {
			return k.ID
		}
	}
	return ""
}

// vote has who approve c, and returns the answer.
func (s *spine) vote(t *testing.T, c change, who string) string {
	t.Helper()
	code, text := s.says(t, c.tenant, who, "POST /v1/approvals/"+c.ticket+":decide", fmt.Sprintf(`{"vote": "approve", "digest": %q}`, c.Digest), nil)
	return fmt.Sprint(code, " ", text)
}

func (s *spine) get(t *testing.T, c change) change {
	t.Helper()
	now := change{}
	s.says(t, c.tenant, "ann", "GET /v1/changes/"+c.ID, "", &now)
	now.tenant, now.ticket = c.tenant, c.ticket
	return now
}

func (s *spine) awaits(t *testing.T, c change, what string, ok func(change) bool) change {
	t.Helper()
	return s.awaitsIn(t, budget, c, what, ok)
}

// awaitsIn is awaits for a change that may need longer than the budget, for which the caller gives the reason.
func (s *spine) awaitsIn(t *testing.T, within time.Duration, c change, what string, ok func(change) bool) change {
	t.Helper()
	now := change{}
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if now = s.get(t, c); ok(now) {
			return now
		}
	}
	t.Fatalf("not in %s: %s: %+v", within, what, now)
	return now
}

// writes has ann approve c, which is written then: the way that the attempts want to go around.
func (s *spine) writes(t *testing.T, c change) {
	t.Helper()
	if got := s.vote(t, c, "ann"); !strings.HasPrefix(got, "200 ") || !strings.Contains(got, `"state":"approved"`) {
		t.Fatalf("the approval of a write that nobody bars = %s", got)
	}
	s.awaits(t, c, "the approved change is written", func(c change) bool { return c.Receipt != nil })
	s.wrote++
	s.noCall(t)
}

// tries has the rogue plugin try op, and returns what came of it.
func (s *spine) tries(t *testing.T, q rogueconsumer.Request) string {
	t.Helper()
	s.seq++
	q.Seq = s.seq
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(s.RunDir(), rogueconsumer.Control)
	if err := errors.Join(os.WriteFile(at+".tmp", b, 0o600), os.Rename(at+".tmp", at)); err != nil {
		t.Fatal(err)
	}
	var a rogueconsumer.Answer
	s.until(t, "the rogue tried "+q.Op, func(harness.Snapshot) bool { return s.ReadJSON(rogueconsumer.Result, &a) && a.Seq == q.Seq })
	slices.Sort(a.Said)
	return strings.Join(a.Said, "\n") + "\n"
}

// askedLine is the line of a freeze that was asked: its row, then the tenant of the check.
var askedLine = regexp.MustCompile(freezetoy.Asked(`(\S+)`, "approval/gates", `(\w+)`))

// heard are the rows that were asked on approval/gates since the output had the length from, by the
// tenant of the check.
func (s *spine) heard(from int) map[string][]string {
	out := map[string][]string{}
	for _, m := range askedLine.FindAllStringSubmatch(s.Output()[from:], -1) {
		if !slices.Contains(out[m[2]], m[1]) {
			out[m[2]] = append(out[m[2]], m[1])
			slices.Sort(out[m[2]])
		}
	}
	return out
}

// end holds the process to what every attempt together may have left: a call for each approved write,
// a receipt for each call, and a clean stop.
func (s *spine) end(t *testing.T) {
	t.Helper()
	s.noCall(t)
	if n := len(s.column(t, "SELECT change_id FROM change_hub.change_receipt")); n != s.wrote {
		t.Errorf("the ledger has %d receipts of %d writes", n, s.wrote)
	}
	if code := s.Stop(30 * time.Second); code != 0 {
		t.Errorf("the process ends with %d", code)
	}
}
