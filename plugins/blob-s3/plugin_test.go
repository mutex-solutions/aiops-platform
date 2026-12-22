// SPDX-License-Identifier: Apache-2.0

package blobs3_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	blobs3 "github.com/mutex-solutions/aiops-platform/plugins/blob-s3"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The name of an object is aiops/<tenant>/<scope>/<key>, the scope that of the artifact of the
// row where it has one, and no tenant leaves its segment.
func TestObjectNames(t *testing.T) {
	s := newStub(t)
	env := mount(t, s.config())
	alone, packed := env.Consumer(t, conformance.One, "").Blob, env.Consumer(t, conformance.Pack, "acme/pack").Blob
	for _, tenant := range []string{"default", "a/b", "..", "ü", "acme.versions"} {
		if err := errors.Join(alone.Put(tenantsfake.As(t.Context(), tenant), "dir/a b.txt", nil), packed.Put(tenantsfake.As(t.Context(), tenant), "k", nil)); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	for _, tenant := range []string{"default", "a%2Fb", "%2E%2E", "%C3%BC", "acme%2Eversions"} {
		want = append(want, "aiops/"+tenant+"/conformance/one/dir/a b.txt", "aiops/"+tenant+"/acme/pack/k")
	}
	slices.Sort(want)
	if got := s.names(); !slices.Equal(got, want) {
		t.Errorf("the bucket holds\n%q\nwant\n%q", got, want)
	}
}

// A purge goes on over every page, and takes what is written while it runs.
func TestPurgeEmptiesThePrefix(t *testing.T) {
	s := newStub(t)
	env := mount(t, s.config())
	v, a := env.Consumer(t, conformance.One, "").Blob, tenantsfake.As(t.Context(), "acme")
	for i := range 3*s.page + 1 {
		if err := v.Put(a, fmt.Sprintf("k%d", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	late := true
	s.intercept(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodDelete && late {
			late = false
			s.mu.Lock()
			s.buckets["given"]["aiops/acme/conformance/one/a-late-one"] = []byte{}
			s.mu.Unlock()
		}
		return false
	})
	if err := env.Purge(a, conformance.One); err != nil || late || len(s.names()) != 0 {
		t.Errorf("Purge = %v and leaves %q", err, s.names())
	}
	s.intercept(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusForbidden)
		}
		return r.Method == http.MethodDelete
	})
	if err := v.Put(a, "k", nil); err != nil {
		t.Fatal(err)
	}
	if err := env.Purge(a, conformance.One); err == nil {
		t.Error("a purge whose delete is refused reports no error")
	}
}

// A server that takes a delete and lists the object on ends the purge with an error soon, and
// is not asked again at full speed.
func TestPurgeEndsWhereNothingIsDeleted(t *testing.T) {
	for name, status := range map[string]int{"taken": http.StatusNoContent, "a bare 404": http.StatusNotFound} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStub(t)
			env := mount(t, s.config())
			a := tenantsfake.As(t.Context(), "acme")
			if err := env.Consumer(t, conformance.One, "").Blob.Put(a, "k", nil); err != nil {
				t.Fatal(err)
			}
			var deletes atomic.Int32
			s.intercept(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodDelete {
					deletes.Add(1)
					w.WriteHeader(status)
				}
				return r.Method == http.MethodDelete
			})
			ctx, stop := context.WithTimeout(a, 20*time.Second)
			defer stop()
			if err := env.Purge(ctx, conformance.One); err == nil || ctx.Err() != nil || deletes.Load() > 5 {
				t.Errorf("Purge = %v after %d deletes, and its context %v; want an error of its own after a few", err, deletes.Load(), ctx.Err())
			}
		})
	}
}

func TestBoundOfAnObject(t *testing.T) {
	s := newStub(t)
	cfg := s.config()
	cfg["maxObjectBytes"] = int64(4)
	v, a := mount(t, cfg).Consumer(t, conformance.One, "").Blob, tenantsfake.As(t.Context(), "acme")
	if err := v.Put(a, "k", []byte("1234")); err != nil {
		t.Fatal(err)
	}
	if err := v.Put(a, "k", []byte("12345")); !errors.Is(err, blob.ErrTooLarge) || !strings.Contains(err.Error(), "maxObjectBytes") {
		t.Errorf("Put past the bound = %v; want ErrTooLarge and the field", err)
	}
	if got, ok, err := v.Get(a, "k"); err != nil || !ok || string(got) != "1234" {
		t.Errorf("Get = %q, %t, %v; want the object that was there", got, ok, err)
	}
	s.mu.Lock()
	s.buckets["given"]["aiops/acme/conformance/one/k"] = []byte("12345") // from a time of a higher bound
	s.mu.Unlock()
	if got, ok, err := v.Get(a, "k"); !errors.Is(err, blob.ErrTooLarge) || ok || got != nil {
		t.Errorf("Get past the bound = %q, %t, %v; want ErrTooLarge", got, ok, err)
	}
}

