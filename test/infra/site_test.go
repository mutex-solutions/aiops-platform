// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/internal/builder"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	ledgertwo "github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger-two"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/internal/proc"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// The site of the exit (ADR-064 decision 42), and what the steps do on it: they run its
// aiopsctl, ask its rows through the files of run/, and ask its stores themselves. A step
// does not know where the kernel runs, so that the steps also run where there is no
// container runtime (TestExitStepsOnTheHost).

// siteProfile is the profile of the site (ADR-064 decision 34).
const siteProfile = "self-host-full-shape"

// The plugins that the site installs beside the two ledgers: two packs of testdata/packs, each
// with a row of the instantiable plugin aiops/example-scoped, and the remote plugin that uses
// every callback (test/remotewire/internal/callbacks).
const (
	vaultOne  = "acme/vault-one"
	vaultTwo  = "acme/vault-two"
	callbacks = "aiops-test/callbacks-a"
)

// siteBudget bounds each wait on the site. The longest is for a job of each state at once.
const siteBudget = 3 * time.Minute

// The load of the site. Its kv entries live longer than the exit, so that no sweep takes one
// between two digests (decision 33).
const (
	loadOn  = "- {id: load, config: {rate: 20, ttl: 24h}}\n"
	loadOff = "- {id: load, config: {rate: 0, ttl: 24h}}\n"
)

// siteRows is the profile layer of a site: its load, the dispatcher and the caller through
// which a step reaches the echoers of the packs and of the remote plugin, and what a purge needs:
// an issuer of people, one of whom may approve, and the approvals (ADR-042 decision 9; ADR-067
// decision 12). Nobody signs in here, so nothing dials the issuer.
const siteRows = loadOn + `- insert:
    - {id: dispatch, plugin: aiops/example-dispatch, roles: [api], config: {deadline: 30s}}
    - {id: caller, plugin: aiops/example-caller, roles: [api]}
- {id: identity-oidc, enabled: true, config: {issuer: "https://idp.example.com", audience: aiops, tenant: default}}
- {id: tenant-directory, config: {admins: [{subject: "` + approver + `", role: approver}]}}
`

// approver is the subject of the person who approves.
const approver = "https://idp.example.com#bob"

// site is a running site.
type site struct {
	home string
	work string // a directory that its aiopsctl sees
	residue.Probe

	// run runs the aiopsctl of the site in work.
	run func(t *testing.T, args ...string) exitenv.Result
	// same fails t unless the kernel is the process that the site started.
	same func(t *testing.T)
	// instance starts the instance of an installed remote plugin, as plugin start does.
	instance func(t *testing.T, id string)
	// builds runs dist build on the dist.yaml in dir. Where given is true and the build runs in
	// a container, the operator gives it test stores; else it starts those that a suite needs.
	builds func(t *testing.T, dir string, given bool) exitenv.Result
	// takes replaces the kernel by the one of the build/ directory that dist build wrote and
	// dist use made current, and run has the aiopsctl of the same distribution from there on.
	// Where build is empty, it makes the test release current again, with the aiopsctl of the
	// release, which alone holds the release key.
	takes func(t *testing.T, build string)
	// log is what the kernel that runs has printed.
	log func(t *testing.T) string

	asked int // requests of the ledgers
}

