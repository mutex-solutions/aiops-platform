// SPDX-License-Identifier: Apache-2.0

package blobdir

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// An object is there once Put returns, also where the host loses its power then: each directory on the
// way to it is synced behind the rename, since a file that is synced has no name yet. So is what a
// delete leaves.
func TestAnObjectIsOnTheDiskOnceItHasItsName(t *testing.T) {
	at := t.TempDir()
	dir, err := os.OpenRoot(at)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	var synced []string
	r := &row{sync: func(f *os.File) error {
		rel, _ := filepath.Rel(at, f.Name())
		synced = append(synced, rel)
		return f.Sync()
	}}
	f, tmp, err := r.create(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.rename(dir, tmp, "aiops/default/acme/pack/a/b"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"aiops/default/acme/pack/a", "aiops/default/acme/pack", "aiops/default/acme", "aiops/default", "aiops", "."}; !slices.Equal(synced, want) {
		t.Errorf("behind the rename the directories %q are synced, want %q", synced, want)
	}
	synced = nil
	if err := r.remove(dir, "aiops/default/acme/pack/a/b"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"aiops", "."}; !slices.Equal(synced, want) {
		t.Errorf("behind the delete the directories %q are synced, want %q", synced, want)
	}
}
