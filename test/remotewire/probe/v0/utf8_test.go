// SPDX-License-Identifier: Apache-2.0

package probe

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
	def "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
)

// invalid is a string that is not valid UTF-8.
const invalid = "a\xffb"

// session is a remote.Session that counts its Callbacks and answers none.
type session struct{ callbacks int }

func (s *session) Register(*kernel.Context, remote.Registration, any) error { return nil }

func (s *session) Callback(context.Context, string, string, []byte, []byte) ([]byte, error) {
	s.callbacks++
	return nil, nil
}

func (s *session) Names(string) []string { return nil }

// answering is a def.Probe whose Echo answers a string that is not valid UTF-8.
type answering struct{}

func (answering) Echo(context.Context, string) (string, error) { return invalid, nil }

func (answering) Listen(*kernel.Context, *kernel.Event[string], string, def.Listener) error {
	return nil
}

// Each hand-written half of probe refuses, before it sends, a string field of its own
// that is not valid UTF-8, with the error of remote.ValidUTF8, which names the field, as
// the halves that the adapter generator writes do: the kernel half of a listener makes
// no call, the kernel side of a callback encodes no reply, and the plugin half of Echo
// sends no Callback (ADR-041 decision 10, its notes of 2026-12-02 and 2026-12-03).
func TestTheHalvesRefuseAStringThatIsNotUTF8(t *testing.T) {
	marks := expectfail.Set{
		"the kernel half of a listener":   "the kernel half of a listener calls with no check of its request",
		"the kernel side of a callback":   "the kernel side of a callback encodes its reply with no check",
		"the plugin half of the callback": "the plugin half of Echo encodes its request with no check",
	}
	named := func(t testing.TB, err error, field string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "the field aiops.test.probe.v0."+field+" is not valid UTF-8") {
			t.Errorf("the error %v, want the one that names the field %s", err, field)
		}
	}
	for _, tc := range []struct {
		name string
		run  func(t testing.TB)
	}{
		{"the kernel half of a listener", func(t testing.TB) {
			calls := 0
			_, err := Listener(func(context.Context, string, any, any) error { calls++; return nil })(t.Context(), invalid)
			named(t, err, "EchoRequest.msg")
			if calls != 0 {
				t.Errorf("%d calls, want none", calls)
			}
		}},
		{"the kernel side of a callback", func(t testing.TB) {
			in, err := proto.Marshal(&EchoRequest{Msg: "x"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = ServeCallback(t.Context(), answering{}, "Echo", in)
			named(t, err, "EchoReply.result")
		}},
		{"the plugin half of the callback", func(t testing.TB) {
			s := &session{}
			_, err := client{s}.Echo(t.Context(), invalid)
			named(t, err, "EchoRequest.msg")
			if s.callbacks != 0 {
				t.Errorf("%d Callbacks, want none", s.callbacks)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { marks.Run(t, tc.name, tc.run) })
	}
}
