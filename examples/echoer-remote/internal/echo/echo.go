// SPDX-License-Identifier: Apache-2.0

// Package echo is the echoer of example/echoer-remote: the stub of the template, filled
// in as the echoer of examples/echoer is.
package echo

import (
	"context"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Echoer answers messages for the activation of the plugin that registered it.
type Echoer struct {
	c      *kernel.Context
	prefix string
}

// New returns the echoer of the activation c, whose reply puts prefix before the message.
func New(c *kernel.Context, prefix string) Echoer { return Echoer{c: c, prefix: prefix} }

// Echo returns prefix and msg, the same reply each time for the same msg. It returns
// ctx's error when ctx is done, and kernel.ErrInactive once the activation is released.
func (e Echoer) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := e.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return e.prefix + msg, nil
}
