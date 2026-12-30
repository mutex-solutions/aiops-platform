// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
)

// The library as the plugin manager calls it, in the process that runs the profile (ADR-067
// decisions 2 to 5).

// echoHome is a library whose profile dev has the enabled row echo, and a home with it.
func echoHome(t *testing.T) (Library, Home) {
	t.Helper()
	rows := []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true}}
	l := Library{Box: rowsBox{installBox{&packBox{}}, launch.Rendered{Composition: launch.Composition{Rows: rows}}}, LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	put(t, h, "profiles/dev/profile.yaml", "bundles: [aiops-core]\n")
	put(t, h, "run/status.json", `{"phase": "running", "profile": "dev"}`)
	return l, h
}

const echoOff = "- {id: echo, enabled: false}\n"

// What the queue of the process answers decides on the files, by
// the table of ADR-062 decision 11, and no connection is made.
func TestTheQueueOfTheProcessDecidesOnTheFiles(t *testing.T) {
	for name, c := range map[string]struct {
		next   *reload.Result
		submit error
		kept   bool
		ids    int
		text   string // of the error, "" for none
	}{
		"passed":                     {next: &reload.Result{Status: reload.Passed, Generation: 7}, kept: true},
		"rolled back":                {next: &reload.Result{Status: reload.RolledBack, Err: reload.ErrVerdict}, text: "rolled back"},
		"rejected":                   {next: &reload.Result{Status: reload.Rejected, Err: reload.ErrDenied}, text: "rejected"},
		"abandoned twice":            {next: &reload.Result{Status: reload.Abandoned, Err: reload.ErrAbandoned}, ids: 2, text: def.NoFinalResult},
		"abandoned after the apply":  {next: &reload.Result{Status: reload.Abandoned, Err: errors.Join(reload.ErrAbandoned, reload.ErrStateUnknown)}, text: "restart the process"},
		"a full queue":               {submit: reload.ErrQueueFull, text: def.SubmitRefused},
		"a process with no lock":     {submit: reload.ErrNotCommitter, text: "several processes"},
		"a tree in an unknown state": {submit: reload.ErrStateUnknown, text: "restart the process"},
		"passed, and echo runs":      {next: &reload.Result{Status: reload.Passed, Report: composition.Report{Rows: []composition.RowReport{{ID: "echo"}}}}, kept: true, text: "does not show"},
	} {
		t.Run(name, func(t *testing.T) {
			l, h := echoHome(t)
			before := tree(t, h)
			q, _ := reloadfake.New()
			q.Next, q.SubmitErr = c.next, c.submit
			var stages []string
			caller := def.Caller{Reload: q, Actor: "fake#ann", AcceptLoss: []string{"kv"}, Stage: func(stage string) {
				stages = append(stages, stage)
				switch stage {
				case def.StageWritten:
					if got := tree(t, h); got["profiles/dev/aiops.patch.yml"] != echoOff || got[snapshotList] == "" || len(q.Submissions()) != 0 {
						t.Error("written did not follow the write and precede submission")
					}
				case def.StageRestored:
					if got := tree(t, h); !equal(got, before) {
						t.Errorf("restored with home %v, want %v", got, before)
					}
				}
			}}
			ch, err := l.Disable(t.Context(), def.RowRequest{Caller: caller, Home: h.Dir, Profile: "dev", Row: "echo"})
			want := []string{def.StageWritten}
			if c.submit == nil {
				want = append(want, def.StageSubmitted)
			}
			if !c.kept {
				want = append(want, def.StageRestored)
			}
			if !slices.Equal(stages, want) {
				t.Errorf("stages %v, want %v", stages, want)
			}
			if c.text == "" != (err == nil) || err != nil && (!errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), c.text)) {
				t.Errorf("Disable: %v; want an error with %q", err, c.text)
			}
			got := tree(t, h)
			if c.kept {
				before["profiles/dev/aiops.patch.yml"] = echoOff
			}
			if !equal(got, before) || c.kept != (len(ch.Written) == 1) {
				t.Errorf("the home holds %v, and the change says %v; want %v", got, ch.Written, before)
			}
			if len(ch.IDs) < c.ids || c.submit != nil && (ch.Error == nil || len(ch.Error.Causes) == 0) {
				t.Errorf("the change %+v", ch)
			}
			for _, op := range q.Submissions() {
				if op.Source != "aiopsctl plugin disable" || op.Actor != "fake#ann" || !slices.Equal(op.AcceptLoss, []string{"kv"}) {
					t.Errorf("submitted %+v", op)
				}
			}
		})
	}
}

