// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// logFrame is the frame Logs{activation 1, data 2} at kind 19 of PluginFrame, written by
// its numbers, so that a change of a number shows here (ADR-041 decision 8, its note of
// 2026-12-23).
func logFrame(t testing.TB, n uint64, id *remotev0.ActivationId, data string) *remotev0.PluginFrame {
	t.Helper()
	var body []byte
	if id != nil {
		b, err := proto.Marshal(id)
		if err != nil {
			t.Fatal(err)
		}
		body = protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), b)
	}
	body = protowire.AppendString(protowire.AppendTag(body, 2, protowire.BytesType), data)
	f := &remotev0.PluginFrame{Id: 7000 + n}
	f.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 19, protowire.BytesType), body))
	return f
}

// sends sends each frame in order.
func sends(s session, frames ...*remotev0.PluginFrame) error {
	for _, f := range frames {
		if err := s.Send(f); err != nil {
			return err
		}
	}
	return nil
}

// taking is row with a hook Logs that hands each data on.
func taking() (Peer, chan string) {
	got := make(chan string, 16)
	p := row(nil)
	p.Logs = func(ctx context.Context, data []byte) {
		if ctx.Err() != nil {
			got <- "a context that has ended"
		}
		got <- string(data)
	}
	return p, got
}

// active runs the handshake with p and the activation.
func active(t testing.TB, c *Conn, p Peer) {
	t.Helper()
	if err := c.Handshake(timeout(t, 5*time.Second), p); err != nil {
		t.Fatal(err)
	}
	if err := c.Activate(timeout(t, 5*time.Second), "g", nil); err != nil {
		t.Fatal(err)
	}
}

// came is each value that ch holds now.
func came(ch <-chan string) (out []string) {
	for len(ch) > 0 {
		out = append(out, <-ch)
	}
	return out
}

// registered is the status of a Register that the plugin sends, which the kernel answers next
// where it answered none of the frames before it.
func registered(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
	st, err := result(s, register(id, 1))
	if err != nil {
		return nil, err
	}
	return []*remotev0.Status{st}, nil
}

// The data of a Logs frame of the activation reaches Peer.Logs as it was sent, in the
// order of the frames (ADR-041 decision 8, its note of 2026-12-23).
func TestLogsReachThePeer(t *testing.T) {
	p, got := taking()
	pl, _ := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
		return nil, sends(s, logFrame(t, 1, id, "one"), logFrame(t, 2, id, "\xff\x00 two"), logFrame(t, 3, id, ""))
	})
	c := over(t, pl, Timings{})
	active(t, c, p)
	if l := []string{next(t, got), next(t, got), next(t, got)}; !slices.Equal(l, []string{"one", "\xff\x00 two", ""}) || c.Err() != nil {
		t.Errorf("Peer.Logs got %q, the session %v; want the three in order and the session kept", l, c.Err())
	}
}

// Logs of another activation, of an earlier boot or of none are dropped: no answer, no
// Bye, and the session goes on (decision 9, its note of 2026-12-23).
func TestLogsOfAnotherActivationAreDropped(t *testing.T) {
	p, got := taking()
	pl, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
		boot := slices.Clone(id.Replica)
		boot[0]++
		if err := sends(s, logFrame(t, 1, &remotev0.ActivationId{Replica: id.Replica, Epoch: id.Epoch - 1}, "superseded"),
			logFrame(t, 2, &remotev0.ActivationId{Replica: boot, Epoch: id.Epoch}, "an earlier boot"), logFrame(t, 3, nil, "none"),
			logFrame(t, 4, id, "mine")); err != nil {
			return nil, err
		}
		return registered(s, id)
	})
	c := over(t, pl, Timings{})
	active(t, c, p)
	if sts := codesOf(next(t, out)); !slices.Equal(sts, []string{"OK/"}) || c.Err() != nil {
		t.Errorf("the Register after them: %v, the session %v; want OK and the session kept", sts, c.Err())
	}
	if l := came(got); !slices.Equal(l, []string{"mine"}) {
		t.Errorf("Peer.Logs got %q, want the one of the activation alone", l)
	}
}

// With no hook Logs the frames are dropped, and the session goes on.
func TestLogsWithNoHook(t *testing.T) {
	pl, out := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
		if err := sends(s, logFrame(t, 1, id, "one"), logFrame(t, 2, id, "two")); err != nil {
			return nil, err
		}
		return registered(s, id)
	})
	c := over(t, pl, Timings{})
	active(t, c, row(nil))
	if sts := codesOf(next(t, out)); !slices.Equal(sts, []string{"OK/"}) || c.Err() != nil {
		t.Errorf("the Register after them: %v, the session %v; want OK and the session kept", sts, c.Err())
	}
}

