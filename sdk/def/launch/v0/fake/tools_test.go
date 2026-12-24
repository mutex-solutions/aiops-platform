// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The fake's Tools answer Unit, Image and Boot from their fields, refusals and failures
// included, keep the container of each plugin id and the attach of the kernel container,
// and record each call in order (ADR-061 decisions 46 and 47). Every other part of Tools
// answers ErrNotCarried.
func TestToolsAnswerFromTheirFields(t *testing.T) {
	ctx := t.Context()
	tl := &fake.Tools{Kernel: "kernel", FromNone: true, Running: []string{"acme/b"}, Systemd: []string{"acme/b"},
		Images:   map[string]string{"acme/a": "registry.test/a@sha256:aa"},
		Refusals: map[string]launch.UnitRefusal{"acme/c": {Point: launch.PointInternal, Object: "remote-plugin-c"}},
		Fails:    map[string]error{"stop acme/b": errors.New("the stop fails")},
		Layout:   launch.ImageLayout{Layout: "/out", Digest: "sha256:ab", Platform: "linux/amd64"},
		Rows:     []launch.RowWait{{ID: "echo", State: kernel.Active}},
		StoreState: launch.StoreState{Container: "pg", Network: "net", NetworkCreated: true,
			Host: "127.0.0.1", Port: "5432", DSN: "dsn://127.0.0.1:5432", NetworkDSN: "dsn://pg:5432"}}
	unit := func(id, action string) (launch.UnitReport, error) {
		return tl.Unit(ctx, launch.UnitRequest{Home: "/home", ID: id, Action: action})
	}
	started := func(id string, want launch.UnitStarted) {
		t.Helper()
		r, err := unit(id, "start")
		if err != nil || r.Started == nil || *r.Started != want || r.Container == nil || !r.Container.Running || !r.Attached {
			t.Errorf("start %s = %+v, %v; want %+v, the container running and the kernel container attached", id, r, err, want)
		}
	}
	if r, err := unit("acme/a", "state"); err != nil || r.Container != nil || r.Target != "compose" || r.Attached ||
		!slices.Equal(r.Kernels, []string{"kernel"}) || r.Started != nil {
		t.Errorf("state of a unit that never ran = %+v, %v", r, err)
	}
	started("acme/a", launch.UnitStarted{Instance: "started", Kernel: "attached", FromNone: true})
	if r, _ := unit("acme/a", "state"); r.Container == nil || r.Container.Image != "registry.test/a@sha256:aa" {
		t.Errorf("state of a started unit = %+v, want the image of the config", r.Container)
	}
	started("acme/a", launch.UnitStarted{Instance: "running", Kernel: "already-attached"})
	started("acme/b", launch.UnitStarted{Instance: "running", Kernel: "attached"})
	if r, _ := unit("acme/b", "state"); r.Target != "systemd" {
		t.Errorf("the target of acme/b = %q, want systemd", r.Target)
	}
	var refusal *launch.UnitRefusal
	if _, err := unit("acme/c", "start"); !errors.As(err, &refusal) || refusal.Point != launch.PointInternal {
		t.Errorf("start of acme/c = %v, want the refusal of the config", err)
	}
	if _, err := unit("acme/b", "stop"); err == nil || err.Error() != "the stop fails" {
		t.Errorf("stop of acme/b = %v, want the failure of the config", err)
	}
	if _, err := unit("acme/a", "stop"); err != nil {
		t.Error(err)
	}
	if r, _ := unit("acme/a", "state"); r.Container != nil || r.Attached {
		t.Errorf("state after stop = %+v", r)
	}
	if l, err := tl.Image(ctx, launch.ImageRequest{Dir: "/plugin", Out: "/out"}); err != nil || l != tl.Layout {
		t.Errorf("Image = %+v, %v", l, err)
	}
	for _, action := range []string{"start", "state", "stop"} {
		s, err := tl.Boot(ctx, launch.BootRequest{Action: action, Image: "registry.test/aiops@sha256:bb", Home: "/home", Profile: "smoke"})
		if err != nil || action == "state" && !reflect.DeepEqual(s.Rows, tl.Rows) {
			t.Errorf("Boot %s = %+v, %v", action, s, err)
		}
	}
	if s, err := tl.Store(ctx, launch.StoreRequest{Action: "start"}); err != nil || s != tl.StoreState {
		t.Errorf("Store start = %+v, %v; want %+v", s, err, tl.StoreState)
	}
	for _, action := range []string{"stop", "clean"} {
		if s, err := tl.Store(ctx, launch.StoreRequest{Action: action}); err != nil || s != (launch.StoreState{}) {
			t.Errorf("Store %s = %+v, %v; want the zero state", action, s, err)
		}
	}
	if _, err := tl.Store(ctx, launch.StoreRequest{Action: "nope"}); err == nil {
		t.Error("Store of an unknown action = nil")
	}
	want := []string{"Unit state acme/a", "Unit start acme/a", "Unit state acme/a", "Unit start acme/a", "Unit start acme/b",
		"Unit state acme/b", "Unit start acme/c", "Unit stop acme/b", "Unit stop acme/a", "Unit state acme/a",
		"Image /plugin", "Boot start", "Boot state", "Boot stop", "Store start", "Store stop", "Store clean", "Store nope"}
	if got := tl.Calls(); !slices.Equal(got, want) {
		t.Errorf("Calls = %q\nwant %q", got, want)
	}
	none := &fake.Tools{NoRuntime: true}
	_, errUnit := none.Unit(ctx, launch.UnitRequest{Home: "/home", ID: "acme/a", Action: "state"})
	_, errImage := none.Image(ctx, launch.ImageRequest{Dir: "/plugin", Out: "/out"})
	_, errBoot := none.Boot(ctx, launch.BootRequest{Action: "start"})
	_, errStore := none.Store(ctx, launch.StoreRequest{Action: "start"})
	for name, err := range map[string]error{"Unit": errUnit, "Image": errImage, "Boot": errBoot, "Store": errStore} {
		if !errors.Is(err, launch.ErrNoRuntime) {
			t.Errorf("%s with no runtime = %v, want ErrNoRuntime", name, err)
		}
	}
	if _, err := none.Build(ctx, launch.BuildRequest{}); !errors.Is(err, launch.ErrNotCarried) {
		t.Errorf("Build = %v, want ErrNotCarried", err)
	}
}

// The errors of 0.5 match through a wrap, and each text is the head of the reason that
// a command prints, which names no program (ADR-061 decisions 47, 84 and 85).
func TestTheErrorsOfTheRuntimeMatchThroughAWrap(t *testing.T) {
	for err, text := range map[error]string{launch.ErrNoRuntime: "no container runtime", launch.ErrNoImage: "no kernel image", launch.ErrNoRun: "no suite run"} {
		wrapped := fmt.Errorf("%w: the program: its error", err)
		if !errors.Is(wrapped, err) || err.Error() != text {
			t.Errorf("%v: errors.Is through a wrap = %v, text %q", err, errors.Is(wrapped, err), err.Error())
		}
	}
	var refusal *launch.UnitRefusal
	if err := fmt.Errorf("start: %w", &launch.UnitRefusal{Point: launch.PointKernels, Found: []string{"a", "b"}}); !errors.As(err, &refusal) || refusal.Point != launch.PointKernels {
		t.Errorf("errors.As of a wrapped UnitRefusal = %v", refusal)
	}
}
