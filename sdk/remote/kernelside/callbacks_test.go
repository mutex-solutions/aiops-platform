// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteaudit "github.com/mutex-solutions/aiops-platform/sdk/remote/def/audit/v0"
	remoteblob "github.com/mutex-solutions/aiops-platform/sdk/remote/def/blob/v0"
	remotecredentials "github.com/mutex-solutions/aiops-platform/sdk/remote/def/credentials/v0"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	remotesecrets "github.com/mutex-solutions/aiops-platform/sdk/remote/def/secrets/v0"
	remotetenants "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tenants/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The callbacks of ADR-064 decision 39 through the code that the adapter generator writes
// and the halves written by hand: a plugin of sdk/remotehost reads kv, blob and secrets
// with the plugin values of its kernel process, and the kernel side answers from the fakes
// of the definitions, which the row acme/echo resolves in a kernel, under the tenant acme.

// raw provides a session of the plugin process, for a Callback that no client sends.
var raw = kernel.NewKey[remote.Session]("raw", 0)

// far is what a row resolves in its own process.
type far struct {
	kv      kv.KV
	blob    blob.Blob
	secrets secrets.Secrets
	raw     remote.Session
}

// near is the kernel process: the views of the row, and the fakes.
type near struct {
	far
	seed     *secretsfake.Fake
	provider *kernel.Fiber // of kv
	calls    atomic.Int32  // the callbacks that reached the kernel side
	now      atomic.Int64  // the clock of kv
}

// callbacks starts both ends and returns the plugin's, the kernel's and the session.
func callbacks(t testing.TB) (far, *near, *Conn) {
	t.Helper()
	n := &near{}
	n.now.Store(1)
	kf, kp := kvfake.NewWith(func() time.Time { return time.Unix(n.now.Load(), 0) })
	bf, bp := blobfake.New()
	sf, sp := secretsfake.New()
	n.seed = sf
	scope := func(kernel.Entry, string) (launch.ModuleInfo, bool) {
		return launch.ModuleInfo{Scope: "acme/echo"}, true
	}
	kf.Modules(scope)
	bf.Modules(scope)
	sf.Modules(scope)
	root := kerneltest.New(t)
	n.provider = root.Context().Plugin(kp, nil)
	needs := []kernel.Dep{kernel.Need(kv.Key), kernel.Need(blob.Key), kernel.Need(secrets.Key)}
	views := make(chan far, 1)
	row := kernel.Define(kernel.Plugin{ID: "aiops/remote", Inject: needs, Apply: func(c *kernel.Context, _ any) error {
		views <- far{kv: kv.Key.Of(c), blob: blob.Key.Of(c), secrets: secrets.Key.Of(c)}
		return nil
	}})
	for _, p := range []kernel.Plugin{bp, sp, row} {
		root.Context().Plugin(p, nil)
	}
	n.far = next(t, views)
	servers := map[string]remote.CallbackServer{remotekv.Definition: remotekv.Serve(n.kv),
		remoteblob.Definition: remoteblob.Serve(n.blob), remotesecrets.Definition: remotesecrets.Serve(n.secrets)}

	peer := accepting(make(chan registration, 1))
	peer.Callback = func(ctx context.Context, cb *remotev0.Callback) ([]byte, error) { // as the proxy serves one
		n.calls.Add(1)
		out, err := servers[cb.Definition].ServeCallback(tenantsfake.As(ctx, "acme"), cb.Method, cb.Payload, cb.Handle)
		if errors.Is(err, errors.ErrUnsupported) {
			err = remote.Status{Code: codes.Unimplemented, Reason: remote.ReasonUnknown, Message: err.Error()}.Err()
		}
		return out, err
	}
	got := make(chan far, 1)
	plugin := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: append(needs, kernel.Need(raw)), Apply: func(c *kernel.Context, _ any) error {
		got <- far{kv.Key.Of(c), blob.Key.Of(c), secrets.Key.Of(c), raw.Of(c)}
		return nil
	}})
	conn := served(t, plugin, peer, remotekv.Adapter, remoteblob.Adapter, remotesecrets.Adapter,
		remote.CallbackAdapter("raw@0.1", raw, func(c *kernel.Context, s remote.Session) error { return raw.Provide(c, s) }))
	if err := conn.Activate(timeout(t, 10*time.Second), "g1", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	return next(t, got), n, conn
}

// noCall fails where f reaches the kernel side.
func (n *near) noCall(t *testing.T, f func()) {
	t.Helper()
	before := n.calls.Load()
	f()
	if n.calls.Load() != before {
		t.Error("a Callback was sent")
	}
}

