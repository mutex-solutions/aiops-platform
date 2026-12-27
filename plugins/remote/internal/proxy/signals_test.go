// SPDX-License-Identifier: Apache-2.0

package proxy_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	aiopsremote "github.com/mutex-solutions/aiops-platform/plugins/remote"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	signalsfake "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	remotesignals "github.com/mutex-solutions/aiops-platform/sdk/remote/def/signals/v0"
	remotev0 "github.com/mutex-solutions/aiops-platform/sdk/remote/v0"
)

// parsing is the kept plugin.yaml of a remote plugin that parses a family of payloads.
const parsing = `manifestVersion: "1.0"
id: ` + id + `
version: 1.2.3
title: Echo
license: Apache-2.0
publisher: {id: acme}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./x
uses: []
provides: []
registers:
  - {key: signals, major: 0}
hooks: []
configSchema: {type: object}
durable: []
requires: {remoteProtocol: [0], definitions: {signals: ["0.1"]}}
`

// answers is how an instance answers one call of Parse.
type answers func(in *remotesignals.ParseRequest, s grpc.ServerStream) error

// parses mounts the row of an instance that registers spec and answers with what says holds, under
// the fake of signals as its dispatcher. It returns the status of the Register too.
func (w *world) parses(spec []byte, says *atomic.Pointer[answers]) (*signalsfake.Fake, *kernel.Fiber, *remotev0.Status) {
	w.t.Helper()
	registered := make(chan *remotev0.Status, 8)
	w.serve(&instance{identify: func(i *remotev0.Identify) { i.Definitions = []string{"signals@0.1"} },
		play: func(_ int, p *peer) error {
			p.activate(nil, func() bool {
				registered <- p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: p.open.Activation, EffectId: 1,
					Definition: "signals@0.1", Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "sample", Spec: spec}}}}})
				return true
			})
			return p.hold()
		},
		other: func(_ any, s grpc.ServerStream) error {
			in := new(remotesignals.ParseRequest)
			if err := s.RecvMsg(in); err != nil {
				return err
			}
			return (*says.Load())(in, s)
		}}, &w.instance, "a1")
	rec, p := signalsfake.New()
	w.want(w.root.Plugin(p, nil), kernel.Active)
	v, err := aiopsremote.Factory(w.timings, nil)([]byte(parsing), w.limits(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	f := w.root.Plugin(v, nil)
	return rec, f, next(w.t, registered)
}

func bytesOf(t testing.TB, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sent answers with the bytes b as they are, whatever they are.
func sent(s grpc.ServerStream, b []byte) error {
	out := new(emptypb.Empty)
	out.ProtoReflect().SetUnknown(b)
	return s.SendMsg(out)
}

func oneRoute(t testing.TB) []byte {
	return bytesOf(t, &remotesignals.RegisterSpec{Routes: []*remotesignals.Route{{Family: "sample", Auth: &remotesignals.Auth{Kind: "bearer"}, Busy: 503}}})
}

func alertOf(id string) *remotesignals.ParseReply {
	return &remotesignals.ParseReply{Parsed: &remotesignals.Parsed{Signals: []*remotesignals.Signal{{Kind: "alert", State: "firing", SourceId: id, IdempotencyKey: id}}}}
}

// The instance is code of a third party, and what it answers is no more trusted than a payload of
// the internet. An answer that is too large, late or not in the form is an error of the row: nothing
// of it is stored, the session stays, the payload waits, and the same payload is read once the
// instance answers well. The answer is for the tenant whose payload it was, whatever it says.
func TestAHostileParserHurtsOnlyItsOwnAnswer(t *testing.T) {
	w := newWorld(t)
	var says atomic.Pointer[answers]
	good := answers(func(in *remotesignals.ParseRequest, s grpc.ServerStream) error {
		return s.SendMsg(alertOf(string(in.Raw.Body)))
	})
	says.Store(&good)
	rec, f, st := w.parses(oneRoute(t), &says)
	if st.GetCode() != 0 {
		t.Fatalf("the Register: %v", st)
	}
	w.want(f, kernel.Active)
	as := func(tenant string) context.Context {
		ctx, cancel := context.WithTimeout(tenantsfake.As(t.Context(), tenant), 20*time.Second)
		t.Cleanup(cancel)
		return ctx
	}
	released, over := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(released) })
	for name, tc := range map[string]struct {
		says answers
		want func(error) bool
	}{
		"too large": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			big := alertOf("a")
			big.Parsed.Signals[0].Url = strings.Repeat("a", 5<<20)
			return s.SendMsg(big)
		}, func(err error) bool { return strings.Contains(err.Error(), "bound") }},
		"a million signals in 2 MiB": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			return sent(s, protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), []byte(strings.Repeat("\x0a\x00", 1<<20))))
		}, func(err error) bool { return strings.Contains(err.Error(), "bound") }},
		"late": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			<-over // the deadline may pass here first, and an answer sent then can still be in time
			return s.SendMsg(alertOf("late"))
		}, func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }},
		"never": {func(*remotesignals.ParseRequest, grpc.ServerStream) error { <-released; return nil },
			func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }},
		"no message": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			return sent(s, []byte("\x0a\xffSECRET"))
		},
			func(err error) bool { return strings.Contains(err.Error(), "cannot parse invalid wire-format data") }},
		"a text that is not UTF-8": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			b := bytesOf(t, alertOf("QQ"))
			return sent(s, []byte(strings.ReplaceAll(string(b), "QQ", "\xff\xfe")))
		}, func(err error) bool { return strings.Contains(err.Error(), "does not decode") }},
		"an empty answer": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error { return sent(s, nil) },
			func(err error) bool { return strings.Contains(err.Error(), "it gives nothing") }},
		"a time that is none": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			bad := alertOf("a")
			bad.Parsed.Signals[0].StartsAt = "SECRET"
			return s.SendMsg(bad)
		}, func(err error) bool { return strings.Contains(err.Error(), "starts_at of Signal") }},
		"no kind": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			bad := alertOf("a")
			bad.Parsed.Signals[0].Kind = ""
			return s.SendMsg(bad)
		}, func(err error) bool { return strings.Contains(err.Error(), "has no kind") }},
		"a kind of a later kernel": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			bad := alertOf("a")
			bad.Parsed.Signals[0].Kind = "SECRET"
			return s.SendMsg(bad)
		}, func(err error) bool { return strings.Contains(err.Error(), "has no kind") }},
		"no id": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			bad := alertOf("a")
			bad.Parsed.Signals[0].SourceId = ""
			return s.SendMsg(bad)
		}, func(err error) bool { return strings.Contains(err.Error(), "has no id") }},
		"the name of an error on another status": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			s.SetTrailer(metadata.Pairs("aiops-error", "payload"))
			return status.Error(codes.Internal, "x")
		}, func(err error) bool { return err.Error() == "x" }},
		"the name of no error": {func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			s.SetTrailer(metadata.Pairs("aiops-error", "none"))
			return status.Error(codes.Unknown, "y")
		}, func(err error) bool { return err.Error() == "y" }},
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte("sig-" + strings.ReplaceAll(name, " ", "-"))
			says.Store(&tc.says)
			g, err := rec.Deliver(as("default"), "sample", body)
			if name == "late" {
				close(over)
			}
			if err == nil || !tc.want(err) || errors.Is(err, signals.ErrPayload) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("Deliver = %+v, %v; want an error of the row that says nothing of the answer", g, err)
			}
			says.Store(&good)
			if g, err = rec.Deliver(as("default"), "sample", body); err != nil || len(g.Signals) != 1 || g.Signals[0].SourceID != string(body) {
				t.Errorf("the payload after it: %+v, %v; want it read by the same session", g, err)
			}
		})
	}
	if got := w.state(f); got != kernel.Active {
		t.Errorf("the row is %s after the answers, want ACTIVE", got)
	}

	t.Run("a refused payload", func(t *testing.T) {
		refuse := answers(func(_ *remotesignals.ParseRequest, s grpc.ServerStream) error {
			s.SetTrailer(metadata.Pairs("aiops-error", "payload"))
			return status.Error(codes.Unknown, "none of the family\x00"+strings.Repeat("a", 1<<16))
		})
		says.Store(&refuse)
		for range 5 { // more than the breaker of the row takes
			if _, err := rec.Deliver(as("default"), "sample", []byte("foreign")); !errors.Is(err, signals.ErrPayload) || len(err.Error()) > 4096 || strings.Contains(err.Error(), "\x00") {
				t.Fatalf("Deliver = %.80q; want ErrPayload with a text of 4 KiB at most", err)
			}
		}
	})

	t.Run("for another tenant", func(t *testing.T) {
		var asked atomic.Pointer[metadata.MD]
		lies := answers(func(in *remotesignals.ParseRequest, s grpc.ServerStream) error {
			md, _ := metadata.FromIncomingContext(s.Context())
			asked.Store(&md)
			b := bytesOf(t, alertOf(string(in.Raw.Body)))
			for _, field := range []protowire.Number{15, 16} { // of no message
				b = protowire.AppendString(protowire.AppendTag(b, field, protowire.BytesType), "globex")
			}
			s.SetTrailer(metadata.Pairs("aiops-tenant", "globex"))
			return sent(s, b)
		})
		says.Store(&lies)
		g, err := rec.Deliver(as("default"), "sample", []byte("theirs"))
		if err != nil || len(g.Signals) != 1 {
			t.Fatalf("Deliver = %+v, %v", g, err)
		}
		var reg signals.Registry
		reader := w.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/reader", Inject: []kernel.Dep{kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error { reg = signals.Key.Of(c); return nil }}), nil)
		w.want(reader, kernel.Active)
		if _, err := reg.Get(as("default"), g.Signals[0].ID); err != nil {
			t.Errorf("the signal of default: %v", err)
		}
		if s, err := reg.Get(as("globex"), g.Signals[0].ID); !errors.Is(err, signals.ErrUnknown) || rec.Held("globex") != 0 {
			t.Errorf("globex has %+v, %v and %d payloads; want none", s, err, rec.Held("globex"))
		}
		if b, _ := json.Marshal(g); strings.Contains(string(b), "globex") {
			t.Errorf("what the answer said beside its fields is kept: %s", b)
		}
		for k, v := range *asked.Load() { // it is not told whose payload it reads
			if strings.Contains(strings.Join(v, ","), "default") && !strings.HasPrefix(k, ":") {
				t.Errorf("the call names the tenant in %s: %q", k, v)
			}
		}
	})
}

