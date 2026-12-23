// SPDX-License-Identifier: Apache-2.0

// Package blob maps the callbacks of blob@0.1 to the blob definition by hand, over the wire
// form that the adapter generator writes from sdk/def/blob/v0/blob.proto (ADR-064 decision
// 39). An object crosses in one frame, so one over remote.MessageBytes is refused bound in
// either direction, by sdk/remotehost for a Put and by the kernel side for a Get.
package blob

import (
	"context"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Adapter provides def.Key in a plugin process: Put, Get and Delete are callbacks, each
// write its own commit in the plugin's own prefix, and Drained makes no call and returns
// remote.ErrNotOffered.
var Adapter = remote.CallbackAdapter(Definition, def.Key, func(c *kernel.Context, s remote.Session) error {
	return def.Key.Provide(c, client{Client{s}})
})

type client struct{ calls Client }

func (c client) Put(ctx context.Context, key string, value []byte) error {
	_, err := c.calls.Put(ctx, &PutRequest{Key: key, Value: value})
	return err
}

func (c client) Get(ctx context.Context, key string) ([]byte, bool, error) {
	out, err := c.calls.Get(ctx, &GetRequest{Key: key})
	if err != nil || !out.Found {
		return nil, false, err
	}
	// The wire has one form for no value and for an empty one, which is not nil.
	return append([]byte{}, out.Value...), true, nil
}

func (c client) Delete(ctx context.Context, key string) error {
	_, err := c.calls.Delete(ctx, &DeleteRequest{Key: key})
	return err
}

func (client) Drained(context.Context) (bool, error) { return false, remote.ErrNotOffered }

// Serve answers the callbacks with v, the view of the proxy row, under the tenant of the
// context of each call.
func Serve(v def.Blob) remote.CallbackServer { return Callbacks(server{v}) }

type server struct{ blob def.Blob }

func answer(ctx context.Context, err error) error {
	return remote.ErrorOf(ctx, def.Key.Name(), err, def.ErrKey, def.ErrTenantRequired, def.ErrTooLarge)
}

func (s server) Put(ctx context.Context, in *PutRequest) (*PutReply, error) {
	return &PutReply{}, answer(ctx, s.blob.Put(ctx, in.Key, in.Value))
}

func (s server) Get(ctx context.Context, in *GetRequest) (*GetReply, error) {
	value, found, err := s.blob.Get(ctx, in.Key)
	return &GetReply{Value: value, Found: found}, answer(ctx, err)
}

func (s server) Delete(ctx context.Context, in *DeleteRequest) (*DeleteReply, error) {
	return &DeleteReply{}, answer(ctx, s.blob.Delete(ctx, in.Key))
}
