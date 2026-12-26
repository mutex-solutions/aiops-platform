// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/authoring"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	ledgertwo "github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger-two"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The residue and the purge cases of ADR-064 decision 33: the built binary runs the shipped
// profile dev on PostgreSQL and an object store, aiopsctl enables, disables, removes and
// purges what the home installs, and package residue asks the stores what is left.

// purgeBudget bounds each wait. The longest is for a job of each state at once: one that fails
// waits as available for its next attempts while they are near, and as retryable after that.
const purgeBudget = 90 * time.Second

// The rows of the two ledgers and of the two packs of test/infra/testdata/packs.
const (
	keepsRow    = "ledger:keeps"
	keepsTwoRow = "ledger-two:keeps"
	vaultOne    = "acme/vault-one"
	vaultTwo    = "acme/vault-two"
)

// A plugin that is packed imports no other one, so the second ledger is a copy of the first.
func TestTheLedgersAreOnePlugin(t *testing.T) {
	read := func(dir string) string {
		b, err := os.ReadFile(filepath.Join("plugins", dir, "plugin.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	names := strings.NewReplacer("// Package ledger is ", "// Package ledgertwo is ", "\npackage ledger\n", "\npackage ledgertwo\n",
		`const ID = "`+ledger.ID+`"`, `const ID = "`+ledgertwo.ID+`"`)
	if names.Replace(read("ledger")) != read("ledger-two") {
		t.Error("plugins/ledger-two/plugin.go is not plugins/ledger/plugin.go under the other names")
	}
}

// purgeSite is one running process with a database and a bucket of its own.
type purgeSite struct {
	t      *testing.T
	p      *harness.Proc
	db     *sqlfake.Bundle
	bucket *residue.Bucket
	residue.Probe
	people *harness.Operators // ann, who administers, and bob, who approves
	patch  string             // the file of the profile layer
	seq    int
}

func purgeStores(t *testing.T) {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" || os.Getenv("AIOPS_TEST_S3") == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset; set both to run this case on PostgreSQL and the object test store")
	}
}

// newPurgeSite boots the site with the rows more on the profile layer. The home installs
// both ledgers, each with one disabled row, and what install adds to it.
func newPurgeSite(t *testing.T, more string, install ...func(home string) error) *purgeSite {
	t.Helper()
	purgeStores(t)
	bin := harness.Binary(t) // which skips under -short
	s := &purgeSite{t: t, db: sqlfake.New(t), people: harness.NewOperators(t)}
	store, err := residue.OpenBucket(os.Getenv("AIOPS_TEST_S3"))
	if err == nil {
		s.bucket, err = store.Make(t.Context())
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := s.bucket.Remove(ctx); err != nil {
			t.Errorf("remove the bucket of the case: %v", err)
		}
	})
	s.Probe = residue.Probe{Prefix: s.db.RolePrefix, Objects: s.bucket.Objects,
		Column: func(ctx context.Context, query string) ([]string, error) { return smokeboot.Column(ctx, s.db, query) }}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s.bucket.URL())
	if err != nil {
		t.Fatal(err)
	}
	refs := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.p, err = harness.Start(t, bin, harness.Options{Profile: "dev", Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: refs, Install: func(home string) error {
		s.patch = filepath.Join(home, "profiles", "dev", "aiops.patch.yml")
		err := installPurged(home, fmt.Sprintf(purgeRows, s.db.RolePrefix)+smokeboot.AnyPorts+s.people.PeopleRows()+more)
		for _, add := range install {
			if err == nil {
				err = add(home)
			}
		}
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the process:\n%s", s.p.Output())
		}
		s.p.Stop(10 * time.Second)
		s.p.Release()
	})
	s.until("the rows of the site", func(got harness.Snapshot) bool {
		return got.Running() && got.Status.Ready && !slices.ContainsFunc([]string{"plugin-manager", "identity-site-operator", "approval", "operators-default", "durable", "secrets", "kv-postgres", "blob-s3", "jobs-queue", "events-outbox", "caller"},
			func(id string) bool { return got.RowState(id) != "ACTIVE" })
	})
	return s
}

// purgeToys are the two rows without which no profile of the test distribution passes its
// required keys, with the roles of a server or, for the profile of aiopsctl, with none.
const purgeToys = "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}%[1]s}\n    - {id: store, plugin: aiops-test/toy-provider%[1]s}\n"

// purgeRows is the profile layer: the rows of aiops-base on the database of the case, whose
// role prefix is the argument, and what a case drives and watches. The chain of the audit is sealed
// at each full minute by default, and one between two digests would look like the work of a purge. So
// would the notice of the approval that a purge waits for, which leaves when its jobs come to it: casefile
// and router, which bring it to a notifier, are off.
const purgeRows = `- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: audit-chain, config: {sealEvery: 20000h}}
- {id: casefile, enabled: false}
- {id: router, enabled: false}
- insert:
    - {id: state, plugin: aiops-test/test-state, roles: [api]}
    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api], config: {deadline: 30s}}
    - {id: caller, plugin: aiops/example-caller, roles: [api]}
`

