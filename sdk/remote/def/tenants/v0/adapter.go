// SPDX-License-Identifier: Apache-2.0

// Package tenants maps the callback of tenants@0.2 to the tenants definition by hand, over
// the wire form that the adapter generator writes from sdk/def/tenants/v0/tenants.proto
// (ADR-041 decision 13). It is read-only.
package tenants

import (
	"context"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Adapter provides def.Key in a plugin process. Record is the callback Info: the record of
// the tenant of the connection, whatever the context of the call carries, with no Pool and no
// Cell, which say where the platform keeps the tenant. Every other method makes no call: it
// returns remote.ErrNotOffered, and Enabled the answer of a provider that cannot read.
var Adapter = remote.CallbackAdapter(Definition, def.Key, func(c *kernel.Context, s remote.Session) error {
	return def.Key.Provide(c, client{Client{s}})
})

type client struct{ calls Client }

func (c client) Record(ctx context.Context) (def.Record, error) {
	out, err := c.calls.Info(ctx, &InfoRequest{})
	if err != nil {
		return def.Record{}, err
	}
	return def.Record{ID: out.Id, Plan: out.Plan, Status: out.Status, Cohort: out.Cohort}, nil
}

func (client) Limits(context.Context) (def.Limits, error) { return def.Limits{}, remote.ErrNotOffered }
func (client) List(context.Context) ([]string, error)     { return nil, remote.ErrNotOffered }
func (client) Enabled(context.Context, string) bool       { return true }
func (client) Switch(context.Context, string) (bool, error) {
	return false, remote.ErrNotOffered
}
func (client) Overlay(context.Context, string) (map[string]any, error) {
	return nil, remote.ErrNotOffered
}
func (client) Audience(context.Context) ([]kernel.Audience, error) { return nil, remote.ErrNotOffered }
func (client) PutBinding(context.Context, def.Binding) error       { return remote.ErrNotOffered }
func (client) DeleteBinding(context.Context, def.Binding) error    { return remote.ErrNotOffered }
func (client) Bindings(context.Context) ([]def.Binding, error)     { return nil, remote.ErrNotOffered }
func (client) PutPlatformUser(context.Context, def.PlatformUser) error {
	return remote.ErrNotOffered
}
func (client) DeletePlatformUser(context.Context, def.PlatformUser) error {
	return remote.ErrNotOffered
}
func (client) PlatformUsers(context.Context) ([]def.PlatformUser, error) {
	return nil, remote.ErrNotOffered
}

// Serve answers the callback with v, the directory, for the tenant of the context of each
// call, which is that of the connection: the request names none.
func Serve(v def.Tenants) remote.CallbackServer { return Callbacks(server{v}) }

type server struct{ tenants def.Tenants }

func (s server) Info(ctx context.Context, _ *InfoRequest) (*InfoReply, error) {
	r, err := s.tenants.Record(ctx)
	return &InfoReply{Id: r.ID, Plan: r.Plan, Status: r.Status, Cohort: r.Cohort}, remote.ErrorOf(ctx, def.Key.Name(), err, def.ErrNoTenant, def.ErrNotFound)
}
