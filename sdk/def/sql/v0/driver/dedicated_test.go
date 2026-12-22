// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// A dial that hangs ends with the unload of an owner, which waits for it, and with the
// caller's context; an owner that is already gone is never dialled for. The session on a
// server is covered by TestListenLeavesNoSessionStateOnDSN.
func TestOpenDedicatedEndsWithItsOwnersAndItsContext(t *testing.T) {
	root := kerneltest.New(t)
	var owner *kernel.Context
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "test/owner", Apply: func(c *kernel.Context, _ any) error { owner = c; return nil }}), nil)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig("postgres://u@192.0.2.1/db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	open := func(ctx context.Context, dialling func()) error {
		cfg.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialling()
			<-ctx.Done()
			return nil, ctx.Err()
		}
		s, err := driver.OpenDedicated(ctx, cfg, func(context.Context, *pgx.Conn) error { return nil }, owner)
		if s != nil {
			t.Error("a session with no connection")
		}
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := open(ctx, cancel); !errors.Is(err, context.Canceled) || errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the caller gave up: %v, want its own context error", err)
	}
	if err := open(t.Context(), func() {
		if err := f.Dispose(t.Context()); err != nil {
			t.Error(err)
		}
	}); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the owner unloads: %v, want ErrInactive", err)
	}
	if err := f.Await(t.Context()); err != nil {
		t.Errorf("the unload did not end: %v", err)
	}
	if err := open(t.Context(), func() { t.Error("dialled for an owner that is gone") }); !errors.Is(err, kernel.ErrInactive) {
		t.Errorf("the owner is gone: %v, want ErrInactive", err)
	}
}
