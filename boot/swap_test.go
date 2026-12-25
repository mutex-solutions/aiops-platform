// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ledgerKey is the key of the durable-class definition ledger-store of the swap tests,
// and plainKey a key of no durable class.
var (
	ledgerKey = kernel.NewKey[string]("ledger", 0)
	plainKey  = kernel.NewKey[string]("plainLedger", 0)
)

// swapWorld is a booted process whose row "ledger" runs t/one, which provides ledgerKey
// and answers Drained() as the test says. t/two is a second provider, t/mute one that
// registers no Drained().
type swapWorld struct {
	t    *testing.T
	f    *fixture
	root *kernel.Root
	pc   launch.ProfileContext

	mu     sync.Mutex
	asked  int
	answer func(ctx context.Context) (bool, error)
	plain  error // what Register said of plainKey
	dr     launch.Drained
}

const swapRows = "- insert:\n    - {id: probe, plugin: t/probe, roles: [api]}\n"

func ledgerRow(id, plugin, more string) string {
	return fmt.Sprintf("    - {id: %s, plugin: %s, roles: [api]%s}\n", id, plugin, more)
}

func (w *swapWorld) drained(ctx context.Context) (bool, error) {
	w.mu.Lock()
	w.asked++
	answer := w.answer
	w.mu.Unlock()
	return answer(ctx)
}

func (w *swapWorld) says(answer func(context.Context) (bool, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answer = answer
}

func (w *swapWorld) calls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.asked
}

func yes(context.Context) (bool, error) { return true, nil }
func no(context.Context) (bool, error)  { return false, nil }

