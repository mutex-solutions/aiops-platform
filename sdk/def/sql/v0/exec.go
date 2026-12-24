// SPDX-License-Identifier: Apache-2.0

package sql

import (
	"context"
	"errors"
	"fmt"
	"reflect"
)

// Errors of typed execution. ErrNoExecutor reports a transaction whose provider
// does not carry the optional execution interface; ErrTenantRequired reports a
// write on a tenant table of a transaction with the zero handle (rule 4).
var (
	ErrNoExecutor     = errors.New("sql: transaction has no operation executor")
	ErrTenantRequired = errors.New("sql: tenant handle required")
)

// Executor is the optional interface a provider's transaction implements behind
// Tx to execute a declared operation (ADR-064 decision 20). It is not a method of
// Tx: the Tx interface stays closed. ExecOperation receives the compiled
// descriptor of the caller's operation and its typed input, looks the operation
// up in the caller's admitted catalog, verifies the catalog digest, binds the
// parameters and returns the typed output (or []Out for KindList).
type Executor interface {
	ExecOperation(ctx context.Context, desc Descriptor, in any) (any, error)
}

// Exec runs one operation returning at most one row (every kind but List).
func Exec[In, Out any](ctx context.Context, tx Tx, op Operation[In, Out], in In) (Out, error) {
	var zero Out
	d, err := op.Descriptor()
	if err != nil {
		return zero, err
	}
	if d.Kind == KindList {
		return zero, fmt.Errorf("%w: %s is a list operation; use ExecList", ErrCatalog, d.Name)
	}
	out, err := runDescriptor(ctx, tx, d, in)
	if err != nil {
		return zero, err
	}
	v, ok := out.(Out)
	if !ok {
		return zero, fmt.Errorf("%w: %s returned %T, want %T", ErrCatalog, d.Name, out, zero)
	}
	return v, nil
}

// ExecList runs a KindList operation and returns its rows.
func ExecList[In, Out any](ctx context.Context, tx Tx, op Operation[In, Out], in In) ([]Out, error) {
	d, err := op.Descriptor()
	if err != nil {
		return nil, err
	}
	if d.Kind != KindList {
		return nil, fmt.Errorf("%w: %s is not a list operation", ErrCatalog, d.Name)
	}
	out, err := runDescriptor(ctx, tx, d, in)
	if err != nil {
		return nil, err
	}
	rows, ok := out.([]Out)
	if !ok {
		return nil, fmt.Errorf("%w: %s returned %T, want []%T", ErrCatalog, d.Name, out, *new(Out))
	}
	return rows, nil
}

func runDescriptor(ctx context.Context, tx Tx, d Descriptor, in any) (any, error) {
	if tx == nil {
		return nil, ErrNoExecutor
	}
	ex, ok := tx.(Executor)
	if !ok || ex == nil {
		return nil, ErrNoExecutor
	}
	if reflect.TypeOf(in) != d.InputType {
		return nil, fmt.Errorf("%w: %s input is %T, want %v", ErrCatalog, d.Name, in, d.InputType)
	}
	return ex.ExecOperation(ctx, d, in)
}

// Lookup returns the compiled descriptor of the named operation of the catalog.
func (c Catalog) Lookup(name string) (Descriptor, error) {
	ds, err := c.Descriptors()
	if err != nil {
		return Descriptor{}, err
	}
	for _, d := range ds {
		if d.Name == name {
			return d, nil
		}
	}
	return Descriptor{}, fmt.Errorf("%w: operation %q is not in the catalog", ErrCatalog, name)
}
