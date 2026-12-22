// SPDX-License-Identifier: Apache-2.0

package kernels3

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

type entryObservation struct {
	entry      kernel.Entry
	ok         bool
	extended   kernel.Entry
	extendedOK bool
}

func newRoot(t testing.TB) *kernel.Root {
	t.Helper()
	r, err := kernel.New(kernel.Config{
		LoadDeadline:    2 * time.Second,
		DrainDeadline:   5 * time.Second,
		DisposeDeadline: 2 * time.Second,
		ArchiveLimit:    1024,
		EventWindow:     1 << 20,
		ObserverQueue:   1 << 16,
		OwnerInbox:      256,
		TerminalLimit:   64,
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := r.Close(ctx); err != nil {
			t.Errorf("kernel close: %v", err)
		}
	})
	return r
}

func wantActive(t testing.TB, f *kernel.Fiber) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := f.Await(ctx)
	state, serr := f.State(ctx)
	if state != kernel.Active || err != nil || serr != nil {
		t.Fatalf("fiber state = %s, await error = %v, state error = %v; want ACTIVE", state, err, serr)
	}
}

// EntryOf reads the registered Plugin entry of a context (ADR-064 decision 3).
// A copy and another mount of the same defined value share it, another definition
// or a root context has its own, and the Entry is opaque and comparable.
func TestEntryOfReadsTheRegisteredPluginEntry(t *testing.T) {
	r := newRoot(t)
	read := func(ch chan<- entryObservation) func(*kernel.Context, any) error {
		return func(c *kernel.Context, _ any) error {
			e, ok := kernel.EntryOf(c)
			x, xok := kernel.EntryOf(c.Extend())
			ch <- entryObservation{entry: e, ok: ok, extended: x, extendedOK: xok}
			return nil
		}
	}
	firstCh := make(chan entryObservation, 1)
	first := kernel.Define(kernel.Plugin{ID: "entry/reader", Apply: read(firstCh)})
	wantActive(t, r.Plugin(first, nil))
	firstObs := <-firstCh

	copyCh := make(chan entryObservation, 1)
	copied := first
	copied.ID = "entry/reader-copy"
	copied.Apply = read(copyCh)
	wantActive(t, r.Plugin(copied, nil))
	copiedObs := <-copyCh

	otherCh := make(chan entryObservation, 1)
	other := kernel.Define(kernel.Plugin{ID: first.ID, Apply: read(otherCh)})
	wantActive(t, r.Plugin(other, nil))
	otherObs := <-otherCh

	againCh := make(chan entryObservation, 1)
	again := kernel.Define(first)
	again.ID = "entry/reader-again"
	again.Apply = read(againCh)
	wantActive(t, r.Plugin(again, nil))
	againObs := <-againCh

	rootEntry, rootOK := kernel.EntryOf(r.Context())
	if !firstObs.ok || !firstObs.extendedOK || firstObs.entry != firstObs.extended {
		t.Fatalf("first entry = %v, %v; extended = %v, %v", firstObs.entry, firstObs.ok, firstObs.extended, firstObs.extendedOK)
	}
	if !copiedObs.ok || copiedObs.entry != firstObs.entry {
		t.Fatalf("copy entry = %v, %v; want %v", copiedObs.entry, copiedObs.ok, firstObs.entry)
	}
	if !otherObs.ok || otherObs.entry == firstObs.entry {
		t.Fatalf("other entry = %v, %v; want an entry distinct from %v", otherObs.entry, otherObs.ok, firstObs.entry)
	}
	if !againObs.ok || againObs.entry == firstObs.entry {
		t.Fatalf("redefined entry = %v, %v; want an entry distinct from %v", againObs.entry, againObs.ok, firstObs.entry)
	}
	if !rootOK || rootEntry == firstObs.entry {
		t.Fatalf("root entry = %v, %v; want an entry distinct from %v", rootEntry, rootOK, firstObs.entry)
	}

	var zero kernel.Entry
	if zero == firstObs.entry {
		t.Fatal("the zero Entry names a plugin entry")
	}
	seen := map[kernel.Entry]string{firstObs.entry: "first", otherObs.entry: "other", rootEntry: "root"}
	if len(seen) != 3 || seen[firstObs.entry] != "first" || seen[otherObs.entry] != "other" || seen[rootEntry] != "root" {
		t.Fatalf("entries as map keys = %v", seen)
	}
	typ := reflect.TypeOf(kernel.Entry{})
	if typ.Kind() != reflect.Struct || !typ.Comparable() {
		t.Fatalf("Entry type = %v, comparable = %v", typ, typ.Comparable())
	}
	if typ.NumMethod() != 0 {
		t.Fatalf("Entry exposes %d methods", typ.NumMethod())
	}
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.PkgPath == "" {
			t.Fatalf("Entry exposes field %s", f.Name)
		}
		if f.Type == reflect.TypeFor[*kernel.Context]() {
			t.Fatalf("Entry stores its context in field %s", f.Name)
		}
	}
}

