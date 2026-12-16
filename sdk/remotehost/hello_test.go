package remotehost

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/remote/handshake"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// unixHost starts h on a Unix socket, the form of the check runner, and dials it.
func unixHost(t testing.TB, h *host) (*started, *grpc.ClientConn) {
	t.Helper()
	s := start(t, h, env(filepath.Join(socketDir(t), "s.sock"), ""))
	return s, s.dial(t, nil)
}

// refusedWith reports whether err is the status code with the reason reason in md, the
// trailer of the call.
func refusedWith(err error, md metadata.MD, code codes.Code, reason string) bool {
	return status.Code(err) == code && slices.Equal(md.Get(remote.MetadataReason), []string{reason})
}

// The Hello exchange of ADR-041 decisions 2, 3 and 19 from the plugin's side: the answer
// carries the majors of the module, kind PLUGIN and the diagnostics sdk, sdkVersion and
// release, the last empty from a plugin. A Hello of the wrong kind is answered protocol,
// and one over a bound bound, with the peer, the bound and the sizes in the log and
// nothing of its content; each bound is measured on the Hello as received, where a field
// that the decoder keeps once counts each time it was sent (the bounds as encoded). Bytes
// that do not decode as a Hello, as a string that is not valid UTF-8 or bytes that parse
// as no message, break the form of a Hello and are answered protocol, with the peer in the
// log and nothing of the content (decision 10), as the kernel side reads them. An
// accepted Hello is logged with its majors and diagnostics,
// each value quoted with its control characters escaped. With no common major the host
// logs both lists. The kernel opens no session before the Hello answer, and one opened
// before it is refused protocol (ADR-041 decision 37: Hello of the wrong kind, a call of a major
// before Hello, each bound of decision 19).
func TestHello(t *testing.T) {
	t.Run("the answer", func(t *testing.T) {
		_, cc := unixHost(t, &host{})
		out, err := hello(t, cc, kernelHello(0))
		if err != nil {
			t.Fatal(err)
		}
		d := out.GetDiagnostics()
		if !slices.Equal(out.GetMajors(), remote.Majors()) || out.GetKind() != handshake.Kind_PLUGIN || len(d) != 3 ||
			d["sdk"] != "github.com/mutex-solutions/aiops-platform/sdk/remotehost" || d["sdkVersion"] == "" || d["release"] != "" ||
			proto.Size(out) > remote.HelloBytes || len(d["sdkVersion"]) > remote.DiagnosticValue {
			t.Errorf("the answer: %v", out)
		}
	})
	t.Run("an accepted Hello is logged", func(t *testing.T) {
		s, cc := unixHost(t, &host{})
		in := kernelHello(0)
		in.Diagnostics["release"] = "v0.3.0\nlevel=ERROR forged"
		if _, err := hello(t, cc, in); err != nil {
			t.Fatal(err)
		}
		log := s.log.String()
		if count(log, "accepted a Hello", "[0]", `\"v0.3.0\\nlevel=ERROR forged\"`) != 1 || strings.Contains(log, "\nlevel=ERROR forged") {
			t.Errorf("the log of an accepted Hello does not hold its majors and its diagnostics escaped:\n%s", log)
		}
	})
	t.Run("the wrong kind", func(t *testing.T) {
		for _, kind := range []handshake.Kind{handshake.Kind_PLUGIN, handshake.Kind_KIND_UNSPECIFIED} {
			_, cc := unixHost(t, &host{})
			in := kernelHello(0)
			in.Kind = kind
			var md metadata.MD
			if _, err := hello(t, cc, in, grpc.Trailer(&md)); !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
				t.Errorf("a Hello of kind %s: %v, %v, want protocol", kind, err, md)
			}
		}
	})
	const content = "content-of-the-hello"
	for _, tc := range []struct {
		name, bound, size string
		hello             func() *handshake.Hello
	}{
		{"over 4096 bytes", "4096 bytes", "", func() *handshake.Hello {
			// Inside the bounds on its parts a Hello fits the bound on the whole, so this
			// one passes it with an unknown field.
			in := kernelHello(0)
			field := protowire.AppendTag(nil, 99, protowire.BytesType)
			in.ProtoReflect().SetUnknown(protowire.AppendBytes(field, []byte(strings.Repeat(content, 250))))
			return in
		}},
		{"over 16 majors", "16 majors", "17", func() *handshake.Hello { return kernelHello(make([]uint32, 17)...) }},
		{"over 8 diagnostics", "8 diagnostics", "9", func() *handshake.Hello {
			in := kernelHello(0)
			for i := range 6 {
				in.Diagnostics[fmt.Sprint(i)] = content
			}
			return in
		}},
		{"a key over 64 bytes", "a key of 64 bytes", "65", func() *handshake.Hello {
			in := kernelHello(0)
			in.Diagnostics[content+strings.Repeat("k", 65-len(content))] = content
			return in
		}},
		{"a value over 256 bytes", "a value of 256 bytes", "257", func() *handshake.Hello {
			in := kernelHello(0)
			in.Diagnostics["release"] = content + strings.Repeat("v", 257-len(content))
			return in
		}},
		{"over 4096 bytes as received", "4096 bytes", "", func() *handshake.Hello {
			// A field that the decoder keeps once counts each time it was sent.
			in := kernelHello(0)
			var b []byte
			for range 2100 {
				b = protowire.AppendVarint(protowire.AppendTag(b, 2, protowire.VarintType), uint64(handshake.Kind_KERNEL))
			}
			in.ProtoReflect().SetUnknown(b)
			return in
		}},
		{"over 8 diagnostics as received", "8 diagnostics", "9", func() *handshake.Hello {
			in := kernelHello(0)
			var b []byte
			for range 6 {
				b = append(b, diagnostic("sdk", content)...)
			}
			in.ProtoReflect().SetUnknown(b)
			return in
		}},
		{"a value over 256 bytes as received", "a value of 256 bytes", "257", func() *handshake.Hello {
			in := kernelHello(0)
			in.ProtoReflect().SetUnknown(append(diagnostic("release", content+strings.Repeat("v", 257-len(content))), diagnostic("release", "v0.3.0")...))
			return in
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, cc := unixHost(t, &host{})
			var md metadata.MD
			if _, err := hello(t, cc, tc.hello(), grpc.Trailer(&md)); !refusedWith(err, md, codes.ResourceExhausted, remote.ReasonBound) {
				t.Errorf("a Hello %s: %v, %v, want bound", tc.name, err, md)
			}
			log := s.log.String()
			if count(log, "refused a Hello", "bound="+fmt.Sprintf("%q", tc.bound), "size="+tc.size) != 1 || strings.Contains(log, content) {
				t.Errorf("the log of a Hello %s does not hold the bound and the sizes, or holds its content:\n%s", tc.name, log)
			}
		})
	}
	valid, err := proto.Marshal(kernelHello(0))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"a diagnostic that is not valid UTF-8", append(valid, diagnostic("release", content+"\xff")...)},
		{"bytes that parse as no message", append(protowire.AppendVarint(protowire.AppendTag(nil, 3, protowire.BytesType), 200), content...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, cc := unixHost(t, &host{})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			in := new(emptypb.Empty)
			in.ProtoReflect().SetUnknown(tc.raw)
			var md metadata.MD
			err := cc.Invoke(ctx, handshake.Handshake_Hello_FullMethodName, in, new(handshake.Hello), grpc.Trailer(&md))
			if !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
				t.Errorf("a Hello with %s: %v, %v, want protocol", tc.name, err, md)
			}
			log := s.log.String()
			if count(log, "refused a Hello that does not decode", "peer=") != 1 || strings.Contains(log, content) {
				t.Errorf("the log of a Hello with %s does not name the peer, or holds its content:\n%s", tc.name, log)
			}
		})
	}
	t.Run("no common major", func(t *testing.T) {
		s, cc := unixHost(t, &host{})
		out, err := hello(t, cc, kernelHello(7, 9))
		if err != nil || !slices.Equal(out.GetMajors(), remote.Majors()) {
			t.Errorf("the answer to a Hello with no common major: %v, %v", out, err)
		}
		if count(s.log.String(), "no common major", "[7 9]", "[0]") != 1 {
			t.Errorf("the log does not hold both lists once:\n%s", s.log)
		}
		// A denial alone is not evidence that the kernel ended the
		// connection. The host observes its end separately (ADR-041 decision 3).
		const ended = "the connection ended after incompatible majors"
		if strings.Contains(s.log.String(), ended) {
			t.Fatal("the connection was reported closed before the client closed it")
		}
		if err := cc.Close(); err != nil {
			t.Fatal(err)
		}
		eventually(t, ended, func() bool { return count(s.log.String(), ended) == 1 })
	})
	session := func(t testing.TB, majors ...uint32) {
		_, cc := unixHost(t, &host{})
		if majors != nil {
			if _, err := hello(t, cc, kernelHello(majors...)); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		st, err := remotev0.NewRemoteClient(cc).Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.Recv()
		if md := st.Trailer(); !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
			t.Errorf("a session: %v, %v, want protocol", err, md)
		}
	}
	t.Run("a session before Hello", func(t *testing.T) {
		session(t)
	})
	t.Run("a session with no common major", func(t *testing.T) {
		session(t, 7)
	})
}

