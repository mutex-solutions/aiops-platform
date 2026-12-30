// SPDX-License-Identifier: Apache-2.0

package wire_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var update = flag.Bool("update", false, "append to testdata/forms.golden the forms that it lacks")

const golden = "testdata/forms.golden"

// errOf is the error of reload that each of its causes names.
var errOf = map[string]error{
	wire.CauseQueueFull: reload.ErrQueueFull, wire.CauseClosed: reload.ErrClosed, wire.CauseNested: reload.ErrNested,
	wire.CauseUnknown: reload.ErrUnknown, wire.CauseAbandoned: reload.ErrAbandoned, wire.CauseVerdict: reload.ErrVerdict,
	wire.CauseDenied: reload.ErrDenied, wire.CauseRollback: reload.ErrRollback, wire.CauseStateUnknown: reload.ErrStateUnknown,
	wire.CauseNotDrained: reload.ErrNotDrained, wire.CauseNotCommitter: reload.ErrNotCommitter,
}

// others are the other causes, each with a text that comes with it.
var others = map[string]string{
	wire.CausePeer:     "pluginmanager: the request names no caller",
	wire.CauseBusy:     "8 requests are open; try again",
	wire.CauseRequest:  "operations: usage: an operation has a number",
	wire.CauseApproval: "pluginmanager: the purge is not approved: it waits as the approval a1",

	wire.CauseInUse:        "durable: the scope has a row in the running composition: acme/ledger: rows [ledger]",
	wire.CauseNoReconciler: "durable: no reconciler declared for the kind: kind [kv] of acme/ledger",
	wire.CauseUnavailable:  "no durable row serves this process, so it reaches no store",
	wire.CauseNotRecorded:  "durable: the registry holds no such namespace: external \"metrcis\" of acme/ledger",

	wire.CauseRefused: "refused", wire.CauseRebuild: "rebuild", wire.CauseSubmission: "submission", wire.CauseNotStopped: "not stopped", wire.CauseNotPurged: "not purged",
	wire.CauseGit: "a --patch file controls the row",

	wire.CauseUntrusted:    "no trusted key signed this artifact for its id",
	wire.CauseGate:         "the artifact does not fit this release or profile",
	wire.CauseTakenDown:    "an index of the site took this digest down",
	wire.CauseInstalled:    "the id is already installed",
	wire.CauseKeyChanged:   "the id came by another key before",
	wire.CauseNotAdded:     "the site did not add this row",
	wire.CauseTwoPeople:    "this takes two people",
	wire.CauseUnreachable:  "the registry does not give it",
	wire.CauseConfig:       "the settings do not hold",
	wire.CauseChanged:      "somebody changed these settings meanwhile",
	wire.CauseSecretsWrite: "changing the settings needs secrets.write",
}

var statuses = []reload.Status{reload.Queued, reload.Running, reload.Passed, reload.RolledBack,
	reload.RollbackFailed, reload.Rejected, reload.Abandoned}

// drained is an answer of each kind, not in the order of the wire.
var drained = []launch.DrainedAnswer{
	{Key: "kv", Row: "kv-test", Plugin: "aiops-test/kv-test"},
	{Key: "kv", Row: "kv-postgres", Plugin: "aiops/kv-postgres", Registered: true, Drained: true},
	{Key: "jobs", Row: "jobs-queue", Plugin: "aiops/jobs-queue", Registered: true, Err: "the store does not answer"},
	{Key: "events", Row: "events-outbox", Plugin: "aiops/events-outbox", Registered: true},
}

func digestOf(b byte) launch.Digest {
	var d launch.Digest
	for i := range d {
		d[i] = b + byte(i)
	}
	return d
}

