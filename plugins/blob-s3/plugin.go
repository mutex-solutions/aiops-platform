// SPDX-License-Identifier: Apache-2.0

// Package blobs3 is the provider of the blob definition on an S3-compatible endpoint
// (03-c3-kernel.md:105; ADR-064 decision 16). An object is aiops/<tenant>/<plugin>/<key> in the
// one bucket of the row config, where <plugin> is the scope of the caller's row. The row dials
// nothing before the first call, so while the endpoint is away it stays ACTIVE and each call
// fails.
package blobs3

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/blob-s3/internal/s3"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loaderdef "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/blob-s3"

// Config is the row config. Everything under aiops/ in the bucket is the row's. The bucket
// keeps no old versions: in one that does, a deleted or purged object stays as a version that
// this row does not see.
type Config struct {
	// Endpoint is the address of the server, http or https, with no user and no query.
	Endpoint string `json:"endpoint" title:"S3 endpoint" description:"HTTP or HTTPS address of the S3 server with no credentials or query string."`
	Region   string `json:"region" default:"us-east-1" title:"S3 region" description:"Region used to sign requests to the bucket."`
	Bucket   string `json:"bucket" title:"Bucket name" description:"Bucket where the plugin stores objects under the aiops/ prefix."`
	// AccessKey and SecretKey are normally ${file:...} references. The key may read, write,
	// delete and list the bucket.
	AccessKey string `json:"accessKey" title:"S3 access key ID" description:"Required access key ID for the account that can read, write, delete, and list the bucket." aiops:"secret"`
	SecretKey string `json:"secretKey" title:"S3 secret access key" description:"Required secret access key paired with the access key ID for the bucket." aiops:"secret"`
	// MaxObjectBytes is the size of the largest object, which is held in memory whole.
	MaxObjectBytes int64 `json:"maxObjectBytes" default:"67108864" title:"Object size limit" description:"Maximum object size in bytes. Objects are held in memory in full."`
}

const (
	// root is the prefix of every object of the row (00-decisions.md:215).
	root = "aiops/"
	// maxPut is what one PUT of S3 takes.
	maxPut = 5 << 30
	// purgePage is how many objects one list of a purge asks for, the most that S3 gives.
	purgePage = 1000
	// purgeAgain is how often a purge deletes an object that the list still holds, and
	// purgePause the wait before each time.
	purgeAgain = 3
	purgePause = time.Second
	// unloadGrace is how long a call may go on once the row unloads. It is less than the drain
	// deadline of dist/limits.yaml, past which the kernel takes the row for leaked.
	unloadGrace = 3 * time.Second
)

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(launch.ModuleTableKey), kernel.Need(launch.DrainedKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{blob.Key},
	Validate: func(cfg *Config) error { _, err := clientConfig(cfg); return err },
	Apply:    apply,
})

// clientConfig checks cfg. An error names the field and never its value.
func clientConfig(cfg *Config) (s3.Config, error) {
	u, err := url.Parse(cfg.Endpoint)
	const lower, digits = "abcdefghijklmnopqrstuvwxyz", "0123456789"
	only := func(s, chars string) bool { return s != "" && strings.Trim(s, chars) == "" }
	switch {
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "":
		return s3.Config{}, errors.New("endpoint must be an http or https URL with a host")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return s3.Config{}, errors.New("endpoint must hold no user, query or fragment: the key goes in accessKey and secretKey")
	case !only(cfg.Region, lower+strings.ToUpper(lower)+digits+"-"):
		return s3.Config{}, errors.New("region must be letters, digits and hyphens")
	case len(cfg.Bucket) < 3 || len(cfg.Bucket) > 63 || !only(cfg.Bucket, lower+digits+".-") || strings.Trim(cfg.Bucket, ".-") != cfg.Bucket:
		return s3.Config{}, errors.New("bucket must be the name of a bucket: 3 to 63 lower-case letters, digits, dots and hyphens, with a letter or a digit at each end")
	case cfg.MaxObjectBytes < 1 || cfg.MaxObjectBytes > maxPut:
		return s3.Config{}, fmt.Errorf("maxObjectBytes must be from 1 to %d", int64(maxPut))
	}
	for field, v := range map[string]string{"accessKey": cfg.AccessKey, "secretKey": cfg.SecretKey} {
		if v == "" || strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return s3.Config{}, fmt.Errorf("%s must be printable ASCII with no space or line end, and not empty", field)
		}
	}
	return s3.Config{Endpoint: u, Region: cfg.Region, Bucket: cfg.Bucket, AccessKey: cfg.AccessKey, SecretKey: cfg.SecretKey, MaxObject: cfg.MaxObjectBytes}, nil
}

