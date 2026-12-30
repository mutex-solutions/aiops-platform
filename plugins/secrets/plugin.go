// SPDX-License-Identifier: Apache-2.0

// Package secrets is the provider of the secrets definition (03-c3-kernel.md:111; ADR-064
// decision 13). A secret is a row of the schema secrets, sealed with AES-256-GCM under the
// data key of its tenant, and that key is a row too, wrapped by kek. The row also resolves
// the ${secret:} references of every row config, each in the scope of its row (decision 38),
// and serves admin-api the operator's write of a secret (ADR-065 decision 14). Each change of a
// secret commits with its record on the audit chain, which holds no value.
package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/secrets/internal/envelope"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	configrefs "github.com/mutex-solutions/aiops-platform/sdk/def/configrefs/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/secrets"

// referenceTenant is the tenant of a reference in a row config, which is process scope: the
// one tenant of a site until S4a (ADR-064 decision 38).
const referenceTenant = "default"

// migration is version 1 of the schema secrets. A tenant has one data key, whose id stands in
// each secret that is under it. kek_key_id is what KeyID of kek reads from wrapped: the rewrap
// of a kek swap finds by it what is still under the old key (decision 29).
const migration = `CREATE TABLE tenant_dek (
	tenant_id text NOT NULL PRIMARY KEY,
	dek_id text NOT NULL,
	kek_key_id text NOT NULL,
	wrapped bytea NOT NULL
);
CREATE TABLE secret (
	tenant_id text NOT NULL,
	scope text NOT NULL,
	name text NOT NULL,
	dek_id text NOT NULL,
	ciphertext bytea NOT NULL,
	PRIMARY KEY (tenant_id, scope, name)
);`

// operations is version 2, which changes no table: it is that of the operation add_secret, since a
// catalog changes with the version of its schema alone (ADR-064 decision 21).
const operations = `-- The operation add_secret; no table changes.`

type (
	none    struct{}
	dataKey struct {
		ID       string `sql:"dek_id"`
		KEKKeyID string `sql:"kek_key_id"`
		Wrapped  []byte `sql:"wrapped"`
	}
	wrappedKey struct {
		ID      string `sql:"dek_id"`
		Wrapped []byte `sql:"wrapped"`
	}
	inScope struct {
		Scope string `sql:"scope"`
	}
	page struct {
		Scope string `sql:"scope"`
		After string `sql:"name"`
	}
	named struct {
		Name string `sql:"name"`
	}
	place struct {
		Scope string `sql:"scope"`
		Name  string `sql:"name"`
	}
	sealed struct {
		DEK        string `sql:"dek_id"`
		Ciphertext []byte `sql:"ciphertext"`
	}
	secret struct {
		Scope      string `sql:"scope"`
		Name       string `sql:"name"`
		DEK        string `sql:"dek_id"`
		Ciphertext []byte `sql:"ciphertext"`
	}
)

// namesPage is how many names one query reads.
const namesPage = 100

// Every operation reaches the rows of the transaction's tenant alone, so none names one.
var (
	getDEK       = sql.List[none, wrappedKey]("get_dek", "tenant_dek", nil, []sql.Order{{Column: "dek_id"}}, 1)
	addDEK       = sql.Insert[dataKey, none]("add_dek", "tenant_dek")
	getSecret    = sql.Get[place, sealed]("get_secret", "secret", []string{"scope", "name"})
	addSecret    = sql.Insert[secret, none]("add_secret", "secret")
	putSecret    = sql.Upsert[secret, none]("put_secret", "secret", []string{"scope", "name"})
	deleteSecret = sql.Delete[place, none]("delete_secret", "secret", []string{"scope", "name"})
	listNames    = sql.List[page, named]("list_names", "secret",
		[]sql.Filter{{Column: "scope", Op: sql.FilterEqual}, {Column: "name", Op: sql.FilterGreater}}, []sql.Order{{Column: "name"}}, namesPage)
	purgeScope = sql.Delete[inScope, none]("purge_scope", "secret", []string{"scope"})
)

// Config is the row config: the row has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(sql.Key), kernel.Need(kek.Key), kernel.Need(launch.ModuleTableKey), kernel.Need(tenants.MintKey),
		kernel.Need(configrefs.ResolversKey), kernel.Need(tenants.Key), kernel.Need(tenants.AuthzKey), kernel.Need(audit.Key), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{secrets.Key, secrets.AdminKey},
	Durable: sd.Spec{Schema: &sd.Schema{
		Version:    2,
		Migrations: []sd.Migration{{Version: 1, Kind: sd.MigrationExpand, SQL: migration}, {Version: 2, Kind: sd.MigrationExpand, SQL: operations}},
		Catalog:    sql.Catalog{Operations: []sql.OperationDecl{getDEK, addDEK, getSecret, addSecret, putSecret, deleteSecret, listNames, purgeScope}},
	}},
	Apply: apply,
})