// The caller is told each result that has an id before it is final, once.
func TestTheCallerIsToldBeforeTheEnd(t *testing.T) {
	l, h := echoHome(t)
	q, _ := reloadfake.New()
	q.Next = &reload.Result{Status: reload.Running, Stage: reload.StageApply}
	var told []wire.Result
	var stages []string
	caller := def.Caller{Reload: q, Stage: func(stage string) { stages = append(stages, stage) }, Told: func(r wire.Result) {
		if want := []string{def.StageWritten, def.StageSubmitted}; !slices.Equal(stages, want) {
			t.Errorf("stages at the first result %v, want %v", stages, want)
		}
		told = append(told, r)
		q.Finish(r.ID, reload.Result{Status: reload.Passed, Generation: 4})
	}}
	ch, err := l.Disable(t.Context(), def.RowRequest{Caller: caller, Home: h.Dir, Profile: "dev", Row: "echo"})
	if err != nil || ch.Result == nil || ch.Result.Generation != 4 {
		t.Fatalf("Disable = %+v, %v", ch, err)
	}
	if len(told) != 1 || told[0].Status != reload.Running || told[0].ID != 1 {
		t.Errorf("told %+v, want the running operation 1", told)
	}
}

func TestAWriteWithoutReloadHasNoStages(t *testing.T) {
	l, h := echoHome(t)
	put(t, h, "run/status.json", `{"phase":"stopped","profile":"dev"}`)
	caller := def.Caller{Stage: func(stage string) { t.Errorf("offline stage %q", stage) }}
	ch, err := l.Disable(t.Context(), def.RowRequest{Caller: caller, Home: h.Dir, Profile: "dev", Row: "echo"})
	if err != nil || len(ch.Written) != 1 || ch.Outcome != def.NotRunning {
		t.Errorf("Disable = %+v, %v; want the change written for the next start", ch, err)
	}
}

// Where the generation restarts the row that waits for it, that row ends first, and its operation
// goes on. The files stay until Settle asks the queue how it ended. One that did not pass is then
// restored, and one that did is kept.
func TestAWriteWhoseVerdictWasNotHeardIsSettled(t *testing.T) {
	for status, kept := range map[reload.Status]bool{reload.RolledBack: false, reload.Rejected: false, reload.Passed: true} {
		t.Run(string(status), func(t *testing.T) {
			l, h, q, before := unheard(t)
			q.Finish(1, reload.Result{Status: status})
			var stages []string
			caller := def.Caller{Reload: q, Stage: func(stage string) { stages = append(stages, stage) }}
			if ch, err := l.Settle(t.Context(), def.SettleRequest{Caller: caller, Home: h.Dir, ID: 2}); !errors.Is(err, reload.ErrUnknown) || len(ch.Notes) != 0 || len(stages) != 0 {
				t.Errorf("Settle of another operation = %+v, %v", ch, err)
			}
			ch, err := l.Settle(t.Context(), def.SettleRequest{Caller: caller, Home: h.Dir, ID: 1})
			if err != nil || kept != (len(ch.Notes) == 0) || !kept && !strings.Contains(ch.Notes[0], "operation 1 ended as "+string(status)) {
				t.Errorf("Settle = %+v, %v", ch, err)
			}
			var want []string
			if !kept {
				want = []string{def.StageRestored}
			}
			if !slices.Equal(stages, want) {
				t.Errorf("Settle stages %v, want %v", stages, want)
			}
			if kept {
				before["profiles/dev/aiops.patch.yml"] = echoOff
			}
			if got := tree(t, h); !equal(got, before) {
				t.Errorf("the home holds %v, want %v and no snapshot", got, before)
			}
		})
	}
}

