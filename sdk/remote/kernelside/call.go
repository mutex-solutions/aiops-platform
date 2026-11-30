// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
)

// ErrNoDeadline is a call whose context has no deadline, refused with no RPC (ADR-041
// decision 16).
var ErrNoDeadline = errors.New("kernelside: a call whose context has no deadline")

// Invoke is the one call path of every generated stub (ADR-063 decision 9): a unary call
// of method for the registration effect of the activation (ADR-041 decision 9). It is a
// stub.
func (c *Conn) Invoke(ctx context.Context, effect uint64, method string, in, out any) error {
	return errors.New("kernelside: the call path is not written")
}
