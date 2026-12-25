// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"

	remoteapproval "github.com/mutex-solutions/aiops-platform/sdk/remote/def/approval/v0"
	remotechanges "github.com/mutex-solutions/aiops-platform/sdk/remote/def/changes/v0"
)

// TestPythonListensOnTheGatesOfAWrite runs the listeners of a Python plugin against the kernel
// side of the protocol and the wire types that the proxy sends (ADR-066 decision 7; ADR-041
// decisions 14 and 31): each registers with its hook and its stage, takes the fields of the request
// in the order of their numbers, and answers with the verdict. None is no verdict, and an error is
// an error of the call, so the gate denies for both.
func TestPythonListensOnTheGatesOfAWrite(t *testing.T) {
	python(t)
	i, socket := unix(t, "freeze")
	conn := over(t, socket)
	p := peer(t, i.dir, activation(1, 1), nil)
	var regs []string
	p.Register = func(_ context.Context, r *remotev0.Register) error {
		regs = append(regs, r.Definition+" "+r.GetListener().GetHook()+"@"+r.GetListener().GetStage())
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := conn.Handshake(ctx, p); err != nil {
		t.Fatalf("the handshake: %v", err)
	}
	if err := conn.Activate(ctx, "g", []byte(`{}`)); err != nil {
		t.Fatalf("the activation: %v", err)
	}
	if want := []string{"approval@0.1 approval/gates@window", "changes@0.1 change/pre-dispatch@policy"}; !slices.Equal(regs, want) {
		t.Fatalf("the plugin registered %q, want %q", regs, want)
	}

	sunday := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ask := &remoteapproval.GatesRequest{Digest: make([]byte, 32), ActionClass: "rollout-restart", Targets: []string{"workload:eu/ops/deployment/api", "host:ext/ip-abc"}, Requester: "https://i#email-abc"}
	for day, want := range map[int]string{0: "deny", 1: "allow"} {
		ask.AtUnixNanos = sunday.AddDate(0, 0, day).UnixNano()
		var reply remoteapproval.GatesReply
		if err := conn.Invoke(ctx, 1, remoteapproval.Approval_Gates_FullMethodName, ask, &reply); err != nil || reply.Verdict != want {
			t.Errorf("the gate on day %d = %q, %v; want %s", day, reply.Verdict, err, want)
		}
	}
	for action, want := range map[string]string{"rollout-restart": "allow", "delete-pod": "raise", "silent": ""} {
		var reply remotechanges.PreDispatchReply
		if err := conn.Invoke(ctx, 2, remotechanges.Changes_PreDispatch_FullMethodName, &remotechanges.PreDispatchRequest{Digest: ask.Digest, ActionClass: action, Targets: ask.Targets, Requester: ask.Requester}, &reply); err != nil || reply.Verdict != want {
			t.Errorf("the gate for %s = %q, %v; want %q", action, reply.Verdict, err, want)
		}
	}
	err := conn.Invoke(ctx, 2, remotechanges.Changes_PreDispatch_FullMethodName, &remotechanges.PreDispatchRequest{ActionClass: "broken"}, new(remotechanges.PreDispatchReply))
	if err == nil || !strings.Contains(err.Error(), "the policy engine does not answer") {
		t.Errorf("a listener that fails: %v", err)
	}
	if err := conn.Deactivate(ctx); err != nil {
		t.Fatalf("the deactivation: %v", err)
	}
}