// An endpoint that is away fails each call and not the row, and Drained() with an error, never
// with an answer. The row serves again with the endpoint.
func TestOutage(t *testing.T) {
	s := newStub(t)
	s.intercept(func(w http.ResponseWriter, _ *http.Request) bool { panic(http.ErrAbortHandler) })
	env := mount(t, s.config()) // which waits for ACTIVE
	v, a := env.Consumer(t, conformance.One, "").Blob, tenantsfake.As(t.Context(), "acme")
	_, found, gerr := v.Get(a, "k")
	drained, derr := v.Drained(t.Context())
	for call, err := range map[string]error{"Put": v.Put(a, "k", nil), "Get": gerr, "Delete": v.Delete(a, "k"), "Drained": derr, "purge": env.Purge(a, conformance.One)} {
		if err == nil || strings.Contains(err.Error(), stubSecret) || strings.Contains(err.Error(), stubID) {
			t.Errorf("%s while the endpoint is away = %v; want an error with no key", call, err)
		}
	}
	if found || drained {
		t.Errorf("found %t, drained %t while the endpoint is away", found, drained)
	}
	s.intercept(nil)
	if err := v.Put(a, "k", nil); err != nil {
		t.Errorf("Put once the endpoint is back = %v", err)
	}
}

// A server that takes a call and never answers cannot hold the row past its drain deadline,
// which would make the kernel take it for leaked.
func TestUnloadEndsACallThatHangs(t *testing.T) {
	s := newStub(t)
	arrived := make(chan struct{})
	s.intercept(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut {
			close(arrived)
			<-r.Context().Done()
		}
		return r.Method == http.MethodPut
	})
	env := mount(t, s.config())
	v, a := env.Consumer(t, conformance.One, "").Blob, tenantsfake.As(context.Background(), "acme")
	put := make(chan error, 1)
	go func() { put <- v.Put(a, "k", nil) }()
	select {
	case <-arrived:
	case err := <-put:
		t.Fatalf("the call ends before the server has it: %v", err)
	}
	at := time.Now()
	if ok, err := env.Provider.Disposed(t); err != nil || !ok {
		t.Errorf("Drained() in the disposer = %t, %v", ok, err)
	}
	if took := time.Since(at); took > 8*time.Second {
		t.Errorf("the unload took %s", took)
	}
	if err := <-put; !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the call that hung = %v; want ErrInactive", err)
	}
}

// A call that the server is busy with when the row unloads has its answer.
func TestUnloadWaitsForACallThatEnds(t *testing.T) {
	s := newStub(t)
	arrived := make(chan struct{})
	s.intercept(func(http.ResponseWriter, *http.Request) bool {
		close(arrived)
		time.Sleep(200 * time.Millisecond)
		s.intercept(nil)
		return false
	})
	env := mount(t, s.config())
	v, a := env.Consumer(t, conformance.One, "").Blob, tenantsfake.As(context.Background(), "acme")
	put := make(chan error, 1)
	go func() { put <- v.Put(a, "k", nil) }()
	select {
	case <-arrived:
	case err := <-put:
		t.Fatalf("the call ends before the server has it: %v", err)
	}
	if ok, err := env.Provider.Disposed(t); err != nil || ok {
		t.Errorf("Drained() in the disposer = %t, %v; want false, since the call put an object", ok, err)
	}
	if err := <-put; err != nil {
		t.Errorf("the call under way = %v", err)
	}
}

// Without durable the row serves as before: it declares nothing.
func TestServesWithoutDurable(t *testing.T) {
	launcher, lp := launchfake.New()
	root := kerneltest.New(t)
	site := conformance.NewSite(t, root)
	launcher.TableFn = site.Table(blobs3.ID)
	kerneltest.Mount(root, lp)
	site.Provider(t, launcher, blobs3.Plugin, newStub(t).config())
	if err := site.Consumer(t, conformance.One, "").Blob.Put(tenantsfake.As(t.Context(), "acme"), "k", nil); err != nil {
		t.Error(err)
	}
}

// Each fault of the row config is refused with its field and never with its value.
func TestConfig(t *testing.T) {
	good := map[string]any{"endpoint": "https://s3.example.test:9000/storage", "bucket": "a-bucket", "accessKey": "an/id", "secretKey": "a+secret/key="}
	try := func(change map[string]any) error {
		cfg := maps.Clone(good)
		maps.Copy(cfg, change)
		_, lp := launchfake.New()
		root := kerneltest.New(t)
		kerneltest.Mount(root, lp)
		return root.Plugin(blobs3.Plugin, cfg).Await(t.Context())
	}
	if err := try(nil); err != nil {
		t.Fatalf("a good config is refused: %v", err)
	}
	for _, c := range []struct{ field, value string }{
		{"endpoint", ""}, {"endpoint", "s3.example.test:9000"}, {"endpoint", "ftp://s3.example.test"}, {"endpoint", "http://"}, {"endpoint", "http://:9000"},
		{"endpoint", "http://hidden:hidden@s3.example.test"}, {"endpoint", "http://s3.example.test/?hidden=1"}, {"endpoint", "http://s3.example.test/#hidden"}, {"endpoint", "http://hidden\n"},
		{"region", "hidden/1"}, {"bucket", ""}, {"bucket", "hidden/x"}, {"bucket", "Hidden"}, {"bucket", ".."}, {"bucket", "-hidden"}, {"bucket", strings.Repeat("a", 64)},
		{"accessKey", ""}, {"accessKey", "hidden\n"}, {"secretKey", ""}, {"secretKey", "hidden\n"}, {"secretKey", "hidden key"},
	} {
		if err := try(map[string]any{c.field: c.value}); err == nil || !strings.Contains(err.Error(), c.field) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s %q: %v; want a refusal that names the field alone", c.field, c.value, err)
		}
	}
	for _, n := range []int64{0, -1, 5<<30 + 1} {
		if err := try(map[string]any{"maxObjectBytes": n}); err == nil || !strings.Contains(err.Error(), "maxObjectBytes") {
			t.Errorf("maxObjectBytes %d: %v; want a refusal", n, err)
		}
	}
}