// The byte limit precedes decoding (ADR-041 decisions 10 and 19). The
// same incomplete field at the limit is a protocol error, not a bound.
func TestHelloByteLimitBeforeDecode(t *testing.T) {
	for _, n := range []int{remote.HelloBytes, remote.HelloBytes + 1} {
		s, cc := unixHost(t, &host{})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		in := new(emptypb.Empty)
		in.ProtoReflect().SetUnknown([]byte(strings.Repeat("\x80", n)))
		var md metadata.MD
		err := cc.Invoke(ctx, handshake.Handshake_Hello_FullMethodName, in, new(handshake.Hello), grpc.Trailer(&md))
		if n == remote.HelloBytes {
			if !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
				t.Errorf("malformed Hello at the limit: %v, %v; want protocol", err, md)
			}
			continue
		}
		expectfail.Run(t, "the Go host decodes an oversized Hello before checking its byte limit", func(t testing.TB) {
			if !refusedWith(err, md, codes.ResourceExhausted, remote.ReasonBound) ||
				count(s.log.String(), "refused a Hello over a bound", `bound="4096 bytes"`, "size=4097", "bytes=4097") != 1 {
				t.Errorf("malformed Hello over the limit: %v, %v; want bound and a size of %d", err, md, n)
			}
		})
	}
}

