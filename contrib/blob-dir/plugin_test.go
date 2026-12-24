// SPDX-License-Identifier: Apache-2.0

package blobdir_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	blobdir "github.com/mutex-solutions/aiops-platform/contrib/blob-dir"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) { conformance.Run(t, MountBlob) }

// MountBlob is the mount that step 5 of plugin check looks up by its name: the row on an empty
// directory of its own.
func MountBlob(t *testing.T) *conformance.Env {
	return mount(t, map[string]any{"dir": t.TempDir()})
}

func mount(t *testing.T, cfg map[string]any) *conformance.Env {
	t.Helper()
	launcher, lp := launchfake.New()
	root := kerneltest.New(t)
	site := conformance.NewSite(t, root)
	launcher.TableFn = site.Table(blobdir.ID)
	kerneltest.Mount(root, lp, site.Durable())
	return &conformance.Env{Provider: site.Provider(t, launcher, blobdir.Plugin, cfg), Consumer: site.Consumer, Purge: site.Purge}
}

// files are the paths of the regular files below dir, and dirs those of its directories.
func paths(t *testing.T, dir string) (files, dirs []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, p)
		if err == nil && d.IsDir() {
			dirs = append(dirs, rel)
		} else {
			files = append(files, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, dirs
}

// An object is a file at aiops/<tenant>/<scope>/<key>, the scope that of the artifact of the
// row where it has one; no tenant leaves its segment, and no call leaves a file elsewhere. The
// last delete takes the directories with it, so that a key is free to be one of them.
func TestObjectsAreFiles(t *testing.T) {
	dir := t.TempDir()
	env := mount(t, map[string]any{"dir": dir, "maxObjectBytes": int64(4)})
	alone, packed := env.Consumer(t, conformance.One, "").Blob, env.Consumer(t, conformance.Pack, "acme/pack").Blob
	names := map[string]string{"default": "default", "a/b": "a%2Fb", "..": "%2E%2E"}
	var want []string
	for tenant, name := range names {
		ctx := tenantsfake.As(t.Context(), tenant)
		if err := errors.Join(alone.Put(ctx, "dir/a b.txt", nil), packed.Put(ctx, "k", []byte("1234"))); err != nil {
			t.Fatal(err)
		}
		if err := packed.Put(ctx, "k", []byte("12345")); !errors.Is(err, blob.ErrTooLarge) || !strings.Contains(err.Error(), "maxObjectBytes") {
			t.Errorf("a Put past the bound = %v; want ErrTooLarge and the field", err)
		}
		if v, _, err := packed.Get(ctx, "k"); err != nil || string(v) != "1234" {
			t.Errorf("Get = %q, %v; want the object that was there", v, err)
		}
		// dir is no object: other keys begin with it, so it is refused as one.
		if err := alone.Put(ctx, "dir", nil); err == nil {
			t.Error("an object takes the place of the directory of another one")
		}
		if _, ok, err := alone.Get(ctx, "dir"); ok || err != nil {
			t.Errorf("Get of a directory = %t, %v", ok, err)
		}
		if err := errors.Join(alone.Delete(ctx, "dir"), alone.Delete(ctx, "dir/a b.txt/under")); err != nil {
			t.Error(err)
		}
		want = append(want, "aiops/"+name+"/conformance/one/dir/a b.txt", "aiops/"+name+"/acme/pack/k")
	}
	files, _ := paths(t, dir)
	slices.Sort(want)
	slices.Sort(files)
	if !slices.Equal(files, want) {
		t.Errorf("the directory holds\n%q\nwant\n%q", files, want)
	}
	a := tenantsfake.As(t.Context(), "default")
	if err := errors.Join(alone.Delete(a, "dir/a b.txt"), alone.Put(a, "dir", []byte("v")), alone.Delete(a, "dir")); err != nil {
		t.Errorf("a key that was a directory: %v", err)
	}
	for tenant := range names {
		if err := errors.Join(env.Purge(tenantsfake.As(t.Context(), tenant), conformance.One), env.Purge(tenantsfake.As(t.Context(), tenant), "acme/pack")); err != nil {
			t.Error(err)
		}
	}
	if _, dirs := paths(t, dir); !slices.Equal(dirs, []string{".", "aiops", "partial"}) {
		t.Errorf("the purge of every scope leaves the directories %q", dirs)
	}
}

// An object is found again by the next activation, what a killed process left half written is
// gone with the first put, and without its directory a call and Drained() fail.
func TestAnotherActivation(t *testing.T) {
	dir := t.TempDir()
	a := tenantsfake.As(t.Context(), "default")
	if err := mount(t, map[string]any{"dir": dir}).Consumer(t, conformance.One, "").Blob.Put(a, "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "partial", "half"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v := mount(t, map[string]any{"dir": dir}).Consumer(t, conformance.One, "").Blob
	if got, ok, err := v.Get(a, "k"); err != nil || !ok || string(got) != "v" {
		t.Errorf("Get = %q, %t, %v", got, ok, err)
	}
	if err := v.Put(a, "k", nil); err != nil {
		t.Fatal(err)
	}
	if files, _ := paths(t, dir); len(files) != 1 {
		t.Errorf("the directory holds %q; want the object alone", files)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if ok, err := v.Drained(t.Context()); ok || err == nil {
		t.Errorf("Drained() without the directory = %t, %v; want an error", ok, err)
	}
	if err := v.Put(a, "k", nil); err == nil {
		t.Error("a Put makes the directory of the row")
	}
}

// A delete takes a directory that a put has just made or is about to use.
func TestPutsBesideDeletes(t *testing.T) {
	v, a := MountBlob(t).Consumer(t, conformance.One, "").Blob, tenantsfake.As(t.Context(), "default")
	var wg sync.WaitGroup
	for _, key := range []string{"a/b/one", "a/b/two", "a/three"} {
		wg.Go(func() {
			for range 200 {
				if err := errors.Join(v.Put(a, key, []byte(key)), v.Delete(a, key)); err != nil {
					t.Errorf("%s: %v", key, err)
					return
				}
			}
		})
	}
	wg.Wait()
	if ok, err := v.Drained(t.Context()); err != nil || !ok {
		t.Errorf("Drained() = %t, %v", ok, err)
	}
}

func TestConfig(t *testing.T) {
	for _, cfg := range []map[string]any{{}, {"dir": ""}, {"dir": t.TempDir(), "maxObjectBytes": int64(0)}} {
		_, lp := launchfake.New()
		root := kerneltest.New(t)
		kerneltest.Mount(root, lp)
		if err := root.Plugin(blobdir.Plugin, cfg).Await(t.Context()); err == nil {
			t.Errorf("the config %v is taken", cfg)
		}
	}
}
