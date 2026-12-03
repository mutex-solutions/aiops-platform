// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// ErrNoDeadline is a call, or an Activate, whose context has no deadline, refused with no
// RPC and no frame (ADR-041 decision 16).
var ErrNoDeadline = errors.New("kernelside: a call whose context has no deadline")

// Invoke is the one call path of every generated stub (ADR-063 decision 9): a unary call
// of method, the full name of a call of a definition's service, for the registration
// effect of the activation (ADR-041 decision 9). It carries the metadata
// aiops-activation and aiops-effect, refuses a context with no deadline with
// ErrNoDeadline and no RPC (decision 16), and reads the status of the answer as its Go
// value (decision 10, remote.Status.Err): a request or a reply over 4 MiB that a size
// limit of its transport refuses is bound, and the session stays (decision 19 and its
// note of 2026-12-01). Once the session has ended a call is UNAVAILABLE, the error that a
// dispatcher's breaker counts: one made then has no RPC, and one in flight, which the
// close of the connection cancels, is not CANCELLED, the caller's context alone.
func (c *Conn) Invoke(ctx context.Context, effect uint64, method string, in, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		return ErrNoDeadline
	}
	ended := func() bool {
		select {
		case <-c.claimed:
			return true
		default:
			return false
		}
	}
	gone := remote.Status{Code: codes.Unavailable, Message: "the session has ended"}
	if ended() {
		return gone.Err()
	}
	ctx = metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, c.p.Activation.String(), remote.MetadataEffect, strconv.FormatUint(effect, 10))
	var trailer metadata.MD
	err := c.cc.Invoke(ctx, method, in, out, grpc.Trailer(&trailer),
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	switch {
	case err == nil:
		return nil
	case status.Code(err) == codes.Canceled && ctx.Err() == nil && ended():
		return gone.Err()
	}
	return statusErr(err, trailer)
}