// One connection carries one Hello exchange (ADR-041 decisions 2 and 5), so a second
// Hello on a connection, before its session or after it, and one after a Hello that was
// refused, breaks an order of the ADR and is refused protocol (decision 10), with the
// peer in the log. It changes nothing of the first: the session that follows an accepted
// Hello opens, and a registration that the activation holds is served after it.
func TestOneHelloOnAConnection(t *testing.T) {
	refused := func(t testing.TB, cc *grpc.ClientConn, in *handshake.Hello) {
		t.Helper()
		var md metadata.MD
		if _, err := hello(t, cc, in, grpc.Trailer(&md)); !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
			t.Errorf("a Hello of kind %s and majors %v: %v, %v, want protocol", in.GetKind(), in.GetMajors(), err, md)
		}
	}
	served := func(t testing.TB, k *scripted) {
		t.Helper()
		if out, md, err := k.call(actID, 1, "x"); err != nil || out != "a:x" {
			t.Errorf("a call of the held registration: %q, %v, %v", out, md, err)
		}
	}
	for _, tc := range []struct {
		name string
		body func(t testing.TB)
	}{
		{"before the session", func(t testing.TB) {
			u := &user{}
			s, cc := unixHost(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			if _, err := hello(t, cc, kernelHello(0)); err != nil {
				t.Fatal(err)
			}
			refused(t, cc, kernelHello(7))
			if count(s.log.String(), "refused a second Hello", "peer=") != 1 {
				t.Errorf("the log does not name the second Hello and its peer once:\n%s", s.log)
			}
			k := s.session(t, cc)
			k.activateUser(`{"register":["a"],"listen":[]}`, ok)
			served(t, k)
		}},
		{"after the session", func(t testing.TB) {
			u := &user{}
			k := openSession(t, &host{plugin: u.plugin(), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{testAdapter{}}})
			k.activateUser(`{"register":["a"],"listen":[]}`, ok)
			served(t, k)
			refused(t, k.cc, kernelHello(7))
			served(t, k)
			refused(t, k.cc, kernelHello(0))
			served(t, k)
			k.ping()
		}},
		{"after a refused Hello", func(t testing.TB) {
			_, cc := unixHost(t, &host{})
			in := kernelHello(0)
			in.Kind = handshake.Kind_PLUGIN
			refused(t, cc, in)
			refused(t, cc, kernelHello(0))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.body(t) })
	}
}

// The bound of ADR-041 decision 19 on any other message: a frame of the kernel over
// 4 MiB ends the session with RESOURCE_EXHAUSTED (ADR-041 decision 37, each bound of decision
// 19). The transport refuses it before any code of the SDK reads it and writes that
// status itself, so the status carries no aiops-reason: the kernel side reads it as
// bound by the text that gRPC writes for its size limits, which tells it from a
// refusal of the transport, a dial that got no session (decisions 10, 61 and 65).
func TestFrameOverTheBound(t *testing.T) {
	_, cc := unixHost(t, &host{})
	if _, err := hello(t, cc, kernelHello(0)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := remotev0.NewRemoteClient(cc).Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	big := &remotev0.KernelFrame{Id: 1, Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Config: make([]byte, remote.MessageBytes)}}}
	if err := st.Send(big); err != nil {
		t.Fatal(err)
	}
	if _, err = st.Recv(); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("a frame over 4 MiB: %v, want RESOURCE_EXHAUSTED", err)
	}
}

// diagnostic is an entry of Hello.diagnostics as encoded, field 3 of the message.
func diagnostic(key, value string) []byte {
	e := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), key)
	e = protowire.AppendString(protowire.AppendTag(e, 2, protowire.BytesType), value)
	return protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), e)
}