// EntryOf returns no entry for a nil context or a context without one, and returns
// the entry of a context that has one.
func TestEntryOfReturnsAnEntryOnlyForAContextWithOne(t *testing.T) {
	if e, ok := kernel.EntryOf(nil); ok || e != (kernel.Entry{}) {
		t.Fatalf("EntryOf(nil) = %v, %v", e, ok)
	}
	if e, ok := kernel.EntryOf(&kernel.Context{}); ok || e != (kernel.Entry{}) {
		t.Fatalf("EntryOf(a context without an entry) = %v, %v", e, ok)
	}
	r := newRoot(t)
	root, ok := kernel.EntryOf(r.Context())
	if !ok || root == (kernel.Entry{}) {
		t.Fatalf("EntryOf(the root context) = %v, %v; want its entry", root, ok)
	}
}

// A ProvideFor view reads the resolving consumer's entry from the caller context,
// not the provider's entry or the provider's context.
func TestEntryOfReadsTheCallerEntryInAProvideForView(t *testing.T) {
	r := newRoot(t)
	svc := kernel.NewKey[string]("entry.view", 0)
	type viewObservation struct {
		entry      kernel.Entry
		ok         bool
		extended   kernel.Entry
		extendedOK bool
		sameCtx    bool
	}
	providerCh := make(chan entryObservation, 1)
	viewCh := make(chan viewObservation, 1)
	provider := kernel.Define(kernel.Plugin{ID: "entry/provider", Provides: []kernel.AnyKey{svc}, Apply: func(c *kernel.Context, _ any) error {
		e, ok := kernel.EntryOf(c)
		providerCh <- entryObservation{entry: e, ok: ok}
		return svc.ProvideFor(c, func(caller *kernel.Context) string {
			e, ok := kernel.EntryOf(caller)
			x, xok := kernel.EntryOf(caller.Extend())
			viewCh <- viewObservation{entry: e, ok: ok, extended: x, extendedOK: xok, sameCtx: caller == c}
			return "view"
		})
	}})
	wantActive(t, r.Plugin(provider, nil))
	consumerCh := make(chan entryObservation, 1)
	consumer := kernel.Define(kernel.Plugin{ID: "entry/consumer", Inject: []kernel.Dep{kernel.Need(svc)}, Apply: func(c *kernel.Context, _ any) error {
		e, ok := kernel.EntryOf(c)
		consumerCh <- entryObservation{entry: e, ok: ok}
		svc.Of(c)
		return nil
	}})
	wantActive(t, r.Plugin(consumer, nil))
	prov := <-providerCh
	cons := <-consumerCh
	view := <-viewCh
	if !prov.ok || !cons.ok || !view.ok || !view.extendedOK {
		t.Fatalf("entries absent: provider %v/%v, consumer %v/%v, view %v/%v extended %v/%v",
			prov.entry, prov.ok, cons.entry, cons.ok, view.entry, view.ok, view.extended, view.extendedOK)
	}
	if prov.entry == cons.entry {
		t.Fatalf("provider and consumer share entry %v", prov.entry)
	}
	if view.entry != cons.entry || view.extended != cons.entry {
		t.Fatalf("view entry = %v (extended %v), want consumer entry %v", view.entry, view.extended, cons.entry)
	}
	if view.sameCtx {
		t.Fatal("the ProvideFor view received the provider's context")
	}
}

// A dispatcher that kept a registrant's context resolves the registrant's view through Of,
// with the registrant's entry and not its own (ADR-064 decision 3, "Where the caller is
// read"): the view is that of the context, and holding one is a capability of in-process
// code. A provider reads the caller there alone, so what a method receives changes nothing.
func TestADispatcherReadsTheViewOfAContextThatItKept(t *testing.T) {
	r := newRoot(t)
	svc := kernel.NewKey[func(*kernel.Context) kernel.Entry]("entry.kept", 0)
	registry := kernel.NewKey[func(*kernel.Context)]("entry.registry", 0)
	provider := kernel.Define(kernel.Plugin{ID: "entry/kept-provider", Provides: []kernel.AnyKey{svc}, Apply: func(c *kernel.Context, _ any) error {
		return svc.ProvideFor(c, func(caller *kernel.Context) func(*kernel.Context) kernel.Entry {
			entry, _ := kernel.EntryOf(caller)
			return func(*kernel.Context) kernel.Entry { return entry }
		})
	}})
	var kept, own *kernel.Context
	dispatcher := kernel.Define(kernel.Plugin{ID: "entry/dispatcher", Inject: []kernel.Dep{kernel.Need(svc)}, Provides: []kernel.AnyKey{registry},
		Apply: func(c *kernel.Context, _ any) error {
			own = c
			return registry.Provide(c, func(registrant *kernel.Context) { kept = registrant })
		}})
	registrant := kernel.Define(kernel.Plugin{ID: "entry/registrant", Inject: []kernel.Dep{kernel.Need(svc), kernel.Need(registry)},
		Apply: func(c *kernel.Context, _ any) error { registry.Of(c)(c); return nil }})
	for _, p := range []kernel.Plugin{provider, dispatcher, registrant} {
		wantActive(t, r.Plugin(p, nil))
	}
	theirs, _ := kernel.EntryOf(kept)
	mine, _ := kernel.EntryOf(own)
	if theirs == mine {
		t.Fatal("the dispatcher and the registrant share an entry")
	}
	if got := svc.Of(kept)(own); got != theirs {
		t.Errorf("Of on the kept context reads the view of %v, want that of the registrant %v", got, theirs)
	}
	if got := svc.Of(own)(kept); got != mine {
		t.Errorf("the dispatcher's own view, given the registrant's context, reads %v, want %v", got, mine)
	}
}
