// SPDX-License-Identifier: Apache-2.0

package reload_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The records of a person (ADR-066 decision 17). The cases on the real launcher and the real chain
// are in test/dist.

// asks submits op and returns its result.
func (w *world) asks(op def.Op) def.Result {
	w.t.Helper()
	id, err := w.svc.Submit(w.t.Context(), op)
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := w.svc.Await(w.t.Context(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func actions(rs []audit.Record) (out []string) {
	for _, r := range rs {
		out = append(out, r.Action)
	}
	return out
}

// lossy is a committer whose launcher takes a provider of kv away in every generation that accepts
// its loss, and refuses any other; ends is what its swaps were ended with.
func lossy(t *testing.T, st *store, ids ...string) (w *cworld, ends *[]bool) {
	t.Helper()
	w, ends = newCommitter(t, st, ids...), new([]bool)
	w.next.Rows = append(slices.Clone(w.next.Rows), row("born", "aiops/p", nil))
	w.l.AdmitFn = func(_ context.Context, c launch.Composition) (launch.Admission, error) {
		if !slices.Contains(c.AcceptLoss, "kv") {
			return launch.Admission{}, launch.ErrNotDrained
		}
		return launch.Admission{Losses: []launch.DrainedAnswer{{Key: "kv", Definition: "kv", Row: "store", Plugin: "acme/kv", Registered: true},
			{Key: "kv", Definition: "kv", Row: "mute", Plugin: "acme/mute"}, {Key: "kv", Definition: "kv", Row: "empty", Plugin: "acme/kv", Registered: true, Drained: true}}}, nil
	}
	w.l.BeginSwapFn = func(_ context.Context, _, to launch.Composition) (func(bool) error, error) {
		if !slices.Equal(to.AcceptLoss, []string{"kv"}) && len(to.AcceptLoss) != 0 {
			t.Errorf("the swap was begun for %q", to.AcceptLoss)
		}
		return func(applied bool) error { *ends = append(*ends, applied); return nil }, nil
	}
	synctest.Wait() // the committer takes the chain in a fiber of its own, and an operation before that has none
	return w, ends
}

var disable = def.Op{Source: "aiopsctl plugin disable", Actor: "uid 7", AcceptLoss: []string{"kv"}}

// The loss is committed to the chain before the loader is given the batch, with who accepted it and
// what each provider said. The verdict on the generation follows, with the same person, and what
// reload does by itself after that names nobody.
func TestALossCommitsBeforeTheBatch(t *testing.T) { synctest.Test(t, aLossCommitsBeforeTheBatch) }

func aLossCommitsBeforeTheBatch(t *testing.T) {
	st := &store{}
	w, ends := lossy(t, st, "platformSql", "audit")
	w.told("at the start", held)
	var before []string
	w.listen(func(a loader.EntryInitArgs) {
		if a.Entry.ID == "born" && before == nil {
			before = actions(st.records())
		}
	}, nil)
	calls := 0
	if err := judgeOf(t, w.world, failsOnce(&calls)); err != nil {
		t.Fatal(err)
	}
	if r := w.asks(disable); r.Status != def.RolledBack {
		t.Fatalf("result = %+v", r)
	}
	if want := []string{"composition.loss_accepted"}; !slices.Equal(before, want) {
		t.Errorf("the chain held %q when the batch was applied, want %q", before, want)
	}
	got := st.records()
	if want := []string{"composition.loss_accepted", "composition.applied", "composition.restored"}; !slices.Equal(actions(got), want) {
		t.Fatalf("the chain holds %+v, want %q", got, want)
	}
	loss := map[string]string{"operation": "aiopsctl plugin disable", "rows": "born", "digest": got[1].Detail["digest"], "definitions": "kv",
		"providers": "store=acme/kv (not drained),mute=acme/mute (unknown),empty=acme/kv (drained)"}
	if got[0].Actor != "uid 7" || got[0].Object != "1" || !maps.Equal(got[0].Detail, loss) {
		t.Errorf("the loss is %+v, want %v", got[0], loss)
	}
	if got[1].Actor != "uid 7" || got[1].Detail["operation"] != "aiopsctl plugin disable" || got[1].Detail["rows"] != "born" || got[1].Detail["verdict"] != "fail" {
		t.Errorf("the verdict is %+v", got[1])
	}
	if got[2].Actor != "" || got[2].Detail["operation"] != "" {
		t.Errorf("the restore names a person: %+v", got[2])
	}
	if !slices.Equal(*ends, []bool{true, true}) {
		t.Errorf("the swaps ended with %v", *ends)
	}
}

// Where the record of a loss does not land, for want of a chain, because it does not answer or
// because it misses an earlier record, and where no person stands behind it, the generation is
// refused with nothing disposed.
func TestNoRecordNoLoss(t *testing.T) { synctest.Test(t, noRecordNoLoss) }

func noRecordNoLoss(t *testing.T) {
	for name, c := range map[string]struct {
		ids    []string
		broken error
		late   bool // a verdict waits for the chain already
		actor  string
		says   string
	}{
		"no chain":           {[]string{"platformSql"}, nil, false, "uid 7", "no audit chain serves this process"},
		"a chain that fails": {[]string{"platformSql", "audit"}, errors.New("the chain is away"), false, "uid 7", "the chain is away"},
		"a record waits":     {[]string{"platformSql", "audit"}, errors.New("the chain is away"), true, "uid 7", "misses an earlier record"},
		"nobody accepts it":  {[]string{"platformSql", "audit"}, nil, false, "", "nobody is named"},
	} {
		st := &store{}
		w, ends := lossy(t, st, c.ids...)
		w.told(name, held)
		if c.late {
			admit := w.l.AdmitFn
			w.l.AdmitFn = nil
			st.set(c.broken)
			if r := w.asks(def.Op{Source: "test"}); r.Status != def.Passed {
				t.Fatalf("%s: %+v", name, r)
			}
			w.l.AdmitFn, w.next.Digest, *ends = admit, launch.Digest{3}, nil
		}
		committed := w.l.Committed().Digest
		st.set(c.broken)
		op := disable
		op.Actor = c.actor
		r := w.asks(op)
		if r.Status != def.Rejected || r.Stage != def.StageApply || !errors.Is(r.Err, def.ErrNotDrained) || !strings.Contains(r.Err.Error(), c.says) || len(r.Applied) != 0 || w.l.Committed().Digest != committed {
			t.Errorf("%s: result = %+v", name, r)
		}
		if !slices.Equal(*ends, []bool{false}) {
			t.Errorf("%s: the swap ended with %v, want it disarmed", name, *ends)
		}
		st.set(nil)
		if len(c.ids) == 2 && c.actor != "" { // the refusal lands once the chain answers
			for end := time.Now().Add(20 * time.Second); !slices.Contains(actions(st.records()), "composition.refused"); time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("%s: the refusal is not on the chain: %+v", name, st.records())
				}
			}
		}
		if got := actions(st.records()); slices.Contains(got, "composition.loss_accepted") {
			t.Errorf("%s: the chain holds %q", name, got)
		}
	}
}

// An operation of a person that is refused has a record of its own, with the stage and the causes,
// and no text of the error. One of a row that acts by itself has none, and neither has one of a
// process that does not hold the lock.
func TestARefusalOfAPersonIsOnRecord(t *testing.T) {
	synctest.Test(t, aRefusalOfAPersonIsOnRecord)
}

func aRefusalOfAPersonIsOnRecord(t *testing.T) {
	st := &store{}
	w, _ := lossy(t, st, "platformSql", "audit")
	w.told("at the start", held)
	person := def.Op{Source: "aiopsctl plugin remove\n", Actor: "uid\x007"}
	if r := w.asks(person); r.Status != def.Rejected {
		t.Fatalf("result = %+v", r)
	}
	w.asks(def.Op{Source: "reload-watch-files"})
	w.l.ComposeFn = func(context.Context) (launch.Composition, error) {
		return launch.Composition{}, errors.New("a secret word")
	}
	w.asks(person)
	got := st.records()
	want := []map[string]string{
		{"operation": "aiopsctl plugin remove\uFFFD", "stage": "admit", "causes": "not-drained", "digest": "sha256:02" + strings.Repeat("00", 31)},
		{"operation": "aiopsctl plugin remove\uFFFD", "stage": "compose", "causes": ""},
	}
	if len(got) != len(want) {
		t.Fatalf("the chain holds %+v", got)
	}
	for i, r := range got {
		if r.Action != "composition.refused" || r.Actor != "uid\uFFFD7" || r.Object != "" || !maps.Equal(r.Detail, want[i]) || r.Check() != nil {
			t.Errorf("the record %d is %+v, want %v", i, r, want[i])
		}
	}
	st.steal()
	if r := w.asks(person); !errors.Is(r.Err, def.ErrNotCommitter) {
		t.Fatalf("result = %+v", r)
	}
	if n := len(st.records()); n != len(want) {
		t.Errorf("a process without the lock wrote %+v", st.records()[len(want):])
	}
}

// Audit has a record of a person written with the verdicts, in their order, and holds nothing that
// the chain refuses. With no chain nobody misses it, and it waits for none.
func TestAuditWritesBesideTheQueue(t *testing.T) { synctest.Test(t, auditWritesBesideTheQueue) }

func auditWritesBesideTheQueue(t *testing.T) {
	st := &store{}
	w := newCommitter(t, st, "platformSql", "audit")
	w.told("at the start", held)
	detail := map[string]string{"namespaces": "kv=\xff\x00" + strings.Repeat("a", 40<<10), "tenant": "default"}
	purge := audit.Record{Actor: "uid 7", Action: "plugin.purge", Object: "acme/\x07ledger", Detail: detail}
	if err := w.svc.Audit(t.Context(), purge); err != nil {
		t.Fatal(err)
	}
	got := st.records()
	if len(got) != 1 || got[0].Actor != "uid 7" || got[0].Object != "acme/\uFFFDledger" || !strings.HasPrefix(got[0].Detail["namespaces"], "kv=\uFFFD\uFFFDaaa") || len(got[0].Detail["namespaces"]) > 16<<10 || got[0].Check() != nil {
		t.Errorf("the chain holds %.200v", got)
	}
	if !strings.Contains(detail["namespaces"], "\xff") {
		t.Error("the detail of the caller was changed")
	}
	st.set(errors.New("the chain is away"))
	if err := w.svc.Audit(t.Context(), audit.Record{Action: "plugin.purge", Object: "late"}); err != nil {
		t.Errorf("a record that is late is an error: %v", err)
	}
	w.told("while it waits", func(s def.CommitterState) bool { return strings.Contains(s.Reason, "misses a verdict") })
	st.set(nil)
	w.told("once it landed", held)
	if got := st.records(); len(got) != 2 || got[1].Object != "late" {
		t.Errorf("the chain holds %.200v", got)
	}

	alone := newCommitter(t, &store{}, "platformSql")
	alone.told("at the start", held)
	start := time.Now()
	if err := alone.svc.Audit(t.Context(), purge); err != nil || time.Since(start) > 4*time.Second {
		t.Errorf("with no chain: %v after %s", err, time.Since(start))
	}
}

// failsOnce is a judge that fails the first verdict and no later one.
func failsOnce(calls *int) def.JudgeFunc {
	return func(context.Context, launch.Plan) ([]composition.RowReport, error) {
		if *calls++; *calls == 1 {
			return []composition.RowReport{{ID: "@acme/notes", Outcome: "fail"}}, nil
		}
		return nil, nil
	}
}
