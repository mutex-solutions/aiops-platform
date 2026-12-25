// SPDX-License-Identifier: Apache-2.0

package def_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	load "github.com/mutex-solutions/aiops-platform/test/dist/def/load/v0"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	"github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0/fake"
	spine "github.com/mutex-solutions/aiops-platform/test/dist/def/spine/v0"
	toy "github.com/mutex-solutions/aiops-platform/test/dist/def/toy/v0"
)

const mod = "github.com/mutex-solutions/aiops-platform/test/dist/def/"

// The definition.yaml of each test definition agrees with its Go keys, as the test of
// every definition does (ADR-060 decision 7): the same keys, majors and classes. Each
// declares suite revision 0, no suite (ADR-060 decision 55).
func TestTestDefinitionsAgreeWithTheirKeys(t *testing.T) {
	for dir, keys := range map[string][]kernel.AnyKey{
		"load/v0":  {load.Key},
		"probe/v0": {probe.Key},
		"spine/v0": {spine.Key},
		"toy/v0":   {toy.StoreKey, toy.PolicyKey, toy.FaultKey},
	} {
		src, err := os.ReadFile(filepath.Join(dir, "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		d, err := plugingen.ParseDefinition(mod+dir, src)
		if err != nil {
			t.Fatal(err)
		}
		if d.Suite != 0 || len(d.Classes) != len(keys) {
			t.Errorf("%s: suite %d, classes %v", dir, d.Suite, d.Classes)
		}
		for _, k := range keys {
			pb, cb, _ := kernel.KeyClasses(k)
			want := plugingen.Class{Provider: class(pb), Consumer: class(cb)}
			if got, ok := d.Classes[k.Name()]; !ok || got != want || k.Major() != d.Major {
				t.Errorf("%s: key %s@%d is %+v in definition.yaml at major %d, want %+v", dir, k.Name(), k.Major(), got, d.Major, want)
			}
		}
	}
}

func class(bound bool) string {
	if bound {
		return "bound"
	}
	return "open"
}

// The definition.yaml of probe marks it callback and declares its three Go hooks, each owned
// by its key: probe/seen of access open and probe/signed of access signed, marked remote, and
// probe/raw of access open, marked raw. Each is there with the stages of its Go hook in their order: probe.SeenStages, the list
// that probe.go gives kernel.Stages, and the default stage alone for the other two, which it
// gives none. A listener on each stage of the file is called in that order when the kernel
// dispatches the hook, as deftest.Agree holds the definitions of sdk/def (ADR-060 decision
// 7; ADR-063 decision 51 and its notes): a stage left out, one added and another order, in
// the file or in the Go list, each fail.
func TestProbeHooksAgreeWithTheirDefinition(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("probe", "v0", "definition.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := plugingen.ParseDefinition(mod+"probe/v0", src)
	if err != nil {
		t.Fatal(err)
	}
	hooks := map[*kernel.Event[string]]struct {
		access, remote string
		stages         []string
	}{probe.Seen: {"open", "yes", probe.SeenStages}, probe.Signed: {"signed", "yes", []string{kernel.DefaultStage}}, probe.Raw: {"open", "raw", []string{kernel.DefaultStage}}}
	if d.Remote != "callback" || len(d.Hooks) != len(hooks) {
		t.Errorf("probe is marked %q and declares %d hooks, want callback and %d", d.Remote, len(d.Hooks), len(hooks))
	}
	for hook, want := range hooks {
		h, ok := d.Hooks[hook.Name()]
		if !ok || h.Access != want.access || h.Remote != want.remote || hook.Owner().Name() != probe.Key.Name() || !slices.Equal(h.Stages, want.stages) {
			t.Errorf("hook %s: %+v in definition.yaml, owned by %s; want access %s, marked %s, owned by probe, with the stages %v", hook.Name(), h, hook.Owner().Name(), want.access, want.remote, want.stages)
		}
		if heard := stageOrder(t, hook, h.Stages); !slices.Equal(heard, h.Stages) {
			t.Errorf("hook %s: the kernel called the stages in the order %v, definition.yaml says %v", hook.Name(), heard, h.Stages)
		}
	}
}

// stageOrder mounts the fake of probe and one listener on each of stages, in the reverse of
// their order and with plugin ids in that reverse too, so that only the stage can put them
// in order, dispatches hook once and returns the stages in the order that the kernel called
// them. A stage that is no stage of the Go hook fails t.
func stageOrder(t *testing.T, hook *kernel.Event[string], stages []string) []string {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p)
	var mu sync.Mutex
	var heard []string
	for i := len(stages) - 1; i >= 0; i-- {
		s := stages[i]
		l := root.Plugin(kernel.Define(kernel.Plugin{ID: fmt.Sprintf("test/listen-%d", len(stages)-i), Inject: []kernel.Dep{kernel.Need(probe.Key)},
			Hooks: []kernel.HookUse{hook.Use(s)},
			Apply: func(c *kernel.Context, _ any) error {
				hook.On(c, s, func(context.Context, string) (any, error) {
					mu.Lock()
					heard = append(heard, s)
					mu.Unlock()
					return nil, nil
				})
				return nil
			}}), nil)
		if err := l.Await(t.Context()); err != nil {
			t.Fatalf("hook %s: a listener at the stage %s: %v", hook.Name(), s, err)
		}
	}
	if _, err := f.Dispatch(t.Context(), hook, "x"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	return heard
}

// The fake of probe answers Echo with its msg, and Dispatch reaches the listener that a
// plugin put on a hook through Listen, at its stage, and returns its answer.
func TestProbeFake(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	var echoed string
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "test/listener", Inject: []kernel.Dep{kernel.Need(probe.Key)},
		Hooks: []kernel.HookUse{probe.Seen.Use("late")},
		Apply: func(c *kernel.Context, _ any) (err error) {
			if echoed, err = probe.Key.Of(c).Echo(c.Std(), "ping"); err != nil {
				return err
			}
			return probe.Key.Of(c).Listen(c, probe.Seen, "late", func(_ context.Context, msg string) (string, error) { return "late:" + msg, nil })
		}}))
	if got, err := f.Dispatch(t.Context(), probe.Seen, "x"); echoed != "ping" || got != "late:x" || err != nil {
		t.Errorf("Echo answered %q, and a dispatch of probe/seen %v, %v; want ping and late:x", echoed, got, err)
	}
	if got, err := f.Dispatch(t.Context(), probe.Signed, "x"); got != nil || err != nil {
		t.Errorf("a dispatch of probe/signed, which has no listener: %v, %v", got, err)
	}
}