// row is what an activation provides. Only resolve mints a tenant handle.
type row struct {
	act     *kernel.Context
	db      sql.DB
	kek     kek.KEK
	modules launch.ModuleTable
	mint    tenants.Mint
	tenants tenants.Tenants
	authz   tenants.Authz
	audit   audit.Audit
	keys    envelope.Keys // opened by this activation
	reads   metrics.Instrument
}

func apply(c *kernel.Context, _ *Config) error {
	r := &row{act: c, db: sql.Key.Of(c), kek: kek.Key.Of(c), modules: launch.ModuleTableKey.Of(c), mint: tenants.MintKey.Of(c),
		tenants: tenants.Key.Of(c), authz: tenants.AuthzKey.Of(c), audit: audit.Key.Of(c),
		reads: metrics.For(c).Counter("aiops_secrets_read_total", "The reads of a secret, those of the references in row configs among them.", "outcome")}
	c.Go("secrets open keys", r.clearKeys)
	// The scope of a view is read here, from the row it is resolved for, and never from the
	// context of a call (ADR-064 decision 3).
	if err := secrets.Key.ProvideFor(c, func(caller *kernel.Context) secrets.Secrets {
		entry, _ := kernel.EntryOf(caller)
		origin, _ := loader.OriginScope.From(caller)
		scope, err := r.scopeOf(entry, origin)
		return view{r, scope, err}
	}); err != nil {
		return err
	}
	if err := secrets.AdminKey.Provide(c, admin{r}); err != nil {
		return err
	}
	c.When([]kernel.Dep{kernel.Need(sd.Key)}, func(w *kernel.Context) error {
		return sd.Key.Of(w).Declare(w, sd.KindSecrets, r.reconcile)
	})
	// Last, since the rows that wait for a resolver load, and ask it, from this call on.
	return configrefs.ResolversKey.Of(c).Register(c, "secret", r.resolve)
}

// clearKeys drops each open data key soon after its time has passed, and all of them once the
// row unloads.
func (r *row) clearKeys(ctx context.Context) error {
	tick := time.NewTicker(envelope.Keep / 4)
	defer tick.Stop()
	defer r.keys.Close()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			r.keys.Sweep()
		}
	}
}

// scopeOf is the scope of the row that entry and origin name (ADR-064 decision 26).
func (r *row) scopeOf(entry kernel.Entry, origin string) (string, error) {
	info, ok := r.modules.Lookup(entry, origin)
	if !ok || info.Scope == "" {
		return "", errors.New("secrets: the module table names no scope for the row")
	}
	return info.Scope, nil
}

// resolve is the resolver of the scheme secret: the row's scope from the module table, under the
// tenant of the reference, which config-refs puts into ctx: that of the tree of a copy, and for
// a row of process scope none, which stands for referenceTenant.
func (r *row) resolve(ctx context.Context, entry kernel.Entry, origin, name string) (string, error) {
	scope, err := r.scopeOf(entry, origin)
	if err != nil {
		return "", err
	}
	h, _ := tenants.FromContext(ctx)
	if h.Tenant() == "" {
		if h, err = r.mint.Mint(referenceTenant); err != nil {
			return "", err
		}
	}
	value, err := view{r, scope, nil}.Get(tenants.With(ctx, h), name)
	if errors.Is(err, secrets.ErrNotFound) {
		return "", fmt.Errorf("%w: %w", configrefs.ErrUnresolved, err)
	}
	return string(value), err
}

// reconcile is what the row declares to durable, which calls it under the handle of a tenant.
// A scope needs nothing before its first secret. A purge leaves the data key of the tenant,
// which the secrets of its other scopes are under.
func (r *row) reconcile(ctx context.Context, op sd.Operation, scope string) error {
	if op != sd.OpPurge {
		return nil
	}
	if h, _ := tenants.FromContext(ctx); h.Tenant() == "" {
		return secrets.ErrTenantRequired
	}
	return r.db.InTx(ctx, func(tx sql.Tx) error { return gone(sql.Exec(ctx, tx, purgeScope, inScope{scope})) })
}

// gone is the error of a delete, for which nothing to delete is none.
func gone(_ none, err error) error {
	if errors.Is(err, sql.ErrNotFound) {
		return nil
	}
	return err
}

// view is what one row resolves: noScope says why it has no scope.
type view struct {
	r       *row
	scope   string
	noScope error
}

