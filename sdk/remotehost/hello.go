// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/mem"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// module is the module path of this SDK, which Hello.diagnostics names (the addition of
// 2026-11-30 under ADR-041 decision 35).
const module = "github.com/mutex-solutions/aiops-platform/sdk/remotehost"

// conn is the state of one connection of the transport, which carries one Hello
// exchange and one session (ADR-041 decisions 2 and 5).
type conn struct {
	mu           sync.Mutex
	hello        bool // a Hello came, accepted or refused
	major        bool // it was accepted, and the two lists of majors hold one in common
	incompatible bool // an accepted Hello with disjoint lists, not a malformed one
	session      bool // the session was opened
}

type connKey struct{}

// connOf returns the state of the connection that ctx, the context of a call, is on.
func connOf(ctx context.Context) *conn {
	if c, ok := ctx.Value(connKey{}).(*conn); ok {
		return c
	}
	return &conn{}
}

// connStats gives each connection its state, in the context of every call on it.
type connStats struct{ log *slog.Logger }

func (connStats) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return context.WithValue(ctx, connKey{}, &conn{})
}

// Log the transport's observation, not the decision to refuse the
// handshake. No session is opened on this connection (ADR-041 decision 3).
func (s connStats) HandleConn(ctx context.Context, event stats.ConnStats) {
	if _, ended := event.(*stats.ConnEnd); !ended {
		return
	}
	c := connOf(ctx)
	c.mu.Lock()
	incompatible := c.incompatible
	c.mu.Unlock()
	if incompatible {
		s.log.Info("the connection ended after incompatible majors")
	}
}

func (connStats) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context { return ctx }
func (connStats) HandleRPC(context.Context, stats.RPCStats)                       {}

// peerOf is how a log names the kernel side of a call: the fingerprint of its
// certificate, or the address of a socket.
func peerOf(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	switch {
	case !ok:
		return ""
	case p.AuthInfo != nil:
		if info, ok := p.AuthInfo.(credentials.TLSInfo); ok && len(info.State.PeerCertificates) > 0 {
			return fingerprint(info.State.PeerCertificates[0].Raw)
		}
	}
	return p.Addr.Network() + ":" + p.Addr.String()
}

// refusal is the error that a handler returns for s: its code and text, and its reason
// in the trailer aiops-reason (ADR-041 decision 10).
func refusal(ctx context.Context, s remote.Status) error {
	if s.Reason != "" {
		_ = grpc.SetTrailer(ctx, metadata.Pairs(remote.MetadataReason, s.Reason))
	}
	return status.Error(s.Code, s.Message)
}

// protocol is the status of a message that breaks an order or a form of ADR-041.
func protocol(format string, a ...any) remote.Status {
	return remote.Status{Code: codes.InvalidArgument, Reason: remote.ReasonProtocol, Message: fmt.Sprintf(format, a...)}
}

// bound is the status of a message over a bound of ADR-041 decision 19.
func bound(format string, a ...any) remote.Status {
	return remote.Status{Code: codes.ResourceExhausted, Reason: remote.ReasonBound, Message: fmt.Sprintf(format, a...)}
}

// helloCodec measures the decompressed request before protobuf decodes it.
// Only the Hello handler requests this envelope. Other messages use the
// normal protobuf codec and retain their separate 4 MiB limit (decision 19).
type helloCodec struct{ encoding.CodecV2 }

type helloRequest struct {
	size     int
	envelope emptypb.Empty
}

func (c helloCodec) Unmarshal(data mem.BufferSlice, dst any) error {
	if req, ok := dst.(*helloRequest); ok {
		req.size = data.Len()
		if req.size > remote.HelloBytes {
			return nil // the handler reports the size and the bound trailer
		}
		dst = &req.envelope
	}
	return c.CodecV2.Unmarshal(data, dst)
}

// helloService is the service of the handshake as handshake.RegisterHandshakeServer
// registers it, but for the handler of its call, hello, which hands Hello the bytes of the
// kernel's Hello as they were received.
func (h *host) helloService() *grpc.ServiceDesc {
	d := handshake.Handshake_ServiceDesc
	d.HandlerType, d.Methods = (*any)(nil), []grpc.MethodDesc{{MethodName: "Hello", Handler: h.hello}}
	return &d
}

// hello is the handler of the call of the handshake. One connection carries one Hello
// exchange, so a Hello on a connection that had one, accepted or refused, is refused
// protocol before it is read, with the peer in the log, and changes nothing of the first
// (ADR-041 decisions 2, 5 and 10), the reading that the owner answers of 2026-12-04 on
// group 1 hold as built. Within the byte limit the Empty envelope preserves
// the encoded fields for Hello. An invalid envelope is a protocol error.
func (h *host) hello(_ any, ctx context.Context, dec func(any) error, ic grpc.UnaryServerInterceptor) (any, error) {
	c := connOf(ctx)
	c.mu.Lock()
	again := c.hello
	c.hello = true
	c.mu.Unlock()
	if again {
		h.log.Warn("refused a second Hello on its connection", "peer", peerOf(ctx))
		return nil, refusal(ctx, protocol("a second Hello on its connection"))
	}
	in := new(helloRequest)
	if err := dec(in); err != nil {
		return nil, h.undecodable(ctx)
	}
	if in.size > remote.HelloBytes {
		return nil, h.helloOverBound(ctx, fmt.Sprintf("%d bytes", remote.HelloBytes), in.size, in.size)
	}
	return ic(ctx, []byte(in.envelope.ProtoReflect().GetUnknown()), &grpc.UnaryServerInfo{Server: h, FullMethod: handshake.Handshake_Hello_FullMethodName},
		func(ctx context.Context, raw any) (any, error) { return h.Hello(ctx, raw.([]byte)) })
}