// siteFiles writes into a home, before the kernel starts, the profile of the site and the
// bundle that no release ships, and has it trust the keys of the plugins that it installs. The
// two ledgers are installed artifacts here, so the bundle loses its rows of them: a purge is
// refused while the composition has a row of the plugin, also a disabled one (ADR-042
// decision 3).
func (s *site) siteFiles(t *testing.T, e *exit) {
	t.Helper()
	for name, key := range map[string]string{"toys.pub": e.SelfKey, "packer.pub": e.packerKey} {
		exitenv.Write(t, filepath.Join(s.work, name), exitenv.Read(t, key))
	}
	s.does(t, "trust", "add", "toys.pub", "--ids", "aiops-test/*", "--runtimes", "inproc")
	s.does(t, "trust", "add", "packer.pub", "--ids", vaultOne+","+vaultTwo)
	s.does(t, "trust", "add", "packer.pub", "--ids", callbacks, "--runtimes", "remote")
	dist := filepath.Join(e.Repo, "test", "dist")
	bundle, own := exitenv.Read(t, filepath.Join(dist, "bundles", "infra-load", "bundle.yaml")), regexp.MustCompile(`(?m)^ +- \{id: ledger(-two)?, .*\n`)
	if n := len(own.FindAllString(bundle, -1)); n != 2 {
		t.Fatalf("the bundle infra-load has %d rows of the ledgers, want 2", n)
	}
	exitenv.Write(t, filepath.Join(s.home, "bundles", "infra-load", "bundle.yaml"), own.ReplaceAllString(bundle, ""))
	exitenv.Write(t, filepath.Join(s.home, "profiles", siteProfile, "profile.yaml"), exitenv.Read(t, filepath.Join(dist, "profiles", siteProfile, "profile.yaml")))
}

// newSite is a site of the exit: the kernel container of the test release and its stores on
// the private runtime of the machine m, with its home there.
func newSite(t *testing.T, e *exit, m *exitenv.Machine, home string) *site {
	t.Helper()
	on := func(t *testing.T) *exitenv.Machine { m := m.With(); m.T = t; return m }
	s, ctl := &site{home: home, work: m.Work}, "aiopsctl"
	s.run = func(t *testing.T, args ...string) exitenv.Result {
		t.Helper()
		return on(t).Run("", append([]string{ctl}, args...)...)
	}
	s.siteFiles(t, e)
	k := e.StartSite(t, m, home, siteProfile, siteRows)
	s.same = k.Unchanged
	s.Probe = residue.Probe{Prefix: exitenv.RolePrefix, Objects: k.Stores.Objects, Column: func(ctx context.Context, query string) ([]string, error) {
		rows, err := k.Stores.Query(ctx, query)
		var out []string
		for _, r := range rows {
			out = append(out, r[0])
		}
		return out, err
	}}
	s.instance = func(t *testing.T, id string) {
		t.Helper()
		if r := on(t).Must("", ctl, "plugin", "start", id); !strings.Contains(r.ErrOut, "started "+id+": ") || !strings.Contains(r.ErrOut, "kernel container "+exitenv.SiteContainer+": attached\n") {
			t.Fatalf("plugin start %s: %s", id, r.ErrOut)
		}
	}
	s.builds = func(t *testing.T, dir string, given bool) exitenv.Result {
		t.Helper()
		return e.buildsApart(t, on(t), k, dir, given)
	}
	s.takes = func(t *testing.T, build string) {
		t.Helper()
		ref := e.ServerImage
		if ctl = "aiopsctl"; build == "" {
			s.does(t, "dist", "use", ref)
		} else {
			ctl = filepath.Join(build, "aiopsctl", "aiopsctl")
			layout := filepath.Join(build, "image")
			_, digest, ok := strings.Cut(strings.TrimSpace(exitenv.Read(t, filepath.Join(s.home, "image.yaml"))), "image: "+layout+"@")
			if !ok {
				t.Fatalf("image.yaml names another image than that of %s:\n%s", layout, exitenv.Read(t, filepath.Join(s.home, "image.yaml")))
			}
			repo := e.Reg + "/" + m.Name + "/aiops"
			exitenv.PushLayout(t, layout, repo)
			ref = repo + "@" + digest
		}
		// Start removes the container, so what it printed is kept here.
		on(t).Must("", "docker", "stop", "-t", "60", k.ID)
		log := s.log(t)
		if dir := os.Getenv("AIOPS_EXIT_LOGS"); dir != "" && !exitenv.PrivateHeader([]byte(log)) {
			exitenv.Write(t, filepath.Join(dir, "replaced", m.Name+"-"+k.ID[:12]+".log"), log)
		}
		s.forgets(t)
		k.Start(t, ref)
	}
	s.log = func(t *testing.T) string {
		t.Helper()
		out, err := exec.Command("docker", "--host", "unix://"+m.RuntimeSocket(), "logs", exitenv.SiteContainer).CombinedOutput()
		if err != nil {
			t.Fatalf("the log of the kernel: %v\n%s", err, out)
		}
		return string(out)
	}
	return s
}