// result is a result of status s with every field a stage reaches set.
func result(s reload.Status) reload.Result {
	r := reload.Result{ID: 7, Op: reload.Op{Source: reload.SourcePrefix + reload.CommandEnable}, Status: s, Stage: reload.StageCompose}
	if s == reload.Queued || s == reload.Abandoned {
		if s == reload.Abandoned {
			r.Err = reload.ErrAbandoned
		}
		return r
	}
	r.Previous = launch.Composition{Rows: []launch.Row{{ID: "a"}}, Digest: digestOf(0x10)}
	r.Digest = digestOf(0xa0)
	r.Stage = reload.StageAdmit
	if s == reload.Rejected {
		r.Err = fmt.Errorf("%w: row extra", reload.ErrDenied)
		r.Admission = launch.Admission{Denied: []launch.Denial{{Row: "extra", Check: "7", Reason: "unlisted consumer of reload"}}}
		return r
	}
	r.Stage = reload.StageApply
	r.Plan = launch.Plan{From: digestOf(0x10), To: digestOf(0xa0), Closure: []string{"extra"},
		Entries: []launch.PlanEntry{{ID: "extra", Action: launch.ActionUpdate, Changed: []string{"enabled"}, ConfigPaths: []string{}}}}
	if s == reload.Running {
		return r
	}
	r.Stage, r.Generation = reload.StagePublish, 4
	r.Applied = []loader.Result{{ID: "extra", Outcome: loader.Created}}
	r.Report = composition.Report{Pass: true, Rows: []composition.RowReport{{ID: "extra", Outcome: "pass", State: kernel.Active}}}
	switch s {
	case reload.RolledBack, reload.RollbackFailed:
		r.Stage = reload.StageRollback
		r.Report = composition.Report{Rows: []composition.RowReport{{ID: "extra", Outcome: "fail", State: kernel.Failed, Detail: "apply: no"}}}
		r.Err = fmt.Errorf("%w: extra is FAILED", reload.ErrVerdict)
		r.Rollback = &reload.Rollback{Plan: launch.Plan{From: digestOf(0xa0), To: digestOf(0x10),
			Entries: []launch.PlanEntry{{ID: "extra", Action: launch.ActionRemove}}},
			Applied: []loader.Result{{ID: "extra", Outcome: loader.Removed}}, Generation: 5,
			Report: composition.Report{Pass: true}}
		if s == reload.RollbackFailed {
			r.Err = errors.Join(r.Err, reload.ErrRollback, reload.ErrStateUnknown)
			r.Rollback.Generation, r.Rollback.Err = 0, errors.New("restore: extra is FAILED")
			r.Rollback.Report = composition.Report{Rows: []composition.RowReport{{ID: "extra", Outcome: "fail", State: kernel.Failed}}}
		}
	}
	return r
}

type form struct {
	name string
	v    any
}

// forms are the forms as this code writes them.
func forms() []form {
	out := []form{
		{"request search", wire.Request{Query: "logs"}},
		{"request inspect", wire.Request{Spec: "acme/hours@1.0.0", Index: "project"}},
		{"request install", wire.Request{Spec: "oci://registry.example/hours@sha256:ab", Digest: "sha256:ab", AcceptLoss: []string{"kv"}}},
		{"request enable", wire.Request{Row: "hours:keeps", AcceptLoss: []string{"jobs", "kv"}}},
		{"request remove", wire.Request{ID: "acme/hours"}},
		{"request purge", wire.Request{ID: "acme/ledger", ExternalCleared: []string{"metrics", "logs"}}},
		{"drained", wire.EncodeDrained(drained)},
		{"drained of no provider", wire.EncodeDrained(nil)},
		{"purged", wire.Purged{Scope: "acme/ledger", Namespaces: []wire.Namespace{{Kind: "schema", Name: "acme__ledger"}, {Kind: "kv", Name: "acme/ledger"}}}},
		{"purged of nothing", wire.Purged{Scope: "acme/ledger", Namespaces: []wire.Namespace{}}},
	}
	for _, s := range statuses {
		out = append(out, form{"result " + string(s), wire.EncodeResult(result(s))})
	}
	for _, c := range slices.Sorted(maps.Keys(errOf)) {
		out = append(out, form{"error " + c, wire.EncodeError(errOf[c])})
	}
	for _, c := range slices.Sorted(maps.Keys(others)) {
		out = append(out, form{"error " + c, wire.NewError(others[c], c)})
	}
	return out
}