// Settle, too, takes a change back whole or leaves it whole where snapshot/ takes no change, and says
// of no home that it restored it that it did not.
func TestSettleWhoseMarkStays(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a directory of mode 0500")
	}
	for name, shut := range map[string]bool{"the directory": false, "the mark too": true} {
		t.Run(name, func(t *testing.T) {
			l, h, q, want := unheard(t)
			q.Finish(1, reload.Result{Status: reload.RolledBack})
			dir, says := h.path(snapshotDir), "the next writer restores"
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			if shut {
				want["profiles/dev/aiops.patch.yml"], says = echoOff, "profiles/dev/aiops.patch.yml"
				if err := os.Chmod(h.path(snapshotSent), 0o400); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			caller := def.Caller{Reload: q, Stage: func(stage string) { t.Errorf("stage %q after a failed restore", stage) }}
			ch, err := l.Settle(t.Context(), def.SettleRequest{Caller: caller, Home: h.Dir, ID: 1})
			if cerr := os.Chmod(dir, 0o700); cerr != nil {
				t.Fatal(cerr)
			}
			_, nerr := h.Write(t.Context(), Write{Command: "next", Plan: plan(nil)})
			got := tree(t, h)
			if err == nil || !strings.Contains(err.Error(), says) || len(ch.Notes) != 0 {
				t.Errorf("Settle = %+v, %v; want no note and an error that says %q", ch, err, says)
			}
			if nerr != nil || !equal(got, want) {
				t.Errorf("home %v after the next write, %v; want %v", got, nerr, want)
			}
		})
	}
}

// unheard is a home whose disable of echo is the operation 1 of the queue, which the caller did not
// await, and what the home held before it.
func unheard(t *testing.T) (Library, Home, *reloadfake.Reload, map[string]string) {
	t.Helper()
	l, h := echoHome(t)
	before := tree(t, h)
	return l, h, pendingOn(t, l, h), before
}

// pendingOn has the disable of echo of the home h be the operation 1 of the queue that it returns.
func pendingOn(t *testing.T, l Library, h Home) *reloadfake.Reload {
	t.Helper()
	q, _ := reloadfake.New()
	q.Next = &reload.Result{Status: reload.Running}
	ctx, cancel := context.WithCancel(t.Context())
	ch, err := l.Disable(ctx, def.RowRequest{Caller: def.Caller{Reload: q, Told: func(wire.Result) { cancel() }}, Home: h.Dir, Profile: "dev", Row: "echo"})
	if !errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), def.VerdictUnknown) || !slices.Equal(ch.IDs, []reload.ID{1}) || len(ch.Written) != 1 {
		t.Fatalf("Disable = %+v, %v; want verdict-unknown of operation 1", ch, err)
	}
	if home, err := l.Home(t.Context(), def.HomeRequest{Home: h.Dir}); err != nil || !home.Snapshot {
		t.Fatalf("the home has no snapshot: %+v, %v", home, err)
	}
	return q
}

// An operation that has nothing to write submits the layers as they stand, and its end may be unheard
// too: the caller gets its id, and there is nothing to restore.
func TestASubmissionOfNoWriteIsUnheardToo(t *testing.T) {
	l, h := echoHome(t)
	before := tree(t, h)
	q, _ := reloadfake.New()
	q.Next = &reload.Result{Status: reload.Running}
	ctx, cancel := context.WithCancel(t.Context())
	var stages []string
	caller := def.Caller{Reload: q, Told: func(wire.Result) { cancel() }, Stage: func(stage string) { stages = append(stages, stage) }}
	ch, err := l.Enable(ctx, def.RowRequest{Caller: caller, Home: h.Dir, Profile: "dev", Row: "echo"})
	if !errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), def.VerdictUnknown) || !slices.Equal(ch.IDs, []reload.ID{1}) || len(ch.Written) != 0 {
		t.Fatalf("Enable = %+v, %v; want verdict-unknown of operation 1", ch, err)
	}
	q.Finish(1, reload.Result{Status: reload.RolledBack})
	if ch, err := l.Settle(t.Context(), def.SettleRequest{Caller: caller, Home: h.Dir, ID: 1}); err != nil || len(ch.Notes) != 0 {
		t.Errorf("Settle = %+v, %v", ch, err)
	}
	if want := []string{def.StageSubmitted}; !slices.Equal(stages, want) {
		t.Errorf("stages %v, want %v", stages, want)
	}
	if got := tree(t, h); !equal(got, before) {
		t.Errorf("the home holds %v, want %v", got, before)
	}
}

