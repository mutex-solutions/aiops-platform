// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A change that was not kept returns only the notes true regardless of the write, the
// restore of an interrupted snapshot, and no note of the copied profile or of the plan;
// a kept change returns both of those notes (§4 (bw) N4; ADR-061 decisions 17 and 18).
func TestChangeKeepsNotesOnlyOfAKeptWrite(t *testing.T) {
	shipped := map[string][]byte{"profiles/dev/profile.yaml": []byte("bundles: [aiops-core]\n")}
	edit := func(ch *operations.Change) func(*layer, *state) error {
		return func(*layer, *state) error {
			ch.Notes = append(ch.Notes, "removed the leftover bundles/acme/connector-x, which no profile names (ADR-047 decision 10)")
			return nil
		}
	}
	f, _ := NewWith(Config{Shipped: shipped, Interrupted: true, Result: &reload.WireResult{ID: 8, Status: reload.RolledBack, Generation: 3}})
	keptFake, _ := NewWith(Config{Shipped: shipped})
	expectfail.Run(t, "the fake returns the notes of a change that was not kept", func(t testing.TB) {
		ch := operations.Change{}
		_, kept, err := f.change(t.Context(), filepath.Join(t.TempDir(), "home"), "dev", reload.CommandInstall, "acme/connector-x", &ch, edit(&ch))
		notes := strings.Join(ch.Notes, "\n")
		if kept || !errors.Is(err, operations.ErrSubmission) || strings.Contains(notes, "copied") || strings.Contains(notes, "leftover") {
			t.Errorf("a rolled back change: kept %v, %v, notes %q; want ErrSubmission, no note of the copy or the plan, and the restore note", kept, err, ch.Notes)
		}
		if !strings.Contains(notes, "restored the snapshot") {
			t.Errorf("notes %q; want the note that says an interrupted snapshot was restored", ch.Notes)
		}

		ch = operations.Change{}
		_, kept, err = keptFake.change(t.Context(), filepath.Join(t.TempDir(), "home"), "dev", reload.CommandInstall, "acme/connector-x", &ch, edit(&ch))
		notes = strings.Join(ch.Notes, "\n")
		if !kept || err != nil || !strings.Contains(notes, "copied the shipped profile dev") || !strings.Contains(notes, "leftover") {
			t.Errorf("a kept change: kept %v, %v, notes %q; want its copy note and its plan note", kept, err, ch.Notes)
		}
	})
}
