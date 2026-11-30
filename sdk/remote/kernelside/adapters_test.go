package kernelside

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The kernel half of the generated adapters of echoers and stampers (ADR-063 decisions
// 9, 13 and 44): New<Service> is the contribution interface over the call path of the
// kernel side. Its method sends the plain Go parameters in the request of the call of
// the definition's service, with the metadata of its effect, returns the result of the
// reply, and reads the status that the plugin sends as its Go value (ADR-041 decisions
// 9 and 10); a context with no deadline is refused with no call.
func TestGeneratedKernelHalf(t *testing.T) {
	expectfail.Run(t, "the adapters of echoers and stampers are not generated (ADR-063 decisions 13 and 44)", func(t testing.TB) {
		// The scripted plugin answers each call of Echo or Stamp with the input that it was
		// sent and the effect that the metadata names, or with the status its input names.
		plugin := &plugin{call: func(method string, s grpc.ServerStream) error {
			md, _ := metadata.FromIncomingContext(s.Context())
			var in string
			var out proto.Message
			switch method {
			case remoteechoers.Echoer_Echo_FullMethodName:
				req := new(remoteechoers.EchoRequest)
				if err := s.RecvMsg(req); err != nil {
					return err
				}
				in = req.GetMsg()
				out = &remoteechoers.EchoReply{Result: "echo " + md.Get(remote.MetadataEffect)[0] + ": " + in}
			case remotestampers.Stamper_Stamp_FullMethodName:
				req := new(remotestampers.StampRequest)
				if err := s.RecvMsg(req); err != nil {
					return err
				}
				in = req.GetBody()
				out = &remotestampers.StampReply{Result: "stamp " + md.Get(remote.MetadataEffect)[0] + ": " + in}
			default:
				return status.Error(codes.Unimplemented, method)
			}
			switch in {
			case "error":
				return status.Error(codes.Unknown, "the contribution failed: %d")
			case "inactive":
				s.SetTrailer(metadata.Pairs(remote.MetadataReason, remote.ReasonInactive))
				return status.Error(codes.FailedPrecondition, "no such registration")
			}
			return s.SendMsg(out)
		}}
		c := over(t, plugin, Timings{})
		if err := c.Handshake(timeout(t, 5*time.Second), row(nil)); err != nil {
			t.Fatal(err)
		}
		ctx := timeout(t, 5*time.Second)
		e, s := remoteechoers.NewEchoer(c, 4), remotestampers.NewStamper(c, 9)
		if out, err := e.Echo(ctx, "x"); err != nil || out != "echo 4: x" {
			t.Errorf("Echo: %q, %v; want %q", out, err, "echo 4: x")
		}
		if out, err := s.Stamp(ctx, "y"); err != nil || out != "stamp 9: y" {
			t.Errorf("Stamp: %q, %v; want %q", out, err, "stamp 9: y")
		}
		var re *remote.Error
		if _, err := e.Echo(ctx, "error"); err == nil || errors.As(err, &re) || err.Error() != "the contribution failed: %d" {
			t.Errorf("the contribution's error: %#v, want a plain error with its text", err)
		}
		if _, err := s.Stamp(ctx, "inactive"); !errors.Is(err, kernel.ErrInactive) {
			t.Errorf("inactive: %v, want kernel.ErrInactive", err)
		}
		if _, err := e.Echo(context.Background(), "x"); !errors.Is(err, ErrNoDeadline) {
			t.Errorf("a call with no deadline: %v, want ErrNoDeadline", err)
		}
	})
}
