// SPDX-License-Identifier: Apache-2.0

// Package kv maps the callbacks of kv@0.2 to the kv definition by hand, over the wire form
// that the adapter generator writes from sdk/def/kv/v0/kv.proto (ADR-064 decision 39).
package kv

import (
	"context"
	"time"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Adapter provides def.Key in a plugin process: Get, Set and Delete are callbacks, each
// write its own commit in the plugin's own prefix, and every other method makes no call and
// returns remote.ErrNotOffered.
var Adapter = remote.CallbackAdapter(Definition, def.Key, func(c *kernel.Context, s remote.Session) error {
	return def.Key.Provide(c, client{Client{s}})
})

type client struct{ calls Client }

func (c client) Get(ctx context.Context, key string) ([]byte, bool, error) {
	out, err := c.calls.Get(ctx, &GetRequest{Key: key})
	if err != nil || !out.Found {
		return nil, false, err
	}
	// The wire has one form for no value and for an empty one, which is not nil.
	return append([]byte{}, out.Value...), true, nil
}

func (c client) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	_, err := c.calls.Set(ctx, &SetRequest{Key: key, Value: value, TtlNanos: int64(ttl)})
	return err
}

func (c client) Delete(ctx context.Context, key string) error {
	_, err := c.calls.Delete(ctx, &DeleteRequest{Key: key})
	return err
}

func (client) SetTx(sql.Tx, string, []byte, time.Duration) error { return remote.ErrNotOffered }
func (client) DeleteTx(sql.Tx, string) error                     { return remote.ErrNotOffered }
func (client) Sweep(context.Context) (int, error)                { return 0, remote.ErrNotOffered }
func (client) Drained(context.Context) (bool, error)             { return false, remote.ErrNotOffered }

// Serve answers the callbacks with v, the view of the proxy row, under the tenant of the
// context of each call.
func Serve(v def.KV) remote.CallbackServer { return Callbacks(server{v}) }

type server struct{ kv def.KV }

func answer(ctx context.Context, err error) error {
	return remote.ErrorOf(ctx, def.Key.Name(), err, def.ErrKeyRequired, def.ErrInvalidTTL, def.ErrTenantRequired)
}

func (s server) Get(ctx context.Context, in *GetRequest) (*GetReply, error) {
	value, found, err := s.kv.Get(ctx, in.Key)
	return &GetReply{Value: value, Found: found}, answer(ctx, err)
}

func (s server) Set(ctx context.Context, in *SetRequest) (*SetReply, error) {
	return &SetReply{}, answer(ctx, s.kv.Set(ctx, in.Key, in.Value, time.Duration(in.TtlNanos)))
}

func (s server) Delete(ctx context.Context, in *DeleteRequest) (*DeleteReply, error) {
	return &DeleteReply{}, answer(ctx, s.kv.Delete(ctx, in.Key))
}
