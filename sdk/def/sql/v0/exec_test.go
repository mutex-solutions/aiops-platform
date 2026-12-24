// SPDX-License-Identifier: Apache-2.0

package sql_test

import (
	"context"
	"errors"
	"testing"

	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
)

type execTx struct {
	got sql.Descriptor
	in  any
	out any
	err error
}

func (t *execTx) AfterCommit(func())     {}
func (t *execTx) OnRollback(func())      {}
func (t *execTx) Tenant() tenants.Handle { return tenants.Handle{} }
func (t *execTx) ExecOperation(_ context.Context, d sql.Descriptor, in any) (any, error) {
	t.got, t.in = d, in
	return t.out, t.err
}

type plainTx struct{}

func (plainTx) AfterCommit(func())     {}
func (plainTx) OnRollback(func())      {}
func (plainTx) Tenant() tenants.Handle { return tenants.Handle{} }

func TestExecRunsThroughOptionalExecutor(t *testing.T) {
	op := sql.Get[keyIn, rowOut]("get_row", "rows", []string{"id"})
	tx := &execTx{out: rowOut{ID: "a", Name: "n", Amount: 3}}
	got, err := sql.Exec(context.Background(), tx, op, keyIn{ID: "a"})
	if err != nil || got.ID != "a" || got.Name != "n" {
		t.Fatalf("Exec = %+v, %v", got, err)
	}
	if tx.got.Name != "get_row" || tx.got.Kind != sql.KindGet || tx.in != (keyIn{ID: "a"}) {
		t.Errorf("executor saw %+v, %#v", tx.got, tx.in)
	}
	sentinel := errors.New("boom")
	tx.err = sentinel
	if _, err := sql.Exec(context.Background(), tx, op, keyIn{ID: "a"}); !errors.Is(err, sentinel) {
		t.Errorf("Exec error = %v, want sentinel", err)
	}
}

func TestExecRefusesMissingExecutorAndList(t *testing.T) {
	get := sql.Get[keyIn, rowOut]("get_row", "rows", []string{"id"})
	if _, err := sql.Exec(context.Background(), plainTx{}, get, keyIn{ID: "a"}); !errors.Is(err, sql.ErrNoExecutor) {
		t.Errorf("Exec without executor = %v, want ErrNoExecutor", err)
	}
	list := sql.List[listIn, rowOut]("list_rows", "rows",
		[]sql.Filter{{Column: "status", Op: sql.FilterEqual}}, []sql.Order{{Column: "name"}}, 10)
	if _, err := sql.Exec(context.Background(), &execTx{}, list, listIn{Status: "ok"}); !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("Exec(List) = %v, want ErrCatalog", err)
	}
	tx := &execTx{out: []rowOut{{ID: "a"}}}
	rows, err := sql.ExecList(context.Background(), tx, list, listIn{Status: "ok"})
	if err != nil || len(rows) != 1 || rows[0].ID != "a" {
		t.Fatalf("ExecList = %+v, %v", rows, err)
	}
	if _, err := sql.ExecList(context.Background(), tx, get, keyIn{ID: "a"}); !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("ExecList(Get) = %v, want ErrCatalog", err)
	}
}

func TestCatalogLookup(t *testing.T) {
	c := validCatalog()
	d, err := c.Lookup("count_rows")
	if err != nil || d.Kind != sql.KindCount {
		t.Fatalf("Lookup = %+v, %v", d, err)
	}
	if _, err := c.Lookup("missing"); !errors.Is(err, sql.ErrCatalog) {
		t.Errorf("Lookup(missing) = %v, want ErrCatalog", err)
	}
}
