// SPDX-License-Identifier: Apache-2.0

// Package audit maps the callback of audit@0.1 to the audit definition by hand, over the wire
// form that the adapter generator writes from sdk/def/audit/v0/audit.proto (ADR-041 decision 13).
// It appends and reads nothing.
package audit

import (
	"context"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// Adapter provides def.Key in a plugin process. Append is the callback, a commit of its own in the
// chain of the tenant of the connection, whatever the context of the call carries. Every other
// method makes no call and returns remote.ErrNotOffered.
var Adapter = remote.CallbackAdapter(Definition, def.Key, func(c *kernel.Context, s remote.Session) error {
	return def.Key.Provide(c, client{Client{s}})
})

type client struct{ calls Client }

func (c client) Append(ctx context.Context, r def.Record) error {
	_, err := c.calls.Append(ctx, &AppendRequest{Actor: r.Actor, Action: r.Action, Object: r.Object, Detail: r.Detail})
	return err
}

func (client) AppendTx(sql.Tx, def.Record) error { return remote.ErrNotOffered }
func (client) Export(context.Context, int64, int) (def.Page, error) {
	return def.Page{}, remote.ErrNotOffered
}

// Serve answers the callback with v, the view of the proxy row: the provider writes the plugin and
// the row that v is of, and the chain is that of the context of each call.
func Serve(v def.Audit) remote.CallbackServer { return Callbacks(server{v}) }

type server struct{ audit def.Audit }

func (s server) Append(ctx context.Context, in *AppendRequest) (*AppendReply, error) {
	err := s.audit.Append(ctx, def.Record{Actor: in.Actor, Action: in.Action, Object: in.Object, Detail: in.Detail})
	return &AppendReply{}, remote.ErrorOf(ctx, def.Key.Name(), err, def.ErrTenantRequired, def.ErrInvalid)
}
