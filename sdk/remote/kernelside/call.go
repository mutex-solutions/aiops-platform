// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
	"io"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/emptypb"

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
// value (decision 10, remote.Status.Err), an error that the definition names with a method
// ErrorName: a request or a reply over 4 MiB that a size limit of its transport refuses,
// and a reply of more than replyMessages, is bound, and the session stays (decision 19 and
// its notes of 2026-12-01 and 2026-12-24). Once the session has ended a call is UNAVAILABLE, the error that a
// dispatcher's breaker counts: one made then has no RPC, and one in flight, which the
// close of the connection cancels, is not CANCELLED, the caller's context alone.
func (c *Conn) Invoke(ctx context.Context, effect uint64, method string, in, out any) error {
	ctx, err := c.calls(ctx, effect)
	if err != nil {
		return err
	}
	var trailer metadata.MD
	raw := new(emptypb.Empty) // whose unknown fields keep the bytes as the plugin sent them
	err = c.cc.Invoke(ctx, method, in, raw, grpc.Trailer(&trailer),
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	if err == nil {
		return decode(raw.ProtoReflect().GetUnknown(), out)
	}
	return c.callErr(ctx, err, trailer)
}

// Stream is Invoke for a call that is a stream in both directions, which do makes with send and recv, one
// at a time: every message has the bounds of a request and of a reply, and the call ends when do returns.
// recv returns io.EOF where the plugin has ended the call with no error, and each of the two the error of the
// call once it has one (ADR-041 decision 35, the addition of 2026-12-24 on a remote harness).
func (c *Conn) Stream(ctx context.Context, effect uint64, method string, do func(send, recv func(any) error) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx, err := c.calls(ctx, effect)
	if err != nil {
		return err
	}
	s, err := c.cc.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, method,
		grpc.MaxCallRecvMsgSize(remote.MessageBytes), grpc.MaxCallSendMsgSize(remote.MessageBytes))
	if err != nil {
		return c.callErr(ctx, err, nil)
	}
	recv := func(out any) error {
		raw := new(emptypb.Empty)
		switch err := s.RecvMsg(raw); {
		case err == nil:
			return decode(raw.ProtoReflect().GetUnknown(), out)
		case errors.Is(err, io.EOF):
			return io.EOF
		default:
			return c.callErr(ctx, err, s.Trailer())
		}
	}
	return do(func(in any) error {
		err := s.SendMsg(in)
		if errors.Is(err, io.EOF) { // the call has ended, and what it reads next says how
			return recv(new(emptypb.Empty))
		}
		if err != nil {
			return c.callErr(ctx, err, nil)
		}
		return nil
	}, recv)
}

// ended says whether the session has.
func (c *Conn) ended() bool {
	select {
	case <-c.claimed:
		return true
	default:
		return false
	}
}

func gone() error {
	return remote.Status{Code: codes.Unavailable, Message: "the session has ended"}.Err()
}

// calls is ctx with the metadata of a call for effect, or the refusal to make one.
func (c *Conn) calls(ctx context.Context, effect uint64) (context.Context, error) {
	if _, ok := ctx.Deadline(); !ok {
		return ctx, ErrNoDeadline
	}
	if c.ended() {
		return ctx, gone()
	}
	return metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, c.p.Activation.String(), remote.MetadataEffect, strconv.FormatUint(effect, 10)), nil
}

// callErr is the error of a call that the transport ended with err and trailer.
func (c *Conn) callErr(ctx context.Context, err error, trailer metadata.MD) error {
	if status.Code(err) == codes.Canceled && ctx.Err() == nil && c.ended() {
		return gone()
	}
	if n := trailer.Get(remote.MetadataError); len(n) > 0 && status.Code(err) == codes.Unknown {
		return named{statusErr(err, trailer), n[0]}
	}
	return statusErr(err, trailer)
}

// named is a contribution's own error with the name that its definition gives it in the enum
// Error of its proto (decision 10). The kernel half of the adapter reads ErrorName, and a name
// that it does not know is none.
type named struct {
	error
	name string
}

func (n named) ErrorName() string { return n.name }

// replyMessages bounds the messages that a reply stands for, at every depth, the entries of a map
// aside. One takes two bytes on the wire and some hundred once it is decoded, so the bound on the
// bytes alone leaves a plugin the memory of the kernel to fill.
const replyMessages = 1 << 16

// decode decodes b, a reply as the plugin sent it, into out.
func decode(b []byte, out any) error {
	m, ok := out.(proto.Message)
	if !ok {
		return errors.New("kernelside: the reply of a call is no message")
	}
	if messages(m.ProtoReflect().Descriptor(), b, 0) > replyMessages {
		return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound,
			Message: "a reply of more than " + strconv.Itoa(replyMessages) + " messages"}.Err()
	}
	if err := proto.Unmarshal(b, m); err != nil {
		return remote.Status{Code: codes.Internal, Message: "a reply that does not decode: " + err.Error()}.Err()
	}
	return nil
}

// messages adds to n the messages that b, the bytes of one of the type d, holds, and stops past
// the bound. Bytes that do not parse end the count, and the decoder refuses them.
func messages(d protoreflect.MessageDescriptor, b []byte, n int) int {
	for len(b) > 0 && n <= replyMessages {
		num, typ, size := protowire.ConsumeTag(b)
		if size < 0 {
			return n
		}
		value := protowire.ConsumeFieldValue(num, typ, b[size:])
		if value < 0 {
			return n
		}
		if f := d.Fields().ByNumber(num); f != nil && f.Message() != nil && !f.IsMap() && typ == protowire.BytesType {
			held, _ := protowire.ConsumeBytes(b[size:])
			n = messages(f.Message(), held, n+1)
		}
		b = b[size+value:]
	}
	return n
}