type row struct {
	act     *kernel.Context
	client  *s3.Client
	modules launch.ModuleTable
	took    metrics.Instrument

	mu    sync.Mutex
	calls map[*context.CancelCauseFunc]struct{} // those that run
	idle  chan struct{}                         // one slot: the last call may have ended
	over  bool                                  // the row has unloaded: a call ends at once
}

type view struct {
	r      *row
	caller *kernel.Context
}

func apply(c *kernel.Context, cfg *Config) error {
	cc, err := clientConfig(cfg)
	if err != nil {
		return err
	}
	r := &row{act: c, client: s3.New(cc), modules: launch.ModuleTableKey.Of(c), calls: map[*context.CancelCauseFunc]struct{}{}, idle: make(chan struct{}, 1),
		took: metrics.For(c).Histogram("aiops_blob_operation_seconds", "The time of an operation of blob.", nil, "operation", "outcome")}
	c.Go("blob-s3 unload", r.unload)
	// Before the registration of Drained(), whose disposer asks the store (ADR-064 decision 30).
	c.Defer("blob-s3 connections", func(context.Context) error { r.client.Close(); return nil })
	if err := blob.Key.ProvideFor(c, func(caller *kernel.Context) blob.Blob { return &view{r: r, caller: caller} }); err != nil {
		return err
	}
	if err := launch.DrainedKey.Of(c).Register(c, blob.Key, r.drained); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error { return sd.Key.Of(w).Declare(w, sd.KindBlob, r.reconcile) })
	return nil
}

// drained lists what is under aiops/, of every tenant and scope. It takes no lease on the row,
// so it answers from the disposer of its registration, after the row has quiesced (ADR-064
// decisions 29 and 30).
func (r *row) drained(ctx context.Context) (bool, error) {
	keys, err := r.client.List(ctx, root, 1)
	return err == nil && len(keys) == 0, err
}

// reconcile is what the row declares to durable. A prefix needs no making, and a purge deletes
// every object of scope and of the tenant of ctx, those that are written meanwhile included.
// A server that takes a delete and lists the object on ends it with an error.
// ponytail: one by one; the call that deletes a thousand when a scope holds many thousands.
func (r *row) reconcile(ctx context.Context, op sd.Operation, scope string) error {
	if op != sd.OpPurge {
		return nil
	}
	return r.call(ctx, func(ctx context.Context) error {
		prefix, err := prefix(ctx, scope)
		if err != nil {
			return err
		}
		first, again := "", 0
		for {
			keys, err := r.client.List(ctx, prefix, purgePage)
			if err != nil || len(keys) == 0 {
				return err
			}
			if keys[0] != first {
				first, again = keys[0], 0
			} else if again++; again == purgeAgain {
				return fmt.Errorf("blob-s3: the server deletes an object and still lists it, after %d tries, with %d objects in the page", again, len(keys))
			} else if err := pause(ctx, purgePause); err != nil {
				return err
			}
			for _, key := range keys {
				if err := r.client.Delete(ctx, key); err != nil {
					return err
				}
			}
		}
	})
}

