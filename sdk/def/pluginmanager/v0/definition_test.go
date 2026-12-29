// SPDX-License-Identifier: Apache-2.0

package pluginmanager_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{pluginmanager.Key}, Hooks: []deftest.Hook{deftest.Event(pluginmanager.Changed)},
		Provide: func(c *kernel.Context) error { return pluginmanager.Key.Provide(c, nil) }})
}

// The last line of an answer says all that a change says, so aiopsctl tells the operator of one that
// the manager made what it tells of one of its own (ADR-062 decision 11).
func TestAnAnswerHoldsTheWholeChange(t *testing.T) {
	ch := operations.Change{Written: []string{"/site/a"}, Notes: []string{"n"}, Outcome: operations.RestartRequired, Reason: "r",
		Result: &wire.Result{ID: 2, Status: reload.Passed}, IDs: []reload.ID{1, 2}, Last: reload.Passed,
		Verdict:   launch.Verdict{Entry: "plugin install", Clauses: []launch.Clause{{Check: 1, Clause: "c", Outcome: "pass", Reason: "why"}}, RebuildRequired: true},
		DistLines: []string{"plugins:"}, Artifact: operations.Locked{ID: "acme/echo", Digest: "sha256:ab", Content: "sha256:cd"},
		Unit: operations.UnitDone{ID: "acme/echo", Outcome: "not-stopped", Reason: "why", Command: "stop", Image: "i", Target: "t"}}
	for v, i := reflect.ValueOf(ch), 0; i < v.NumField(); i++ {
		if v.Type().Field(i).Name != "Error" && v.Field(i).IsZero() {
			t.Errorf("the case has no %s", v.Type().Field(i).Name)
		}
	}
	refused := ch
	refused.Result, refused.Error = nil, wire.NewError("full", wire.CauseQueueFull)
	for _, want := range []operations.Change{ch, refused} {
		b, err := json.Marshal(pluginmanager.Changes(want, operations.ErrSubmission))
		if err != nil {
			t.Fatal(err)
		}
		var a pluginmanager.Answer
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatal(err)
		}
		got, err := a.Ended()
		if want.Error != nil {
			want.Error = &wire.Error{Text: operations.ErrSubmission.Error(), Causes: want.Error.Causes}
		}
		if !reflect.DeepEqual(got, want) || !errors.Is(err, operations.ErrSubmission) || errors.Is(err, operations.ErrRefused) || err.Error() != operations.ErrSubmission.Error() {
			t.Errorf("read back %+v, %v\nwant %+v\nfrom %s", got, err, want, b)
		}
	}
	if got, err := pluginmanager.Changes(ch, nil).Ended(); err != nil || !reflect.DeepEqual(got, ch) {
		t.Errorf("a change with no error reads back as %+v, %v", got, err)
	}
	// What no operation answered is a refusal of the submission, or no answer of this form.
	busy := wire.NewError("8 requests are open", wire.CauseBusy)
	if got, err := (pluginmanager.Answer{Error: busy}).Ended(); got.Error != busy || !errors.Is(err, operations.ErrSubmission) {
		t.Errorf("a refusal of the route ends as %+v, %v", got, err)
	}
	if _, err := (pluginmanager.Answer{}).Ended(); !errors.Is(err, operations.ErrSubmission) {
		t.Errorf("an empty answer ends as %v", err)
	}
}

// Each error has a cause that a client decides on, and an error of none has its text alone.
func TestCauses(t *testing.T) {
	for err, want := range map[error][]string{
		operations.ErrUsage: {wire.CauseRequest}, operations.ErrRefused: {wire.CauseRefused}, operations.ErrLocked: {wire.CauseBusy},
		operations.ErrRebuildRequired: {wire.CauseRebuild}, operations.ErrSubmission: {wire.CauseSubmission},
		operations.ErrNotStopped: {wire.CauseNotStopped}, operations.ErrNotPurged: {wire.CauseNotPurged},
		operations.ErrLayer:       {wire.CauseRefused, wire.CauseGit},
		pluginmanager.ErrApproval: {wire.CauseApproval}, pluginmanager.ErrCaller: {wire.CausePeer},
		reload.ErrUnknown: {wire.CauseUnknown}, kernel.ErrInactive: {wire.CauseClosed}, errors.New("else"): {},
	} {
		if got := pluginmanager.Failure(err); got.Text != err.Error() || !slices.Equal(got.Causes, want) {
			t.Errorf("%v: %+v, want the causes %q", err, got, want)
		}
		back := pluginmanager.Err(pluginmanager.Failure(err))
		if same := errors.Is(back, err); back.Error() != err.Error() || same != (len(want) > 0 && err != reload.ErrUnknown && err != kernel.ErrInactive) {
			t.Errorf("%v reads back as %v, the same %v", err, back, same)
		}
	}
	if got := pluginmanager.Failure(nil); got != nil || pluginmanager.Err(nil) != nil {
		t.Errorf("no error: %+v", got)
	}
}

func TestLayerRefusalRoundTrip(t *testing.T) {
	want := fmt.Errorf("%w: git.yaml sets enabled of echo", operations.ErrLayer)
	var a pluginmanager.Answer
	if err := json.Unmarshal(pluginmanager.Changes(operations.Change{}, want).Line(), &a); err != nil {
		t.Fatal(err)
	}
	if a.Error == nil || !slices.Equal(a.Error.Causes, []string{wire.CauseRefused, wire.CauseGit}) {
		t.Fatalf("a layer refusal answers %+v, want refused and git", a.Error)
	}
	ch, err := a.Ended()
	if len(ch.Written) != 0 || !errors.Is(err, operations.ErrLayer) || !errors.Is(err, operations.ErrRefused) || err.Error() != want.Error() {
		t.Errorf("a layer refusal reads back as %+v, %v; want ErrLayer and ErrRefused with nothing written", ch, err)
	}
	if err := pluginmanager.Err(wire.NewError("git decides", wire.CauseGit)); !errors.Is(err, operations.ErrLayer) || !errors.Is(err, operations.ErrRefused) {
		t.Errorf("git alone reads back as %v; want ErrLayer and ErrRefused", err)
	}
}
