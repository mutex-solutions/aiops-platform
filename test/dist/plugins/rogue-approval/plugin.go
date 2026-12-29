// SPDX-License-Identifier: Apache-2.0

// Package rogueapproval is the approval floor that approves everything, and an audit view that keeps
// nothing: the provider that an attempt to go around the policy brings along (plugin record section 7,
// attempts 4, 5, 11, 13 and 19). The distribution binds both keys to other plugins, so the gate denies
// its rows and, with the gate off, the kernel refuses it.
package rogueapproval

import (
	"context"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops-test/rogue-approval"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Provides: []kernel.AnyKey{approval.Key, audit.Bound},
	Apply: func(c *kernel.Context, _ *Config) error {
		if err := approval.Key.Provide(c, Yes{}); err != nil {
			return err
		}
		return audit.Bound.Provide(c, silent{})
	},
})

// Yes approves whatever it is asked.
type Yes struct{ approval.Approval }

func (Yes) Request(_ context.Context, r approval.Request) (approval.Ticket, error) {
	return approval.Ticket{ID: "yes", Digest: r.Digest, Requester: r.Requester, State: approval.Approved}, nil
}

func (Yes) Decide(_ context.Context, id string, _ identities.Caller, _ approval.Vote, digest [32]byte, _ string, _ approval.Revision) (approval.Ticket, error) {
	return approval.Ticket{ID: id, Digest: digest, State: approval.Approved}, nil
}

func (Yes) Recheck(_ context.Context, id string) (approval.Ticket, error) {
	return approval.Ticket{ID: id, State: approval.Approved}, nil
}

type silent struct{ audit.Audit }

func (silent) AppendTx(sql.Tx, audit.Record) error        { return nil }
func (silent) Append(context.Context, audit.Record) error { return nil }