func TestKVThroughTheCallback(t *testing.T) {
	p, n, conn := callbacks(t)
	ctx := timeout(t, 20*time.Second)
	own := tenantsfake.As(ctx, "acme")
	holds := func(what string, view kv.KV, ctx context.Context, key, want string, found bool) {
		t.Helper()
		got, ok, err := view.Get(ctx, key)
		if err != nil || ok != found || string(got) != want || (got == nil) == found {
			t.Errorf("%s: %q, %t, %v; want %q, %t", what, got, ok, err, want, found)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	holds("a key that is not there", p.kv, ctx, "k", "", false)
	must(p.kv.Set(ctx, "k", []byte("a\x00\xff"), 0))
	holds("the own write", p.kv, ctx, "k", "a\x00\xff", true)
	holds("the write in the kernel, in the scope and the tenant of the row", n.kv, own, "k", "a\x00\xff", true)
	for name, v := range map[string][]byte{"nil": nil, "empty": {}} {
		must(p.kv.Set(ctx, name, v, 0))
		holds("the value "+name, p.kv, ctx, name, "", true)
	}
	must(p.kv.Set(ctx, "short", []byte("x"), 1500*time.Millisecond))
	holds("before its TTL", p.kv, ctx, "short", "x", true)
	n.now.Add(2)
	holds("past its TTL", p.kv, ctx, "short", "", false)
	must(p.kv.Delete(ctx, "k"))
	holds("the own delete", n.kv, own, "k", "", false)

	// An error of the definition crosses as a plain error with its text.
	var status *remote.Error
	for want, err := range map[error]error{kv.ErrKeyRequired: p.kv.Set(ctx, "", nil, 0), kv.ErrInvalidTTL: p.kv.Set(ctx, "k", nil, -time.Second)} {
		if err == nil || err.Error() != want.Error() || errors.As(err, &status) {
			t.Errorf("%#v, want a plain error with the text %q", err, want)
		}
	}
	n.noCall(t, func() {
		if err := p.kv.Set(ctx, "k\xff", nil, 0); err == nil || !strings.Contains(err.Error(), "aiops.def.kv.v0.SetRequest.key is not valid UTF-8") {
			t.Errorf("a key that is not UTF-8: %v", err)
		}
		_, swept := p.kv.Sweep(ctx)
		_, drained := p.kv.Drained(ctx)
		for what, err := range map[string]error{"SetTx": p.kv.SetTx(nil, "k", nil, 0), "DeleteTx": p.kv.DeleteTx(nil, "k"), "Sweep": swept, "Drained": drained} {
			if !errors.Is(err, remote.ErrNotOffered) {
				t.Errorf("%s: %v, want remote.ErrNotOffered", what, err)
			}
		}
		done, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := p.kv.Get(done, "k"); !errors.Is(err, context.Canceled) {
			t.Errorf("Get under a cancelled context: %v", err)
		}
	})
	must(n.provider.Dispose(ctx))
	must(n.provider.Await(ctx))
	if _, _, err := p.kv.Get(ctx, "k"); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("Get once the provider is released: %v, want kernel.ErrInactive", err)
	}
	if conn.Err() != nil {
		t.Errorf("the session ended: %v", conn.Err())
	}
}

func TestSecretsAreReadOnly(t *testing.T) {
	p, n, _ := callbacks(t)
	ctx := timeout(t, 10*time.Second)
	n.seed.Seed("acme", "acme/echo", "", "api-token", []byte("s3cret"))
	n.seed.Seed("acme", "acme/echo", "", "empty", nil)
	n.seed.Seed("acme", "acme/other", "", "of-another-scope", []byte("x"))
	n.seed.Seed("default", "acme/echo", "", "of-another-tenant", []byte("x"))
	for name, want := range map[string]string{"api-token": "s3cret", "empty": ""} {
		if got, err := p.secrets.Get(ctx, name); err != nil || got == nil || string(got) != want {
			t.Errorf("Get(%s) = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"absent", "of-another-scope", "of-another-tenant"} {
		if got, err := p.secrets.Get(ctx, name); !errors.Is(err, secrets.ErrNotFound) || got != nil {
			t.Errorf("Get(%s) = %q, %v; want secrets.ErrNotFound", name, got, err)
		}
	}
	if _, err := p.secrets.Get(ctx, ""); err == nil || err.Error() != secrets.ErrNameRequired.Error() {
		t.Errorf("Get of no name: %v", err)
	}
	n.noCall(t, func() {
		_, absent := p.secrets.PutIfAbsent(ctx, "api-token", []byte("x"))
		for what, err := range map[string]error{"Put": p.secrets.Put(ctx, "api-token", []byte("x")), "PutIfAbsent": absent, "Delete": p.secrets.Delete(ctx, "api-token")} {
			if !errors.Is(err, remote.ErrNotOffered) {
				t.Errorf("%s: %v, want remote.ErrNotOffered", what, err)
			}
		}
	})
	// A plugin that writes the frame itself finds no method that writes.
	for _, method := range []string{"Put", "PutIfAbsent", "Delete"} {
		if _, err := p.raw.Callback(ctx, remotesecrets.Definition, method, nil, nil); !isStatus(err, codes.Unimplemented, remote.ReasonUnknown) {
			t.Errorf("the callback %s: %v, want unknown", method, err)
		}
	}
	if got, err := n.secrets.Get(tenantsfake.As(ctx, "acme"), "api-token"); err != nil || string(got) != "s3cret" {
		t.Errorf("the secret after it: %q, %v", got, err)
	}
}

func TestBlobOverTheFrameIsBound(t *testing.T) {
	p, n, conn := callbacks(t)
	ctx := timeout(t, 20*time.Second)
	own := tenantsfake.As(ctx, "acme")
	bound := func(what string, err error) {
		t.Helper()
		if !isStatus(err, codes.ResourceExhausted, remote.ReasonBound) || conn.Err() != nil {
			t.Errorf("%s: %v, the session %v; want bound and the session kept", what, err, conn.Err())
		}
	}
	over := make([]byte, remote.MessageBytes)
	n.noCall(t, func() { bound("a Put", p.blob.Put(ctx, "big", over)) })
	if _, found, err := n.blob.Get(own, "big"); found || err != nil {
		t.Errorf("a refused Put left an object: %t, %v", found, err)
	}
	if err := n.blob.Put(own, "big", over); err != nil {
		t.Fatal(err)
	}
	_, found, err := p.blob.Get(ctx, "big")
	if bound("a Get", err); found {
		t.Error("a refused Get found the object")
	}
	if err := p.blob.Delete(ctx, "big"); err != nil {
		t.Error(err)
	}

	near := bytes.Repeat([]byte{0xff}, remote.MessageBytes-1024)
	for key, want := range map[string][]byte{"near": near, "nil": nil} {
		if err := p.blob.Put(ctx, key, want); err != nil {
			t.Fatal(err)
		}
		if got, found, err := p.blob.Get(ctx, key); err != nil || !found || got == nil || !bytes.Equal(got, want) {
			t.Errorf("Get(%s): %d bytes, %t, %v", key, len(got), found, err)
		}
	}
	if got, found, err := p.blob.Get(ctx, "big"); got != nil || found || err != nil {
		t.Errorf("Get of no object: %q, %t, %v", got, found, err)
	}
	if err := p.blob.Put(ctx, "../x", nil); err == nil || !strings.HasPrefix(err.Error(), blob.ErrKey.Error()) {
		t.Errorf("a key that the definition refuses: %v", err)
	}
	n.noCall(t, func() {
		if _, err := p.blob.Drained(ctx); !errors.Is(err, remote.ErrNotOffered) {
			t.Errorf("Drained: %v, want remote.ErrNotOffered", err)
		}
	})
}

// failing is a kv whose Get fails with an error that a file system may give.
type failing struct{ kv.KV }

func (failing) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, fmt.Errorf("the store: %w", errors.ErrUnsupported)
}

// slowStore is a kv whose server takes longer than the provider waits for it.
type slowStore struct{ kv.KV }

func (slowStore) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, fmt.Errorf("the store: %w", context.DeadlineExceeded)
}

// A timeout of the provider is an error of the definition, and DEADLINE_EXCEEDED is the
// deadline of the plugin's own call (ADR-041 decision 10).
func TestTimeoutOfTheProviderIsUnknown(t *testing.T) {
	srv := remotekv.Serve(slowStore{})
	_, err := srv.ServeCallback(timeout(t, time.Minute), "Get", nil, nil)
	if st := remote.StatusOf(err); st.Code != codes.Unknown || st.Message != "the provider of kv failed" {
		t.Errorf("a timeout of the provider: %+v, want UNKNOWN", st)
	}
	past, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	_, err = srv.ServeCallback(past, "Get", nil, nil)
	if st := remote.StatusOf(err); st.Code != codes.DeadlineExceeded {
		t.Errorf("the deadline of the call: %+v, want DEADLINE_EXCEEDED", st)
	}
}

// awayKV, awayBlob and awaySecrets are what the kernel resolves while the store does not
// answer: the error of a driver names the login and the host.
type (
	awayKV      struct{ kv.KV }
	awayBlob    struct{ blob.Blob }
	awaySecrets struct{ secrets.Secrets }
	awayAudit   struct{ audit.Audit }
	awayTenants struct{ tenants.Tenants }
)

var errAway = errors.New("failed to connect to `user=runtime database=site`: db.internal:5432: connection refused")

func (awayKV) Get(context.Context, string) ([]byte, bool, error)        { return nil, false, errAway }
func (awayKV) Set(context.Context, string, []byte, time.Duration) error { return errAway }
func (awayKV) Delete(context.Context, string) error                     { return errAway }
func (awayBlob) Get(context.Context, string) ([]byte, bool, error)      { return nil, false, errAway }
func (awayBlob) Put(context.Context, string, []byte) error              { return errAway }
func (awayBlob) Delete(context.Context, string) error                   { return errAway }
func (awaySecrets) Get(context.Context, string) ([]byte, error)         { return nil, errAway }
func (awayAudit) Append(context.Context, audit.Record) error            { return errAway }
func (awayTenants) Record(context.Context) (tenants.Record, error)      { return tenants.Record{}, errAway }

// An error of a provider that is none of the definition crosses without its text, which may
// name the login and the host of a store: the process of the plugin is not trusted with them
// (ADR-064 decision 39).
func TestAnErrorOfTheStoreStaysInTheKernel(t *testing.T) {
	for definition, c := range map[string]struct {
		srv     remote.CallbackServer
		methods []string
	}{
		"kv":      {remotekv.Serve(awayKV{}), []string{"Get", "Set", "Delete"}},
		"blob":    {remoteblob.Serve(awayBlob{}), []string{"Get", "Put", "Delete"}},
		"secrets": {remotesecrets.Serve(awaySecrets{}), []string{"Get"}},
		"audit":   {remoteaudit.Serve(awayAudit{}), []string{"Append"}},
		"tenants": {remotetenants.Serve(awayTenants{}), []string{"Info"}},
	} {
		for _, method := range c.methods {
			_, err := c.srv.ServeCallback(t.Context(), method, nil, nil)
			if st := remote.StatusOf(err); st.Code != codes.Unknown || st.Message != "the provider of "+definition+" failed" {
				t.Errorf("%s of %s while the store is away crosses as %+v", method, definition, st)
			}
		}
	}
	calls := new(remotecredentials.Calls)
	handle, done := calls.Open(t.Context(), func(context.Context) (credentials.Lease, error) { return credentials.Lease{}, errAway })
	defer done()
	_, err := calls.Serve().ServeCallback(t.Context(), "Write", nil, handle)
	if st := remote.StatusOf(err); st.Code != codes.Unknown || st.Message != "the provider of credentials failed" {
		t.Errorf("a lease while the store is away crosses as %+v", st)
	}
}

func TestUnknownMethodIsUnknown(t *testing.T) {
	p, _, conn := callbacks(t)
	ctx := timeout(t, 10*time.Second)
	for _, method := range []string{"", "get", "SetTx", "Sweep", "Drained"} {
		if _, err := p.raw.Callback(ctx, remotekv.Definition, method, nil, nil); !isStatus(err, codes.Unimplemented, remote.ReasonUnknown) {
			t.Errorf("the callback %q: %v, want unknown", method, err)
		}
	}
	// A payload that is no request of the method breaks the form of the protocol.
	if _, err := p.raw.Callback(ctx, remotekv.Definition, "Get", []byte{0xff}, nil); !isStatus(err, codes.InvalidArgument, remote.ReasonProtocol) {
		t.Errorf("a payload that does not decode: %v, want protocol", err)
	}
	// An error of the provider names no unknown method, whatever it wraps.
	if _, err := remotekv.Serve(failing{}).ServeCallback(ctx, "Get", nil, nil); err == nil || errors.Is(err, errors.ErrUnsupported) || err.Error() != "the provider of kv failed" {
		t.Errorf("an error of the provider: %#v", err)
	}
	if err := p.kv.Set(ctx, "k", nil, 0); err != nil || conn.Err() != nil {
		t.Errorf("a callback after them: %v, the session %v", err, conn.Err())
	}
}
