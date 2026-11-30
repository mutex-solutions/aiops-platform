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
// nothing of its content. An accepted Hello is logged with its majors and diagnostics,
// each value quoted with its control characters escaped. With no common major the host
// logs both lists. The kernel opens no session before the Hello answer, and one opened
// before it is refused protocol (ADR-041 decision 37: Hello of the wrong kind, a call of a major
// before Hello, each bound of decision 19).
func TestHello(t *testing.T) {
	mark := expectfail.Set{
		"the answer":                     "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"an accepted Hello is logged":    "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"the wrong kind":                 "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"over 4096 bytes":                "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"over 16 majors":                 "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"over 8 diagnostics":             "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"a key over 64 bytes":            "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"a value over 256 bytes":         "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"no common major":                "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"a session before Hello":         "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
		"a session with no common major": "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)",
	}
	t.Run("the answer", func(t *testing.T) {
		mark.Run(t, "the answer", func(t testing.TB) {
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
	})
	t.Run("an accepted Hello is logged", func(t *testing.T) {
		mark.Run(t, "an accepted Hello is logged", func(t testing.TB) {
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
	})
	t.Run("the wrong kind", func(t *testing.T) {
		mark.Run(t, "the wrong kind", func(t testing.TB) {
			_, cc := unixHost(t, &host{})
			for _, kind := range []handshake.Kind{handshake.Kind_PLUGIN, handshake.Kind_KIND_UNSPECIFIED} {
				in := kernelHello(0)
				in.Kind = kind
				var md metadata.MD
				if _, err := hello(t, cc, in, grpc.Trailer(&md)); !refusedWith(err, md, codes.InvalidArgument, remote.ReasonProtocol) {
					t.Errorf("a Hello of kind %s: %v, %v, want protocol", kind, err, md)
				}
			}
		})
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			mark.Run(t, tc.name, func(t testing.TB) {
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
		})
	}
	t.Run("no common major", func(t *testing.T) {
		mark.Run(t, "no common major", func(t testing.TB) {
			s, cc := unixHost(t, &host{})
			out, err := hello(t, cc, kernelHello(7, 9))
			if err != nil || !slices.Equal(out.GetMajors(), remote.Majors()) {
				t.Errorf("the answer to a Hello with no common major: %v, %v", out, err)
			}
			if count(s.log.String(), "no common major", "[7 9]", "[0]") != 1 {
				t.Errorf("the log does not hold both lists once:\n%s", s.log)
			}
		})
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
		mark.Run(t, "a session before Hello", func(t testing.TB) { session(t) })
	})
	t.Run("a session with no common major", func(t *testing.T) {
		mark.Run(t, "a session with no common major", func(t testing.TB) { session(t, 7) })
	})
}

// The bound of ADR-041 decision 19 on any other message: a frame of the kernel over
// 4 MiB ends the session with RESOURCE_EXHAUSTED (ADR-041 decision 37, each bound of decision
// 19). The transport refuses it before any code of the SDK reads it, so the status
// carries no aiops-reason, and the kernel acts on the code alone (decision 10), as for
// the refusals of the transport in the note of 2026-11-28 at decision 31.
func TestFrameOverTheBound(t *testing.T) {
	expectfail.Run(t, "sdk/remotehost does not answer Hello yet (ADR-063 decision 30, group 1)", func(t testing.TB) {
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
	})
}
