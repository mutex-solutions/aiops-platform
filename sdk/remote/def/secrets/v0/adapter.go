// SPDX-License-Identifier: Apache-2.0

// Package secrets maps the callback of secrets@0.3 to the secrets definition by hand, over
// the wire form that the adapter generator writes from sdk/def/secrets/v0/secrets.proto
// (ADR-064 decision 39). It is read-only.
package secrets

import (
	"context"
	"errors"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Adapter provides def.Key in a plugin process: Get is a callback, which reads the plugin's
// own scope, and Put and Delete make no call and return remote.ErrNotOffered.
var Adapter = remote.CallbackAdapter(Definition, def.Key, func(c *kernel.Context, s remote.Session) error {
	return def.Key.Provide(c, client{Client{s}})
})

type client struct{ calls Client }

func (c client) Get(ctx context.Context, name string) ([]byte, error) {
	out, err := c.calls.Get(ctx, &GetRequest{Name: name})
	switch {
	case err != nil:
		return nil, err
	case !out.Found:
		return nil, def.ErrNotFound
	}
	// The wire has one form for no value and for an empty one, which is not nil.
	return append([]byte{}, out.Value...), nil
}

func (client) Put(context.Context, string, []byte) error { return remote.ErrNotOffered }
func (client) PutIfAbsent(context.Context, string, []byte) ([]byte, error) {
	return nil, remote.ErrNotOffered
}
func (client) Delete(context.Context, string) error { return remote.ErrNotOffered }

// Serve answers the callback with v, the view of the proxy row, under the tenant of the
// context of each call.
func Serve(v def.Secrets) remote.CallbackServer { return Callbacks(server{v}) }

type server struct{ secrets def.Secrets }

func (s server) Get(ctx context.Context, in *GetRequest) (*GetReply, error) {
	value, err := s.secrets.Get(ctx, in.Name)
	if errors.Is(err, def.ErrNotFound) {
		return &GetReply{}, nil
	}
	return &GetReply{Value: value, Found: true}, remote.ErrorOf(ctx, def.Key.Name(), err, def.ErrNameRequired, def.ErrTenantRequired, def.ErrDamaged)
}
