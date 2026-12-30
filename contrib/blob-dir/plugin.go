// SPDX-License-Identifier: Apache-2.0

// Package blobdir is contrib/blob-dir, a provider of blob on a local directory, for a site of one
// process that has no object store: an object is the file aiops/<tenant>/<scope>/<key> below one
// directory of the host. Every path is resolved inside that directory, so no key, scope or
// tenant leads out of it. A value is written beside the objects and renamed over the old one, so
// a reader sees the one or the other whole, and each call returns once its change is on the disk, with
// its name. The row touches nothing before the first call, so
// without its directory it stays ACTIVE and each call fails.
package blobdir

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"

	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "contrib/blob-dir"

// Config is the row config.
type Config struct {
	// Dir is the directory of the row, which nothing else writes. The operator makes it: a
	// row that made it would take a disk that is not mounted for an empty store.
	Dir string `json:"dir" title:"Storage directory" description:"An existing directory on the host, dedicated to this plugin row. Create it and mount any backing disk before enabling the row."`
	// MaxObjectBytes is the size of the largest object, which is held in memory whole.
	MaxObjectBytes int64 `json:"maxObjectBytes" default:"67108864" title:"Maximum object size (bytes)" description:"Limit in bytes for a single object. Each object is held in memory in full, so choose a limit that fits the available memory."`
}

// The directories below Dir: that of the objects, and that of the values that are written.
const (
	objects = "aiops"
	partial = "partial"
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey)},
	Provides: []kernel.AnyKey{blob.Key},
	Validate: func(cfg *Config) error {
		if cfg.Dir == "" || cfg.MaxObjectBytes < 1 {
			return errors.New("dir must name a directory, and maxObjectBytes be positive")
		}
		return nil
	},
	Apply: apply,
})

type row struct {
	act     *kernel.Context
	cfg     *Config
	modules launch.ModuleTable
	sync    func(*os.File) error // what puts a file on the disk

	// mu holds what renames, removes or lists, since a delete takes the directories that it
	// leaves empty and a put makes them.
	// ponytail: a lock of this process, so one process writes the directory.
	mu    sync.Mutex
	swept bool // partial holds no value of the activation before
}

func apply(c *kernel.Context, cfg *Config) error {
	r := &row{act: c, cfg: cfg, modules: launch.ModuleTableKey.Of(c), sync: (*os.File).Sync}
	if err := blob.Key.ProvideFor(c, func(caller *kernel.Context) blob.Blob { return &view{r, caller} }); err != nil {
		return err
	}
	if err := launch.DrainedKey.Of(c).Register(c, blob.Key, r.drained); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(durable.Key)}, func(w *kernel.Context) error {
		return durable.Key.Of(w).Declare(w, durable.KindBlob, r.reconcile)
	})
	return nil
}

// drained looks for one object of any tenant and scope. It takes no lease on the row, so it
// answers also from the disposer of its registration, after the row has quiesced.
func (r *row) drained(ctx context.Context) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	dir, err := os.OpenRoot(r.cfg.Dir)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	empty := true
	err = fs.WalkDir(dir.FS(), objects, func(p string, d fs.DirEntry, err error) error {
		if p == objects && errors.Is(err, fs.ErrNotExist) {
			return ctx.Err() // no object was ever put
		}
		if err = errors.Join(err, ctx.Err()); err != nil || d.IsDir() {
			return err
		}
		empty = false
		return fs.SkipAll
	})
	return empty && err == nil, err
}

