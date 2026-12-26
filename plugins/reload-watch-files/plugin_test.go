// SPDX-License-Identifier: Apache-2.0

package reloadwatchfiles_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	row "github.com/mutex-solutions/aiops-platform/plugins/reload-watch-files"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// files are the layer files of a site, as the launcher composes them: a digest, or an error.
type files struct {
	mu    sync.Mutex
	c     launch.Composition
	err   error
	looks int
	set   int // looks at the time of the last say
}

func (f *files) compose(context.Context) (launch.Composition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looks++
	return f.c, f.err
}

func of(digest byte) launch.Composition { return launch.Composition{Digest: launch.Digest{digest}} }

func (f *files) say(c launch.Composition, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.c, f.err, f.set = c, err, f.looks
}

func (f *files) since() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.looks - f.set
}

type site struct {
	*files
	t     *testing.T
	queue *reloadfake.Reload
	root  *kernel.Root
	row   *kernel.Fiber
}

func newSite(t *testing.T) *site {
	launcher, launchPlugin := launchfake.New()
	s := &site{files: &files{c: of(1)}, t: t}
	var queue kernel.Plugin
	s.queue, queue = reloadfake.New()
	launcher.Current, launcher.ComposeFn = of(1), s.compose
	s.root = kerneltest.New(t)
	kerneltest.Mount(s.root, launchPlugin, queue)
	s.row = s.root.Plugin(row.New(), map[string]any{"interval": "2ms"})
	if err := s.row.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// asked waits until the row has looked at the files a few times more and wants n submissions so far.
func (s *site) asked(what string, n int) {
	s.t.Helper()
	for end := time.Now().Add(20 * time.Second); len(s.queue.Submissions()) < n || s.since() < 8; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			break
		}
	}
	if got := s.queue.Submissions(); len(got) != n {
		s.t.Fatalf("%s: the row submitted %d times, want %d", what, len(got), n)
	}
}

// Each change of the files is one submission, whatever becomes of it, and files that say what runs are none.
func TestAChangeOfTheFilesIsOneSubmission(t *testing.T) {
	s := newSite(t)
	s.asked("files that nobody touched", 0)
	s.say(of(2), nil)
	s.asked("a change", 1)
	if op := s.queue.Submissions()[0]; op.Source != "reload-watch-files" || op.Actor != "" {
		t.Errorf("the submission is %+v", op)
	}
	s.queue.Next = &reload.Result{Status: reload.Rejected, Stage: reload.StageCompose, Err: errors.New("no such bundle")}
	s.say(launch.Composition{}, errors.New("line 3: no such bundle"))
	s.asked("files that do not compose", 2)
	s.say(of(1), nil)
	s.asked("files that say what runs", 2)
	s.say(of(2), nil)
	s.asked("a change that comes again", 3)
}

// A submission that reload dropped or did not take is made again.
func TestAChangeThatWasNotTakenIsSubmittedAgain(t *testing.T) {
	s := newSite(t)
	s.queue.Next = &reload.Result{Status: reload.Abandoned, Err: reload.ErrAbandoned}
	s.say(of(2), nil)
	for end := time.Now().Add(20 * time.Second); len(s.queue.Submissions()) < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("an abandoned submission is not made again")
		}
	}
}

// A generation that restarts the row and is rolled back is submitted once, and not by each activation.
func TestARestartOfTheRowSubmitsNothingAgain(t *testing.T) {
	s := newSite(t)
	s.queue.Next = &reload.Result{Status: reload.RolledBack, Err: reload.ErrVerdict}
	s.say(of(2), nil)
	s.asked("a change", 1)
	for range 3 {
		if err := s.row.Update(t.Context(), map[string]any{"interval": "3ms"}); err != nil {
			t.Fatal(err)
		}
		s.say(of(2), nil)
		s.asked("after a restart", 1)
	}
}

// A change that comes while the row is away is not lost.
func TestAChangeWhileTheRowIsAway(t *testing.T) {
	s := newSite(t)
	if err := errors.Join(s.row.Dispose(t.Context()), s.row.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.say(of(2), nil)
	if err := s.root.Plugin(row.New(), map[string]any{"interval": "2ms"}).Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.asked("a change while the row was away", 1)
}

func TestTheIntervalIsPositive(t *testing.T) {
	if _, err := row.New().Decode(map[string]any{"interval": "0s"}); err == nil {
		t.Error("an interval of 0 is taken")
	}
}