// Another write, of aiopsctl or after a restart of the process, cannot know how the operation ended.
// It keeps the files, as after any write that was killed while it was out, and Settle then finds
// nothing to restore.
func TestAnotherWriteKeepsWhatIsPending(t *testing.T) {
	l, h, q, _ := unheard(t)
	done, err := h.Write(t.Context(), Write{Command: "next", Plan: plan(nil)})
	if err != nil || len(done.Notes) != 1 || !strings.Contains(done.Notes[0], "verdict of that submission is unknown") {
		t.Errorf("the next write = %+v, %v", done, err)
	}
	q.Finish(1, reload.Result{Status: reload.RolledBack})
	if ch, err := l.Settle(t.Context(), def.SettleRequest{Caller: def.Caller{Reload: q}, Home: h.Dir, ID: 1}); err != nil || len(ch.Notes) != 0 {
		t.Errorf("Settle = %+v, %v", ch, err)
	}
	if got := tree(t, h)["profiles/dev/aiops.patch.yml"]; got != echoOff {
		t.Errorf("the profile layer is %q; want it kept", got)
	}
}

// A search that meets a new document of an index writes that one file, and takes nothing from an
// operation that is pending: Settle still restores what the process rolled back.
func TestASearchKeepsTheSnapshotOfAnOperation(t *testing.T) {
	m := newMarket(t)
	l, h := echoHome(t)
	m.home = h.Dir
	key := m.index("project", "acme/*")
	m.publish("project", key, bytesOf(t, document("project", 1, listed("acme/x", "0.1.0"))))
	before := tree(t, h)
	q := pendingOn(t, l, h)
	if fs, err := m.search(m.l, ""); err != nil || len(fs) != 1 {
		t.Fatalf("search = %+v, %v", fs, err)
	}
	q.Finish(1, reload.Result{Status: reload.RolledBack})
	if ch, err := l.Settle(t.Context(), def.SettleRequest{Caller: def.Caller{Reload: q}, Home: h.Dir, ID: 1}); err != nil || len(ch.Notes) == 0 {
		t.Errorf("Settle = %+v, %v", ch, err)
	}
	got := tree(t, h)
	if got["index/project.json"] == "" {
		t.Error("the home keeps no document")
	}
	if delete(got, "index/project.json"); !equal(got, before) {
		t.Errorf("the home holds %v, want %v", got, before)
	}
}

