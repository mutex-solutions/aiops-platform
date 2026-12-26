// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteharnesses "github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// scene is a harness that does what the persona of its request says.
type scene struct{ release chan struct{} }

func (scene) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: "acme/echo", Version: "1", Kinds: harnesses.Kinds()}
}

func (s scene) Run(_ context.Context, req *harnesses.Request, out harnesses.Sink) error {
	switch req.Persona {
	case "panic":
		panic("the harness panics")
	case "fail":
		return fmt.Errorf("no answer: %w", harnesses.ErrEnded)
	case "hang":
		<-s.release
		return nil
	}
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: "because", StoppedBy: harnesses.Done}})
}

// A call that is a stream has the guard and the statuses of any call of a contribution (ADR-041 decision 10;
// decision 35, the addition of 2026-12-24 on a remote harness): an error of the harness is UNKNOWN with its text and
// its name, a panic INTERNAL with no text of it, and a harness that does not return holds neither the call past its
// context nor the host. The session is a stream too, and none of that is for it.
func TestAContributionThatIsAStream(t *testing.T) {
	s := scene{make(chan struct{})}
	p := kernel.Define(kernel.Plugin{ID: "acme/echo", Inject: []kernel.Dep{kernel.Need(harnesses.Key)},
		Apply: func(c *kernel.Context, _ any) error { return harnesses.Key.Of(c).Register(c, "loop", s) }})
	k := openSession(t, &host{plugin: p, version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{remoteharnesses.Adapter, remotetools.Adapter}})
	t.Cleanup(func() { close(s.release) })
	k.activateUser(`{}`, ok)
	go func() { // the callback for the tools of the run
		for {
			f, err := k.st.Recv()
			if err != nil {
				return
			}
			if f.GetCallback() != nil {
				_ = k.st.Send(&remotev0.KernelFrame{Id: 1000 + f.Id, Re: f.Id, Message: &remotev0.KernelFrame_Result{Result: &remotev0.Result{Status: &remotev0.Status{}}}})
			}
		}
	}()
	act, _ := idOf(actID)
	run := func(ctx context.Context, effect uint64, persona string) (string, metadata.MD, error) {
		ctx = metadata.AppendToOutgoingContext(ctx, remote.MetadataActivation, act.String(), remote.MetadataEffect, fmt.Sprint(effect))
		c, err := k.cc.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, remoteharnesses.Harness_Run_FullMethodName)
		if err != nil {
			return "", nil, err
		}
		if err := c.SendMsg(&remoteharnesses.RunRequest{Request: &remoteharnesses.Request{Run: &remoteharnesses.RunHandle{Id: "run-1", Secret: []byte("s")}, Persona: persona}}); err != nil {
			return "", nil, err
		}
		out := new(remoteharnesses.RunReply)
		err = c.RecvMsg(out)
		return out.GetStep().GetAnswer().GetText(), c.Trailer(), err
	}
	within, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if text, _, err := run(within, 1, ""); err != nil || text != "because" {
		t.Errorf("a run = %q, %v", text, err)
	}
	if _, md, err := run(within, 1, "fail"); status.Code(err) != codes.Unknown || !strings.Contains(err.Error(), "no answer: ") || len(md.Get(remote.MetadataError)) != 1 || md.Get(remote.MetadataError)[0] != "ended" {
		t.Errorf("an error of the harness = %v, %v", err, md)
	}
	if _, _, err := run(within, 1, "panic"); status.Code(err) != codes.Internal || strings.Contains(err.Error(), "the harness panics") {
		t.Errorf("a panic = %v", err)
	}
	if _, md, err := run(within, 9, ""); status.Code(err) != codes.FailedPrecondition || len(md.Get(remote.MetadataReason)) != 1 || md.Get(remote.MetadataReason)[0] != remote.ReasonInactive {
		t.Errorf("a run of no registration = %v, %v", err, md)
	}
	short, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	if _, _, err := run(short, 1, "hang"); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("a harness that does not return = %v", err)
	}
	k.s.stop()
	select {
	case err := <-k.s.done:
		k.s.done <- err
	case <-time.After(5 * time.Second):
		t.Fatal("a harness that does not return holds the host")
	}
}
