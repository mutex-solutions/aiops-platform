// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
)

// managedHome is a home of the profile dev with the row echo, and the library on it.
func managedHome(t *testing.T) (Library, Home) {
	t.Helper()
	rows := []launch.Row{{ID: "echo", Plugin: "acme/echo", Enabled: true}}
	l := Library{Box: rowsBox{installBox{&packBox{}}, launch.Rendered{Composition: launch.Composition{Rows: rows}}}, LockWait: time.Second}
	h := Home{Dir: filepath.Join(t.TempDir(), "home")}
	put(t, h, "profiles/dev/profile.yaml", "bundles: [aiops-core]\n")
	return l, h
}

func disables(h Home) def.RowRequest {
	return def.RowRequest{Home: h.Dir, Profile: "dev", Row: "echo", ConnectWait: time.Second}
}

// queued is the line of an operation of disable that waits in the queue.
func queued(id reload.ID) pluginmanager.Answer {
	return pluginmanager.Answer{Result: &wire.Result{ID: id, Source: reload.SourcePrefix + reload.CommandDisable, Status: reload.Queued}}
}

// files is the tree of h but for run/, operator/ and the lock.
func filesOf(t *testing.T, h Home) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p, v := range tree(t, h) {
		if !strings.HasPrefix(p, "run/") && !strings.HasPrefix(p, "operator") && p != lockFile {
			out[p] = v
		}
	}
	return out
}

// With a process that answers, its plugin manager writes the files and submits, and aiopsctl writes
// none of them: it tells what the manager told (ADR-067 decision 2).
func TestTheManagerOfTheProcessMakesTheChange(t *testing.T) {
	l, h := managedHome(t)
	want := def.Change{Written: []string{"/site/aiops.patch.yml"}, Notes: []string{"passed at generation 2"},
		Result: &wire.Result{ID: 3, Status: reload.Passed, Generation: 2}, IDs: []reload.ID{3}, Last: reload.Passed}
	p := managertest.Serve(t, h.Dir, managertest.Says(queued(3), pluginmanager.Changes(want, nil)))
	before := filesOf(t, h)
	ch, err := l.Disable(t.Context(), disables(h))
	if err != nil || !reflect.DeepEqual(ch, want) {
		t.Errorf("Disable = %+v, %v; want %+v", ch, err, want)
	}
	if after := filesOf(t, h); !equal(after, before) {
		t.Errorf("aiopsctl wrote the home itself: %v", after)
	}
	if got := p.Asked(); len(got) != 1 || got[0].Route != "POST /disable" || !reflect.DeepEqual(got[0].Body, wire.Request{Row: "echo"}) {
		t.Errorf("the process was asked for %+v", got)
	}
}

// What the manager refuses has the error that the library has for it, and every route its body.
func TestTheRefusalOfTheManagerIsThatOfTheLibrary(t *testing.T) {
	l, h := managedHome(t)
	refused := managertest.Says(pluginmanager.Changes(def.Change{}, refused("it is a required row")))
	p := managertest.Serve(t, h.Dir, refused)
	for route, do := range map[string]func() (def.Change, error){
		"enable": func() (def.Change, error) { return l.Enable(t.Context(), disables(h)) },
		"remove": func() (def.Change, error) {
			return l.Remove(t.Context(), def.RemoveRequest{Home: h.Dir, Profile: "dev", ID: "acme/echo"})
		},
	} {
		if ch, err := do(); !errors.Is(err, def.ErrRefused) || errors.Is(err, def.ErrSubmission) || !strings.HasSuffix(err.Error(), "it is a required row") || len(ch.Written) != 0 {
			t.Errorf("%s = %+v, %v", route, ch, err)
		}
		got := p.Asked()
		if last := got[len(got)-1]; last.Route != "POST /"+route || route == "remove" && last.Body.ID != "acme/echo" {
			t.Errorf("%s asked for %+v", route, last)
		}
	}
}

// With a process that takes no request, aiopsctl writes the files itself once the connect window is
// over, and says that they apply at the next start (ADR-062 decision 9).
func TestAProcessThatTakesNoRequest(t *testing.T) {
	l, h := managedHome(t)
	managertest.Status(t, h.Dir, "running", "dev")
	r := disables(h)
	r.ConnectWait = 200 * time.Millisecond
	ch, err := l.Disable(t.Context(), r)
	if !errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), "restart-required") || ch.Outcome != def.RestartRequired || ch.Reason != def.ReasonNoAnswer {
		t.Errorf("Disable = %+v, %v; want restart-required", ch, err)
	}
	if got := tree(t, h)["profiles/dev/aiops.patch.yml"]; !strings.Contains(got, "{id: echo, enabled: false}") {
		t.Errorf("the profile layer: %q; want the departure", got)
	}
}