// Of two first commands at once one makes the pair of the site operator, and both sign with it.
func TestTwoFirstCommandsHaveOneKey(t *testing.T) {
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	if err := os.Mkdir(h.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	other, first := h, []byte(nil)
	h.hook = func(stage string) {
		if stage == "no key" { // the other command makes the pair in between
			var err error
			if first, err = other.siteKey(); err != nil {
				t.Error(err)
			}
		}
	}
	key, err := h.siteKey()
	kept, rerr := other.readSiteKey()
	if err := errors.Join(err, rerr); err != nil || first == nil || string(key) != string(first) || string(kept) != string(first) {
		t.Errorf("the keys of the two and the one in the home are the same: %t and %t, %v", string(key) == string(first), string(kept) == string(first), err)
	}
	// Half a pair, as somebody left it, is made whole.
	if err := os.Remove(h.path("operator/" + wire.SitePubFile)); err != nil {
		t.Fatal(err)
	}
	if again, err := other.siteKey(); err != nil || string(again) == string(first) {
		t.Errorf("with half a pair = %t, %v", string(again) == string(first), err)
	}
}

// aiopsctl leaves the artifact that it pulled under incoming/ of the home, and the manager reads it
// by its digest, with no path and no connection: a directory that holds another artifact is refused,
// as is a spec that names another one. A pack needs no spec, and the digest is that of the answer.
func TestInstallReadsWhatAiopsctlLeft(t *testing.T) {
	l := Library{Box: installBox{&packBox{sum: packSummary()}}, LockWait: time.Second}
	home := filepath.Join(t.TempDir(), "home")
	out := signedPack(t, l, home, pack, "acme")
	_, d, err := openLayout(t.Context(), out)
	if err != nil {
		t.Fatal(err)
	}
	digest := d.Digest.String()
	leave := func(digest string) {
		if err := os.CopyFS(filepath.Join(home, "incoming", strings.Replace(digest, ":", "-", 1)), os.DirFS(out)); err != nil {
			t.Fatal(err)
		}
	}
	other := "sha256:" + strings.Repeat("0", 64)
	leave(digest)
	leave(other)
	q, _ := reloadfake.New()
	dialled := false
	c := def.Caller{Reload: q, Dial: failDial(&dialled)}
	before := tree(t, Home{Dir: home})
	for what, r := range map[string]def.InstallRequest{
		"a directory of another artifact": {Incoming: other},
		"a path":                          {Incoming: "sha256:../../../etc"},
		"a digest that nobody left":       {Incoming: "sha256:" + strings.Repeat("1", 64)},
		"a spec of another artifact":      {Incoming: digest, Spec: "oci://127.0.0.1:1/acme/pack@" + other},
	} {
		r.Caller, r.Home, r.Profile = c, home, "dev"
		if ch, err := l.Install(t.Context(), r); err == nil || len(ch.Written) != 0 || !equal(tree(t, Home{Dir: home}), before) {
			t.Errorf("%s: %+v, %v; want a refusal and nothing written", what, ch, err)
		}
	}
	ch, err := l.Install(t.Context(), def.InstallRequest{Caller: c, Home: home, Profile: "dev", Incoming: digest})
	if err != nil || ch.Artifact.Digest != digest || ch.Artifact.ID == "" {
		t.Fatalf("Install = %+v, %v; want the artifact %s", ch, err, digest)
	}
	if dialled {
		t.Error("the install of a layout dialled")
	}
	if ch, err := l.Remove(t.Context(), def.RemoveRequest{Caller: c, Home: home, Profile: "dev", ID: ch.Artifact.ID}); err != nil || ch.Artifact.Digest != digest {
		t.Errorf("Remove = %+v, %v; want the artifact %s", ch, err, digest)
	}
}

// A pull holds no lock of the home, however slowly the registry answers, and ends within its bound: the
// other operations of the site go on meanwhile.
func TestAPullHoldsUpNoOtherOperation(t *testing.T) {
	t.Parallel()
	m, reg := newMarket(t), ocitest.New(t, ocitest.Options{})
	host, asked := drips(t, reg)
	spec := strings.Replace(m.packed(reg, "0.1.0", pack).Versions[0].Artifact, reg.Host, host, 1)
	h := Home{Dir: m.home}
	put(t, h, "profiles/dev/profile.yaml", "bundles: [aiops-core]\n")
	put(t, h, "run/status.json", `{"phase": "running", "profile": "dev"}`)
	l := m.l
	l.LockWait, l.pull = 300*time.Millisecond, 3*time.Second
	l.Box = rowsBox{installBox{m.box}, launch.Rendered{Composition: launch.Composition{Rows: []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true}}}}}
	q, _ := reloadfake.New()
	c := def.Caller{Reload: q}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pulled := make(chan error, 1)
	begun := time.Now()
	go func() {
		_, err := l.Install(ctx, def.InstallRequest{Caller: c, Home: m.home, Profile: "dev", Spec: spec})
		pulled <- err
	}()
	<-asked
	if _, err := l.Disable(t.Context(), def.RowRequest{Caller: c, Home: m.home, Profile: "dev", Row: "echo"}); err != nil {
		t.Errorf("a disable beside a pull: %v", err)
	}
	if err := <-pulled; err == nil || time.Since(begun) > 20*time.Second {
		t.Errorf("a pull that never ends = %v after %s", err, time.Since(begun))
	}
	if left, _ := filepath.Glob(filepath.Join(m.home, "incoming", "*")); len(left) != 0 {
		t.Errorf("the pull left %q", left)
	}
}

