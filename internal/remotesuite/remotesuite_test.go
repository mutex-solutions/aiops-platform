// SPDX-License-Identifier: Apache-2.0

package remotesuite

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	probefake "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0/fake"
)

// probeEvents are the hooks of probe by the names that a plugin.yaml lists.
var probeEvents = map[string]*kernel.Event[string]{"probe/seen": probe.Seen, "probe/signed": probe.Signed}

// probeListener mounts the fake of probe and a fiber that listens on each hook of hooks at
// its stage, as the proxy's listener does through the wire form of probe, and answers with
// answer. It returns the dispatch of each hook of probe, by its name, and what the
// listeners heard, one line per call as "<hook>@<stage> <message>". A case gives it a root
// of its own: a second kernel root in one test function reaches no listener.
func probeListener(t testing.TB, hooks []boot.ManifestHook, answer func(ctx context.Context, stage, msg string) (string, error)) (map[string]Dispatch, func() []string) {
	t.Helper()
	fake, p := probefake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	var mu sync.Mutex
	var heard []string
	var uses []kernel.HookUse
	for _, h := range hooks {
		uses = append(uses, probeEvents[h.Hook].Use(h.Stage))
	}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "acme/listener", Inject: []kernel.Dep{kernel.Need(probe.Key)}, Hooks: uses,
		Apply: func(c *kernel.Context, _ any) error {
			value := probe.Key.Of(c)
			for _, h := range hooks {
				if err := value.Listen(c, probeEvents[h.Hook], h.Stage, func(ctx context.Context, msg string) (string, error) {
					mu.Lock()
					heard = append(heard, h.Hook+"@"+h.Stage+" "+msg)
					mu.Unlock()
					return answer(ctx, h.Stage, msg)
				}); err != nil {
					return err
				}
			}
			return nil
		}}))
	ds := map[string]Dispatch{
		"probe/seen":   func(ctx context.Context, msg string) (any, error) { return fake.Dispatch(ctx, probe.Seen, msg) },
		"probe/signed": func(ctx context.Context, msg string) (any, error) { return fake.Dispatch(ctx, probe.Signed, msg) },
	}
	return ds, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(heard)
	}
}

// Step 4 dispatches each hook that the run's plugin.yaml lists once per stage, after
// Activated, through the dispatch of its definition, under a bound (ADR-063 decision 51;
// G4-D44): the listener that the proxy registered is called, and so is the callback that a
// listener makes inside that call. A hook that nothing serves, one that answers nothing,
// one that errs and one that passes its bound each fail step 4 with one line that names
// the hook and the stage.
func TestTheDispatchOfTheHooks(t *testing.T) {
	hooks := []boot.ManifestHook{{Hook: "probe/seen", Stage: "early"}, {Hook: "probe/seen", Stage: "late"}}
	t.Run("each hook is dispatched once per stage that the manifest lists", func(t *testing.T) {
		// The listener of each stage answers the dispatch of its own stage and lets the
		// dispatch of the other go on, as a listener that answers only its message does.
		ds, heard := probeListener(t, hooks, func(_ context.Context, stage, msg string) (string, error) {
			if strings.HasSuffix(msg, "@"+stage) {
				return msg, nil
			}
			return "", nil
		})
		if lines := (Binary{}).dispatchHooks(t, hooks, ds); len(lines) > 0 {
			t.Fatalf("the dispatch of the hooks = %q; want no line", lines)
		}
		var msgs []string
		for _, l := range heard() {
			_, msg, _ := strings.Cut(l, " ")
			if !slices.Contains(msgs, msg) {
				msgs = append(msgs, msg)
			}
		}
		if want := []string{"probe/seen@early", "probe/seen@late"}; !slices.Equal(msgs, want) {
			t.Errorf("the dispatch reached the listeners with %q; want one dispatch per stage of the manifest: %q", msgs, want)
		}
		if !slices.Contains(heard(), "probe/seen@late probe/seen@late") {
			t.Errorf("the listener of the late stage heard %q; want the dispatch of its stage", heard())
		}
	})
	t.Run("a listener that errs fails step 4 with one line naming the hook and the stage", func(t *testing.T) {
		// A listener that errs answers nothing, so the dispatch of the hook fails.
		bad, _ := probeListener(t, hooks[:1], func(context.Context, string, string) (string, error) {
			return "", context.DeadlineExceeded
		})
		if lines := (Binary{}).dispatchHooks(t, hooks[:1], bad); len(lines) != 1 ||
			lines[0] != "the hook probe/seen at the stage early: no listener answered the dispatch" {
			t.Errorf("the dispatch of a listener that errs = %q; want one line naming the hook and the stage", lines)
		}
	})
	t.Run("a hook that no served definition dispatches fails step 4", func(t *testing.T) {
		// The run lists a hook that nothing of the served data dispatches, and no dispatch
		// of the release answers it.
		if lines := (Binary{}).dispatchHooks(t, hooks[:1], map[string]Dispatch{}); len(lines) != 1 ||
			lines[0] != "the hook probe/seen at the stage early: no served definition dispatches it" {
			t.Errorf("the dispatch of a hook that nothing serves = %q; want one line naming the hook and the stage", lines)
		}
	})
	t.Run("a dispatch passes its bound", func(t *testing.T) {
		// A listener that passes the bound of the dispatch fails it with the bound's error.
		defer func(b time.Duration) { dispatchBound = b }(dispatchBound)
		dispatchBound = 50 * time.Millisecond
		slow, _ := probeListener(t, hooks[:1], func(ctx context.Context, _, _ string) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Minute):
				return "", nil
			}
		})
		if lines := (Binary{}).dispatchHooks(t, hooks[:1], slow); len(lines) != 1 ||
			lines[0] != "the hook probe/seen at the stage early: context deadline exceeded" {
			t.Errorf("the dispatch of a listener that passes its bound = %q; want one line with the bound's error", lines)
		}
	})
}
