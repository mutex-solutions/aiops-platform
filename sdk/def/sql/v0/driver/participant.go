// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

// Participant is a transaction that a participant of sqlDriver can enter: one of sql, of
// sqlDriver or of platformSql, whichever provider began it (ADR-065 decision 10). A provider
// embeds an Identity in it, and nothing else implements it. What the functions below do with
// one is no method of it, since a plugin that holds the transaction could call that.
type Participant interface {
	sql.Tx
	// Platform reports whether it is one of platformSql: work in it is the platform's. A
	// transaction of sql with no handle is not, which rule 4 refuses.
	Platform() bool
	// Ended reports whether the function that it was opened for has returned (sql.Ended).
	Ended() bool
	identity() *Identity
}

// Identity is who a transaction runs as now, and belongs to the goroutine of its caller, but
// for Ended, which whoever kept the transaction may ask.
type Identity struct {
	tx       pgx.Tx
	ctx      context.Context
	platform bool
	now      as
	broken   error // now is not known
	ended    atomic.Bool
}

// as is what decides which rows a statement reaches.
type as struct{ role, schema, tenant string }

// Identify returns the identity of tx, whose context is ctx, before the first Enter.
func Identify(ctx context.Context, tx pgx.Tx, platform bool) *Identity {
	return &Identity{tx: tx, ctx: ctx, platform: platform}
}

func (i *Identity) Platform() bool      { return i.platform }
func (i *Identity) Ended() bool         { return i.ended.Load() }
func (i *Identity) identity() *Identity { return i }

// Run runs fn in p, which has ended once fn is over, whichever way: a provider commits or
// rolls back after it, and calls the callbacks of p.
func Run(p Participant, fn func(sql.Tx) error) error {
	defer p.identity().ended.Store(true)
	return fn(p)
}

// Raw returns the transaction of the driver behind p.
func Raw(p Participant) pgx.Tx { return p.identity().tx }

// Current returns the schema that the statements of p run in, or an error once the role of p
// is not known: such a transaction runs no typed operation and must not commit.
func Current(p Participant) (schema string, err error) {
	i := p.identity()
	return i.now.schema, i.broken
}

// Enter gives p a role, a schema, "" for none, and a tenant, "" for none, until the next call
// or its end.
func Enter(p Participant, role, schema, tenant string) error {
	return p.identity().enter(as{role, schema, tenant})
}

// SearchPath is the search_path of a schema. A participant with no schema of its own, "",
// names the one of each table, and no table of another plugin answers to a bare name.
func SearchPath(schema string) string {
	if schema == "" {
		return "pg_catalog"
	}
	return pgx.Identifier{schema}.Sanitize()
}

func (i *Identity) enter(to as) error {
	if _, err := i.tx.Exec(i.ctx, "SELECT set_config('role', $1, true), set_config('search_path', $2, true), set_config($3, $4, true)",
		to.role, SearchPath(to.schema), TenantSetting, to.tenant); err != nil {
		i.broken = errors.Join(i.broken, fmt.Errorf("sql: the role of the transaction is unknown: %w", err))
		return err
	}
	i.now = to
	return nil
}

// As is Driver.As for a provider: it runs fn under the role and in the schema of a
// participant, and gives those of now back, whichever way fn ends. The tenant stays, but in a
// transaction of platformSql, which has none: fn runs there under tenants.Platform, and sees
// and writes the rows of that id alone. A failed way back poisons p, since an aborted
// transaction cannot be told from one that would go on under the wrong role.
func As(p Participant, role, schema string, fn func(context.Context) error) (err error) {
	i := p.identity()
	if i.broken != nil {
		return i.broken
	}
	was, to := i.now, as{role, schema, i.now.tenant}
	if i.platform {
		to.tenant = tenants.Platform
	}
	if err := i.enter(to); err != nil {
		return err
	}
	defer func() {
		if back := i.enter(was); back != nil {
			err = errors.Join(err, back)
		}
	}()
	return fn(i.ctx)
}
