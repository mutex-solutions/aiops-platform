// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteapproval "github.com/mutex-solutions/aiops-platform/sdk/remote/def/approval/v0"
	remotenotifiers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/notifiers/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// freeze is a plugin that listens on two gates as it does in the kernel process, with On of the
// gate and no key: it denies on Sundays, and what it was asked is in asked.
func freeze(asked chan approval.GateRequest) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "acme/freeze", Hooks: []kernel.HookUse{approval.Gates.Use("window"), notifiers.PreSend.Use("policy")},
		Apply: func(c *kernel.Context, _ any) error {
			approval.Gates.On(c, "window", func(_ context.Context, r approval.GateRequest) (approval.Verdict, error) {
				asked <- r
				switch {
				case r.ActionClass == "fail":
					return approval.Allow, errors.New("the calendar does not answer")
				case r.At.Weekday() == time.Sunday:
					return approval.Deny, nil
				}
				return approval.Allow, nil
			})
			notifiers.PreSend.On(c, "policy", func(_ context.Context, r notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
				if r.Severity == "P1" {
					return notifiers.Allow, nil
				}
				return notifiers.Delay, nil
			})
			return nil
		}})
}

// One plugin value listens on a gate in the same way in both runtimes (ADR-041 decision 35, the
// addition of 2026-12-01; ADR-066 decision 7): in the plugin process On sends the Register of a
// listener, with the hook and the stage, and a call of the service of the definition asks the
// listener that it names with what the wire holds. An error of the listener, a digest of another
// length and a target that is no reference are errors of the call, and never a verdict.
func TestAPluginListensOnAGateThroughItsAdapter(t *testing.T) {
	asked := make(chan approval.GateRequest, 8)
	h := &host{plugin: freeze(asked), version: "1.2.3", manifest: manifest, adapters: []remote.Adapter{remoteapproval.Adapter, remotenotifiers.Adapter}}
	k := openSession(t, h)
	regs := k.activateUser(`{}`, ok)
	if len(regs) != 2 {
		t.Fatalf("the Register frames: %v", regs)
	}
	for i, want := range []*remotev0.Register{register("approval@0.1", 1, "", "approval/gates", "window"), register("notifiers@0.1", 2, "", "notify/pre-send", "policy")} {
		if got := regs[i].GetRegister(); got.String() != want.String() {
			t.Errorf("Register %d: %v, want %v", i, got, want)
		}
	}

	sunday := time.Date(2026, 12, 27, 3, 0, 0, 7, time.UTC)
	in := &remoteapproval.GatesRequest{Digest: make([]byte, 32), ActionClass: "rollout-restart", Targets: []string{"host:ext/ip-abc", "service:prod//web"}, Requester: "https://i#email-abc", AtUnixNanos: sunday.UnixNano()}
	in.Digest[31] = 9
	out := new(remoteapproval.GatesReply)
	if _, err := k.invoke(remoteapproval.Approval_Gates_FullMethodName, 1, in, out); err != nil || out.Verdict != "deny" {
		t.Fatalf("Gates = %v, %v; want deny", out, err)
	}
	host, _ := entity.New(entity.Host, "ext", "ip-abc")
	if r := <-asked; r.Digest[31] != 9 || r.ActionClass != in.ActionClass || len(r.Targets) != 2 || r.Targets[0] != host || r.Targets[1].String() != in.Targets[1] || r.Requester != in.Requester || !r.At.Equal(sunday) {
		t.Errorf("the listener was asked %+v", r)
	}
	in.AtUnixNanos = sunday.Add(24 * time.Hour).UnixNano()
	if _, err := k.invoke(remoteapproval.Approval_Gates_FullMethodName, 1, in, out); err != nil || out.Verdict != "allow" {
		t.Errorf("Gates on a Monday = %v, %v", out, err)
	}
	<-asked
	sent := new(remotenotifiers.PreSendReply)
	if _, err := k.invoke(remotenotifiers.Notifier_PreSend_FullMethodName, 2, &remotenotifiers.PreSendRequest{Target: "ops", Severity: "P3"}, sent); err != nil || sent.Verdict != "delay" {
		t.Errorf("PreSend = %v, %v; want delay", sent, err)
	}

	for want, bad := range map[string]*remoteapproval.GatesRequest{
		"the calendar does not answer":       {Digest: in.Digest, ActionClass: "fail"},
		"the field digest is of 31 bytes":    {Digest: in.Digest[:31]},
		"the field digest is of 33 bytes":    {Digest: append(in.Digest, 0)},
		`entity: "bob" is not <kind>:<id>`:   {Digest: in.Digest, Targets: []string{"bob", "service:prod//web"}},
		"entity: unknown kind \"continent\"": {Digest: in.Digest, Targets: []string{"continent:eu"}},
	} {
		out := new(remoteapproval.GatesReply)
		if _, err := k.invoke(remoteapproval.Approval_Gates_FullMethodName, 1, bad, out); status.Code(err) != codes.Unknown || !strings.Contains(err.Error(), want) || out.Verdict != "" {
			t.Errorf("Gates = %v, %v; want %q", out, err, want)
		}
	}
	if n := len(asked); n != 1 {
		t.Errorf("the listener was asked %d times more, want once", n)
	}
	// A listener of one definition is no target of the service of the other.
	if md, err := k.invoke(remoteapproval.Approval_Gates_FullMethodName, 2, in, out); !refusedWith(err, md, codes.FailedPrecondition, remote.ReasonInactive) {
		t.Errorf("Gates of the listener of another hook: %v, %v; want inactive", err, md)
	}
}

// A listener on a gate whose definition has no adapter in the process, and one that the kernel
// refuses, fail the Apply of the plugin, which so never runs without the listener that its
// manifest declares.
func TestAGateWithNoAdapterFailsThePlugin(t *testing.T) {
	for name, c := range map[string]struct {
		adapters []remote.Adapter
		refuses  string // the hook whose Register the kernel refuses
		want     string
	}{
		"no adapter":         {[]remote.Adapter{remoteapproval.Adapter}, "", "no adapter that the main gives to Serve owns the hook notify/pre-send"},
		"a refused Register": {[]remote.Adapter{remoteapproval.Adapter, remotenotifiers.Adapter}, "approval/gates", "the hooks of the manifest do not name it"},
	} {
		t.Run(name, func(t *testing.T) {
			k := openSession(t, &host{plugin: freeze(nil), version: "1.2.3", manifest: manifest, adapters: c.adapters})
			k.open()
			k.send(&remotev0.KernelFrame{Message: &remotev0.KernelFrame_Activate{Activate: &remotev0.Activate{Activation: actID, Config: []byte(`{}`)}}})
			f, _ := k.frames(func(f *remotev0.PluginFrame) *remotev0.Status {
				if c.refuses != "" && f.GetRegister().GetListener().GetHook() == c.refuses {
					return &remotev0.Status{Code: uint32(codes.PermissionDenied), Reason: remote.ReasonGateCheck9, Message: "the hooks of the manifest do not name it"}
				}
				return &remotev0.Status{}
			}, isActivated)
			if st := f.GetActivated().GetStatus(); st.GetCode() == 0 || !strings.Contains(st.GetMessage()+k.s.log.String(), c.want) {
				t.Errorf("Activated carries %v, want an error for %q:\n%s", st, c.want, k.s.log)
			}
		})
	}
}