// No Logs frame is answered, taken or dropped: after Activate the kernel sends Deactivate
// and Bye alone. The logs of the plugin's own unload, which come between Deactivate and
// Deactivated, still reach the row, and what comes after Deactivated does not.
func TestLogsNeverAnswer(t *testing.T) {
	p, got := taking()
	frames, ready := make(chan *remotev0.KernelFrame, 8), make(chan struct{})
	c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
		if _, err := activate(s, ok0); err != nil {
			return err
		}
		if err := sends(s, logFrame(t, 1, o.Activation, "runs"), logFrame(t, 2, &remotev0.ActivationId{}, "dropped")); err != nil {
			return err
		}
		close(ready)
		f, err := s.Recv()
		if err != nil {
			return err
		}
		frames <- f
		if err := sends(s, logFrame(t, 3, o.Activation, "unloads"),
			&remotev0.PluginFrame{Id: 8000, Re: f.Id, Message: &remotev0.PluginFrame_Deactivated{Deactivated: &remotev0.Deactivated{Activation: o.Activation}}},
			logFrame(t, 4, o.Activation, "late")); err != nil {
			return err
		}
		return drain(s, frames)
	})}, Timings{})
	active(t, c, p)
	next(t, ready)
	if l := next(t, got); l != "runs" {
		t.Errorf("Peer.Logs got %q, want runs", l)
	}
	if err := c.Deactivate(timeout(t, 5*time.Second)); err != nil {
		t.Error(err)
	}
	if all := all(frames); len(all) != 2 || all[0].GetDeactivate() == nil || all[1].GetBye() == nil {
		t.Errorf("the kernel sent %v, want Deactivate and Bye", all)
	}
	if l := came(got); !slices.Equal(l, []string{"unloads"}) {
		t.Errorf("Peer.Logs got %q as the activation ended, want the one before Deactivated", l)
	}
}

// Logs stop as the kernel ends the session for a rule that the plugin broke, though the
// reader reads on until the plugin has ended its side (decision 9, its note of 2026-12-23).
func TestLogsStopWithTheSession(t *testing.T) {
	p, got := taking()
	pl, _ := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
		return nil, sends(s, logFrame(t, 1, id, "runs"),
			&remotev0.PluginFrame{Id: 8000, Re: 999, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: id, Status: ok0}}}, // no request waits for it
			logFrame(t, 2, id, "late"))
	})
	c := over(t, pl, Timings{})
	if err := c.Handshake(timeout(t, 5*time.Second), p); err != nil {
		t.Fatal(err)
	}
	_ = c.Activate(timeout(t, 5*time.Second), "g", nil) // the session may end first
	if !ended(c, 5*time.Second) || !isStatus(c.Err(), codes.InvalidArgument, remote.ReasonProtocol) {
		t.Fatalf("an answer that no request waits for: %v, want protocol", c.Err())
	}
	if l := came(got); !slices.Equal(l, []string{"runs"}) {
		t.Errorf("Peer.Logs got %q, want the one before the end of the session", l)
	}
}

// Logs are taken from Activate on, so those of the plugin's Apply, before Activated,
// reach the row; the ones before Activate are of no activation and are dropped.
func TestLogsBeforeActivated(t *testing.T) {
	p, got := taking()
	early := make(chan *remotev0.Status, 1)
	c := over(t, &plugin{session: script(identify(), func(s session, o *remotev0.Open) error {
		if err := s.Send(logFrame(t, 1, o.Activation, "before Activate")); err != nil {
			return err
		}
		st, err := result(s, register(o.Activation, 1)) // the reader has passed the Logs
		early <- st
		if err != nil {
			return err
		}
		f, err := s.Recv()
		if err != nil {
			return err
		}
		if err := sends(s, logFrame(t, 2, o.Activation, "applies"),
			&remotev0.PluginFrame{Id: 2, Re: f.Id, Message: &remotev0.PluginFrame_Activated{Activated: &remotev0.Activated{Activation: o.Activation, Status: ok0}}}); err != nil {
			return err
		}
		return drain(s, nil)
	})}, Timings{})
	if err := c.Handshake(timeout(t, 5*time.Second), p); err != nil {
		t.Fatal(err)
	}
	if st := next(t, early); st.GetReason() != remote.ReasonInactiveEffect {
		t.Errorf("a Register before Activate: %v, want inactive-effect", st)
	}
	if err := c.Activate(timeout(t, 5*time.Second), "g", nil); err != nil {
		t.Fatal(err)
	}
	if l := came(got); !slices.Equal(l, []string{"applies"}) { // the reader took it before Activated
		t.Errorf("Peer.Logs got %q, want the one after Activate alone", l)
	}
}

// A hook Logs that panics, or calls runtime.Goexit, ends the session with INTERNAL and is
// logged, as the other hooks of the caller do, and the process goes on.
func TestLogsHookPanics(t *testing.T) {
	for how, hook := range map[string]func(){"panicked: no room": func() { panic("no room") }, "called runtime.Goexit": runtime.Goexit} {
		log, l := newLog()
		p := row(log)
		p.Logs = func(context.Context, []byte) { hook() }
		pl, _ := statuses(func(s session, id *remotev0.ActivationId) ([]*remotev0.Status, error) {
			return nil, s.Send(logFrame(t, 1, id, "one"))
		})
		c := over(t, pl, Timings{})
		if err := c.Handshake(timeout(t, 5*time.Second), p); err != nil {
			t.Fatal(err)
		}
		_ = c.Activate(timeout(t, 5*time.Second), "g", nil) // the hook may end the session first
		if !ended(c, 5*time.Second) || !isStatus(c.Err(), codes.Internal, "") || !strings.Contains(l.String(), "a hook of the caller "+how) || !strings.Contains(l.String(), "hook=Logs") {
			t.Errorf("a hook that %s: %v, want INTERNAL and the hook logged in\n%s", how, c.Err(), l)
		}
	}
}
