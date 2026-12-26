// SPDX-License-Identifier: Apache-2.0

package notifiers

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// wire is a session and a call path in one: what crosses it is encoded and decoded again.
type wire struct {
	c      *kernel.Context
	reg    remote.Registration
	target any
}

func (w *wire) Register(_ *kernel.Context, r remote.Registration, target any) error {
	w.reg, w.target = r, target
	return nil
}

func (w *wire) Names(string) []string { return []string{w.reg.Name} }

func (*wire) Callback(context.Context, string, string, []byte, []byte) ([]byte, error) {
	return nil, errors.ErrUnsupported
}

func (w *wire) Invoke(ctx context.Context, effect uint64, method string, in, out any) error {
	leave, ok := w.c.Enter()
	if !ok {
		return kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	if effect != 7 || method != "/aiops.def.notifiers.v0.Notifier/Send" {
		return fmt.Errorf("a call of %s for the effect %d", method, effect)
	}
	b, err := proto.Marshal(in.(proto.Message))
	if err != nil {
		return err
	}
	req := new(SendRequest)
	if err := proto.Unmarshal(b, req); err != nil {
		return err
	}
	reply, err := server{func(context.Context, string) (any, error) { return w.target, nil }}.Send(ctx, req)
	if err != nil {
		return err
	}
	if b, err = proto.Marshal(reply); err != nil {
		return err
	}
	return proto.Unmarshal(b, out.(proto.Message))
}

// board is the notifier in the plugin process.
type board struct {
	can      def.Capabilities
	mu       sync.Mutex
	messages []conformance.Message
	got      []def.Notification
	ids      map[string]string
}

func (b *board) Capabilities() def.Capabilities { return b.can }

func (b *board) Send(ctx context.Context, n def.Notification) (string, error) {
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.got = append(b.got, n)
	key := h.Tenant() + "/" + n.DedupeKey
	if id := b.ids[key]; id != "" {
		return id, nil
	}
	m := conformance.Message{ID: fmt.Sprintf("m-%d", len(b.messages)+1), Under: n.ReplyTo, Text: strings.Join([]string{n.IncidentKey, n.Title, n.Body, fmt.Sprint(n.Fields, n.Actions)}, "\n")}
	if n.Recipient != nil {
		m.To = n.Recipient.Address
	}
	if n.Update {
		m.ID, m.Under = n.ReplyTo, ""
		b.messages[slices.IndexFunc(b.messages, func(o conformance.Message) bool { return o.ID == n.ReplyTo })] = m
	} else {
		b.messages = append(b.messages, m)
	}
	b.ids[key] = m.ID
	return m.ID, nil
}

// proxied is a row whose notifier is on the other side of a wire.
func proxied(w *wire, b *board, o def.Options) kernel.Plugin {
	b.ids = map[string]string{}
	return kernel.Define(kernel.Plugin{ID: "test/proxied", Inject: []kernel.Dep{kernel.Need(def.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			w.c = c
			if err := (registry{w}).Register(c, "board", o, b); err != nil {
				return err
			}
			got, n, err := NewNotifier(w, 7, w.reg.Spec)
			if err != nil {
				return err
			}
			return def.Key.Of(c).Register(c, w.reg.Name, got, n)
		}})
}

// A notifier passes the obligations half of the suite through both halves of the adapter.
func TestSuiteThroughTheAdapter(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		b := &board{can: def.Capabilities{Threads: true, Updates: true, Actions: true, Direct: true}}
		f := root.Plugin(proxied(&wire{}, b, def.Options{Receives: def.Classes()}), nil)
		return conformance.Contribution(f, func() []conformance.Message {
			b.mu.Lock()
			defer b.mu.Unlock()
			return slices.Clone(b.messages)
		}), root
	})
}

