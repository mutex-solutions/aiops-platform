// SPDX-License-Identifier: Apache-2.0

package notifierslack_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	notifierslack "github.com/mutex-solutions/aiops-platform/plugins/notifier-slack"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	chatfake "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// wall is a surface that keeps what it is given, by the name that the row posts to.
type wall struct {
	mu        sync.Mutex
	posts     []*post
	sessions  []chatsurfaces.Thread
	places    []chatsurfaces.Place
	fails     error
	updateErr error
}

type post struct {
	ref chatsurfaces.MessageRef
	m   *chatsurfaces.OutboundMessage
}

func (w *wall) lock() func() { w.mu.Lock(); return w.mu.Unlock }

func (*wall) Serve(ctx context.Context, _ chatsurfaces.EnvelopeSink) error {
	<-ctx.Done()
	return ctx.Err()
}

func (*wall) ResolveTenant(context.Context, *chatsurfaces.InboundEnvelope, chatsurfaces.As) (string, error) {
	return "", chatsurfaces.ErrDropped
}

func (w *wall) Post(_ context.Context, m *chatsurfaces.OutboundMessage) (*chatsurfaces.MessageRef, error) {
	defer w.lock()()
	if w.fails != nil {
		return nil, w.fails
	}
	at := m.At
	if at.Channel == "" {
		at = chatsurfaces.Place{Installation: "i", Channel: "of-" + m.Pillar}
		if len(m.Only) == 1 {
			at.Channel = "direct-" + m.Only[0]
		}
	}
	p := &post{chatsurfaces.MessageRef{At: at, ID: fmt.Sprint("m", len(w.posts)+1)}, m}
	w.posts = append(w.posts, p)
	return &p.ref, nil
}

func (w *wall) UpdateMessage(_ context.Context, ref *chatsurfaces.MessageRef, m *chatsurfaces.OutboundMessage) error {
	defer w.lock()()
	if w.updateErr != nil {
		return w.updateErr
	}
	for _, p := range w.posts {
		if p.ref == *ref {
			p.m = m
			return nil
		}
	}
	return errors.New("no such message")
}

func (*wall) Session(context.Context, chatsurfaces.Place, string) (*chatsurfaces.Session, error) {
	return &chatsurfaces.Session{}, nil
}

func (w *wall) SetSession(_ context.Context, at chatsurfaces.Place, _ string, t chatsurfaces.Thread) error {
	defer w.lock()()
	w.places, w.sessions = append(w.places, at), append(w.sessions, t)
	return nil
}

func (*wall) Record(context.Context, *chatsurfaces.Interaction) error { return nil }

func (w *wall) seen() []post {
	defer w.lock()()
	out := make([]post, len(w.posts))
	for i, p := range w.posts {
		out[i] = *p
	}
	return out
}

func id(t testing.TB, ref chatsurfaces.MessageRef) string {
	t.Helper()
	raw, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// mounted is a root with the row over chat and the wall.
func mounted(t *testing.T) (*kernel.Root, *kernel.Fiber, *wall) {
	t.Helper()
	root, w := kerneltest.New(t), &wall{}
	_, chat := chatfake.New()
	_, store := kvfake.New()
	kerneltest.Mount(root, chat, store, kernel.Define(kernel.Plugin{ID: "aiops-test/wall", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return chatsurfaces.Key.Of(c).Register(c, "slack", chatsurfaces.Options{}, w)
		}}))
	return root, root.Plugin(notifierslack.Plugin, map[string]any{"receives": []any{"incidents", "approvals", "digests", "pages"}}), w
}

// The suite runs on the row over the fake of chat. chat-surface-slack passes the suite of chatsurfaces, and
// TestChatopsSlackOnDSN of cmd/aiopsctl/smokeboot has both over the real rows.
func TestConformance(t *testing.T) { conformance.Run(t, MountNotifiers) }

// MountNotifiers is the mount that step 5 of plugin check looks up by its name.
func MountNotifiers(t *testing.T) (conformance.Subject, *kernel.Root) {
	root, f, w := mounted(t)
	return conformance.Contribution(f, func() (out []conformance.Message) {
		posts := w.seen()
		for _, p := range posts {
			m := conformance.Message{ID: id(t, p.ref), To: strings.Join(p.m.Only, " "), Text: p.m.Title + "\n" + p.m.Text}
			if i := slices.IndexFunc(posts, func(o post) bool { return o.ref.ID == p.ref.At.Thread && o.ref.At.Channel == p.ref.At.Channel }); i >= 0 {
				m.Under = id(t, posts[i].ref)
			}
			for _, f := range p.m.Fields {
				m.Text += "\n" + f.Name + ": " + f.Value
			}
			for _, a := range p.m.Actions {
				kind := map[string]notifiers.ActionKind{"ack": notifiers.Ack, "investigate": notifiers.Investigate, "request": notifiers.Catalogue}[a.Verb]
				m.Text += fmt.Sprintf("\n[%s %s %s]", kind, a.Label, a.Ref)
			}
			out = append(out, m)
		}
		return out
	}), root
}