// A command interrupted after the process accepted its operation ends with verdict-unknown, naming
// the operation and its last status: the process goes on to apply it (ADR-062 decision 11).
func TestAnInterruptAfterAcceptanceLeavesTheVerdictUnknown(t *testing.T) {
	l, h := managedHome(t)
	ctx, cancel := context.WithCancel(t.Context())
	managertest.Serve(t, h.Dir, managertest.Holds(func() { time.Sleep(50 * time.Millisecond); cancel() }, queued(3)))
	before := filesOf(t, h)
	ch, err := l.Disable(ctx, disables(h))
	if !errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), def.VerdictUnknown) || !slices.Equal(ch.IDs, []reload.ID{3}) || ch.Last != reload.Queued {
		t.Errorf("an interrupted disable: %+v, %v; want ErrSubmission of %s with operation 3, queued", ch, err, def.VerdictUnknown)
	}
	if after := filesOf(t, h); !equal(after, before) {
		t.Errorf("aiopsctl wrote the home itself: %v", after)
	}
}

// An operation whose last line was lost is told by its id, as the table of ADR-062 decision 11 has it.
func TestAnOperationHeardByItsID(t *testing.T) {
	for status, want := range map[reload.Status]string{reload.Passed: "", reload.RolledBack: "rolled back at generation 2", reload.RollbackFailed: "restart the process"} {
		l, h := managedHome(t)
		w := wire.Result{ID: 3, Status: status, Generation: 2}
		if status == reload.RollbackFailed {
			w.Error = wire.NewError("the state is unknown", wire.CauseStateUnknown)
		}
		managertest.Serve(t, h.Dir, managertest.Cut(queued(3)), managertest.Says(pluginmanager.Answer{Result: &w}))
		ch, err := l.Disable(t.Context(), disables(h))
		if (want == "") != (err == nil) || err != nil && (!errors.Is(err, def.ErrSubmission) || !strings.Contains(err.Error(), want)) || ch.Result == nil || ch.Result.Status != status {
			t.Errorf("an operation that ended %s: %+v, %v", status, ch, err)
		}
	}
}

// The losses that the caller accepts go with the request, and with the second one that follows
// an end of the connection with no answer (ADR-066 decision 17; ADR-062 decision 31).
func TestAcceptedLossesGoWithEachRequest(t *testing.T) {
	l, h := managedHome(t)
	p := managertest.Serve(t, h.Dir, managertest.Cut(), managertest.Says(pluginmanager.Answer{Error: wire.NewError("no", wire.CauseBusy)}))
	r := disables(h)
	r.AcceptLoss = []string{"kv", "jobs"}
	if _, err := l.Disable(t.Context(), r); !errors.Is(err, def.ErrSubmission) {
		t.Fatal(err)
	}
	want := wire.Request{Row: "echo", AcceptLoss: []string{"kv", "jobs"}}
	if got := p.Asked(); len(got) != 2 || !reflect.DeepEqual(got[0].Body, want) || !reflect.DeepEqual(got[1].Body, want) {
		t.Errorf("the process was asked for %+v; want twice %+v", got, want)
	}
}

// A home of another user has no operator here, root included, and gets no key (ADR-067 decision 9).
func TestTheKeyIsOfTheOwnerOfTheHome(t *testing.T) {
	_, h := managedHome(t)
	h.euid = func() int { return os.Geteuid() + 1 }
	if key, err := h.siteKey(); !errors.Is(err, ErrOwner) || key != nil {
		t.Errorf("the key of a home of another user: %v", err)
	}
	h.euid = nil
	first, err := h.siteKey()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := h.siteKey(); err != nil || string(again) != string(first) {
		t.Errorf("a second command has another key: %v", err)
	}
	if err := os.Chmod(h.path("operator/site.key"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := h.siteKey(); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "only the site user may read it") {
		t.Errorf("a key that others can read: %v", err)
	}
	// To remove a file of the pair, or all of operator/, is to rotate it.
	for _, gone := range []string{"operator/site.pub", "operator"} {
		if err := os.RemoveAll(h.path(gone)); err != nil {
			t.Fatal(err)
		}
		next, err := h.siteKey()
		if err != nil || string(next) == string(first) {
			t.Errorf("after the removal of %s the key is the one before, %v", gone, err)
		}
		first = next
	}
	es, err := os.ReadDir(h.Dir)
	if err != nil || slices.ContainsFunc(es, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ".operator") }) {
		t.Errorf("the home holds %v, %v", es, err)
	}
}