// buildsApart is dist build on the image path of the machine m, with the test stores of ADR-064
// decision 37: those that the operator gives, on a network of the run, which the builder's
// container joins, or those that dist build starts itself. It watches the networks: nothing
// under build joins that of the kernel k and its stores (decision 42).
func (e *exit) buildsApart(t *testing.T, m *exitenv.Machine, k *exitenv.Site, dir string, given bool) exitenv.Result {
	t.Helper()
	args := []string{"aiopsctl", "dist", "build", "dist.yaml", "--modcache", e.Proxy, "--builder", "image"}
	watch := func(network string) func() ([]string, error) {
		t.Helper()
		end, err := guests(t.Context(), m.RuntimeSocket(), network)
		if err != nil {
			t.Fatal(err)
		}
		return end
	}
	builder := func() ([]string, error) { return nil, nil }
	if given {
		const network = "exit-run"
		docker := func(args ...string) ([]byte, error) {
			return exec.Command("docker", append([]string{"--host", "unix://" + m.RuntimeSocket()}, args...)...).CombinedOutput()
		}
		if out, err := docker("network", "create", "--internal", network); err != nil {
			t.Fatalf("the network of the run: %v\n%s", err, out)
		}
		t.Cleanup(func() { // after the stores, which are on it
			if out, err := docker("network", "rm", network); err != nil {
				t.Errorf("remove the network of the run: %v\n%s", err, out)
			}
		})
		run := e.StartStoreSet(t, "", exitenv.StoreRuntimeAt(m.RuntimeSocket()), exitenv.StoreSet{Objects: true, Network: network})
		args = append(args, "--dsn", run.Store.NetworkDSN, "--s3", run.ObjectStore.NetworkDSN, "--network", network)
		builder = watch(network)
	}
	stores := watch(k.Stores.Store.Network)
	r := m.Run(dir, args...)
	if names, err := stores(); err != nil || len(names) != 0 {
		t.Errorf("while the site built, the network of the kernel and its stores had %q beside them, %v; want nothing", names, err)
	}
	if names, err := builder(); given && r.Code == 0 && (err != nil || len(names) != 1) {
		t.Errorf("the network of the run had %q beside its stores, %v; want the builder's container", names, err)
	}
	if !given && !strings.Contains(r.ErrOut, "test stores: starting the ") {
		t.Error("dist build on the image path started no store of the run for its suites")
	}
	return r
}

