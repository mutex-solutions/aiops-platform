// SPDX-License-Identifier: Apache-2.0

// Package credentials maps the callback of credentials@0.1 by hand, over the wire form that the adapter
// generator writes from sdk/def/credentials/v0/credentials.proto (ADR-041 decision 13; ADR-066 decision
// 11). The lease of a call that writes goes to an executor of another process while that call is in
// flight, and to nobody else: whoever calls the executor there opens the call in Calls, with the lease
// that the dispatcher of executors gave it, and puts the handle into the request. The key credentials is
// bound to that dispatcher, so neither half here reaches it, and no token crosses.
package credentials

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// ErrClient refuses the lease of a kind of target whose credential stays in a client of the kernel
// (ADR-019 decision 3): it has no value that could cross.
var ErrClient = errors.New("credentials: the lease is a client of the kernel process, which no other process has")

// Calls are the calls in flight of one proxy row. The zero value is ready.
type Calls struct {
	mu   sync.Mutex
	open map[[sha256.Size]byte]call // by the digest of the handle, so that no compare tells of it
}

type call struct {
	ctx   context.Context
	lease func(context.Context) (def.Lease, error)
}

// Open has the callbacks with handle, 32 random bytes, answered by lease, the Lease of the request
// of the call that ctx is of, until done is called, which ends with the call.
func (c *Calls) Open(ctx context.Context, lease func(context.Context) (def.Lease, error)) (handle []byte, done func()) {
	handle = make([]byte, 32)
	_, _ = rand.Read(handle)
	at := sha256.Sum256(handle)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open = map[[sha256.Size]byte]call{}
	}
	c.open[at] = call{ctx, lease}
	return handle, func() { c.mu.Lock(); defer c.mu.Unlock(); delete(c.open, at) }
}

// Serve answers the callback with the calls of c.
func (c *Calls) Serve() remote.CallbackServer { return Callbacks(server{c}) }

type server struct{ calls *Calls }

// Write answers a handle that names no call as one of a call that ended. The tenant is that of the
// call and not of the connection, and a lease that comes when the call is over is not handed out.
func (s server) Write(ctx context.Context, _ *WriteRequest) (*WriteReply, error) {
	at := sha256.Sum256(remote.Handle(ctx))
	find := func() (call, error) {
		s.calls.mu.Lock()
		defer s.calls.mu.Unlock()
		of, ok := s.calls.open[at]
		if !ok || of.ctx.Err() != nil {
			return of, fmt.Errorf("no call in flight has this handle: %w", kernel.ErrInactive)
		}
		return of, nil
	}
	of, err := find()
	if err != nil {
		return nil, err
	}
	h, _ := tenants.FromContext(of.ctx)
	l, err := of.lease(tenants.With(ctx, h))
	if err == nil {
		_, err = find()
	}
	if value := l.Value(); err == nil && len(value) > 0 {
		return &WriteReply{Value: value, ExpiresUnixNanos: l.Expires.UnixNano()}, nil
	}
	if err == nil {
		err = ErrClient
	}
	return nil, remote.ErrorOf(ctx, def.Key.Name(), err, ErrClient, def.ErrNoMechanism, def.ErrLeased, executors.ErrRefused)
}

// Lease asks through s for the lease of the call whose request had handle, in the plugin process.
func Lease(ctx context.Context, s remote.Session, handle []byte) (def.Lease, error) {
	out, err := Client{s}.Write(remote.WithHandle(ctx, handle), &WriteRequest{})
	if err != nil {
		return def.Lease{}, err
	}
	return def.Bare(out.Value, time.Unix(0, out.ExpiresUnixNanos)), nil
}