// pause waits for d, or returns the error of ctx when that ends first.
func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// prefix is where the objects of scope and of the tenant of ctx are. A scope is always
// owner/name and a tenant one segment, so no prefix begins another.
func prefix(ctx context.Context, scope string) (string, error) {
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		return "", blob.ErrTenantRequired
	}
	tenant := url.PathEscape(h.Tenant())
	if strings.Trim(tenant, ".") == "" || blob.Reserved(tenant) { // "." and ".." are no name in a path
		tenant = strings.ReplaceAll(tenant, ".", "%2E")
	}
	return root + tenant + "/" + scope + "/", nil
}

// call runs fn under a lease on the row, with a context that ends with ctx, or a grace after the
// row begins to unload.
func (r *row) call(ctx context.Context, fn func(context.Context) error) error {
	leave, ok := r.act.Enter()
	if !ok {
		return fmt.Errorf("blob-s3 after release: %w", kernel.ErrInactive)
	}
	defer leave()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r.mu.Lock()
	r.calls[&cancel] = struct{}{}
	if r.over {
		cancel(kernel.ErrInactive)
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.calls, &cancel)
		r.mu.Unlock()
		select {
		case r.idle <- struct{}{}:
		default:
		}
	}()
	err := fn(ctx)
	if err != nil && errors.Is(context.Cause(ctx), kernel.ErrInactive) {
		return fmt.Errorf("blob-s3 unloads: %w", kernel.ErrInactive)
	}
	return err
}

// unload waits until the row unloads, gives the calls that run a grace and then ends them, so a
// server that does not answer cannot hold the unload past its deadline.
func (r *row) unload(ctx context.Context) error {
	<-ctx.Done()
	grace := time.NewTimer(unloadGrace)
	defer grace.Stop()
	for ended := false; ; {
		r.mu.Lock()
		if ended || len(r.calls) == 0 {
			r.over = true
			for cancel := range r.calls {
				(*cancel)(kernel.ErrInactive)
			}
			r.mu.Unlock()
			return nil
		}
		r.mu.Unlock()
		select {
		case <-r.idle:
		case <-grace.C:
			ended = true
		}
	}
}

// object runs an operation, fn, with the name of the object key of the caller's row and of the
// tenant of ctx.
func (v *view) object(ctx context.Context, operation, key string, fn func(context.Context, string) error) error {
	began, outcome := time.Now(), "ok"
	err := v.r.call(ctx, func(ctx context.Context) error {
		if err := blob.CheckKey(key); err != nil {
			return err
		}
		entry, _ := kernel.EntryOf(v.caller)
		origin, _ := loaderdef.OriginScope.From(v.caller)
		info, ok := v.r.modules.Lookup(entry, origin)
		if !ok || info.Scope == "" {
			return errors.New("blob-s3: the caller has no scope in the module table")
		}
		prefix, err := prefix(ctx, info.Scope)
		if err != nil {
			return err
		}
		if err := fn(ctx, prefix+key); errors.Is(err, s3.ErrTooLarge) {
			return fmt.Errorf("%w: maxObjectBytes of blob-s3 is %d", blob.ErrTooLarge, v.r.client.MaxObject)
		} else {
			return err
		}
	})
	if err != nil {
		outcome = "error"
	}
	v.r.took.Record(ctx, time.Since(began).Seconds(), operation, outcome)
	return err
}

func (v *view) Put(ctx context.Context, key string, value []byte) error {
	return v.object(ctx, "put", key, func(ctx context.Context, name string) error { return v.r.client.Put(ctx, name, value) })
}

func (v *view) Get(ctx context.Context, key string) (value []byte, found bool, err error) {
	err = v.object(ctx, "get", key, func(ctx context.Context, name string) (err error) {
		value, err = v.r.client.Get(ctx, name)
		found = err == nil
		if errors.Is(err, s3.ErrNotFound) {
			return nil
		}
		return err
	})
	return value, found, err
}

func (v *view) Delete(ctx context.Context, key string) error {
	return v.object(ctx, "delete", key, v.r.client.Delete)
}

func (v *view) Drained(ctx context.Context) (bool, error) { return v.r.drained(ctx) }