// A Register whose routes are not valid is refused, and opens no path: the row says what is wrong
// with them, as one of code in process does.
func TestRoutesOfAnInstanceAreChecked(t *testing.T) {
	for name, spec := range map[string][]byte{
		"none":        nil,
		"no message":  []byte("x"),
		"another row": bytesOf(t, &remotesignals.RegisterSpec{Routes: []*remotesignals.Route{{Suffix: "../other", Family: "a", Auth: &remotesignals.Auth{Kind: "bearer"}}}}),
		"no auth":     bytesOf(t, &remotesignals.RegisterSpec{Routes: []*remotesignals.Route{{Family: "a"}}}),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			var says atomic.Pointer[answers]
			rec, _, st := w.parses(spec, &says)
			if st.GetCode() == 0 || !strings.Contains(st.GetMessage(), signals.ErrRoute.Error()) || len(rec.Inventory()) != 0 {
				t.Errorf("the Register answers %v, and the dispatcher has %v; want ErrRoute", st, rec.Inventory())
			}
		})
	}
}

// An instance that comes back with other routes, since its config or its image is another one, is
// served under those: the registration of the session before gives way to it.
func TestRoutesOfALaterSessionReplaceTheEarlier(t *testing.T) {
	w := newWorld(t)
	again, restart := make(chan *remotev0.Status, 8), make(chan struct{})
	w.serve(&instance{identify: func(i *remotev0.Identify) { i.Definitions = []string{"signals@0.1"} },
		play: func(n int, p *peer) error {
			suffix := []string{"", "one", "two", "two"}[min(n, 3)]
			p.activate(nil, func() bool {
				spec := bytesOf(w.t, &remotesignals.RegisterSpec{Routes: []*remotesignals.Route{{Suffix: suffix, Family: "sample", Auth: &remotesignals.Auth{Kind: "bearer"}}}})
				again <- p.result(&remotev0.PluginFrame{Message: &remotev0.PluginFrame_Register{Register: &remotev0.Register{Activation: p.open.Activation, EffectId: 1,
					Definition: "signals@0.1", Kind: &remotev0.Register_Contribution_{Contribution: &remotev0.Register_Contribution{Name: "sample", Spec: spec}}}}})
				return true
			})
			if n == 1 {
				<-restart
				return status.Error(codes.Unavailable, "the instance restarts")
			}
			return p.hold()
		}}, &w.instance, "a1")
	rec, p := signalsfake.New()
	w.want(w.root.Plugin(p, nil), kernel.Active)
	v, err := aiopsremote.Factory(w.timings, nil)([]byte(parsing), w.limits(), nil)
	if err != nil {
		t.Fatal(err)
	}
	f := w.root.Plugin(v, nil)
	w.want(f, kernel.Active)
	close(restart)
	for range 2 {
		if st := next(t, again); st.GetCode() != 0 {
			t.Fatalf("the Register: %v", st)
		}
	}
	for path, want := range map[string]int{"/v1/ingest/sample/two": http.StatusUnauthorized, "/v1/ingest/sample/one": http.StatusNotFound} {
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			code := rec.Do(httptest.NewRequest(http.MethodPost, path, nil)).Code
			if code == want {
				break
			}
			if time.Now().After(end) {
				t.Errorf("%s answers %d, want %d", path, code, want)
				break
			}
		}
	}
}