func line(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// within reports whether every field of old is in cur with the same value: cur may
// hold fields old lacks, and nothing else may differ.
func within(old, cur any) bool {
	switch o := old.(type) {
	case map[string]any:
		c, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range o {
			if w, ok := c[k]; !ok || !within(v, w) {
				return false
			}
		}
		return true
	case []any:
		c, ok := cur.([]any)
		if !ok || len(c) != len(o) {
			return false
		}
		for i := range o {
			if !within(o[i], c[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(old, cur)
}

func tree(t *testing.T, line []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(line, &v); err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return v
}

// reread decodes a recorded form into its type and writes it again.
func reread(name string, data []byte) ([]byte, error) {
	kind, _, _ := strings.Cut(name, " ")
	v := map[string]any{"request": &wire.Request{}, "drained": &[]wire.Drained{}, "purged": &wire.Purged{}, "result": &wire.Result{}, "error": &wire.Error{}}[kind]
	if v == nil {
		return nil, errors.New("no type of that form")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// The forms change only by addition (ADR-062 decisions 6 and 18, for what the routes carry on):
// every recorded form is still written, with every field it had and the same values, and still
// reads; a form this code writes that the file lacks fails until it is recorded, which freezes it.
func TestFormsChangeOnlyByAddition(t *testing.T) {
	data, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	cur := map[string][]byte{}
	var order []string
	for _, f := range forms() {
		cur[f.name] = line(t, f.v)
		order = append(order, f.name)
	}
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		name, was, ok := strings.Cut(sc.Text(), "\t")
		if !ok || seen[name] {
			t.Fatalf("%s: %q is not one <name>TAB<json> line of its own", golden, sc.Text())
		}
		seen[name] = true
		c, ok := cur[name]
		switch {
		case !ok:
			t.Errorf("the form %q is gone: a form is never removed", name)
		case !within(tree(t, []byte(was)), tree(t, c)):
			t.Errorf("the form %q changed other than by an added field:\nrecorded %s\nnow      %s", name, was, c)
		}
		again, err := reread(name, []byte(was))
		if err != nil || !within(tree(t, []byte(was)), tree(t, again)) {
			t.Errorf("the form %q as recorded does not read back: %s (%v)", name, again, err)
		}
	}
	var missing []string
	for _, n := range order {
		if !seen[n] {
			missing = append(missing, n+"\t"+string(cur[n])+"\n")
		}
	}
	if len(missing) == 0 {
		return
	}
	if *update {
		if err := os.WriteFile(golden, append(data, strings.Join(missing, "")...), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("forms not recorded in %s; run go test -run %s -update:\n%s", golden, t.Name(), strings.Join(missing, ""))
}

// A result of each status, with each cause, is encoded and decoded again unchanged.
func TestResultsRoundTrip(t *testing.T) {
	for _, s := range statuses {
		for cause, err := range errOf {
			r := result(s)
			r.Err = err
			want := wire.EncodeResult(r)
			var got wire.Result
			if derr := json.Unmarshal(line(t, want), &got); derr != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s with %s: decoded %+v, %v; want %+v", s, cause, got, derr, want)
			}
			if got.Status.Done() != s.Done() || !got.Error.Has(cause) || got.Error.Text != err.Error() {
				t.Errorf("%s with %s: error %+v", s, cause, got.Error)
			}
		}
	}
}

func TestErrorsCarryEachCauseTheyMatch(t *testing.T) {
	for cause, err := range errOf {
		if got := wire.EncodeError(fmt.Errorf("wrapped: %w", err)); !slices.Equal(got.Causes, []string{cause}) {
			t.Errorf("%s: %+v", cause, got)
		}
	}
	joined := errors.Join(reload.ErrStateUnknown, reload.ErrVerdict, reload.ErrRollback)
	if got := wire.EncodeError(joined).Causes; !slices.Equal(got, []string{wire.CauseVerdict, wire.CauseRollback, wire.CauseStateUnknown}) {
		t.Errorf("joined causes = %v, in the order of the closed list", got)
	}
	if got := wire.EncodeError(errors.New("other")); got.Text != "other" || got.Causes == nil || len(got.Causes) != 0 {
		t.Errorf("an error of no cause = %+v, want an empty list", got)
	}
	if wire.EncodeError(nil) != nil {
		t.Error("EncodeError(nil) is not nil")
	}
	if e := wire.NewError("busy", wire.CauseBusy); !e.Has(wire.CauseBusy) || e.Has(wire.CausePeer) || (*wire.Error)(nil).Has(wire.CauseBusy) {
		t.Errorf("Has = %+v", e)
	}
}

func TestDigestsAreLowercaseHex(t *testing.T) {
	w := wire.EncodeResult(result(reload.RolledBack))
	for _, d := range []string{w.Digest, w.Previous, w.Plan.From, w.Plan.To, w.Rollback.Plan.From} {
		if len(d) != 64 || strings.ToLower(d) != d || strings.Trim(d, "0123456789abcdef") != "" {
			t.Errorf("digest %q is not 64 lowercase hex digits", d)
		}
	}
	if w.Digest != "a0a1a2a3a4a5a6a7a8a9aaabacadaeafb0b1b2b3b4b5b6b7b8b9babbbcbdbebf" || w.Previous != w.Plan.From {
		t.Errorf("digest %s, previous %s", w.Digest, w.Previous)
	}
	if !strings.Contains(string(line(t, w)), `"previous":"101112`) || strings.Contains(string(line(t, w)), `"rows"`+":null") {
		t.Errorf("line %s", line(t, w))
	}
}

// Only a registered Drained() that answered true with no error is a yes in an answer,
// whatever the other fields of an answer say.
func TestDrainedIsTrueOnlyForAYes(t *testing.T) {
	for _, registered := range []bool{false, true} {
		for _, answered := range []bool{false, true} {
			for _, failed := range []string{"", "down"} {
				got := wire.EncodeDrained([]launch.DrainedAnswer{{Key: "kv", Registered: registered, Drained: answered, Err: failed}})
				if want := registered && answered && failed == ""; len(got) != 1 || got[0].Drained != want || got[0].Registered != registered || got[0].Error != failed {
					t.Errorf("registered %v, drained %v, error %q goes as %+v", registered, answered, failed, got)
				}
			}
		}
	}
}