func (h *host) helloOverBound(ctx context.Context, b string, size, total int) error {
	h.log.Warn("refused a Hello over a bound", "peer", peerOf(ctx), "bound", b, "size", size, "bytes", total)
	return refusal(ctx, bound("a Hello over the bound of %s", b))
}

// Hello answers the call of the handshake, whose request is raw, the kernel's Hello as
// received (ADR-041 decisions 2, 3 and 19). It checks the bounds on raw before it decodes
// it, refuses a Hello of another kind than KERNEL, logs an accepted one with its values
// quoted, and with no common major logs both lists. The answer carries the majors of this
// module, kind PLUGIN and the diagnostics. Bytes that do not decode are refused protocol.
func (h *host) Hello(ctx context.Context, raw []byte) (*handshake.Hello, error) {
	if b, size := remote.HelloBound(raw); b != "" {
		return nil, h.helloOverBound(ctx, b, size, len(raw))
	}
	in := new(handshake.Hello)
	if err := proto.Unmarshal(raw, in); err != nil {
		return nil, h.undecodable(ctx)
	}
	if in.GetKind() != handshake.Kind_KERNEL {
		h.log.Warn("refused a Hello of another kind than KERNEL", "peer", peerOf(ctx), "kind", in.GetKind().String())
		return nil, refusal(ctx, protocol("a Hello of kind %s, not KERNEL", in.GetKind()))
	}
	quoted := make([]string, 0, len(in.GetDiagnostics()))
	for _, k := range slices.Sorted(maps.Keys(in.GetDiagnostics())) {
		quoted = append(quoted, fmt.Sprintf("%q=%q", k, in.GetDiagnostics()[k]))
	}
	h.log.Info("accepted a Hello", "peer", peerOf(ctx), "majors", fmt.Sprint(in.GetMajors()), "diagnostics", strings.Join(quoted, " "))
	common := slices.ContainsFunc(remote.Majors(), func(m uint32) bool { return slices.Contains(in.GetMajors(), m) })
	if !common {
		h.log.Warn("no common major", "kernel", fmt.Sprint(in.GetMajors()), "plugin", fmt.Sprint(remote.Majors()))
	}
	c := connOf(ctx)
	c.mu.Lock()
	c.major, c.incompatible = common, !common
	c.mu.Unlock()
	return &handshake.Hello{Majors: remote.Majors(), Kind: handshake.Kind_PLUGIN, Diagnostics: diagnostics()}, nil
}

// undecodable refuses a Hello whose bytes do not decode as a Hello, as bytes that parse as
// no message or a string that is not valid UTF-8: they break the form of a Hello, which
// is protocol (ADR-041 decision 10), as the kernel side reads them in the Hello of a
// plugin. The log names the peer and the rule and nothing of the content.
func (h *host) undecodable(ctx context.Context) error {
	h.log.Warn("refused a Hello that does not decode", "peer", peerOf(ctx))
	return refusal(ctx, protocol("a Hello that does not decode"))
}

// diagnostics are the entries of a plugin's Hello.diagnostics: the module path of this
// SDK, its version as the build information of the binary records it, and an empty
// release, which only the kernel sends.
func diagnostics() map[string]string {
	v := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Path == module {
			v = bi.Main.Version
		}
		for _, d := range bi.Deps {
			if d.Path == module {
				v = d.Version
			}
		}
	}
	return map[string]string{"sdk": module, "sdkVersion": v, "release": ""}
}

// Session serves the session of the major that the kernel picked: the one major of this
// module, 0 (ADR-041 decisions 3 and 4). A session is opened only after a Hello with a
// common major on its connection, and once.
func (h *host) Session(s grpc.BidiStreamingServer[remotev0.KernelFrame, remotev0.PluginFrame]) error {
	c := connOf(s.Context())
	c.mu.Lock()
	ok := c.hello && c.major && !c.session
	c.session = true
	c.mu.Unlock()
	if !ok {
		return refusal(s.Context(), protocol("a session that does not follow one Hello with a common major on its connection"))
	}
	return (&session{h: h, s: s, work: make(chan *remotev0.KernelFrame, 16), sending: make(chan struct{}, 1),
		pending: map[uint64]chan *remotev0.Result{}, done: make(chan struct{})}).serve()
}

// ended is what a session on ctx returns when its stream ends with err: nothing when the
// kernel closed it. A frame over the bound of 4 MiB ends it in the transport, which
// answers RESOURCE_EXHAUSTED before any code of the SDK reads the frame (ADR-041
// decision 19; the server's MaxRecvMsgSize). So does a frame that the decoder of the
// transport cannot read, which breaks the form of its message (decision 10), with
// INTERNAL and the text "failed to unmarshal the received message", which the kernel
// side reads as protocol: the host logs the peer and the rule and nothing of the content.
func (h *host) ended(ctx context.Context, err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	if s := status.Convert(err); s.Code() == codes.Internal && strings.HasPrefix(s.Message(), "grpc: failed to unmarshal the received message") {
		h.log.Warn("refused a frame that does not decode", "peer", peerOf(ctx))
	}
	return err
}
