// SPDX-License-Identifier: Apache-2.0

package blobdir

import (
	"errors"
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

// Each directory is synced after the rename, and a disk that refuses is an error of the Put.
func TestADiskThatRefusesTheNameFailsThePut(t *testing.T) {
	const object = "objects/acme/o/n/a/b"
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	var fails error
	r := &row{sync: func(f *os.File) error {
		if _, err := dir.Lstat(object); err != nil {
			t.Errorf("%s is synced before the object has its name", f.Name())
		}
		return errors.Join(fails, f.Sync())
	}}
	put := func() error {
		f, tmp, err := r.create(dir)
		if err != nil {
			t.Fatal(err)
		}
		return errors.Join(f.Close(), r.rename(dir, tmp, object))
	}
	if err := put(); err != nil {
		t.Error(err)
	}
	fails = errors.New("the disk is gone")
	if err := put(); !errors.Is(err, fails) {
		t.Errorf("a Put whose name is not on the disk ends with %v", err)
	}
}