// newSwapWorld boots the rows with --role all.
func newSwapWorld(t *testing.T, rows string, edit ...func(*RunOptions)) *swapWorld {
	t.Helper()
	w, l := swapFixture(t, rows)
	for _, fn := range edit {
		fn(&w.f.opt)
	}
	done := w.f.start(t.Context())
	w.f.waitReady(t, done)
	t.Cleanup(func() {
		if code := stopAndWait(t, w.f, done); code != ExitOK {
			t.Errorf("exit %d; stderr:\n%s", code, w.f.errb.String())
		}
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	w.pc = l.profile
	return w
}

// swapFixture is the process of newSwapWorld, not yet booted, and what its probe holds then.
func swapFixture(t *testing.T, rows string) (*swapWorld, *launched) {
	t.Helper()
	w := &swapWorld{t: t, answer: yes}
	register := func(c *kernel.Context, _ any) error {
		dr := launch.DrainedKey.Of(c)
		err := dr.Register(c, plainKey, w.drained)
		w.mu.Lock()
		w.plain, w.dr = err, dr
		w.mu.Unlock()
		return dr.Register(c, ledgerKey, w.drained)
	}
	provides := []kernel.AnyKey{ledgerKey, plainKey}
	l := &launched{}
	w.f = newFixture(t, swapRows+rows, probe(l),
		toy(toySpec{id: "t/one", provides: provides, needs: []kernel.AnyKey{launch.DrainedKey}, apply: register}),
		toy(toySpec{id: "t/two", provides: provides, needs: []kernel.AnyKey{launch.DrainedKey}, apply: register}),
		toy(toySpec{id: "t/mute", provides: provides}))
	w.f.durable = map[string]string{"ledger-store": ledgerKey.Name()}
	w.f.dist.Consumers = append(w.f.dist.Consumers, Binding{Key: launch.DrainedKey.Name(), Plugins: []string{"t/one", "t/two"}})
	bindLaunch(w.f, "t/probe")
	w.f.opt.Kernel = func(r *kernel.Root) { w.root = r }
	return w, l
}

// compose returns the candidate of the rows.
func (w *swapWorld) compose(rows string) launch.Composition {
	w.t.Helper()
	w.f.files["bundles/b/bundle.yaml"] = &fstest.MapFile{Data: []byte(swapRows + rows)}
	c, err := w.pc.Compose(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// dispose disposes the fiber of a row, as the batch that swaps it does, and does not
// wait for the end of it.
func (w *swapWorld) dispose(row string) {
	w.t.Helper()
	ins, err := w.root.Inspect(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	for _, p := range ins.Provisions {
		if rd, ok := p.Value.(toyReader); ok {
			if _, err := w.root.Batch(w.t.Context(), kernel.DisposeOp(rd.fibers[row])); err != nil {
				w.t.Fatal(err)
			}
			return
		}
	}
	w.t.Fatal("no loader")
}

// refusedSwap says what is wrong with the refusal of a swap, "" for nothing: it matches
// ErrNotDrained and names the definition, the row and its plugin, and the flag that
// accepts the loss.
func refusedSwap(err error, plugin string) string {
	if !errors.Is(err, launch.ErrNotDrained) {
		return fmt.Sprintf("%v does not match ErrNotDrained", err)
	}
	for _, want := range []string{`Drained() of "ledger-store"`, `row "ledger" (` + plugin + `)`, "with --accept-loss ledger-store, which is audited"} {
		if !strings.Contains(err.Error(), want) {
			return fmt.Sprintf("%q lacks %q", err, want)
		}
	}
	return ""
}

// The admit step refuses every candidate that takes the row of a durable-class key away
// from its provider while Drained() is not true, and asks nothing for one that does not
// (ADR-064 decisions 30 and 31).
func TestDurableSwapRefusedAtAdmit(t *testing.T) {
	w := newSwapWorld(t, ledgerRow("ledger", "t/one", ""))
	w.says(no)
	for name, rows := range map[string]string{
		"another plugin": ledgerRow("ledger", "t/two", ""),
		"another row":    ledgerRow("other", "t/two", ""),
		"disabled":       ledgerRow("ledger", "t/one", ", enabled: false"),
		"removed":        "",
	} {
		before := w.calls()
		_, err := w.pc.Admit(t.Context(), w.compose(rows))
		if bad := refusedSwap(err, "t/one"); bad != "" {
			t.Errorf("%s: %s", name, bad)
		}
		if got := w.calls() - before; got != 1 {
			t.Errorf("%s: Drained() was asked %d times, want once", name, got)
		}
	}
	before := w.calls()
	if _, err := w.pc.Admit(t.Context(), w.compose(ledgerRow("ledger", "t/one", ", config: {a: 1}")+ledgerRow("store", "t/store", ""))); err != nil {
		t.Errorf("a generation that keeps the provider = %v", err)
	}
	if w.calls() != before {
		t.Error("Drained() was asked for a generation that keeps the provider")
	}
	for name, answer := range map[string]func(context.Context) (bool, error){
		"the store does not answer": func(context.Context) (bool, error) { return true, errors.New("the store does not answer") },
		"broken store":              func(context.Context) (bool, error) { panic("broken store") },
	} {
		w.says(answer)
		_, err := w.pc.Admit(t.Context(), w.compose(ledgerRow("ledger", "t/two", "")))
		if bad := refusedSwap(err, "t/one"); bad != "" || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v %s", name, err, bad)
		}
	}
	w.says(yes)
	if _, err := w.pc.Admit(t.Context(), w.compose(ledgerRow("ledger", "t/two", ""))); err != nil {
		t.Errorf("a drained swap = %v", err)
	}
}

// A swap made while no process ran is refused at boot, before any row mounts, and one that a
// process would finish whose composition had no provider at admit: nobody can ask the Drained()
// of the plugin that kept the data. The record follows the providers that ran.
func TestDurableSwapOfAStoppedProcess(t *testing.T) {
	const says = "durable swap of ledger: t/one -> t/two: Drained() of \"ledger\" is not evaluated"
	one, two := ledgerRow("ledger", "t/one", ""), ledgerRow("ledger", "t/two", "")
	w, _ := swapFixture(t, two)
	w.f.opt.Stores = map[string][]string{"ledger": {"t/one"}}
	w.f.opt.KeepStores = func(m map[string][]string) { t.Errorf("a boot that is refused keeps %v", m) }
	if code := w.f.run(t.Context()); code != ExitRefused || !strings.Contains(w.f.errb.String(), says) {
		t.Errorf("the boot with another provider: exit %d, stderr:\n%s", code, w.f.errb.String())
	}

	var mu sync.Mutex
	var kept []string
	keep := func(o *RunOptions) {
		o.KeepStores = func(m map[string][]string) { mu.Lock(); defer mu.Unlock(); kept = append(kept, fmt.Sprint(m)) }
	}
	last := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(kept, " ") }
	w = newSwapWorld(t, one, keep)
	next := w.compose(two)
	if _, err := w.pc.Admit(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.pc.Commit(next), w.pc.Commit(next)); err != nil {
		t.Fatal(err)
	}
	if got := last(); got != "map[ledger:[t/one]] map[ledger:[t/two]]" {
		t.Errorf("a boot, a swap and the same generation again keep %s", got)
	}

	// The key had no provider at boot: its record stays, and another provider is refused.
	kept = nil
	w = newSwapWorld(t, "", keep, func(o *RunOptions) { o.Stores = map[string][]string{"ledger": {"t/one"}} })
	if _, err := w.pc.Admit(t.Context(), w.compose(two)); !errors.Is(err, launch.ErrNotDrained) || !strings.Contains(err.Error(), says) {
		t.Errorf("the second half of a swap = %v", err)
	}
	next = w.compose(one)
	if _, err := w.pc.Admit(t.Context(), next); err != nil {
		t.Errorf("the provider that kept the data = %v", err)
	}
	if err := w.pc.Commit(next); err != nil || last() != "" {
		t.Errorf("its commit = %v, and keeps %s, want the record as it was", err, last())
	}
}

// A provider keeps its data from when it starts, whenever that is: one that waits at the verdict
// of the boot is in the record once it is ACTIVE, with no commit, and one of a process that stops
// before its verdict is there too.
func TestDurableSwapOfAProviderThatStartsLate(t *testing.T) {
	gate := kernel.NewKey[string]("ledgerGate", 0)
	var open atomic.Bool
	w, _ := swapFixture(t, ledgerRow("gate", "t/gate", "")+ledgerRow("ledger", "t/late", ""))
	for _, e := range []ModuleEntry{
		toy(toySpec{id: "t/gate", provides: []kernel.AnyKey{gate}, apply: func(c *kernel.Context, _ any) error {
			return gate.Provide(c, "open", kernel.Available(func(*kernel.Context) bool { return open.Load() }))
		}}),
		toy(toySpec{id: "t/late", provides: []kernel.AnyKey{ledgerKey}, needs: []kernel.AnyKey{gate}}),
	} {
		w.f.reg.Modules[e.ID] = e
	}
	kept := make(chan map[string][]string, 8)
	w.f.opt.KeepStores = func(m map[string][]string) { kept <- m }
	done := w.f.start(t.Context())
	w.f.waitReady(t, done)
	if got := rowsByID(w.f.lastStatus().Rows)["ledger"].State; got != StatePending || len(kept) != 0 {
		t.Errorf("at the verdict the provider is %s, with %d records; want PENDING and none", got, len(kept))
	}
	open.Store(true)
	if err := w.root.Notify(t.Context(), gate); err != nil {
		t.Fatal(err)
	}
	var stores map[string][]string
	select {
	case stores = <-kept:
	case <-time.After(10 * time.Second):
		t.Error("a provider that became ACTIVE is in no record")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second) // a boot that is not refused runs on
	defer cancel()
	if code := stopAndWait(t, w.f, done); code != ExitOK {
		t.Errorf("exit %d; stderr:\n%s", code, w.f.errb.String())
	}
	w, _ = swapFixture(t, ledgerRow("ledger", "t/two", ""))
	w.f.opt.Stores = stores
	if code := w.f.run(ctx); code != ExitRefused || !strings.Contains(w.f.errb.String(), "durable swap of ledger: t/late -> t/two") {
		t.Errorf("the boot with another provider: exit %d, stderr:\n%s", code, w.f.errb.String())
	}

	w, _ = swapFixture(t, ledgerRow("ledger", "t/one", "")+ledgerRow("stuck", "t/stuck", ""))
	stuck := toy(toySpec{id: "t/stuck", apply: func(c *kernel.Context, _ any) error { <-c.Std().Done(); return c.Std().Err() }})
	w.f.reg.Modules[stuck.ID] = stuck
	w.f.opt.KeepStores = func(m map[string][]string) { stores = m; w.f.signal <- syscall.SIGTERM }
	if code := w.f.run(t.Context()); code != ExitOK || fmt.Sprint(stores) != "map[ledger:[t/one]]" || slices.Contains(w.f.phases(), PhaseRunning) {
		t.Errorf("a process that stops before its verdict: exit %d, phases %v, and keeps %v", code, w.f.phases(), stores)
	}

	// Boot's observer lost the event that a provider is ACTIVE, and finds it in the tree.
	w = newSwapWorld(t, ledgerRow("ledger", "t/one", ""))
	pc := w.pc.(*profileContext)
	pc.mu.Lock()
	pc.stores = nil
	pc.mu.Unlock()
	if err := (&run{root: w.root, pc: pc}).resync(t.Context()); err != nil {
		t.Fatal(err)
	}
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if fmt.Sprint(pc.stores) != "map[ledger:[t/one]]" {
		t.Errorf("after an overflow of the observer the record is %v", pc.stores)
	}
}

// A provider that registered no Drained() counts as not drained, so a swap away from it
// fails closed, at admit and before the batch, and the answers list it.
func TestProviderWithoutRegistrationIsNotDrained(t *testing.T) {
	w := newSwapWorld(t, ledgerRow("ledger", "t/mute", ""))
	next := w.compose(ledgerRow("ledger", "t/one", ""))
	_, admit := w.pc.Admit(t.Context(), next)
	end, begin := w.pc.BeginSwap(t.Context(), w.pc.Committed(), next)
	for name, err := range map[string]error{"Admit": admit, "BeginSwap": begin} {
		if bad := refusedSwap(err, "t/mute"); bad != "" || !strings.Contains(err.Error(), "registered no Drained()") {
			t.Errorf("%s: %v %s", name, err, bad)
		}
	}
	if end != nil {
		t.Error("a refused BeginSwap returned an end")
	}
	want := []launch.DrainedAnswer{{Key: "ledger", Definition: "ledger-store", Row: "ledger", Plugin: "t/mute"}}
	if got := w.pc.Drained(t.Context()); !slices.Equal(got, want) {
		t.Errorf("Drained = %+v, want %+v", got, want)
	}
}

// Between the check and the batch intake can write. The disposer of the registration asks
// once more, after the provider quiesced, and end reports an answer that is not true
// (ADR-064 decision 30).
func TestDisposerAnswerFailsTheSwap(t *testing.T) {
	// begin starts a drained swap from t/one to rows and returns its end.
	begin := func(t *testing.T, ctx context.Context, w *swapWorld, rows string) func(bool) error {
		t.Helper()
		end, err := w.pc.BeginSwap(ctx, w.pc.Committed(), w.compose(rows))
		if err != nil || w.calls() != 1 {
			t.Fatalf("BeginSwap = %v after %d calls", err, w.calls())
		}
		return end
	}
	to, one := ledgerRow("ledger", "t/two", ""), ledgerRow("ledger", "t/one", "")
	for name, answer := range map[string]func(context.Context) (bool, error){
		"a write landed": no,
		"the last ask fails": func(context.Context) (bool, error) {
			return true, errors.New("the last ask fails")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSwapWorld(t, one)
			end := begin(t, t.Context(), w, to)
			w.says(answer)
			w.dispose("ledger")
			if bad := refusedSwap(end(true), "t/one"); bad != "" {
				t.Error(bad)
			}
			if w.calls() != 2 {
				t.Errorf("Drained() was asked %d times, want before the batch and in the disposer", w.calls())
			}
		})
	}
	t.Run("end waits for the disposer", func(t *testing.T) {
		w := newSwapWorld(t, one)
		end := begin(t, t.Context(), w, "")
		entered, release := make(chan struct{}), make(chan struct{})
		w.says(func(context.Context) (bool, error) { close(entered); <-release; return false, nil })
		w.dispose("ledger")
		got := make(chan error, 1)
		go func() { got <- end(true) }()
		<-entered
		select {
		case err := <-got:
			t.Errorf("end = %v before the disposer had its answer", err)
		case <-time.After(20 * time.Millisecond):
		}
		close(release)
		if bad := refusedSwap(<-got, "t/one"); bad != "" {
			t.Error(bad)
		}
	})
	t.Run("a drained provider passes", func(t *testing.T) {
		w := newSwapWorld(t, one)
		end := begin(t, t.Context(), w, to)
		w.dispose("ledger")
		if err := end(true); err != nil || w.calls() != 2 {
			t.Errorf("end = %v after %d calls", err, w.calls())
		}
	})
	t.Run("a refused batch disarms", func(t *testing.T) {
		w := newSwapWorld(t, one)
		end := begin(t, t.Context(), w, to)
		w.says(no)
		if err := end(false); err != nil {
			t.Errorf("end of a refused batch = %v", err)
		}
		w.dispose("ledger")
		w.awaitNoRegistration()
		if w.calls() != 1 {
			t.Errorf("Drained() was asked %d times: a disposer stayed armed after end", w.calls())
		}
	})
	t.Run("no answer is not true", func(t *testing.T) {
		w := newSwapWorld(t, one)
		ctx, cancel := context.WithCancel(t.Context())
		end := begin(t, ctx, w, to)
		cancel()
		if err := end(true); !strings.Contains(refusedSwapText(err), "gave no answer") {
			t.Errorf("end with no answer = %v", err)
		}
	})
	// The operator accepts the loss of the definition, so nothing is asked but what Admit reports,
	// and what the disposer would find is no error (ADR-066 decision 17).
	t.Run("a loss that is accepted", func(t *testing.T) {
		w := newSwapWorld(t, one)
		w.says(no)
		next := w.compose(to)
		next.AcceptLoss = []string{"other", "ledger-store"}
		a, err := w.pc.Admit(t.Context(), next)
		if want := []launch.DrainedAnswer{{Key: "ledger", Definition: "ledger-store", Row: "ledger", Plugin: "t/one", Registered: true}}; err != nil || !slices.Equal(a.Losses, want) {
			t.Fatalf("Admit = %+v, %v; want the losses %+v", a, err, want)
		}
		end, err := w.pc.BeginSwap(t.Context(), w.pc.Committed(), next)
		if err != nil {
			t.Fatal(err)
		}
		w.dispose("ledger")
		w.awaitNoRegistration()
		if err := end(true); err != nil || w.calls() != 1 {
			t.Errorf("end = %v after %d calls, want one of Admit", err, w.calls())
		}
	})
	t.Run("the loss of another definition", func(t *testing.T) {
		w := newSwapWorld(t, one)
		w.says(no)
		next := w.compose(to)
		next.AcceptLoss = []string{"ledger", ""} // the key, and nothing
		a, admit := w.pc.Admit(t.Context(), next)
		_, begin := w.pc.BeginSwap(t.Context(), w.pc.Committed(), next)
		for name, err := range map[string]error{"Admit": admit, "BeginSwap": begin} {
			if bad := refusedSwap(err, "t/one"); bad != "" || len(a.Losses) != 0 {
				t.Errorf("%s: %v %s, losses %+v", name, err, bad, a.Losses)
			}
		}
	})
	t.Run("a swap of nothing", func(t *testing.T) {
		w := newSwapWorld(t, one)
		c := w.pc.Committed()
		end, err := w.pc.BeginSwap(t.Context(), c, c)
		if err != nil || end(true) != nil || w.calls() != 0 {
			t.Errorf("BeginSwap = %v after %d calls", err, w.calls())
		}
		if _, err := w.pc.BeginSwap(t.Context(), c, launch.Composition{Digest: launch.Digest{9}}); err == nil {
			t.Error("BeginSwap took a composition that the launcher did not compose")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := w.pc.BeginSwap(ctx, c, c); !errors.Is(err, context.Canceled) {
			t.Errorf("BeginSwap with an ended context = %v", err)
		}
	})
}

// A provider that leaves by itself while BeginSwap asks it, with a write that lands after
// its answer, gives its last answer all the same: the registrations are armed before they
// are asked (ADR-064 decision 30).
func TestProviderThatLeavesWhileItIsAskedAnswersOnceMore(t *testing.T) {
	w := newSwapWorld(t, ledgerRow("ledger", "t/one", ""))
	next := w.compose(ledgerRow("ledger", "t/two", ""))
	w.says(func(context.Context) (bool, error) {
		w.says(no)
		w.dispose("ledger")
		w.awaitNoRegistration()
		return true, nil
	})
	end, err := w.pc.BeginSwap(t.Context(), w.pc.Committed(), next)
	if err != nil {
		t.Fatal(err)
	}
	if bad := refusedSwap(end(true), "t/one"); bad != "" {
		t.Error(bad)
	}
}

// A store that does not answer holds nothing up: each ask has a bound of its own, and an
// ask that reaches it is not true. The queue of reload has one worker, so one without a
// bound would hold every later operation (ADR-064 decision 30).
func TestDrainedThatDoesNotAnswerIsNotDrained(t *testing.T) {
	w := newSwapWorld(t, ledgerRow("ledger", "t/one", ""))
	next := w.compose(ledgerRow("ledger", "t/two", ""))
	w.says(func(ctx context.Context) (bool, error) { <-ctx.Done(); return true, ctx.Err() })
	ctx, cancel := context.WithTimeout(t.Context(), 6*drainedBound)
	defer cancel()
	var wg sync.WaitGroup
	for name, ask := range map[string]func() error{
		"Admit": func() error { _, err := w.pc.Admit(ctx, next); return err },
		"BeginSwap": func() error {
			_, err := w.pc.BeginSwap(ctx, w.pc.Committed(), next)
			return err
		},
		"Drained": func() error {
			if got := w.pc.Drained(ctx); len(got) != 1 || got[0].Drained || got[0].Err == "" {
				return fmt.Errorf("Drained = %+v", got)
			}
			return nil
		},
	} {
		wg.Go(func() {
			start := time.Now()
			err := ask()
			if bad := refusedSwap(err, "t/one"); name != "Drained" && bad != "" || name == "Drained" && err != nil {
				t.Errorf("%s: %v %s", name, err, bad)
			}
			if took := time.Since(start); took > 3*drainedBound {
				t.Errorf("%s took %s", name, took)
			}
		})
	}
	wg.Wait()
}

// refusedSwapText is the text of err where it is the refusal of a swap, "" otherwise.
func refusedSwapText(err error) string {
	if !errors.Is(err, launch.ErrNotDrained) {
		return ""
	}
	return err.Error()
}

// awaitNoRegistration waits until every registration left, without asking one.
func (w *swapWorld) awaitNoRegistration() {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); len(w.dr.Inventory()) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("still registered: %v", w.dr.Inventory())
		}
	}
}