// installPurged writes the two profiles of the home and installs the ledgers.
func installPurged(home, layer string) error {
	files := map[string]string{
		"profiles/dev/profile.yaml":    "bundles: [aiops-core, aiops-base, aiops-selfhost, " + ledger.ID + ", " + ledgertwo.ID + "]\n",
		"profiles/dev/aiops.patch.yml": layer + fmt.Sprintf(purgeToys, ", roles: [api]"),
		"profiles/cli/profile.yaml":    "bundles: [aiops-core, aiops-cli, toys]\n",
		"bundles/toys/bundle.yaml":     fmt.Sprintf(purgeToys, ""),
	}
	for id, dir := range map[string]string{ledger.ID: "ledger", ledgertwo.ID: "ledger-two"} {
		manifest, err := manifests.ReadFile("plugins/" + dir + "/plugin.yaml")
		if err != nil {
			return err
		}
		m, err := boot.ReadManifest("plugin.yaml", manifest, boot.ManifestLenient)
		if err != nil {
			return err
		}
		ran := map[string]map[string]string{} // what an attestation names, each at the version that the manifest requires
		for name, versions := range m.Requires.Definitions {
			ran[name] = map[string]string{"version": versions[0]}
		}
		definitions, err := json.Marshal(ran)
		if err != nil {
			return err
		}
		if err := trusted.Install(home, trusted.Artifact{Manifest: manifest, Definitions: string(definitions),
			Bundle: []byte("- insert:\n    - {id: keeps, plugin: " + id + ", roles: [worker], enabled: false}\n")}); err != nil {
			return err
		}
	}
	for name, data := range files {
		p := filepath.Join(home, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// packs installs the two packs of test/infra/testdata/packs into the running process, as an
// author and an operator do: each is packed, signed, pushed, gated and installed.
func (s *purgeSite) packs() {
	s.t.Helper()
	against, err := filepath.Abs("distribution.yaml")
	dir, derr := filepath.Abs(filepath.Join("..", "infra", "testdata", "packs"))
	if err := errors.Join(err, derr); err != nil {
		s.t.Fatal(err)
	}
	work, reg := s.t.TempDir(), ocitest.New(s.t, ocitest.Options{}).Host
	s.does(work, "key", "generate", "author")
	s.does(work, "trust", "add", "author.pub", "--ids", "acme/*")
	for _, id := range []string{vaultOne, vaultTwo} {
		name := strings.TrimPrefix(id, "acme/")
		out := filepath.Join(work, name)
		s.does(filepath.Join(dir, name), "plugin", "pack", "--out", out)
		s.does(work, "plugin", "sign", "--key", "author.key", "--out", out)
		spec := strings.TrimSpace(s.does(work, "plugin", "push", reg+"/"+name, "--out", out).out)
		s.does(work, "plugin", "gate", spec, "--against", against)
		s.does(work, "plugin", "install", spec, "--profile", "dev")
	}
}

// packSuites stand in for the suite of echoers and the echo scenario that the aiopsctl of a
// release embeds, each reporting a pass: the suite runs on example-scoped in its own package.
var packSuites = fstest.MapFS{
	"suites/echoers.test":       packSuite(`{"Name":"echoers","Revision":6,"Halves":["obligations"]}`),
	"suites/scenario-echo.test": packSuite(`{"Name":"echo","Version":"1","Halves":["kernel"]}`),
}

func packSuite(report string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("#!/bin/sh\nprintf '%s' '" + report + "' > \"$AIOPS_REPORT\"\n"), Mode: 0o755}
}

func (s *purgeSite) until(what string, ok func(harness.Snapshot) bool) harness.Snapshot {
	s.t.Helper()
	got, held := s.p.Until(purgeBudget, ok)
	if !held {
		s.t.Fatalf("timed out waiting for %s: exited %t with %d, rows %+v", what, got.Exited, got.Code, got.State.Rows)
	}
	return got
}

// settles waits until ok holds, which asks the stores.
func (s *purgeSite) settles(what string, ok func() (bool, error)) {
	s.t.Helper()
	for end := time.Now().Add(purgeBudget); ; time.Sleep(50 * time.Millisecond) {
		done, err := ok()
		if err != nil {
			s.t.Fatalf("%s: %v", what, err)
		}
		if done {
			return
		}
		if time.Now().After(end) {
			s.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// noUnits are the tools of aiopsctl on a host where it reaches no container runtime, as inside
// a container: the unit of a remote plugin is stopped there by a command of its own. An
// instance of these cases is a process of the test and no unit.
type noUnits struct{ launch.Tools }

func (noUnits) Unit(context.Context, launch.UnitRequest) (launch.UnitReport, error) {
	return launch.UnitReport{}, launch.ErrNotCarried
}

type ctlResult struct {
	code        int
	out, errOut string
}

// ctl runs aiopsctl in the directory dir on the home of the site.
func (s *purgeSite) ctl(dir string, args ...string) ctlResult {
	s.t.Helper()
	d, err := Distribution()
	if err != nil {
		s.t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	tools := authoring.New()
	tools.Signed, tools.Progress, tools.Suites = d.Signed, &errOut, packSuites
	code := aiopsctl.Run(s.t.Context(), args, aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errOut, Dir: dir, Files: os.DirFS("/"),
		Environ: []string{"PWD=" + dir, "AIOPS_HOME=" + s.p.Home, "AIOPS_KEY_PASSWORD=test"}},
		aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Release: d.Release, Limits: boot.DefaultLimits(), Shipped: d.Shipped, Suites: packSuites,
			Tools: noUnits{tools}})
	return ctlResult{code, out.String(), errOut.String()}
}

// does runs a command that has to pass.
func (s *purgeSite) does(dir string, args ...string) ctlResult {
	s.t.Helper()
	r := s.ctl(dir, args...)
	if r.code != 0 {
		s.t.Fatalf("aiopsctl %q: exit %d; stderr:\n%s", args, r.code, r.errOut)
	}
	return r
}

// plugin runs aiopsctl plugin on the profile of the site, which has to pass, and returns what
// it says on stderr.
func (s *purgeSite) plugin(args ...string) string {
	s.t.Helper()
	return s.does("/", slices.Concat([]string{"plugin"}, args, []string{"--profile", "dev"})...).errOut
}

// refuses is plugin for a command that has to exit with 1 and to say want.
func (s *purgeSite) refuses(want string, args ...string) {
	s.t.Helper()
	if r := s.ctl("/", slices.Concat([]string{"plugin"}, args, []string{"--profile", "dev"})...); r.code != 1 || !strings.Contains(r.errOut, want) {
		s.t.Errorf("aiopsctl plugin %q: exit %d; want 1 and %q in:\n%s", args, r.code, want, r.errOut)
	}
}

// row enables or disables a row and waits for it.
func (s *purgeSite) row(verb, id string) {
	s.t.Helper()
	s.plugin(verb, id)
	s.until(verb+" of "+id, func(got harness.Snapshot) bool { return (got.RowState(id) == "ACTIVE") == (verb == "enable") })
}

// approves has bob approve the one ticket that is open.
func (s *purgeSite) approves() {
	s.t.Helper()
	if err := smokeboot.Exec(s.t.Context(), s.db, harness.Approve); err != nil {
		s.t.Fatal(err)
	}
}

// purge asks for the purge of a scope: where it waits for an approval, bob gives it and the same
// request comes again. An approval that a refused purge gave back is good for the next one.
func (s *purgeSite) purge(scope string) ctlResult {
	s.t.Helper()
	args := []string{"plugin", "purge", scope, "--confirm", "--profile", "dev"}
	r := s.ctl("/", args...)
	if r.code == 1 && strings.Contains(r.errOut, "it waits as the approval ") {
		s.approves()
		r = s.ctl("/", args...)
	}
	return r
}

// refusesPurge is refuses for a purge that has its approval.
func (s *purgeSite) refusesPurge(want, scope string) {
	s.t.Helper()
	if r := s.purge(scope); r.code != 1 || !strings.Contains(r.errOut, want) {
		s.t.Errorf("the purge of %s: exit %d; want 1 and %q in:\n%s", scope, r.code, want, r.errOut)
	}
}

// purges purges a scope and holds the command to naming what it dropped.
func (s *purgeSite) purges(scope string, dropped ...string) {
	s.t.Helper()
	want := ""
	for _, d := range dropped {
		want += "purged " + d + "\n"
	}
	if r := s.purge(scope); r.code != 0 || !strings.HasSuffix("\n"+r.errOut, "\n"+want) || strings.Count(r.errOut, "purged ") != len(dropped) {
		s.t.Errorf("the purge of %s: exit %d, %q; want %q", scope, r.code, r.errOut, want)
	}
}

// drops are what a purge of a ledger names: its schema, and its namespaces in the order of
// the registry.
func drops(id, schema string) []string {
	return []string{"schema " + schema, "blob " + id, "events " + id, "jobs " + schema, "kv " + id, "secrets " + id}
}

// asks has the row of a ledger serve a request, and returns the answer.
func (s *purgeSite) asks(id string, q ledger.Request) ledger.Result {
	s.t.Helper()
	s.seq++
	q.Seq = s.seq
	request, result := ledger.Files(id)
	s.writes(filepath.Join(s.p.RunDir(), request), fmt.Sprintf(`{"seq": %d, "op": %q, "ttl": %q, "settled": %t}`, q.Seq, q.Op, q.TTL, q.Settled))
	var r ledger.Result
	s.until(q.Op+" of "+id, func(harness.Snapshot) bool { r = ledger.Result{}; return s.p.ReadJSON(result, &r) && r.Seq == q.Seq })
	if r.Error != "" {
		s.t.Fatalf("%s of %s: %s", q.Op, id, r.Error)
	}
	return r
}

func (s *purgeSite) writes(file, body string) {
	s.t.Helper()
	if err := errors.Join(os.WriteFile(file+".tmp", []byte(body), 0o600), os.Rename(file+".tmp", file)); err != nil {
		s.t.Fatal(err)
	}
}

// whole is what a ledger reads of its own after a fill.
var whole = ledger.Counts{Rows: ledger.Rows, Entries: ledger.Entries, Objects: len(ledger.Objects()), Secrets: ledger.Secrets}

// fills has a ledger fill every store, and waits until its events and its jobs are as far as
// they go: for a settled fill until nothing of any scope waits, and otherwise until a job of
// each state is there at once.
func (s *purgeSite) fills(id, schema string, settled bool) {
	s.t.Helper()
	got := s.asks(id, ledger.Request{Op: "fill", Settled: settled})
	if got.Holds != whole || !slices.Equal(got.Refused, ledger.Reserved()) {
		s.t.Fatalf("the fill of %s = %+v; want it to hold %+v and blob to refuse %q", id, got, whole, ledger.Reserved())
	}
	s.settles("the jobs and the events of "+id, func() (bool, error) {
		states := "available cancelled completed discarded retryable running scheduled"
		if settled {
			states = "cancelled completed discarded scheduled"
		}
		got, err := s.Column(s.t.Context(), fmt.Sprintf(`SELECT coalesce(string_agg(DISTINCT state::text, ' ' ORDER BY state::text), '') FROM jobs_queue.river_job WHERE kind ^@ '%s.'
			UNION ALL SELECT (EXISTS (SELECT 1 FROM events_outbox.subscription WHERE scope = '%s' AND acked_through > 0)
				AND (NOT %t OR events_outbox.drained() AND NOT EXISTS (SELECT 1 FROM jobs_queue.river_job WHERE scope = 'aiops/events-outbox' AND finalized_at IS NULL)))::text`, schema, id, settled))
		return err == nil && slices.Equal(got, []string{states, "true"}), err
	})
}

func (s *purgeSite) presents(what, scope string, kinds ...string) {
	s.t.Helper()
	if got, err := s.Present(s.t.Context(), scope, "default"); err != nil || !slices.Equal(got, kinds) {
		s.t.Errorf("%s the scope %s holds %q, %v; want %q", what, scope, got, err, kinds)
	}
}

func (s *purgeSite) leaves(what, scope string, want ...string) {
	s.t.Helper()
	if got, err := s.Left(s.t.Context(), scope, "default"); err != nil || !slices.Equal(got, want) {
		s.t.Errorf("%s %s has left %q, %v; want %q", what, scope, got, err, want)
	}
}

// records holds the registry to one state for each namespace of a scope.
func (s *purgeSite) records(what, scope, state string, kinds ...string) {
	s.t.Helper()
	want := map[string]string{}
	for _, k := range kinds {
		want[k] = state
	}
	if got, err := s.State(s.t.Context(), scope); err != nil || !maps.Equal(got, want) {
		s.t.Errorf("%s the registry holds %s as %v, %v; want %v", what, scope, got, err, want)
	}
}

// data returns what a scope has to keep over a disable and a removal, with the contents.
func (s *purgeSite) data(scope string) map[string]string {
	s.t.Helper()
	out, err := s.Kept(s.t.Context(), scope, "default")
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

// same holds a scope to having what it had before, with the contents.
func (s *purgeSite) same(what, scope string, before map[string]string) {
	s.t.Helper()
	if changed := residue.Changed(before, s.data(scope)); len(changed) != 0 {
		s.t.Errorf("%s changed what %s holds:\n%s", what, scope, strings.Join(changed, "\n"))
	}
}

// everyKind are the kinds under which the registry holds the namespaces of a ledger.
var everyKind = []string{"blob", "events", "jobs", "kv", "schema", "secrets"}

// unlisted holds the object store to have none of the reserved keys of a ledger, which it
// would keep and not list, so that a purge and a list of the bucket would both miss them.
func (s *purgeSite) unlisted(what string) {
	s.t.Helper()
	for _, key := range ledger.Reserved() {
		if _, ok, err := s.bucket.Get(s.t.Context(), "aiops/default/"+ledger.ID+"/"+key); err != nil || ok {
			s.t.Errorf("%s the store has the object %s = %t, %v; want none", what, key, ok, err)
		}
	}
}

const ledgerSchema, ledgerTwoSchema = "aiops_test__ledger", "aiops_test__ledger_two"

func TestResidueOnDSN(t *testing.T) {
	// A rate gives each job kind a token bucket in kv, which a purge drops too.
	s := newPurgeSite(t, "- {id: jobs-queue, config: {softStop: 300ms, ratePerMinute: 6000}}\n")

	// A plugin with a namespace of every kind: a disable keeps everything, a removal keeps
	// everything and marks it detached, and a purge leaves nothing.
	t.Run("plugin", func(t *testing.T) {
		s.t = t
		s.row("enable", keepsRow)
		s.fills(ledger.ID, ledgerSchema, false)
		s.presents("after the fill", ledger.ID, residue.Kinds()...)
		s.unlisted("after the fill")
		if all, err := s.Left(t.Context(), ledger.ID, "default"); err != nil || !slices.Contains(all, "kv entry aiops/jobs-queue bucket/"+ledgerSchema+".work") {
			t.Errorf("no token bucket of the job kind among %q, %v", all, err)
		}
		before := s.data(ledger.ID)

		s.row("disable", keepsRow)
		s.same("the disable", ledger.ID, before)
		s.records("after the disable", ledger.ID, "active", everyKind...)
		s.row("enable", keepsRow)
		if got := s.asks(ledger.ID, ledger.Request{Op: "status"}); got.Holds != whole {
			t.Errorf("enabled again it reads %+v, want %+v", got.Holds, whole)
		}

		s.plugin("remove", ledger.ID)
		s.same("the removal", ledger.ID, before)
		s.presents("after the removal", ledger.ID, residue.Kinds()...)
		s.records("after the removal", ledger.ID, "detached", everyKind...)

		s.spoiled(t)
		s.purges(ledger.ID, drops(ledger.ID, ledgerSchema)...)
		s.leaves("after the purge", ledger.ID)
		s.unlisted("after the purge")
		s.records("after the purge", ledger.ID, "purged", everyKind...)
		s.refusesPurge("nothing is recorded for "+ledger.ID, ledger.ID)

		t.Run("planted", s.planted)
	})

	// Two packs that instantiate one plugin: a purge of the first by its id leaves the
	// second as it was.
	t.Run("pack", func(t *testing.T) {
		s.t = t
		s.packs()
		for _, row := range []string{"vault-one:keeps", "vault-two:keeps"} {
			s.row("enable", row)
		}
		s.writes(filepath.Join(s.p.RunDir(), "call.json"), "put v")
		held := func(id string) []string {
			return []string{"kv entry " + id + " " + scoped.Name, "object aiops/default/" + id + "/" + scoped.Name, "secret " + scoped.Name}
		}
		s.settles("the values of both packs", func() (bool, error) {
			one, err := s.Left(t.Context(), vaultOne, "default")
			two, err2 := s.Left(t.Context(), vaultTwo, "default")
			return slices.Equal(one, held(vaultOne)) && slices.Equal(two, held(vaultTwo)), errors.Join(err, err2)
		})
		kinds := []string{"blob", "kv", "secrets"}
		one, two := s.data(vaultOne), s.data(vaultTwo)
		s.plugin("remove", vaultOne)
		s.same("the removal", vaultOne, one)
		s.leaves("after the removal", vaultOne, held(vaultOne)...)
		s.records("after the removal", vaultOne, "detached", kinds...)
		s.refusesPurge("vault-two:keeps", scoped.ID) // the plugin of a row that stays

		s.purges(vaultOne, "blob "+vaultOne, "kv "+vaultOne, "secrets "+vaultOne)
		s.leaves("after the purge", vaultOne)
		s.records("after the purge", vaultOne, "purged", kinds...)
		s.leaves("after the purge of the other pack", vaultTwo, held(vaultTwo)...)
		s.same("the purge of the other pack", vaultTwo, two)
		s.records("after the purge of the other pack", vaultTwo, "active", kinds...)
	})
}

// spoiled writes over one value of each kind that has one and ends a job that waits, as a removal
// that keeps the keys and destroys the data would, and holds data to seeing each.
func (s *purgeSite) spoiled(t *testing.T) {
	t.Helper()
	last := s.data(ledger.ID)
	sees := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		now := s.data(ledger.ID)
		if got := residue.Changed(last, now); len(got) == 0 {
			t.Errorf("nothing shows that %s changed", what)
		}
		last = now
	}
	const of = " WHERE scope = '" + ledger.ID + "'"
	for what, q := range map[string]string{
		"an entry":         `UPDATE kv_postgres.entries SET value = 'x'` + of + ` AND key = '00'`,
		"a row":            `UPDATE ` + ledgerSchema + `.entries SET note = 'x' WHERE id = '00'`,
		"a secret":         `UPDATE secrets.secret SET ciphertext = 'x'` + of + ` AND name = '00'`,
		"the tenant's key": `UPDATE secrets.tenant_dek SET wrapped = wrapped || 'x'`,
		"a job":            `UPDATE jobs_queue.river_job SET args = args || '{"payload": "eA=="}'` + of + ` AND state = 'scheduled'`,
	} {
		sees(what, smokeboot.Exec(t.Context(), s.db, q))
	}
	sees("an object", s.bucket.Put(t.Context(), "aiops/default/"+ledger.ID+"/plain", []byte("x")))
	sees("the time at which a job is due", smokeboot.Exec(t.Context(), s.db, `UPDATE jobs_queue.river_job SET scheduled_at = scheduled_at + interval '1 day'`+
		of+` AND state = 'scheduled' AND scheduled_at > now() + interval '1 hour'`))
	sees("a job that waited and is cancelled", smokeboot.Exec(t.Context(), s.db, `UPDATE jobs_queue.river_job SET state = 'cancelled', finalized_at = now()`+
		of+` AND state = 'scheduled' AND scheduled_at > now() + interval '1 hour'`))
	// The packs of the next case have secrets under that key too.
	sees("the tenant's key", smokeboot.Exec(t.Context(), s.db, `UPDATE secrets.tenant_dek SET wrapped = substring(wrapped FOR length(wrapped) - 1)`))
}

// planted puts one leftover of each kind back after a purge, by hand, and holds Left to it:
// an empty answer means something only if each of these is found.
func (s *purgeSite) planted(t *testing.T) {
	s.t = t
	role, err := driver.PluginRole(s.db.RolePrefix, ledger.ID)
	login, lerr := driver.BootstrapRole(s.db.RolePrefix, driver.PrincipalRuntimeLogin)
	if err := errors.Join(err, lerr); err != nil {
		t.Fatal(err)
	}
	job := func(scope, kind, args string) [2]string {
		return [2]string{fmt.Sprintf(`INSERT INTO jobs_queue.river_job (args, kind, max_attempts, metadata, queue, state, finalized_at)
			VALUES ('%s', '%s', 1, '{"aiops_tenant": "default", "aiops_scope": "%s"}', 'stable_planted', 'completed', now())`, args, kind, scope),
			`DELETE FROM jobs_queue.river_job WHERE queue = 'stable_planted'`}
	}
	const object = "aiops/default/" + ledger.ID + "/.uploads.d/late"
	found := map[string]bool{}
	for _, c := range []struct {
		does, kinds string // of what is found, with a comma between them
		sql         [2]string
	}{
		{"a schema", residue.Schema, [2]string{"CREATE SCHEMA " + ledgerSchema, "DROP SCHEMA " + ledgerSchema}},
		{"a row", residue.Row + "," + residue.Schema, [2]string{"CREATE SCHEMA " + ledgerSchema + "; CREATE TABLE " + ledgerSchema + ".entries AS SELECT 1 AS n", "DROP SCHEMA " + ledgerSchema + " CASCADE"}},
		{"a role", residue.Role, [2]string{"CREATE ROLE " + role, "DROP ROLE " + role}},
		{"a privilege", residue.Grant + "," + residue.Role, [2]string{"CREATE ROLE " + role + "; GRANT USAGE ON SCHEMA events_outbox TO " + role,
			"REVOKE USAGE ON SCHEMA events_outbox FROM " + role + "; DROP ROLE " + role}},
		{"a membership", residue.Grant + "," + residue.Role, [2]string{"CREATE ROLE " + role + "; GRANT " + role + " TO " + login, "DROP ROLE " + role}},
		{"an entry", residue.Entry, [2]string{`INSERT INTO kv_postgres.entries (tenant_id, scope, key, value) VALUES ('default', '` + ledger.ID + `', 'k', '')`,
			`DELETE FROM kv_postgres.entries WHERE scope = '` + ledger.ID + `'`}},
		{"a token bucket", residue.Entry, [2]string{`INSERT INTO kv_postgres.entries (tenant_id, scope, key, value) VALUES ('default', 'aiops/jobs-queue', 'bucket/` + ledgerSchema + `.work', '')`,
			`DELETE FROM kv_postgres.entries WHERE key = 'bucket/` + ledgerSchema + `.work'`}},
		{"a secret", residue.Secret, [2]string{`INSERT INTO secrets.secret (tenant_id, scope, name, dek_id, ciphertext) VALUES ('default', '` + ledger.ID + `', 'n', '', '')`,
			`DELETE FROM secrets.secret WHERE scope = '` + ledger.ID + `'`}},
		{"a job of its scope", residue.Job, job(ledger.ID, "other.kind", "{}")},
		{"a job of its kinds", residue.Job, job("aiops-test/other", ledgerSchema+".work", "{}")},
		{"a job whose arguments name it", residue.Job, job("aiops-test/other", "other.kind", `{"for": "`+ledger.ID+`"}`)},
		{"a job whose payload names it", residue.Job, job("aiops-test/other", "other.kind", `{"payload": "`+encoded("purge "+ledger.ID+" now")+`"}`)},
		{"a job whose key names it", residue.Job, job("aiops-test/other", "other.kind", `{"key": {"tenant": "default", "unique": "`+encoded(ledger.ID)+`"}}`)},
		{"a job that names another plugin", "", job("aiops-test/other", "other.kind", `{"for": "`+ledgertwo.ID+`", "payload": "`+encoded(ledgertwo.ID)+`"}`)},
		{"a subscriber", residue.Subscription, [2]string{`INSERT INTO events_outbox.subscriber (scope, topic) VALUES ('` + ledger.ID + `', 'planted')`,
			`DELETE FROM events_outbox.subscriber WHERE scope = '` + ledger.ID + `'`}},
		{"a subscription", residue.Subscription, [2]string{`INSERT INTO events_outbox.subscription (tenant_id, scope, topic) VALUES ('default', '` + ledger.ID + `', 'planted')`,
			`DELETE FROM events_outbox.subscription WHERE scope = '` + ledger.ID + `'`}},
		{"an acknowledgement", residue.Acknowledgement + "," + residue.Subscription, [2]string{`WITH e AS (INSERT INTO events_outbox.outbox (tenant_id, seq, scope, topic, payload) VALUES ('default', 1000000, 'aiops-test/other', 'planted', '') RETURNING seq),
			s AS (INSERT INTO events_outbox.subscription (tenant_id, scope, topic) VALUES ('default', '` + ledger.ID + `', 'planted') RETURNING id)
			INSERT INTO events_outbox.ack (subscription_id, tenant_id, seq) SELECT s.id, 'default', e.seq FROM e, s`,
			`DELETE FROM events_outbox.subscription WHERE scope = '` + ledger.ID + `'; DELETE FROM events_outbox.outbox WHERE seq = 1000000`}},
		{"an object", residue.Object, [2]string{}},
	} {
		put, take := func() error { return smokeboot.Exec(t.Context(), s.db, c.sql[0]) }, func() error { return smokeboot.Exec(t.Context(), s.db, c.sql[1]) }
		if c.kinds == residue.Object {
			put, take = func() error { return s.bucket.Put(t.Context(), object, nil) }, func() error { return s.bucket.Delete(t.Context(), object) }
		}
		if err := put(); err != nil {
			t.Fatalf("plant %s: %v", c.does, err)
		}
		got, err := s.Present(t.Context(), ledger.ID, "default")
		if err != nil || strings.Join(got, ",") != c.kinds {
			t.Errorf("with %s planted the probe finds %q, %v; want %q", c.does, got, err, c.kinds)
		}
		for _, k := range got {
			found[k] = true
		}
		if err := take(); err != nil {
			t.Fatalf("take %s back: %v", c.does, err)
		}
	}
	if got := slices.Sorted(maps.Keys(found)); !slices.Equal(got, residue.Kinds()) {
		t.Errorf("the leftovers planted are of %q, want each of %q", got, residue.Kinds())
	}
	s.leaves("after every leftover was taken back", ledger.ID)
}

func encoded(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func (s *purgeSite) digests() map[string]string {
	s.t.Helper()
	d, err := s.Digest(s.t.Context(), ledger.ID, "-infinity")
	if err != nil {
		s.t.Fatal(err)
	}
	return d
}

// A purge of one plugin changes nothing of any other scope (ADR-064 decision 33): with both
// ledgers filled and the backlog of the relay drained, the digests before and after it are
// equal, but for its one record on the chain of the platform, the seal of that (ADR-042
// decision 10) and the use of its approval, and every other row stays ACTIVE in the same process, on the same instance.
func TestPurgeIsolationOnDSN(t *testing.T) {
	s := newPurgeSite(t, "- {id: jobs-queue, config: {softStop: 300ms}}\n")
	s.row("enable", keepsRow)
	s.row("enable", keepsTwoRow)
	s.fills(ledger.ID, ledgerSchema, true)
	s.fills(ledgertwo.ID, ledgerTwoSchema, true)
	s.presents("after the fill", ledger.ID, residue.Kinds()...)
	s.presents("after the fill", ledgertwo.ID, residue.Kinds()...)
	s.plugin("remove", ledger.ID)
	// rows are the mounted rows with their states, and the instances of the process.
	rows := func() (states []string, instances map[uint64]string) {
		t.Helper()
		got := s.until("the state of the process", func(got harness.Snapshot) bool { return got.Running() && got.HaveState && got.HaveKernel })
		instances = map[uint64]string{}
		for _, f := range got.Kernel {
			instances[f.ID] = f.Plugin
		}
		for _, r := range got.State.Rows {
			states = append(states, r.ID+" "+r.State)
		}
		slices.Sort(states)
		return states, instances
	}
	// No row of the site takes a lease of limiter, so one is there as of another process.
	if err := smokeboot.Exec(t.Context(), s.db, `INSERT INTO limiter.tenant_lease (tenant_id, name, held, bound) VALUES ('default', 'other', 1, 2)`); err != nil {
		t.Fatal(err)
	}
	recorded := func() []string {
		t.Helper()
		got, err := s.Column(t.Context(), `SELECT concat_ws(' ', tenant_id, action, object) FROM audit_chain.audit_event WHERE action <> 'chain.sealed' ORDER BY tenant_id = 'platform', tenant_id, seq`)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// The approval is there before, and its one use is a lease of limiter.
	s.refuses("it waits as the approval ", "purge", ledger.ID, "--confirm")
	s.approves()
	before, records := s.digests(), recorded()
	for _, of := range []string{"rows durable.", "rows events_outbox.", "rows jobs_queue.", "rows kv_postgres.", "rows limiter.tenant_lease default/other", "rows secrets.", "rows " + ledgerTwoSchema + ".",
		"rows events_outbox.outbox emitted by " + ledger.ID, "object aiops/default/" + ledgertwo.ID + "/"} {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(before)), func(item string) bool { return strings.HasPrefix(item, of) }) {
			t.Errorf("the digest before the purge holds nothing of %q", of)
		}
	}
	states, instances := rows()
	for _, id := range []string{keepsTwoRow, "sql-postgres", "sql-platform", "durable", "tenant-handle", "kek-local-file", "secrets", "kv-postgres",
		"jobs-queue", "http-server", "events-outbox", "limiter", "blob-s3"} {
		if !slices.Contains(states, id+" ACTIVE") {
			t.Errorf("the row %s is not ACTIVE before the purge: %q", id, states)
		}
	}

	s.purges(ledger.ID, drops(ledger.ID, ledgerSchema)...)
	s.leaves("after the purge", ledger.ID)
	if got, want := recorded(), append(records, "platform plugin.purge "+ledger.ID); !slices.Equal(got, want) {
		t.Errorf("the chains hold %q after the purge, want %q", got, want)
	}
	if changed := residue.Disturbed(residue.Changed(before, s.digests())); len(changed) != 0 {
		t.Errorf("the purge of %s changed what it does not own:\n%s", ledger.ID, strings.Join(changed, "\n"))
	}
	if got, same := rows(); !slices.Equal(states, got) || !maps.Equal(instances, same) {
		t.Errorf("the purge changed the rows of the process:\nbefore %q %v\n after %q %v", states, instances, got, same)
	}
	if got := s.asks(ledgertwo.ID, ledger.Request{Op: "status"}); got.Holds != whole {
		t.Errorf("the other plugin reads %+v, want %+v", got.Holds, whole)
	}

	if code := s.p.Stop(purgeBudget); code != 0 {
		t.Errorf("the process ended with %d", code)
	}
	t.Run("planted", s.changes)
}

// changes makes one change of another scope of each kind that a digest covers, and holds the
// digest to naming it: that two digests are equal means something only if each is seen. The
// process has stopped, so nothing else writes.
func (s *purgeSite) changes(t *testing.T) {
	s.t = t
	role, err := driver.PluginRole(s.db.RolePrefix, ledgertwo.ID)
	if err != nil {
		t.Fatal(err)
	}
	const of = " WHERE scope = '" + ledgertwo.ID + "'"
	last := s.digests()
	for _, c := range []struct{ sql, item string }{
		{`UPDATE kv_postgres.entries SET value = 'x'` + of + ` AND key = '00'`, "changed: rows kv_postgres.entries " + ledgertwo.ID},
		{`DELETE FROM secrets.secret` + of + ` AND name = '00'`, "changed: rows secrets.secret " + ledgertwo.ID},
		{`UPDATE jobs_queue.river_job SET attempt = attempt + 1` + of, "changed: rows jobs_queue.river_job " + ledgertwo.ID + " clock"},
		{`UPDATE jobs_queue.river_job SET attempt = attempt + 1 WHERE scope = 'aiops/events-outbox'`, "changed: rows jobs_queue.river_job aiops/events-outbox clock"},
		{`UPDATE events_outbox.subscription SET acked_through = 1` + of, "changed: rows events_outbox.subscription " + ledgertwo.ID},
		{`INSERT INTO events_outbox.ack (subscription_id, tenant_id, seq) SELECT s.id, o.tenant_id, max(o.seq) FROM events_outbox.subscription s JOIN events_outbox.outbox o ON o.topic = s.topic` +
			` WHERE s.scope = '` + ledgertwo.ID + `' GROUP BY 1, 2`, "new: rows events_outbox.ack " + ledgertwo.ID},
		{`DELETE FROM events_outbox.outbox WHERE scope = '` + ledger.ID + `'`, "gone: rows events_outbox.outbox emitted by " + ledger.ID},
		{`UPDATE events_outbox.outbox SET payload = 'x'` + of, "changed: rows events_outbox.outbox emitted by " + ledgertwo.ID},
		{`UPDATE events_outbox.tenant_seq SET last = 0`, "changed: rows events_outbox.tenant_seq"},
		{`DELETE FROM events_outbox.subscriber` + of, "gone: rows events_outbox.subscriber " + ledgertwo.ID},
		{`UPDATE durable.durable_namespace SET state = 'detached'` + of + ` AND kind = 'kv'`, "changed: rows durable.durable_namespace " + ledgertwo.ID},
		{`UPDATE durable.durable_schema SET state = 'detached' WHERE plugin_id = '` + ledgertwo.ID + `'`, "changed: rows durable.durable_schema " + ledgertwo.ID},
		{`DELETE FROM ` + ledgerTwoSchema + `.entries WHERE id = '00'`, "changed: rows " + ledgerTwoSchema + ".entries"},
		{`REVOKE SELECT ON ` + ledgerTwoSchema + `.entries FROM ` + role, "changed: relation " + ledgerTwoSchema + ".entries"},
		{`REVOKE USAGE ON SCHEMA ` + ledgerTwoSchema + ` FROM ` + role, "changed: schema " + ledgerTwoSchema},
		{`GRANT SELECT ON events_outbox.outbox TO ` + role, "changed: relation events_outbox.outbox"},
		{`GRANT EXECUTE ON FUNCTION events_outbox.drained() TO ` + role, "changed: function events_outbox.drained()"},
		{`CREATE POLICY planted ON ` + ledgerTwoSchema + `.entries USING (true)`, "new: policy " + ledgerTwoSchema + ".entries planted"},
		{`ALTER ROLE ` + role + ` CREATEDB`, "changed: role " + role},
		{`GRANT pg_monitor TO ` + role, "new: member " + role + " of pg_monitor by postgres"},
		{`DROP TABLE ` + ledgerTwoSchema + `.entries CASCADE; DROP SCHEMA ` + ledgerTwoSchema + ` CASCADE`, "gone: schema " + ledgerTwoSchema},
	} {
		if err := smokeboot.Exec(t.Context(), s.db, c.sql); err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		now := s.digests()
		if got := residue.Changed(last, now); !slices.Contains(got, c.item) || !strings.HasPrefix(c.item, "gone: schema") && len(got) != 1 {
			t.Errorf("%s: the digest shows %q, want %q", c.sql, got, c.item)
		}
		last = now
	}
	const object = "aiops/default/" + ledgertwo.ID + "/plain"
	if err := s.bucket.Put(t.Context(), object, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := residue.Changed(last, s.digests()); !slices.Equal(got, []string{"changed: object " + object}) {
		t.Errorf("an object written over: the digest shows %q", got)
	}
	if err := smokeboot.Exec(t.Context(), s.db, `CREATE TABLE jobs_queue.river_new (n int)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Digest(t.Context(), ledger.ID, "-infinity"); err == nil || !strings.Contains(err.Error(), "jobs_queue.river_new") {
		t.Errorf("the digest with a table of River that it does not know = %v", err)
	}
}

// A digest covers what a relation has beside its columns and rights, so that a purge that
// takes a foreign key, or anything like it, from another schema is seen.
func TestDigestCoversConstraintsDefaultsAndTriggersOnDSN(t *testing.T) {
	db := sqlfake.New(t)
	p := residue.Probe{Prefix: db.RolePrefix, Objects: func(context.Context) (map[string]string, error) { return nil, nil },
		Column: func(ctx context.Context, q string) ([]string, error) { return smokeboot.Column(ctx, db, q) }}
	if err := smokeboot.Exec(t.Context(), db, `CREATE SCHEMA `+ledgerSchema+`; CREATE TABLE `+ledgerSchema+`.entries (id text PRIMARY KEY);
		CREATE SCHEMA other; CREATE TABLE other.entries (id text CONSTRAINT leads REFERENCES `+ledgerSchema+`.entries, n int DEFAULT 1 CHECK (n > 0))`); err != nil {
		t.Fatal(err)
	}
	digest := func() map[string]string {
		d, err := p.Digest(t.Context(), ledger.ID, "-infinity")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	last := digest()
	for _, q := range []string{"DROP SCHEMA " + ledgerSchema + " CASCADE", "ALTER TABLE other.entries DROP CONSTRAINT entries_n_check", "ALTER TABLE other.entries ALTER n SET DEFAULT 2",
		"CREATE TRIGGER planted BEFORE UPDATE ON other.entries FOR EACH ROW EXECUTE FUNCTION suppress_redundant_updates_trigger()", "ALTER TABLE other.entries DISABLE TRIGGER planted"} {
		if err := smokeboot.Exec(t.Context(), db, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		now := digest()
		if got := residue.Changed(last, now); !slices.Equal(got, []string{"changed: relation other.entries"}) {
			t.Errorf("%s: the digest shows %q, want the table", q, got)
		}
		last = now
	}
}

// A plugin with a row in the composition is not purged, whether the row is enabled or not
// (ADR-042 decision 3). The refusal names the row and deletes nothing.
func TestPurgeRefusedWhileComposed(t *testing.T) {
	s := newPurgeSite(t, "- {id: jobs-queue, config: {softStop: 300ms}}\n")
	s.row("enable", keepsRow)
	s.fills(ledger.ID, ledgerSchema, true)
	held := s.data(ledger.ID)
	for _, verb := range []string{"enable", "disable"} {
		if verb == "disable" {
			s.row(verb, keepsRow)
		}
		s.refusesPurge("nothing was purged of "+ledger.ID+": durable: the scope has a row in the running composition: "+ledger.ID+": rows [ledger "+keepsRow+"]", ledger.ID)
		s.same("a purge refused after the "+verb, ledger.ID, held)
		s.records("after the "+verb, ledger.ID, "active", everyKind...)
	}
	s.row("enable", keepsRow)
	if got := s.asks(ledger.ID, ledger.Request{Op: "status"}); got.Holds != whole {
		t.Errorf("after the refusals it reads %+v, want %+v", got.Holds, whole)
	}
	// Without the flag nothing is sent (ADR-042 decision 8).
	if r := s.ctl("/", "plugin", "purge", ledger.ID, "--profile", "dev"); r.code != 2 || !strings.Contains(r.errOut, "cannot be recovered") {
		t.Errorf("a purge without --confirm: exit %d, %q", r.code, r.errOut)
	}
}

// A purge stops before it deletes anything while the registry holds a namespace of a kind
// that no provider declares, and names the kind (ADR-042 decision 4). It goes through once
// the provider is back.
func TestPurgeBlocksOnAKind(t *testing.T) {
	s := newPurgeSite(t, "- {id: jobs-queue, config: {softStop: 300ms}}\n")
	s.row("enable", keepsRow)
	s.fills(ledger.ID, ledgerSchema, true)
	s.plugin("remove", ledger.ID)
	// A provider of blob leaves only when it holds no object, so the operator emptied the
	// store by hand, and one came back since.
	objects, err := s.bucket.Objects(t.Context())
	for key := range objects {
		if err == nil {
			err = s.bucket.Delete(t.Context(), key)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	s.row("disable", "blob-s3")
	if err := s.bucket.Put(t.Context(), "aiops/default/"+ledger.ID+"/late", []byte("v")); err != nil {
		t.Fatal(err)
	}
	held := s.data(ledger.ID)
	s.refusesPurge("nothing was purged of "+ledger.ID+": durable: no reconciler declared for the kind: kind [blob] of "+ledger.ID, ledger.ID)
	s.presents("after the refusal", ledger.ID, residue.Kinds()...)
	s.same("a purge that is blocked", ledger.ID, held)
	s.records("after the refusal", ledger.ID, "detached", everyKind...)

	s.row("enable", "blob-s3")
	s.purges(ledger.ID, drops(ledger.ID, ledgerSchema)...)
	s.leaves("after the purge", ledger.ID)
}

// The swap of kv by the operator, who disables the old provider in the profile layer and
// enables the new one: refused while an expired entry is left, admitted after the sweep, and
// a purge after it leaves nothing of the scope in either store (ADR-064 decisions 29 and 43).
func TestPurgeAfterKVSwapOnDSN(t *testing.T) {
	const swapped = "    - {id: kv-next, plugin: aiops-test/kv-test, roles: [edge, api, worker], enabled: false}\n"
	s := newPurgeSite(t, "- {id: jobs-queue, config: {softStop: 300ms}}\n- {id: kv-postgres, config: {sweepEvery: 1h}}\n- insert:\n"+swapped)
	layer := func(old, with string) {
		t.Helper()
		b, err := os.ReadFile(s.patch)
		if err != nil {
			t.Fatal(err)
		}
		if old != "" && !strings.Contains(string(b), old) {
			t.Fatalf("the profile layer has no %q:\n%s", old, b)
		}
		body := string(b) + with
		if old != "" {
			body = strings.Replace(string(b), old, with, 1)
		}
		s.writes(s.patch, body)
	}
	s.row("enable", keepsRow)
	s.fills(ledger.ID, ledgerSchema, true)
	if got := s.asks(ledger.ID, ledger.Request{Op: "fill", TTL: "1s", Settled: true}); got.Holds.Rows != ledger.Rows {
		t.Fatalf("the fill with entries that expire = %+v", got)
	}
	s.settles("expired entries alone", func() (bool, error) {
		got, err := s.Column(t.Context(), `SELECT (count(*) > 0 AND count(*) FILTER (WHERE expires_at IS NULL OR expires_at > now()) = 0)::text FROM kv_postgres.entries`)
		return err == nil && got[0] == "true", err
	})

	const off = "- {id: kv-postgres, enabled: false}\n"
	layer("", off)
	s.refuses(`Drained() of "kv" is false for row "kv-postgres" (aiops/kv-postgres)`, "enable", "kv-next")
	layer(off, "")
	if got := s.asks(ledger.ID, ledger.Request{Op: "sweep"}); got.Holds.Entries != 0 {
		t.Fatalf("after the sweep it reads %+v", got.Holds)
	}
	layer("", off)
	s.plugin("enable", "kv-next")
	s.until("the ledger on the new provider", func(got harness.Snapshot) bool {
		return got.RowState("kv-next") == "ACTIVE" && got.RowState("kv-postgres") != "ACTIVE" && got.RowState(keepsRow) == "ACTIVE"
	})
	if got := s.asks(ledger.ID, ledger.Request{Op: "fill", Settled: true}); got.Holds != whole {
		t.Fatalf("the fill of the new store = %+v, want it to hold %+v", got, whole)
	}
	// back is the swap back, which passes only when the new store is empty: it is in memory,
	// so nothing but its Drained() reads it.
	back := func(code int) {
		t.Helper()
		b, err := os.ReadFile(s.patch)
		if err != nil {
			t.Fatal(err)
		}
		s.writes(s.patch, string(b)+"- {id: kv-next, enabled: false}\n")
		if r := s.ctl("/", "plugin", "enable", "kv-postgres", "--profile", "dev"); r.code != code || code != 0 && !strings.Contains(r.errOut, `Drained() of "kv" is false for row "kv-next" (aiops-test/kv-test)`) {
			t.Fatalf("the swap back: exit %d, want %d; stderr:\n%s", r.code, code, r.errOut)
		}
		if code != 0 {
			s.writes(s.patch, string(b))
		}
	}
	back(1)

	s.plugin("remove", ledger.ID)
	s.purges(ledger.ID, drops(ledger.ID, ledgerSchema)...)
	s.leaves("after the purge", ledger.ID)
	s.records("after the purge", ledger.ID, "purged", everyKind...)
	if got, err := s.Column(t.Context(), `SELECT count(*)::text FROM kv_postgres.entries`); err != nil || got[0] != "0" {
		t.Errorf("the old store holds %q entries, %v", got, err)
	}
	back(0)
}
