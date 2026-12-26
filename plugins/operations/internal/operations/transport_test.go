// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
)

// site is a home with the key pair of its operator, and what aiopsctl asks on it.
type site struct {
	home string
	key  []byte
}

func newSite(t *testing.T) site {
	t.Helper()
	s := site{home: t.TempDir()}
	key, pub, err := wire.NewSiteKey()
	dir := filepath.Join(s.home, wire.OperatorDir)
	if err := errors.Join(err, os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, wire.SitePubFile), pub, 0o600)); err != nil {
		t.Fatal(err)
	}
	s.key = key
	return s
}

func (s site) ask() submit.Ask {
	return submit.Ask{Home: s.home, Profile: "dev", Key: s.key, Route: "enable", Body: wire.Request{Row: "echo"}, ConnectWait: 300 * time.Millisecond, Wait: 10 * time.Second}
}

func (s site) does(t *testing.T) submit.Reply {
	t.Helper()
	r, err := submit.Do(t.Context(), s.ask())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// is a line that tells the result of an operation.
func is(id reload.ID, st reload.Status, causes ...string) pluginmanager.Answer {
	w := wire.Result{ID: id, Source: reload.SourcePrefix + reload.CommandEnable, Status: st}
	if len(causes) > 0 {
		w.Error = wire.NewError("reload: "+strings.Join(causes, ", "), causes...)
	}
	return pluginmanager.Answer{Result: &w}
}

// ends is the last line of an operation that ended with the result.
func ends(id reload.ID, st reload.Status, causes ...string) pluginmanager.Answer {
	a := is(id, st, causes...)
	var err error
	if st != reload.Passed {
		err = operations.ErrSubmission
	}
	return pluginmanager.Changes(operations.Change{Result: a.Result, IDs: []reload.ID{id}, Last: st}, err)
}

func refusal(cause string) pluginmanager.Answer {
	return pluginmanager.Answer{Error: wire.NewError("refused: "+cause, cause)}
}

func check(t *testing.T, r submit.Reply, kind submit.Kind, ids []reload.ID, last reload.Status) {
	t.Helper()
	if r.Kind != kind || !slices.Equal(r.IDs, ids) || r.Status != last {
		t.Fatalf("the reply is %+v; want %s with the operations %v, last %q", r, kind, ids, last)
	}
}

func routes(t *testing.T, p *managertest.Process, want ...string) {
	t.Helper()
	if got := p.Routes(); !slices.Equal(got, want) {
		t.Errorf("the process was asked for %q, want %q", got, want)
	}
}

const enables = "POST /enable"

func TestTheLastLineDecides(t *testing.T) {
	for _, c := range []struct {
		status reload.Status
		causes []string
	}{
		{reload.Passed, nil},
		{reload.Rejected, []string{wire.CauseDenied}},
		{reload.RolledBack, []string{wire.CauseVerdict}},
		{reload.RollbackFailed, []string{wire.CauseVerdict, wire.CauseRollback, wire.CauseStateUnknown}},
		{reload.Abandoned, []string{wire.CauseAbandoned, wire.CauseStateUnknown}},
	} {
		t.Run(string(c.status), func(t *testing.T) {
			s := newSite(t)
			p := managertest.Serve(t, s.home, managertest.Says(is(4, reload.Queued), ends(4, c.status, c.causes...)))
			r := s.does(t)
			check(t, r, submit.Final, []reload.ID{4}, c.status)
			if r.Last == nil || r.Last.Change == nil || r.Last.Result.Status != c.status {
				t.Errorf("the last line is %+v", r.Last)
			}
			routes(t, p, enables)
			if b := p.Asked()[0].Body; b.Row != "echo" {
				t.Errorf("the body is %+v", b)
			}
		})
	}
}

// A refusal before there is an id is final: nothing was written, and nothing is asked again.
func TestARefusalBeforeAnIDIsFinal(t *testing.T) {
	for _, cause := range []string{wire.CauseBusy, wire.CauseRequest, wire.CausePeer, wire.CauseRefused} {
		s := newSite(t)
		p := managertest.Serve(t, s.home, managertest.Says(refusal(cause)))
		r := s.does(t)
		check(t, r, submit.Final, nil, "")
		if !r.Last.Error.Has(cause) {
			t.Errorf("the last line is %+v", r.Last)
		}
		routes(t, p, enables)
	}
}

// Whom the site does not let in learns it, and at once: nobody else can do it for them.
func TestTheSiteThatRefusesTheOperator(t *testing.T) {
	s := newSite(t)
	managertest.Serve(t, s.home, managertest.Refuses(http.StatusUnauthorized, "the request is not identified"))
	r := s.does(t)
	if r.Kind != submit.Final || !r.Last.Error.Has(wire.CausePeer) || !strings.Contains(r.Last.Error.Text, "aiops/identity-site-operator") {
		t.Errorf("a request that is not identified: %+v", r)
	}
	s = newSite(t)
	p := managertest.Serve(t, s.home, managertest.Refuses(http.StatusForbidden, "the subject lacks the permission"))
	if r := s.does(t); r.Kind != submit.Final || !r.Last.Error.Has(wire.CausePeer) {
		t.Errorf("a request that is not allowed: %+v", r)
	}
	routes(t, p, enables)
}

// An end of the connection before the first line asks once more, and the second answer decides.
func TestAnEndBeforeTheFirstLineAsksOnceMore(t *testing.T) {
	s := newSite(t)
	p := managertest.Serve(t, s.home, managertest.Cut(), managertest.Says(is(2, reload.Queued), ends(2, reload.Passed)))
	check(t, s.does(t), submit.Final, []reload.ID{2}, reload.Passed)
	routes(t, p, enables, enables)
}

// A second request that the rules refuse says nothing of the first, whose answer was lost: an install
// that went through is refused when it is asked for again.
func TestARefusalOfTheSecondRequestLeavesTheVerdictUnknown(t *testing.T) {
	s := newSite(t)
	managertest.Serve(t, s.home, managertest.Cut(), managertest.Says(pluginmanager.Changes(operations.Change{}, operations.ErrRefused)))
	r := s.does(t)
	check(t, r, submit.Unknown, nil, "")
	if !strings.Contains(r.Why, "the first answer was lost") {
		t.Errorf("why = %q", r.Why)
	}
}

// An end of the connection after the id asks for that operation, and once more where the process
// is busy.
func TestAnEndAfterTheIDAsksForTheOperation(t *testing.T) {
	s := newSite(t)
	p := managertest.Serve(t, s.home, managertest.Cut(is(7, reload.Queued)), managertest.Says(refusal(wire.CauseBusy)),
		managertest.Says(is(7, reload.RolledBack, wire.CauseVerdict)))
	r := s.does(t)
	check(t, r, submit.Final, []reload.ID{7}, reload.RolledBack)
	if r.Last != nil || r.Result == nil || !r.Result.Error.Has(wire.CauseVerdict) {
		t.Errorf("the reply is %+v", r)
	}
	routes(t, p, enables, "GET /operations/7", "GET /operations/7")
}

// The listener may be back before the row that knows the key: a process that took a request with it says
// for a moment that nobody knows it, and is asked again.
func TestAKeyThatWasTakenIsAskedWithAgain(t *testing.T) {
	s := newSite(t)
	p := managertest.Serve(t, s.home, managertest.Cut(is(7, reload.Queued)), managertest.Refuses(http.StatusUnauthorized, "the request is not identified"),
		managertest.Says(is(7, reload.Passed)))
	check(t, s.does(t), submit.Final, []reload.ID{7}, reload.Passed)
	routes(t, p, enables, "GET /operations/7", "GET /operations/7")
}

// The operation that restarts the plugin manager ends there with its id and no verdict, which the
// next activation has. What the manager had done until then stays known.
func TestAnOperationThatRestartsTheManager(t *testing.T) {
	s := newSite(t)
	unheard := pluginmanager.Changes(operations.Change{Written: []string{"/site/x"}, IDs: []reload.ID{5}, Last: reload.Running},
		errors.Join(operations.ErrSubmission, errors.New(operations.VerdictUnknown)))
	p := managertest.Serve(t, s.home, managertest.Says(is(5, reload.Queued), unheard), managertest.Refuses(http.StatusServiceUnavailable, "the owner of the route is not active"),
		managertest.Says(refusal(wire.CauseClosed)), managertest.Says(is(5, reload.Passed)))
	r := s.does(t)
	check(t, r, submit.Final, []reload.ID{5}, reload.Passed)
	if r.Seen == nil || !slices.Equal(r.Seen.Change.Written, []string{"/site/x"}) {
		t.Errorf("the reply is %+v", r)
	}
	routes(t, p, enables, "GET /operations/5", "GET /operations/5", "GET /operations/5")
}

// An id that the process does not know, since it was replaced, asks for the operation once more.
func TestAnUnknownIDAsksOnceMore(t *testing.T) {
	s := newSite(t)
	p := managertest.Serve(t, s.home, managertest.Cut(is(7, reload.Queued)), managertest.Says(refusal(wire.CauseUnknown)), managertest.Says(ends(1, reload.Passed)))
	check(t, s.does(t), submit.Final, []reload.ID{7, 1}, reload.Passed)
	routes(t, p, enables, "GET /operations/7", enables)
}

// The second request that ends with no final result either is the last.
func TestNoFinalResultOnTheSecondRequest(t *testing.T) {
	s := newSite(t)
	p := managertest.Serve(t, s.home, managertest.Cut(is(3, reload.Queued)), managertest.Says(refusal(wire.CauseUnknown)),
		managertest.Cut(is(9, reload.Running)), managertest.Says(is(9, reload.Abandoned, wire.CauseAbandoned)))
	check(t, s.does(t), submit.NoFinal, []reload.ID{3, 9}, reload.Abandoned)
	routes(t, p, enables, "GET /operations/3", enables, "GET /operations/9")
}

func TestNoProcessOnTheProfileIsNotRunning(t *testing.T) {
	s := newSite(t)
	for name, prepare := range map[string]func(){
		"absent":        func() {},
		"stopped":       func() { managertest.Status(t, s.home, "stopped", "dev") },
		"other profile": func() { managertest.Status(t, s.home, "running", "cli") },
	} {
		if prepare(); submit.Running(s.home, "dev") || submit.Offline(submit.Request{Home: s.home, Profile: "dev"}).Kind != submit.NotRunning {
			t.Errorf("%s: a process runs dev", name)
		}
	}
}

// A server killed with its status saying that it runs left run/process.lock, whose
// flock the system released with it: no process runs the profile (ADR-062 decisions 2 and 9). One
// that ends while a command tries is not waited for either.
func TestAKilledProcessIsNotRunning(t *testing.T) {
	s := newSite(t)
	managertest.Status(t, s.home, "running", "dev")
	lock := filepath.Join(s.home, "run", "process.lock")
	time.AfterFunc(200*time.Millisecond, func() { _ = os.WriteFile(lock, nil, 0o600) })
	a, start := s.ask(), time.Now()
	a.ConnectWait = 20 * time.Second
	r, err := submit.Do(t.Context(), a)
	if err != nil || r.Kind != submit.NotRunning || time.Since(start) > 10*time.Second || submit.Running(s.home, "dev") {
		t.Errorf("a request to a process that was killed: %+v, %v after %v; want not-running at once", r, err, time.Since(start))
	}
}

// held holds run/process.lock of the home, as a server does while it runs.
func held(t *testing.T, home string) {
	t.Helper()
	lock, err := os.OpenFile(filepath.Join(home, "run", "process.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
}

// A process runs the profile, holding run/process.lock, and takes no request within the connect
// window: it says nowhere where it listens, or what it says does not read, or nobody serves the
// route there.
func TestNothingAnswersIsRestartRequired(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	managertest.Status(t, s.home, "running", "dev")
	held(t, s.home)
	check(t, s.does(t), submit.RestartRequired, nil, "")
	if o := submit.Offline(submit.Request{Home: s.home, Profile: "dev"}); o.Kind != submit.RestartRequired || o.Restore() {
		t.Errorf("the write that follows: %+v", o)
	}
	if err := os.WriteFile(filepath.Join(s.home, "run", "admin.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(t, s.does(t), submit.RestartRequired, nil, "")
	for name, h := range map[string]http.HandlerFunc{
		"no admin-api":             managertest.Refuses(http.StatusNotFound, "404 page not found"),
		"a row that is not ACTIVE": managertest.Refuses(http.StatusServiceUnavailable, "the owner of the route is not active"),
		"no plugin manager":        managertest.Says(refusal(wire.CauseClosed)),
	} {
		s := newSite(t)
		managertest.Serve(t, s.home, h)
		if r := s.does(t); r.Kind != submit.RestartRequired || r.Lost || r.Why == "" {
			t.Errorf("a process with %s: %+v; want restart-required", name, r)
		}
	}
	// A status file that does not read names no phase: a process may run.
	if err := os.WriteFile(filepath.Join(s.home, "run", "status.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(t, s.does(t), submit.RestartRequired, nil, "")
}

// Whoever else listens on the port has not the certificate that the kernel wrote, so it gets no
// token, and is not taken for the kernel (ADR-067 decision 10).
func TestAnotherProcessOnThePort(t *testing.T) {
	s := newSite(t)
	p := managertest.Serve(t, s.home)
	p.Announce([]byte("the certificate of the kernel"))
	r := s.does(t)
	check(t, r, submit.RestartRequired, nil, "")
	if !strings.Contains(r.Why, "another process listens") || len(p.Routes()) != 0 {
		t.Errorf("why = %q, and the other process was asked for %q", r.Why, p.Routes())
	}
}

// --wait elapsed after the operation was accepted: nobody knows its end, and the reply has the id and
// the last status.
func TestWaitElapsedLeavesTheVerdictUnknown(t *testing.T) {
	s := newSite(t)
	managertest.Serve(t, s.home, managertest.Holds(func() {}, is(6, reload.Running)))
	a := s.ask()
	a.Wait = 300 * time.Millisecond
	r, err := submit.Do(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	check(t, r, submit.Unknown, []reload.ID{6}, reload.Running)
}

// The end of ctx ends the wait with what was heard so far.
func TestTheEndOfTheContextEndsTheWait(t *testing.T) {
	s := newSite(t)
	ctx, cancel := context.WithCancel(t.Context())
	managertest.Serve(t, s.home, managertest.Holds(func() { time.Sleep(50 * time.Millisecond); cancel() }, is(8, reload.Queued)))
	r, err := submit.Do(ctx, s.ask())
	if !errors.Is(err, context.Canceled) || !r.Lost {
		t.Fatalf("%+v, %v", r, err)
	}
	check(t, r, submit.Unknown, []reload.ID{8}, reload.Queued)
}

// An answer of another form is no verdict: the operation is asked for by its id.
func TestAnAnswerOfAnotherForm(t *testing.T) {
	s := newSite(t)
	odd := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(append(is(3, reload.Queued).Line(), "passed\n"...))
	}
	p := managertest.Serve(t, s.home, odd, managertest.Says(is(3, reload.Passed)))
	check(t, s.does(t), submit.Final, []reload.ID{3}, reload.Passed)
	routes(t, p, enables, "GET /operations/3")
}