// boot takes a registration for a durable-class key alone, and names the key that it
// refuses (ADR-064 decision 30).
func TestDrainedRefusesAKeyOfNoDurableClass(t *testing.T) {
	w := newSwapWorld(t, ledgerRow("ledger", "t/one", ""))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.plain == nil || !strings.Contains(w.plain.Error(), plainKey.Name()) || !strings.Contains(w.plain.Error(), "durable") {
		t.Errorf("Register of a key of no durable class = %v", w.plain)
	}
}

// Drained answers for each durable-class key and row of the committed composition with
// what its provider says now, and for nothing once the launcher is released.
func TestDrainedAnswersPerKeyAndRow(t *testing.T) {
	var w *swapWorld
	t.Cleanup(func() { // after the stop that newSwapWorld registers
		if got := w.pc.Drained(context.Background()); got != nil {
			t.Errorf("Drained after release = %+v", got)
		}
	})
	w = newSwapWorld(t, ledgerRow("ledger", "t/one", "")+ledgerRow("store", "t/store", "")+ledgerRow("off", "t/two", ", enabled: false"))
	ask := func(answer func(context.Context) (bool, error)) []launch.DrainedAnswer {
		w.says(answer)
		return w.pc.Drained(t.Context())
	}
	base := launch.DrainedAnswer{Key: "ledger", Definition: "ledger-store", Row: "ledger", Plugin: "t/one", Registered: true}
	held, empty, failed := base, base, base
	empty.Drained, failed.Err = true, "the store does not answer"
	for _, tc := range []struct {
		answer func(context.Context) (bool, error)
		want   launch.DrainedAnswer
	}{{no, held}, {yes, empty}, {func(context.Context) (bool, error) { return true, errors.New(failed.Err) }, failed}} {
		if got := ask(tc.answer); !slices.Equal(got, []launch.DrainedAnswer{tc.want}) {
			t.Errorf("Drained = %+v, want %+v", got, tc.want)
		}
	}
}

// The registration is one per key and provider row, so two rows of one plugin each have
// theirs. Both read the one store of the plugin: all of them must be true.
func TestTwoRowsOfOneProviderEachRegister(t *testing.T) {
	second := ledgerRow("second", "t/one", ", isolate: [ledger, plainLedger]")
	both := ledgerRow("ledger", "t/one", "") + second
	w := newSwapWorld(t, both)
	if got := rowsByID(w.f.lastStatus().Rows); got["ledger"].State != StateActive || got["second"].State != StateActive {
		t.Fatalf("rows = %+v", got)
	}
	w.says(no)
	if got := w.pc.Drained(t.Context()); len(got) != 2 || got[0].Row != "ledger" || got[1].Row != "second" || !got[1].Registered {
		t.Fatalf("Drained = %+v", got)
	}
	w.says(yes)
	end, err := w.pc.BeginSwap(t.Context(), w.pc.Committed(), w.compose(second))
	if err != nil {
		t.Fatal(err)
	}
	w.says(no)
	w.dispose("ledger")
	if bad := refusedSwap(end(true), "t/one"); bad != "" {
		t.Error(bad)
	}
}