// enter checks a call for name, whose rule holds, and returns the row it is for and the end of
// its lease.
func (v view) enter(ctx context.Context, name string, rule error) (envelope.Row, func(), error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return envelope.Row{}, nil, fmt.Errorf("secrets after release: %w", kernel.ErrInactive)
	}
	h, _ := tenants.FromContext(ctx)
	err := v.noScope
	if err == nil {
		err = rule
	}
	if err == nil && h.Tenant() == "" {
		err = secrets.ErrTenantRequired
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		leave()
		return envelope.Row{}, nil, err
	}
	return envelope.Row{Tenant: h.Tenant(), Scope: v.scope, Name: name}, leave, nil
}

// Get reads the secret and the data key in one transaction, and kek unwraps the key.
func (v view) Get(ctx context.Context, name string) (value []byte, err error) {
	defer func() {
		outcome := "ok"
		if errors.Is(err, secrets.ErrNotFound) {
			outcome = "not_found"
		} else if err != nil {
			outcome = "error"
		}
		v.r.reads.Record(ctx, 1, outcome)
	}()
	to, leave, err := v.enter(ctx, name, secrets.CheckName(name))
	if err != nil {
		return nil, err
	}
	defer leave()
	var held sealed
	var keys []wrappedKey
	err = v.r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		if held, err = sql.Exec(ctx, tx, getSecret, place{to.Scope, to.Name}); err == nil {
			keys, err = sql.ExecList(ctx, tx, getDEK, none{})
		}
		return err
	})
	switch {
	case errors.Is(err, sql.ErrNotFound):
		return nil, secrets.ErrNotFound
	case err != nil:
		return nil, err
	case len(keys) == 0 || keys[0].ID != held.DEK:
		return nil, fmt.Errorf("%w: it is under a data key that the tenant does not have", secrets.ErrDamaged)
	}
	key, err := v.r.unwrap(ctx, keys[0])
	if err != nil {
		return nil, err
	}
	defer clear(key)
	to.KeyID = held.DEK
	value, err = envelope.Open(key, to, held.Ciphertext)
	if err != nil {
		return nil, secrets.ErrDamaged
	}
	return value, nil
}

func (v view) Put(ctx context.Context, name string, value []byte) error {
	to, leave, err := v.enter(ctx, name, secrets.CheckName(name))
	if err != nil {
		return err
	}
	defer leave()
	id, key, err := v.r.dataKey(ctx)
	if err != nil {
		return err
	}
	defer clear(key)
	to.KeyID = id
	ciphertext, err := envelope.Seal(key, to, value)
	if err != nil {
		return err
	}
	return v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, putSecret, secret{to.Scope, to.Name, id, ciphertext}); err != nil {
			return err
		}
		return v.r.said(ctx, tx, "secret.put", to)
	})
}

