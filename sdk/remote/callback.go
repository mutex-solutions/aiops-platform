// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Call sends in as the callback method of definition through s and decodes the answer into
// out. An in that ValidUTF8 refuses is its error, with no Callback (ADR-041 decisions 10
// and 13).
func Call(ctx context.Context, s Session, definition, method string, in, out proto.Message) error {
	if err := ValidUTF8(in); err != nil {
		return err
	}
	b, err := proto.Marshal(in)
	if err != nil {
		return err
	}
	if b, err = s.Callback(ctx, definition, method, b, nil); err != nil {
		return err
	}
	if err := proto.Unmarshal(b, out); err != nil {
		return fmt.Errorf("the answer of the callback %s of %s: %w", method, definition, err)
	}
	return nil
}

// Answer decodes payload into in, runs call and encodes its reply, which ValidUTF8 checks.
// A payload that does not decode is refused protocol. An error of call is returned as it
// is, except that none matches errors.ErrUnsupported, which would name an unknown method
// (CallbackServer) and which an error of the operating system may match, and that none is
// CANCELLED or DEADLINE_EXCEEDED while ctx runs: a timeout of the provider's own is an error
// of the definition, UNKNOWN with its text (ADR-041 decision 10).
func Answer[Q, R proto.Message](ctx context.Context, payload []byte, in Q, call func(context.Context, Q) (R, error)) ([]byte, error) {
	if err := proto.Unmarshal(payload, in); err != nil {
		return nil, Status{codes.InvalidArgument, ReasonProtocol, "the payload of a callback is no " + string(in.ProtoReflect().Descriptor().FullName())}.Err()
	}
	reply, err := call(ctx, in)
	if err == nil {
		err = ValidUTF8(reply)
	}
	code := StatusOf(err).Code
	if errors.Is(err, errors.ErrUnsupported) || ctx.Err() == nil && (code == codes.Canceled || code == codes.DeadlineExceeded) {
		err = errors.New(err.Error())
	}
	if err != nil {
		return nil, err
	}
	return proto.Marshal(reply)
}

// CallbackAdapter is the Adapter of a definition that the kernel calls nothing of: in the
// plugin process provide provides key with a client of the callbacks of the session.
func CallbackAdapter(definition string, key kernel.AnyKey, provide func(*kernel.Context, Session) error) Adapter {
	return callbackAdapter{definition, key, provide}
}

type callbackAdapter struct {
	definition string
	key        kernel.AnyKey
	provide    func(*kernel.Context, Session) error
}

func (a callbackAdapter) Definition() string                         { return a.definition }
func (a callbackAdapter) Key() kernel.AnyKey                         { return a.key }
func (a callbackAdapter) Provide(c *kernel.Context, s Session) error { return a.provide(c, s) }
func (callbackAdapter) Serve(grpc.ServiceRegistrar, func(context.Context, string) (any, error)) {
}
