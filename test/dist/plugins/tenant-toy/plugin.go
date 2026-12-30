// SPDX-License-Identifier: Apache-2.0

// Package tenanttoy is the toy plugin of tenant scope of the test distribution (ADR-065, the
// exit case N2): it reaches data through the bound views alone, and keeps a value in a table,
// in kv and in secrets. The copy in the tree of each tenant registers an echoer, which answers
//
//   - "put <v>": it adds v to the table, replaces the value of kv and the secret, and appends a
//     record to the audit chain;
//   - "get", with anything behind it: what the three hold, and the token of the config;
//
// and any other message as it is. Each answer names the tenant and ends with the message.
package tenanttoy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the value is kept under in kv and in secrets.
const (
	ID   = "aiops-test/tenant-toy"
	Name = "value"
)

// Config is the row config.
type Config struct {
	// Echoer is the name of the echoer.
	Echoer string `default:"toy"`
	// Token is a text that "get" answers, which a test points at the secret of the tenant.
	Token string `aiops:"secret" title:"Test token" description:"A synthetic token echoed by the get command to verify tenant-scoped secret resolution. Do not use a live credential."`
	// FailFor is a tenant for which the row does not start.
	FailFor string
}

const schema = `CREATE TABLE note (
	tenant_id text NOT NULL,
	value text NOT NULL,
	puts int NOT NULL,
	PRIMARY KEY (tenant_id, value)
);`

type note struct {
	Value string `sql:"value"`
	Puts  int32  `sql:"puts"`
}

var (
	putNote   = sql.Upsert[note, note]("put_note", "note", []string{"value"})
	listNotes = sql.List[struct{}, note]("list_notes", "note", nil, []sql.Order{{Column: "value"}}, 100)
)

// Plugin is the toy.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Bound), kernel.Need(kv.Bound), kernel.Need(secrets.Bound), kernel.Need(audit.Bound), kernel.Need(tenants.Bound),
		kernel.Need(echoers.Key)},
	Registers: []kernel.AnyKey{echoers.Key},
	Durable: durable.Spec{KV: true, Secrets: true, Schema: &durable.Schema{
		Version:    1,
		Migrations: []durable.Migration{{Version: 1, Kind: durable.MigrationExpand, SQL: schema}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{putNote, listNotes}},
	}},
	Apply: func(c *kernel.Context, cfg *Config) error {
		h, _ := tenants.FromContext(tenants.Bound.Of(c).Ctx())
		if h.Tenant() == cfg.FailFor {
			return fmt.Errorf("the toy does not start for the tenant %q", h.Tenant())
		}
		return echoers.Key.Of(c).Register(c, cfg.Echoer, &toy{c, cfg, h.Tenant(), sql.Bound.Of(c), kv.Bound.Of(c), secrets.Bound.Of(c), audit.Bound.Of(c)})
	},
})

type toy struct {
	c       *kernel.Context
	cfg     *Config
	tenant  string
	db      sql.DB
	kv      kv.KV
	secrets secrets.Secrets
	audit   audit.Audit
}

func (t *toy) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := t.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch verb, v, has := strings.Cut(msg, " "); {
	case verb == "put" && has:
		if err := t.put(ctx, v); err != nil {
			return "", err
		}
	case verb == "get":
		held, err := t.get(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s holds %s: %s", t.tenant, held, msg), nil
	}
	return t.tenant + ": " + msg, nil
}

func (t *toy) put(ctx context.Context, v string) error {
	return errors.Join(t.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, putNote, note{v, 1}); err != nil {
			return err
		}
		return t.audit.AppendTx(tx, audit.Record{Action: "toy.put", Object: v})
	}), t.kv.Set(ctx, Name, []byte(v), 0), t.secrets.Put(ctx, Name, []byte(v)))
}

func (t *toy) get(ctx context.Context) (string, error) {
	var notes []string
	err := t.db.InTx(ctx, func(tx sql.Tx) error {
		held, err := sql.ExecList(ctx, tx, listNotes, struct{}{})
		for _, n := range held {
			notes = append(notes, n.Value)
		}
		return err
	})
	entry, _, kerr := t.kv.Get(ctx, Name)
	secret, serr := t.secrets.Get(ctx, Name)
	if errors.Is(serr, secrets.ErrNotFound) {
		serr = nil
	}
	return fmt.Sprintf("notes %q kv %q secret %q token %q", notes, entry, secret, t.cfg.Token), errors.Join(err, kerr, serr)
}
