// SPDX-License-Identifier: Apache-2.0
// Adapted from the Cordis lifecycle model; see NOTICE.

package kernel

import (
	"reflect"
	"testing"
)

type entryObservation struct {
	entry      Entry
	ok         bool
	extended   Entry
	extendedOK bool
}

// EntryOf reads the registered Plugin entry of a context (ADR-064 decision 3).
// A copy and another mount of the same defined value share it, another definition
// or a root context has its own, and the Entry is opaque and comparable.
func TestEntryOfReadsTheRegisteredPluginEntry(t *testing.T) {
	r := newKernel(t)
	read := func(ch chan<- entryObservation) func(*Context, any) error {
		return func(c *Context, _ any) error {
			e, ok := EntryOf(c)
			x, xok := EntryOf(c.Extend())
			ch <- entryObservation{entry: e, ok: ok, extended: x, extendedOK: xok}
			return nil
		}
	}
	firstCh := make(chan entryObservation, 1)
	first := Define(Plugin{ID: "entry/reader", Apply: read(firstCh)})
	want(t, r.Plugin(first, nil), Active)
	firstObs := <-firstCh

	copyCh := make(chan entryObservation, 1)
	copied := first
	copied.ID = "entry/reader-copy"
	copied.Apply = read(copyCh)
	want(t, r.Plugin(copied, nil), Active)
	copiedObs := <-copyCh

	otherCh := make(chan entryObservation, 1)
	other := Define(Plugin{ID: first.ID, Apply: read(otherCh)})
	want(t, r.Plugin(other, nil), Active)
	otherObs := <-otherCh

	againCh := make(chan entryObservation, 1)
	again := Define(first)
	again.ID = "entry/reader-again"
	again.Apply = read(againCh)
	want(t, r.Plugin(again, nil), Active)
	againObs := <-againCh

	rootEntry, rootOK := EntryOf(r.Context())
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

	var zero Entry
	if zero == firstObs.entry {
		t.Fatal("the zero Entry names a plugin entry")
	}
	seen := map[Entry]string{firstObs.entry: "first", otherObs.entry: "other", rootEntry: "root"}
	if len(seen) != 3 || seen[firstObs.entry] != "first" || seen[otherObs.entry] != "other" || seen[rootEntry] != "root" {
		t.Fatalf("entries as map keys = %v", seen)
	}
	typ := reflect.TypeOf(Entry{})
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
		if f.Type == reflect.TypeFor[*Context]() {
			t.Fatalf("Entry stores its context in field %s", f.Name)
		}
	}
}

// EntryOf returns no entry for a nil context or a context without one.
func TestEntryOfReturnsAnEntryOnlyForAContextWithOne(t *testing.T) {
	if e, ok := EntryOf(nil); ok || e != (Entry{}) {
		t.Fatalf("EntryOf(nil) = %v, %v", e, ok)
	}
	if e, ok := EntryOf(&Context{}); ok || e != (Entry{}) {
		t.Fatalf("EntryOf(a context without an entry) = %v, %v", e, ok)
	}
	tip := new(entryToken)
	if e, ok := EntryOf(&Context{entry: tip}); !ok || e.token != tip {
		t.Fatalf("EntryOf(a context with an entry) = %v, %v", e, ok)
	}
}

// A ProvideFor view reads the resolving consumer's entry from the caller context,
// not the provider's entry or the provider's context.
func TestEntryOfReadsTheCallerEntryInAProvideForView(t *testing.T) {
	r := newKernel(t)
	svc := NewKey[string]("entry.view", 0, ConsumerBound())
	type viewObservation struct {
		entry      Entry
		ok         bool
		extended   Entry
		extendedOK bool
		sameCtx    bool
	}
	providerCh := make(chan entryObservation, 1)
	viewCh := make(chan viewObservation, 1)
	provider := Define(Plugin{ID: "entry/provider", Provides: []AnyKey{svc}, Apply: func(c *Context, _ any) error {
		e, ok := EntryOf(c)
		providerCh <- entryObservation{entry: e, ok: ok}
		return svc.ProvideFor(c, func(caller *Context) string {
			e, ok := EntryOf(caller)
			x, xok := EntryOf(caller.Extend())
			viewCh <- viewObservation{entry: e, ok: ok, extended: x, extendedOK: xok, sameCtx: caller == c}
			return "view"
		})
	}})
	want(t, r.Plugin(provider, nil), Active)
	consumerCh := make(chan entryObservation, 1)
	consumer := Define(Plugin{ID: "entry/consumer", Inject: []Dep{Need(svc)}, Apply: func(c *Context, _ any) error {
		e, ok := EntryOf(c)
		consumerCh <- entryObservation{entry: e, ok: ok}
		svc.Of(c)
		return nil
	}})
	want(t, r.Plugin(consumer, nil), Active)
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
