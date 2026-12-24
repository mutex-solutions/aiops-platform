// SPDX-License-Identifier: Apache-2.0

package events_test

import (
	"reflect"
	"slices"
	"testing"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
)

// The view holds what the definition says and nothing that settles another plugin's
// delivery, and an event has its place in the order of its tenant (ADR-064 decisions 12
// and 29).
func TestTheShapeOfTheView(t *testing.T) {
	view := reflect.TypeFor[events.Events]()
	var got []string
	for i := range view.NumMethod() {
		got = append(got, view.Method(i).Name)
	}
	if want := []string{"Drained", "EmitTx", "Subscribe"}; !slices.Equal(got, want) {
		t.Errorf("the methods of events.Events are %v, want %v", got, want)
	}
	if f, ok := reflect.TypeFor[events.Event]().FieldByName("Seq"); !ok || f.Type.Kind() != reflect.Int64 {
		t.Error("events.Event has no int64 Seq")
	}
}