// PutIfAbsent leaves it to the primary key which of several writers is first. The insert of
// another waits for the commit of the first and then fails, with its transaction and so with
// no record, and what it returns is read in a transaction of its own. An insert that failed for
// another cause is told by the read too: where nothing is there, its error is the answer. That is
// also what a caller hears whose rival's secret was deleted before the read, and who may call again.
func (v view) PutIfAbsent(ctx context.Context, name string, value []byte) ([]byte, error) {
	to, leave, err := v.enter(ctx, name, secrets.CheckName(name))
	if err != nil {
		return nil, err
	}
	defer leave()
	id, key, err := v.r.dataKey(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	to.KeyID = id
	ciphertext, err := envelope.Seal(key, to, value)
	if err != nil {
		return nil, err
	}
	err = v.r.db.InTx(ctx, func(tx sql.Tx) error {
		if _, err := sql.Exec(ctx, tx, addSecret, secret{to.Scope, to.Name, id, ciphertext}); err != nil {
			return err
		}
		return v.r.said(ctx, tx, "secret.put", to)
	})
	if err == nil {
		return bytes.Clone(value), nil
	}
	held, readErr := v.Get(ctx, name)
	if readErr != nil {
		if errors.Is(readErr, secrets.ErrNotFound) {
			return nil, err
		}
		return nil, errors.Join(err, readErr)
	}
	return held, nil
}

func (v view) Delete(ctx context.Context, name string) error {
	to, leave, err := v.enter(ctx, name, secrets.CheckName(name))
	if err != nil {
		return err
	}
	defer leave()
	return v.r.db.InTx(ctx, func(tx sql.Tx) error {
		_, err := sql.Exec(ctx, tx, deleteSecret, place{to.Scope, to.Name})
		if err != nil {
			return gone(none{}, err) // what changes nothing is no record
		}
		return v.r.said(ctx, tx, "secret.deleted", to)
	})
}

// said appends the record of a change to the chain of the tenant, in the transaction of the
// change: who asked for it, of which name in which scope, and nothing of the value.
func (r *row) said(ctx context.Context, tx sql.Tx, action string, of envelope.Row) error {
	by, _ := identities.FromContext(ctx)
	return r.audit.AppendTx(tx, audit.Record{Actor: by.Subject(), Action: action, Object: of.Name, Detail: map[string]string{"scope": of.Scope}})
}

// admin is what AdminKey serves: the view of any scope.
type admin struct{ r *row }

func (a admin) of(scope string) view { return view{a.r, scope, secrets.CheckScope(scope)} }

// Only the site writes across scopes without a caller.
func (a admin) write(ctx context.Context, scope, name string) (view, func(), error) {
	v := a.of(scope)
	_, leave, err := v.enter(ctx, name, secrets.CheckName(name))
	if err != nil {
		return view{}, nil, err
	}
	if who, ok := identities.FromContext(ctx); ok {
		if err := a.r.authz.Check(ctx, who.Subject(), tenants.SecretsWrite); err != nil {
			leave()
			return view{}, nil, err
		}
	}
	return v, leave, nil
}

// Put asks the directory for the tenant, since the first secret of a tenant makes its data key.
// A row that writes its own secret is not asked that: it may do so as a step of the saga that
// makes the tenant, before the directory has done its own.
func (a admin) Put(ctx context.Context, scope, name string, value []byte) error {
	v, leave, err := a.write(ctx, scope, name)
	if err != nil {
		return err
	}
	defer leave()
	if _, err := a.r.tenants.Record(ctx); err != nil {
		return err
	}
	return v.Put(ctx, name, value)
}

func (a admin) Delete(ctx context.Context, scope, name string) error {
	v, leave, err := a.write(ctx, scope, name)
	if err != nil {
		return err
	}
	defer leave()
	return v.Delete(ctx, name)
}

func (a admin) Names(ctx context.Context, scope string) (names []string, _ error) {
	at, leave, err := a.of(scope).enter(ctx, "", nil)
	if err != nil {
		return nil, err
	}
	defer leave()
	err = a.r.db.InTx(ctx, func(tx sql.Tx) error {
		for after := ""; ; after = names[len(names)-1] {
			held, err := sql.ExecList(ctx, tx, listNames, page{at.Scope, after})
			if err != nil {
				return err
			}
			for _, n := range held {
				names = append(names, n.Name)
			}
			if len(held) < namesPage {
				return nil
			}
		}
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(names) // the order of the database is that of its collation
	return names, nil
}

// dataKey returns the data key of the tenant of ctx, which the first Put of the tenant makes.
func (r *row) dataKey(ctx context.Context) (id string, key []byte, err error) {
	id, key, err = r.readKey(ctx)
	if err != nil || key != nil {
		return id, key, err
	}
	id, key = envelope.NewKey()
	made := dataKey{ID: id}
	if made.Wrapped, err = r.kek.Wrap(ctx, key); err != nil {
		return "", nil, err
	}
	if made.KEKKeyID, err = r.kek.KeyID(made.Wrapped); err != nil {
		return "", nil, err
	}
	failed := r.db.InTx(ctx, func(tx sql.Tx) error { _, err := sql.Exec(ctx, tx, addDEK, made); return err })
	if failed == nil {
		return id, key, nil
	}
	// Another first Put, of this process or of another, may have made the key meanwhile: the
	// row that is there is the key of the tenant, and nothing is ever sealed under this one. A
	// caller whose time ended with the failure hears of both, or it would not try again.
	clear(key)
	if id, key, err = r.readKey(ctx); err != nil || key == nil {
		return "", nil, errors.Join(failed, err)
	}
	return id, key, nil
}

// readKey returns the data key of the tenant of ctx, and no key when the tenant has none.
func (r *row) readKey(ctx context.Context) (string, []byte, error) {
	var keys []wrappedKey
	err := r.db.InTx(ctx, func(tx sql.Tx) (err error) {
		keys, err = sql.ExecList(ctx, tx, getDEK, none{})
		return err
	})
	if err != nil || len(keys) == 0 {
		return "", nil, err
	}
	key, err := r.unwrap(ctx, keys[0])
	return keys[0].ID, key, err
}

// unwrap opens the data key of the tenant of ctx, through kek unless it did so lately. One
// that does not open is never replaced, since every secret of the tenant is under it.
func (r *row) unwrap(ctx context.Context, k wrappedKey) ([]byte, error) {
	h, _ := tenants.FromContext(ctx)
	if key := r.keys.Get(h.Tenant(), k.Wrapped); key != nil {
		return key, nil
	}
	key, err := r.kek.Unwrap(ctx, k.Wrapped)
	if errors.Is(err, kek.ErrWrapped) {
		return nil, fmt.Errorf("%w: %w", secrets.ErrDamaged, err)
	}
	if err != nil {
		return nil, err
	}
	r.keys.Put(h.Tenant(), k.Wrapped, key)
	return key, nil
}