// guests watches a network on the runtime at socket until the function that it returns is
// called, which names the containers that joined it or left it in the meantime.
func guests(ctx context.Context, socket, network string) (end func() ([]string, error), err error) {
	members := func(ctx context.Context) ([]string, error) {
		out, err := exec.CommandContext(ctx, "docker", "--host", "unix://"+socket, "network", "inspect", "-f", "{{range .Containers}}{{.Name}} {{end}}", network).Output()
		return strings.Fields(string(out)), err
	}
	first, err := members(ctx)
	if err != nil {
		return nil, fmt.Errorf("the members of the network %s: %w", network, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	seen, done := map[string]bool{}, make(chan error, 1)
	go func() {
		for {
			now, err := members(ctx)
			if err != nil {
				if ctx.Err() != nil { // the look that the end cut short
					err = nil
				}
				done <- err
				return
			}
			for _, name := range slices.Concat(first, now) {
				if !slices.Contains(first, name) || !slices.Contains(now, name) {
					seen[name] = true
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
	}()
	return func() ([]string, error) {
		cancel()
		err := <-done
		return slices.Sorted(maps.Keys(seen)), err
	}, nil
}

// forgets removes the control file by which a step asked the caller of the kernel, before
// another one starts: the row takes the file that it finds there for a new request.
func (s *site) forgets(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(runfile.Dir(s.home), caller.Control)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// does runs a command of the site that has to pass, and returns what it says on stderr.
func (s *site) does(t *testing.T, args ...string) string {
	t.Helper()
	r := s.run(t, args...)
	if r.Code != 0 {
		t.Fatalf("aiopsctl %q: exit %d\n%s%s", args, r.Code, r.Out, r.ErrOut)
	}
	return r.ErrOut
}

// plugin runs a plugin command on the profile of the site, which has to pass.
func (s *site) plugin(t *testing.T, args ...string) string {
	t.Helper()
	return s.does(t, slices.Concat([]string{"plugin"}, args, []string{"--profile", siteProfile})...)
}

// refuses is plugin for a command that has to exit with 1 and to say want.
func (s *site) refuses(t *testing.T, want string, args ...string) {
	t.Helper()
	if r := s.run(t, slices.Concat([]string{"plugin"}, args, []string{"--profile", siteProfile})...); r.Code != 1 || !strings.Contains(r.ErrOut, want) {
		t.Errorf("aiopsctl plugin %q: exit %d; want 1 and %q in:\n%s", args, r.Code, want, r.ErrOut)
	}
}

// commits is plugin for one that changes the running composition, which has to take it.
func (s *site) commits(t *testing.T, args ...string) {
	t.Helper()
	if said := s.plugin(t, args...); !strings.Contains(said, "result passed, generation ") {
		t.Fatalf("plugin %q did not commit in the running process:\n%s", args, said)
	}
}

// install installs an artifact into the running process. One of in-process code takes no
// rebuild, since it names the module that the release links.
func (s *site) install(t *testing.T, spec string) {
	t.Helper()
	s.commits(t, "install", spec)
}

// row enables or disables a row and waits for it.
func (s *site) row(t *testing.T, verb, id string) {
	t.Helper()
	s.commits(t, verb, id)
	exitenv.WaitState(t, s.home, func(st teststate.State) bool { return exitenv.Active(st, id) == (verb == "enable") })
}

// settles waits until ok holds, which asks the site.
func (s *site) settles(t *testing.T, what string, ok func() (bool, error)) {
	t.Helper()
	for end := time.Now().Add(siteBudget); ; time.Sleep(200 * time.Millisecond) {
		done, err := ok()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if done {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// file reads a JSON file that a row of the site writes, false while there is none.
func (s *site) file(name string, v any) bool {
	b, err := os.ReadFile(filepath.Join(runfile.Dir(s.home), name))
	return err == nil && json.Unmarshal(b, v) == nil
}

// layer replaces a line of the profile layer and submits the profile with aiopsctl, as an
// operator who edits it does: plugin enable of a row that is enabled, here the load, writes
// nothing and submits the layers as they stand. The generation has to pass.
func (s *site) layer(t *testing.T, old, with string) {
	t.Helper()
	text := exitenv.Read(t, s.layerFile())
	if strings.Count(text, old) != 1 {
		t.Fatalf("the profile layer has not one line %q:\n%s", old, text)
	}
	text = strings.Replace(text, old, with, 1)
	exitenv.Write(t, s.layerFile(), text)
	s.commits(t, "enable", "load")
	if now := exitenv.Read(t, s.layerFile()); now != text {
		t.Fatalf("the submission of the layer\n%s\nleft\n%s", text, now)
	}
}

// asks has the row of a ledger serve a request, and returns its answer.
func (s *site) asks(t *testing.T, id string, q ledger.Request) ledger.Result {
	t.Helper()
	s.asked++
	q.Seq = s.asked
	request, result := ledger.Files(id)
	body, err := json.Marshal(q)
	if err == nil {
		err = runfile.Write(runfile.Dir(s.home), request, body)
	}
	if err != nil {
		t.Fatal(err)
	}
	var r ledger.Result
	s.settles(t, q.Op+" of "+id, func() (bool, error) { r = ledger.Result{}; return s.file(result, &r) && r.Seq == q.Seq, nil })
	if r.Error != "" {
		t.Fatalf("%s of %s: %s", q.Op, id, r.Error)
	}
	return r
}

// whole is what a ledger reads of its own after a fill.
var whole = ledger.Counts{Rows: ledger.Rows, Entries: ledger.Entries, Objects: len(ledger.Objects()), Secrets: ledger.Secrets}

// fills has a ledger fill every store and waits until its events and its jobs are as far as
// they go: after a settled fill each job is final or waits for tomorrow, and after another one
// there is a job of each state at once.
func (s *site) fills(t *testing.T, id string, settled bool) {
	t.Helper()
	if got := s.asks(t, id, ledger.Request{Op: "fill", Settled: settled}); got.Holds != whole || !slices.Equal(got.Refused, ledger.Reserved()) {
		t.Fatalf("the fill of %s = %+v; want it to hold %+v and blob to refuse %q", id, got, whole, ledger.Reserved())
	}
	states := "available cancelled completed discarded retryable running scheduled"
	if settled {
		states = "cancelled completed discarded scheduled"
	}
	s.settles(t, "the jobs and the events of "+id, func() (bool, error) {
		got, err := s.Column(t.Context(), fmt.Sprintf(`SELECT coalesce(string_agg(DISTINCT state::text, ' ' ORDER BY state::text), '') FROM jobs_queue.river_job WHERE scope = '%[1]s'
			UNION ALL SELECT (EXISTS (SELECT 1 FROM events_outbox.subscription WHERE scope = '%[1]s' AND acked_through > 0))::text`, id))
		return err == nil && slices.Equal(got, []string{states, "true"}), err
	})
}

// presents holds a scope to having something of each of kinds, and of no other.
func (s *site) presents(t *testing.T, what, scope string, kinds ...string) {
	t.Helper()
	if got, err := s.Present(t.Context(), scope, "default"); err != nil || !slices.Equal(got, kinds) {
		t.Errorf("%s the scope %s holds %q, %v; want %q", what, scope, got, err, kinds)
	}
}

// records holds the registry of durable to one state for each namespace of a scope.
func (s *site) records(t *testing.T, what, scope, state string, kinds ...string) {
	t.Helper()
	want := map[string]string{}
	for _, k := range kinds {
		want[k] = state
	}
	if got, err := s.State(t.Context(), scope); err != nil || !maps.Equal(got, want) {
		t.Errorf("%s the registry holds %s as %v, %v; want %v", what, scope, got, err, want)
	}
}

// data is what a scope has to keep over a disable and a removal, with the contents.
func (s *site) data(t *testing.T, scope string) map[string]string {
	t.Helper()
	out, err := s.Kept(t.Context(), scope, "default")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// names are those of what a scope has to keep.
func (s *site) names(t *testing.T, scope string) []string {
	t.Helper()
	return slices.Sorted(maps.Keys(s.data(t, scope)))
}

// approves gives the approval of the one purge that waits for it, written as the floor writes the vote
// of a person.
func (s *site) approves(t *testing.T) {
	t.Helper()
	if got, err := s.Column(t.Context(), `WITH vote AS (INSERT INTO approval.approval_decision (tenant_id, request_id, subject, vote, source, void, at)
			SELECT tenant_id, id, '`+approver+`', 'approve', 'test', false, now() FROM approval.approval_request WHERE state = 'open' RETURNING request_id),
		now AS (UPDATE approval.approval_request SET state = 'approved' WHERE state = 'open' RETURNING id)
		SELECT (SELECT count(*) FROM vote) || ' ' || (SELECT count(*) FROM now)`); err != nil || !slices.Equal(got, []string{"1 1"}) {
		t.Fatalf("the approval of the purge: %q, %v", got, err)
	}
}

// purge asks for the purge of a scope: where it waits for an approval, that is given and the same
// request comes again. An approval that a refused purge gave back is good for the next one.
func (s *site) purge(t *testing.T, scope string) exitenv.Result {
	t.Helper()
	args := []string{"plugin", "purge", scope, "--confirm", "--profile", siteProfile}
	r := s.run(t, args...)
	if r.Code == 1 && strings.Contains(r.ErrOut, "it waits as the approval ") {
		s.approves(t)
		r = s.run(t, args...)
	}
	return r
}

// purges purges a scope, and holds the command to naming what it dropped and
// the stores to having nothing left of it.
func (s *site) purges(t *testing.T, scope string, dropped ...string) {
	t.Helper()
	want := ""
	for _, d := range dropped {
		want += "purged " + d + "\n"
	}
	if r := s.purge(t, scope); r.Code != 0 || !strings.HasSuffix("\n"+r.ErrOut, "\n"+want) || strings.Count(r.ErrOut, "purged ") != len(dropped) {
		t.Errorf("the purge of %s: exit %d, %q; want %q", scope, r.Code, r.ErrOut, want)
	}
	if left, err := s.Left(t.Context(), scope, "default"); err != nil || len(left) != 0 {
		t.Errorf("the purge of %s has left %q, %v", scope, left, err)
	}
	var kinds []string
	for _, d := range dropped {
		kind, _, _ := strings.Cut(d, " ")
		kinds = append(kinds, kind)
	}
	s.records(t, "after the purge", scope, "purged", kinds...)
}

// drops are what a purge of a ledger names: its schema, and its namespaces in the order of the
// registry.
func drops(id string) []string {
	schema := map[string]string{ledger.ID: "aiops_test__ledger", ledgertwo.ID: "aiops_test__ledger_two"}[id]
	return []string{"schema " + schema, "blob " + id, "events " + id, "jobs " + schema, "kv " + id, "secrets " + id}
}

// hostctl runs the aiopsctl of the test release outside any environment, in dir, on a home of
// its own.
func (e *exit) hostctl(t *testing.T, dir, home string, args ...string) exitenv.Result {
	t.Helper()
	return onHost(t, dir, []string{"AIOPS_HOME=" + home}, append([]string{e.AIOPSctl}, args...)...)
}

// onHost runs a program of this host in dir with env over the environment of the test.
func onHost(t *testing.T, dir string, env []string, args ...string) exitenv.Result {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	var out, errOut strings.Builder
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errOut
	cmd.Env = append(append(os.Environ(), "PWD="+dir, "AIOPS_KEY_PASSWORD=a throwaway key of the exit"), env...)
	err := cmd.Run()
	r := exitenv.Result{Out: out.String(), ErrOut: errOut.String()}
	if x, ok := errors.AsType[*exec.ExitError](err); ok {
		r.Code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if exitenv.PrivateHeader([]byte(r.Out + r.ErrOut)) {
		t.Fatal("private key in command output; output withheld")
	}
	t.Logf("%s$ %s %s: exit %d\n%s%s", filepath.Base(dir), filepath.Base(args[0]), strings.Join(args[1:], " "), r.Code, r.Out, r.ErrOut)
	return r
}

// builds is a stand-in for the docker client of the job that builds one image: the file that
// the last COPY of the build file names, as the one layer of an image of no base. plugin pack
// of remote code asks for no more of a container runtime.
const builds = `#!/bin/sh
set -eu
case "$1 $2" in
'version --format') echo '{"Os":"linux","Arch":"amd64"}'; exit ;;
'buildx version') exit ;;
'buildx build') ;;
*) echo "no container runtime on this host: docker $*" >&2; exit 1 ;;
esac
for a do case $a in type=oci,*) out=${a#*dest=} ;; esac; last=$a; done
mkdir -p "$out/blobs/sha256"
put() { d=$(sha256sum "$1" | cut -d' ' -f1); n=$(stat -c %s "$1"); mv "$1" "$out/blobs/sha256/$d"; }
tar -C "$last" -cf "$out/layer" "$(sed -n 's/^COPY \([^ ]*\) .*/\1/p' "$last/Containerfile")"
put "$out/layer"; layer=$d; size=$n
printf '{"architecture":"amd64","os":"linux","config":{"WorkingDir":"/"},"rootfs":{"type":"layers","diff_ids":["sha256:%s"]}}' "$layer" > "$out/config"
put "$out/config"
printf '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:%s","size":%d},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":"sha256:%s","size":%d}]}' "$d" "$n" "$layer" "$size" > "$out/manifest"
put "$out/manifest"
printf '{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","size":%d}]}' "$d" "$n" > "$out/index.json"
printf '{"imageLayoutVersion":"1.0.0"}' > "$out/oci-layout"
`

// TestExitStepsOnTheHost runs X2, X3, X4, X6 and X7 of the exit where there is no container
// runtime: the same test release, the same signed artifacts, the same third-party modules and
// the same steps, with the server, the aiopsctl of the release and the programs of the author
// as processes of this host on the stores of AIOPS_TEST_DSN and AIOPS_TEST_S3 and a registry in
// the test. That PostgreSQL has to keep the times of commits, track_commit_timestamp, as those
// of the exit do. What the test cannot show is what TestS3Exit is for: the containers and
// their networks, the builder image, the image of the remote plugin, which a stand-in writes
// here, and plugin start, in place of which the test starts the binary.
func TestExitStepsOnTheHost(t *testing.T) {
	needStores(t)
	if !hasToolchain(t) {
		t.Skipf("the module cache holds no %s@%s: go mod download it to run this case", builder.Toolchain, builder.ToolchainVersion)
	}
	e := newExit(t)
	defer e.keep()()
	e.Reg = ocitest.New(t, ocitest.Options{NoReferrers: true}).Host // as the pinned image of the exit
	bin := filepath.Join(e.Root, "bin")
	exitenv.Write(t, filepath.Join(bin, "docker"), builds)
	if err := os.Chmod(filepath.Join(bin, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	specs := e.pipeline(t)
	e.stage("the sites")
	e.site = e.hostSite(t, "clean")
	fresh := e.hostSite(t, "fresh")
	e.home, e.freshHome = e.site.home, fresh.home
	t.Run("X2", func(t *testing.T) { e.stage("X2"); e.stepX2(t) })
	t.Run("X3", func(t *testing.T) { e.stage("X3"); e.stepX3(t) })
	t.Run("X4", func(t *testing.T) { e.stage("X4"); e.stepX4(t, func(*testing.T) *site { return fresh }) })
	t.Run("X7", func(t *testing.T) { e.stage("X7"); e.site.stepX7(t, specs) })
	t.Run("X6", func(t *testing.T) { e.stage("X6"); e.site.stepX6(t, specs) })
}

// hostSite is a site whose kernel is a process of this host.
func (e *exit) hostSite(t *testing.T, name string) *site {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	home, refs := filepath.Join(dir, "home"), filepath.Join(dir, "refs")
	s := &site{home: home, work: filepath.Join(dir, name)} // the output of a command names the site
	if err := errors.Join(os.MkdirAll(s.work, 0o755), os.Mkdir(refs, 0o700)); err != nil {
		t.Fatal(err)
	}
	var instances []*proc.Child
	release := filepath.Join(e.Root, "release") // of the shape of the build/ directory of dist build
	runs := release                             // the distribution of the site
	on := func(t *testing.T, dir string, args ...string) exitenv.Result {
		t.Helper()
		return onHost(t, dir, []string{"AIOPS_HOME=" + home}, append([]string{filepath.Join(runs, "aiopsctl", "aiopsctl")}, args...)...)
	}
	s.run = func(t *testing.T, args ...string) exitenv.Result {
		t.Helper()
		r := on(t, s.work, args...)
		// A disable and a removal of a remote plugin also stop its unit, and say so where they
		// cannot, as on this host.
		if r.Code == 1 && strings.Contains(r.ErrOut, "result passed, generation ") && strings.Contains(r.ErrOut, "its unit was not stopped: no container runtime") {
			for _, i := range instances {
				_ = i.Cmd.Process.Signal(syscall.SIGTERM)
				<-i.Done()
			}
			r.Code = 0
		}
		return r
	}
	s.siteFiles(t, e)

	db := sqlfake.New(t)
	store, err := residue.OpenBucket(os.Getenv("AIOPS_TEST_S3"))
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := store.Make(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := bucket.Remove(ctx); err != nil {
			t.Errorf("remove the bucket of the case: %v", err)
		}
	})
	s.Probe = residue.Probe{Prefix: db.RolePrefix, Objects: bucket.Objects,
		Column: func(ctx context.Context, query string) ([]string, error) { return smokeboot.Column(ctx, db, query) }}
	files, err := smokeboot.Refs(db.DSN, db.RolePrefix, bucket.URL())
	if err := errors.Join(err, smokeboot.ApplyBootstrap(t.Context(), db.DSN, db.RolePrefix)); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(refs, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.does(t, "dist", "use", e.ServerImage)
	exitenv.Write(t, filepath.Join(home, "profiles", siteProfile, "aiops.patch.yml"), fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]q}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]q}}
- {id: durable, config: {rolePrefix: %[1]q}}
`, db.RolePrefix)+smokeboot.AnyPorts+siteRows)

	start := func(t *testing.T, name string, cmd *exec.Cmd) *proc.Child {
		log, err := os.Create(filepath.Join(dir, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdout, cmd.Stderr = log, log
		child, err := proc.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		e.t.Cleanup(func() { // the instance of a remote plugin stays for the whole test, too
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-child.Done():
			case <-time.After(time.Minute):
				t.Logf("%s did not end within a minute", name)
			}
			child.Kill()
			if e.t.Failed() {
				e.t.Logf("the output of %s:\n%s", name, tail(exitenv.Read(e.t, log.Name()), 200))
			}
		})
		return child
	}
	var kernel *proc.Child
	kernels := 0
	starts := func(t *testing.T) {
		t.Helper()
		kernels++
		kernel = start(t, fmt.Sprintf("%s-kernel-%d", name, kernels), proc.Command(context.Background(), filepath.Join(runs, "aiops", "aiops"),
			"--home", home, "--profile", siteProfile, "--role", "all", "--refs-dir", refs))
		exitenv.WaitState(t, home, exitenv.Reachable)
	}
	starts(t)
	s.same = func(t *testing.T) {
		t.Helper()
		if closed(kernel.Done()) {
			t.Fatalf("the kernel ended: %v", kernel.Err())
		}
	}
	s.builds = func(t *testing.T, dir string, _ bool) exitenv.Result {
		t.Helper()
		return on(t, dir, "dist", "build", "dist.yaml", "--modcache", e.Proxy, "--builder", "local")
	}
	s.takes = func(t *testing.T, build string) {
		t.Helper()
		if runs = cmp.Or(build, release); build == "" {
			s.does(t, "dist", "use", e.ServerImage)
		}
		_ = kernel.Cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-kernel.Done():
		case <-time.After(time.Minute):
			t.Fatal("the kernel did not end within a minute")
		}
		if err := kernel.Err(); err != nil {
			t.Errorf("the kernel that the site replaces ended with %v", err)
		}
		// The state of the kernel before says nothing of the next one.
		if err := os.Remove(filepath.Join(runfile.Dir(home), teststate.File)); err != nil {
			t.Fatal(err)
		}
		s.forgets(t)
		starts(t)
	}
	s.log = func(t *testing.T) string {
		t.Helper()
		return exitenv.Read(t, filepath.Join(dir, fmt.Sprintf("%s-kernel-%d.log", name, kernels)))
	}

	s.instance = func(t *testing.T, id string) {
		t.Helper()
		addr, creds := proc.Address(t), filepath.Join(home, "remote", "instances", id)
		cmd := proc.Command(context.Background(), filepath.Join(e.Root, "pack", path.Base(id), path.Base(id)))
		cmd.Env = append(os.Environ(), "AIOPS_REMOTE_LISTEN="+addr, "AIOPS_REMOTE_CREDENTIALS="+creds)
		child := start(t, path.Base(id), cmd)
		instances = append(instances, child)
		if !child.Listening(addr, []byte(exitenv.Read(t, filepath.Join(creds, "cert.pem"))), 20*time.Second) {
			t.Fatalf("the instance of %s does not listen", id)
		}
		// install wrote the address that the unit of the plugin has on its network.
		table, unit := exitenv.Read(t, filepath.Join(home, "remote", "sidecars.json")), regexp.MustCompile(`"remote-plugin-[^"]*:7443"`)
		if n := len(unit.FindAllString(table, -1)); n != 1 {
			t.Fatalf("the endpoint table has %d units, want that of %s:\n%s", n, id, table)
		}
		exitenv.Write(t, filepath.Join(home, "remote", "sidecars.json"), unit.ReplaceAllString(table, strconv.Quote(addr)))
	}
	return s
}