func failDial(dialled *bool) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		*dialled = true
		return nil, errors.New("no registry")
	}
}

// In a container the kernel can write the directories that ADR-067 decision 2 names and write.lock,
// and not the home itself. Every operation does with that, a restore among them, and leaves
// snapshot/, which it cannot remove there, empty.
func TestAnOperationWritesTheMountsAlone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a directory of no write permission stops no root")
	}
	rows := []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true}}
	l := Library{Box: rowsBox{installBox{&packBox{sum: packSummary()}}, launch.Rendered{Composition: launch.Composition{Rows: rows}}}, LockWait: time.Second}
	home := filepath.Join(t.TempDir(), "home")
	out := signedPack(t, l, home, pack, "acme")
	_, d, err := openLayout(t.Context(), out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(home, "incoming", strings.Replace(d.Digest.String(), ":", "-", 1)), os.DirFS(out)); err != nil {
		t.Fatal(err)
	}
	for _, dir := range append(slices.Clone(def.Mounts), "run") {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
	q, _ := reloadfake.New()
	c := def.Caller{Reload: q}
	ch, err := l.Install(t.Context(), def.InstallRequest{Caller: c, Home: home, Profile: "dev", Incoming: d.Digest.String()})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, next := range []*reload.Result{nil, {Status: reload.RolledBack}} {
		q.Next = next
		_, err = l.Disable(t.Context(), def.RowRequest{Caller: c, Home: home, Profile: "dev", Row: "echo"})
		if (err == nil) != (next == nil) || strings.Contains(errText(err), "the restore stopped") {
			t.Errorf("Disable that ends as %+v: %v", next, err)
		}
	}
	q.Next = nil
	if _, err := l.Remove(t.Context(), def.RemoveRequest{Caller: c, Home: home, Profile: "dev", ID: ch.Artifact.ID}); err != nil {
		t.Errorf("Remove: %v", err)
	}
	if es, err := os.ReadDir(filepath.Join(home, "snapshot")); err != nil || len(es) != 0 {
		t.Errorf("snapshot/ holds %v, %v; want nothing", es, err)
	}
	if st, err := os.Stat(home); err != nil || st.Mode().Perm() != 0o500 {
		t.Errorf("the home has the mode %v, %v", st.Mode(), err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// The kernel stops no process of a plugin, so a disable of remote code says that the unit runs and
// how to stop it, and asks no container runtime (ADR-067 decision 5).
func TestTheManagerStopsNoUnit(t *testing.T) {
	b := newUnitBox()
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	l, home := site(t, b)
	q, _ := reloadfake.New()
	c := def.Caller{Reload: q}
	if _, err := l.Enable(t.Context(), def.RowRequest{Caller: c, Home: home, Profile: "dev", Row: "echo-remote:echo"}); err != nil && !errors.Is(err, def.ErrSubmission) {
		t.Fatal(err)
	}
	b.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote"}}
	b.running, b.calls = true, nil
	ch, err := l.Disable(t.Context(), def.RowRequest{Caller: c, Home: home, Profile: "dev", Row: "echo-remote:echo"})
	if !errors.Is(err, def.ErrNotStopped) || ch.Unit.Outcome != def.UnitNotStopped || !strings.HasPrefix(ch.Unit.Command, "docker stop remote-plugin-") ||
		!strings.Contains(ch.Unit.Reason, "systemctl stop remote-plugin-") || len(b.calls) != 0 {
		t.Errorf("Disable = %+v, %v, and the runtime was asked for %v; want not-stopped with the command", ch, err, b.calls)
	}
	if _, err := os.Stat(filepath.Join(home, "remote", "pins", "acme", "echo-remote", "cert.pem")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the credential was not revoked: %v", err)
	}
}

// The manager labels no directory, and root may enable the unit of remote code before anybody runs
// plugin start: aiopsctl gives the directory of the instance its label once the manager installed the
// artifact (ADR-047 decision 56; ADR-067 decision 5). One that is refused fails the command, which says
// that the artifact stays, and one that the manager did not install gets none.
func TestAiopsctlLabelsWhatTheManagerInstalled(t *testing.T) {
	for what, c := range map[string]struct {
		label   error
		refuses bool
	}{"labelled": {}, "a refused label": {label: errors.New("operation not permitted")}, "a refused install": {refuses: true}} {
		l := Library{Box: newRemoteBox(), LockWait: time.Second}
		p, home := newPublisher(t, l, "remote"), filepath.Join(t.TempDir(), "home")
		p.trusts(t, home)
		spec, _ := p.publish(t, remotePlugin, true)
		labels := map[string]string{}
		l.host = &host{ids: func() (int, int) { return os.Geteuid(), os.Getegid() }, selinux: func() bool { return true },
			getLabel: func(p string) (string, error) { return cmp.Or(labels[p], "unconfined_u:object_r:user_tmp_t:s0"), nil },
			setLabel: func(p, label string) error {
				if c.label == nil {
					labels[p] = label
				}
				return c.label
			}}
		q, _ := reloadfake.New()
		managertest.Serve(t, home, func(w http.ResponseWriter, r *http.Request) {
			if c.refuses {
				managertest.Says(pluginmanager.Changes(def.Change{}, refused("no")))(w, r)
				return
			}
			_, digest, _ := strings.Cut(spec, "@")
			ch, err := l.Install(r.Context(), def.InstallRequest{Caller: def.Caller{Reload: q}, Home: home, Profile: "dev", Spec: spec, Incoming: digest})
			if err != nil || len(labels) != 0 {
				t.Errorf("%s: the manager installed %+v, %v and labelled %v", what, ch, err, labels)
			}
			managertest.Says(pluginmanager.Changes(ch, err))(w, r)
		})
		ch, err := l.Install(t.Context(), def.InstallRequest{Caller: caller(), Home: home, Profile: "dev", Spec: spec, ConnectWait: time.Second})
		dir := filepath.Join(home, "remote", "instances", "acme", "echo-remote")
		switch {
		case c.refuses:
			if !errors.Is(err, def.ErrRefused) || len(labels) != 0 {
				t.Errorf("%s: Install = %+v, %v, labels %v", what, ch, err, labels)
			}
		case c.label != nil:
			if err == nil || !strings.Contains(err.Error(), "acme/echo-remote is installed") || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "operation not permitted") || len(ch.Written) == 0 {
				t.Errorf("%s: Install = %+v, %v; want the change kept and the refusal of the label", what, ch, err)
			}
		case err != nil || labels[dir] != "unconfined_u:object_r:container_file_t:s0" || labels[filepath.Join(dir, "key.pem")] != labels[dir] || !slices.Contains(ch.Notes, dir+": labelled container_file_t"):
			t.Errorf("%s: Install = %+v, %v, labels %v; want the directory of the instance and its files labelled", what, ch, err, labels)
		}
	}
}

// The endpoint table is under remote/, which a container can write. That of a home of before is read
// where it was, and the first write puts it there.
func TestTheEndpointTableMoves(t *testing.T) {
	h := Home{Dir: t.TempDir()}
	const attempt = "0123456789abcdef0123456789abcdef"
	put(t, h, sidecars.TableBefore, `{"tableVersion":1,"endpoints":[{"name":"acme/a","address":"a:7443","attempt":"`+attempt+`"}]}`)
	if tb, err := readTable(h); err != nil || len(tb.Endpoints) != 1 {
		t.Fatalf("the table of before = %+v, %v", tb, err)
	}
	b, err := withLine(h, "acme/b", "b:7443")
	if err != nil {
		t.Fatal(err)
	}
	put(t, h, sidecars.TableFile, string(b))
	names := map[string]bool{}
	tb, err := readTable(h)
	for _, e := range tb.Endpoints {
		names[e.Name] = true
	}
	if err != nil || !maps.Equal(names, map[string]bool{"acme/a": true, "acme/b": true}) {
		t.Errorf("the table = %+v, %v; want both lines", tb, err)
	}
}