// call runs fn on the directory of the row, under a lease on the row.
func (r *row) call(ctx context.Context, fn func(dir *os.Root) error) error {
	leave, ok := r.act.Enter()
	if !ok {
		return fmt.Errorf("blob-dir after release: %w", kernel.ErrInactive)
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := os.OpenRoot(r.cfg.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return fn(dir)
}

// reconcile is what the row declares to durable. A directory is made with its first object,
// and a purge drops that of scope and of the tenant of ctx.
func (r *row) reconcile(ctx context.Context, op durable.Operation, scope string) error {
	if op != durable.OpPurge {
		return nil
	}
	return r.call(ctx, func(dir *os.Root) error {
		at, err := place(ctx, scope)
		if err != nil {
			return err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		err = dir.RemoveAll(at)
		prune(dir, path.Dir(at))
		return errors.Join(err, r.settle(dir, path.Dir(at)))
	})
}

// place is the directory of scope and of the tenant of ctx. A tenant is one segment, and a
// scope is always owner/name, so no such directory is in another one.
func place(ctx context.Context, scope string) (string, error) {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return "", blob.ErrTenantRequired
	}
	tenant := url.PathEscape(h.Tenant())
	if strings.Trim(tenant, ".") == "" { // "." and ".." are no name of a directory
		tenant = strings.ReplaceAll(tenant, ".", "%2E")
	}
	return path.Join(objects, tenant, scope), nil
}

// prune removes at and what is above it, up to the first directory that holds something.
func prune(dir *os.Root, at string) {
	for at != objects {
		if err := dir.Remove(at); err != nil && !absent(err) {
			break
		}
		at = path.Dir(at)
	}
}

type view struct {
	r      *row
	caller *kernel.Context
}

// object runs fn with the path, below the directory of the row, of the object key of the
// caller's row and of the tenant of ctx.
func (v *view) object(ctx context.Context, key string, fn func(dir *os.Root, name string) error) error {
	return v.r.call(ctx, func(dir *os.Root) error {
		if err := blob.CheckKey(key); err != nil {
			return err
		}
		entry, _ := kernel.EntryOf(v.caller)
		origin, _ := loader.OriginScope.From(v.caller)
		info, ok := v.r.modules.Lookup(entry, origin)
		if !ok || info.Scope == "" {
			return errors.New("blob-dir: the caller has no scope in the module table")
		}
		at, err := place(ctx, info.Scope)
		if err != nil {
			return err
		}
		return fn(dir, path.Join(at, key))
	})
}

func (r *row) tooLarge() error {
	return fmt.Errorf("%w: maxObjectBytes of blob-dir is %d", blob.ErrTooLarge, r.cfg.MaxObjectBytes)
}

func (v *view) Put(ctx context.Context, key string, value []byte) error {
	return v.object(ctx, key, func(dir *os.Root, name string) error {
		if int64(len(value)) > v.r.cfg.MaxObjectBytes {
			return v.r.tooLarge()
		}
		f, tmp, err := v.r.create(dir)
		if err != nil {
			return err
		}
		_, err = f.Write(value)
		if err = errors.Join(err, v.r.sync(f), f.Close(), ctx.Err()); err == nil {
			err = v.r.rename(dir, tmp, name)
		}
		if err != nil {
			_ = dir.Remove(tmp)
		}
		return err
	})
}

// create makes the file that a value is written into. The first of an activation drops what
// a process that was killed left half written.
func (r *row) create(dir *os.Root) (f *os.File, tmp string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.swept {
		if err := dir.RemoveAll(partial); err != nil {
			return nil, "", err
		}
		r.swept = true
	}
	if err := dir.MkdirAll(partial, 0o700); err != nil {
		return nil, "", err
	}
	tmp = path.Join(partial, rand.Text())
	f, err = dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	return f, tmp, err
}

// rename makes the directory of name and gives name the file tmp. Of a key a and a key a/b it
// refuses the second one, as blob allows a store of paths.
func (r *row) rename(dir *os.Root, tmp, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := dir.MkdirAll(path.Dir(name), 0o700); err != nil {
		return err
	}
	if err := dir.Rename(tmp, name); err != nil {
		return err
	}
	return r.settle(dir, path.Dir(name))
}

// settle puts the directory at and each one above it on the disk, up to the root: a rename, a new
// directory and a removal are entries of the directory above, which a sync of the file leaves out. One
// that is gone was removed with what is above it.
// ponytail: all of them each time, since a put that failed may have left a new one unsynced.
func (r *row) settle(dir *os.Root, at string) error {
	for ; ; at = path.Dir(at) {
		f, err := dir.Open(at)
		if err == nil {
			err = errors.Join(r.sync(f), f.Close())
		}
		if err != nil && !absent(err) || at == "." {
			return err
		}
	}
}

// absent reports that err says that there is no object at a path: nothing, or an object
// where the path has a directory.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func (v *view) Get(ctx context.Context, key string) (value []byte, found bool, err error) {
	err = v.object(ctx, key, func(dir *os.Root, name string) error {
		f, err := dir.Open(name)
		if absent(err) {
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		if info, err := f.Stat(); err != nil || info.IsDir() { // other keys begin with this one
			return err
		}
		b, err := io.ReadAll(io.LimitReader(f, v.r.cfg.MaxObjectBytes+1))
		if int64(len(b)) > v.r.cfg.MaxObjectBytes {
			err = v.r.tooLarge()
		}
		if err == nil {
			value, found = b, true
		}
		return err
	})
	return value, found, err
}

func (v *view) Delete(ctx context.Context, key string) error {
	return v.object(ctx, key, v.r.remove)
}

// remove takes the object at name away, and the directories that it leaves empty.
func (r *row) remove(dir *os.Root, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	info, err := dir.Lstat(name)
	if absent(err) || err == nil && info.IsDir() {
		return nil
	}
	if err == nil {
		err = dir.Remove(name)
	}
	prune(dir, path.Dir(name))
	return errors.Join(err, r.settle(dir, path.Dir(name)))
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.r.drained(ctx) }