// Every field of a notification, each capability and each class cross as they are.
func TestEveryFieldCrosses(t *testing.T) {
	full := def.Notification{Class: def.Page, Kind: "a", Target: "b", Recipient: &def.Recipient{Subject: "c", Address: "d"}, Pillar: "e", IncidentKey: "f", Severity: "g",
		DedupeKey: "h", ReplyTo: "i", Update: true, Title: "j", Body: "k", Fields: []def.Field{{Name: "l", Value: "m"}, {Name: "n", Value: "o"}},
		Actions: []def.Action{{Kind: def.Ack, Ref: "p"}, {Kind: def.Catalogue, Name: "q", Ref: "r"}}, Folded: []string{"s", "t"}}
	for v, i := reflect.ValueOf(full), 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Fatalf("the case leaves the field %s empty", v.Type().Field(i).Name)
		}
	}
	root := kerneltest.New(t)
	b, w := &board{ids: map[string]string{}}, &wire{}
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "test/holder", Apply: func(c *kernel.Context, _ any) error { w.c = c; return nil }}))
	b.messages = []conformance.Message{{ID: "i"}}
	for i, can := range []def.Capabilities{{Threads: true}, {Updates: true}, {Actions: true}, {Direct: true}, {}} {
		b.can = can
		o := def.Options{Receives: def.Classes()[:min(i, 4)]}
		if err := (registry{w}).Register(w.c, "x", o, b); err != nil {
			t.Fatal(err)
		}
		got, n, err := NewNotifier(w, 7, w.reg.Spec)
		if err != nil || !slices.Equal(got.Receives, o.Receives) || n.Capabilities() != can {
			t.Errorf("the registration of %+v, %+v reads as %+v, %+v, %v", o, can, got, n.Capabilities(), err)
		}
	}
	_, n, err := NewNotifier(w, 7, w.reg.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if want := (remote.Registration{Definition: "notifiers@0.1", Label: def.Label("x"), Name: "x", Spec: w.reg.Spec}); !reflect.DeepEqual(w.reg, want) {
		t.Errorf("the registration is %+v, want %+v", w.reg, want)
	}
	ctx := tenantsfake.As(t.Context(), "acme")
	if id, err := n.Send(ctx, full); id != "i" || err != nil || !reflect.DeepEqual(b.got[0], full) {
		t.Errorf("Send = %q, %v and the notifier got %+v; want %+v", id, err, b.got, full)
	}
	bad := full
	bad.Fields = []def.Field{{Name: "l", Value: "\xff"}}
	if id, err := n.Send(ctx, bad); id != "" || err == nil || len(b.got) != 1 {
		t.Errorf("Send of a text that is not UTF-8 = %q, %v with %d calls; want an error and no call", id, err, len(b.got))
	}
}

func TestRefusals(t *testing.T) {
	empty, _ := proto.Marshal(&RegisterSpec{Receives: []string{"page"}})
	unknown, _ := proto.Marshal(&RegisterSpec{Receives: []string{"pages"}, Capabilities: &Capabilities{}})
	for name, spec := range map[string][]byte{"no spec": nil, "no capabilities": empty, "an unknown class": unknown, "no message": []byte("x")} {
		if _, _, err := NewNotifier(nil, 1, spec); !errors.Is(err, def.ErrOptions) {
			t.Errorf("a registration with %s: %v, want ErrOptions", name, err)
		}
	}
	w := &wire{}
	if err := (registry{w}).Register(nil, "x", def.Options{Receives: []def.Class{"pages"}}, &board{}); !errors.Is(err, def.ErrOptions) || w.target != nil {
		t.Errorf("Register for an unknown class = %v, want ErrOptions and no Register on the wire", err)
	}
	if err := (registry{w}).Register(nil, "x", def.Options{}, nil); !errors.Is(err, def.ErrOptions) {
		t.Errorf("Register of nothing = %v, want ErrOptions", err)
	}
	if _, err := (registry{w}).Notify(t.Context(), def.Notification{}); !errors.Is(err, remote.ErrNotOffered) {
		t.Errorf("Notify in a plugin process = %v, want ErrNotOffered", err)
	}
	if got, err := (registry{w}).Targets(t.Context(), def.Page); !errors.Is(err, remote.ErrNotOffered) || got != nil {
		t.Errorf("Targets in a plugin process = %v, %v, want ErrNotOffered", got, err)
	}
}
