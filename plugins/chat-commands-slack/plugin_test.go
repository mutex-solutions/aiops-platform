// SPDX-License-Identifier: Apache-2.0

package chatcommandsslack_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	chatcommandsslack "github.com/mutex-solutions/aiops-platform/plugins/chat-commands-slack"
	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0/fake"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	incidentsfake "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0/fake"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The obligations of the suite of chatsurfaces run on the commands of the row. The one that
// needs the incidents is of a fiber of its own, below which the suite does not look: see TestVerbs.
func TestConformance(t *testing.T) { conformance.Run(t, MountChatsurfaces) }

// MountChatsurfaces is the mount that step 5 of plugin check looks up by its name.
func MountChatsurfaces(t *testing.T) (conformance.Subject, *kernel.Root) {
	root := kerneltest.New(t)
	return conformance.Contribution(root.Plugin(chatcommandsslack.Plugin, nil)), root
}

// room is a surface with one conversation, that of an incident.
type room struct{ chatsurfaces.Surface }

func (room) Serve(ctx context.Context, _ chatsurfaces.EnvelopeSink) error {
	<-ctx.Done()
	return ctx.Err()
}

func (room) Session(context.Context, chatsurfaces.Place, string) (*chatsurfaces.Session, error) {
	return &chatsurfaces.Session{Thread: chatsurfaces.Thread{State: chatsurfaces.Active, Subject: incidents.Subject("i-7")}, Channel: "change"}, nil
}

func TestVerbs(t *testing.T) {
	root := kerneltest.New(t)
	rec, chat := fake.New()
	kerneltest.Mount(root, chat, kernel.Define(kernel.Plugin{ID: "aiops-test/room", Inject: []kernel.Dep{kernel.Need(chatsurfaces.Key)},
		Apply: func(c *kernel.Context, _ any) error {
			return chatsurfaces.Key.Of(c).Register(c, "slack", chatsurfaces.Options{}, room{})
		}}), chatcommandsslack.Plugin)
	alice := identitiesfake.Caller("acme", "alice", false)
	run := func(verb, ref, text string) (reply *chatsurfaces.Reply, refused string) {
		t.Helper()
		x, ok := rec.Command(verb)
		if !ok {
			t.Fatalf("there is no verb %q", verb)
		}
		reply, err := x.Run(tenantsfake.As(t.Context(), "acme"), &chatsurfaces.Invocation{Key: "k", Surface: "slack", Kind: chatsurfaces.Typed, Person: chatsurfaces.Person{ID: "UALICE"}, By: alice, Verb: verb, Ref: ref, Text: text})
		if no := (*chatsurfaces.Refusal)(nil); errors.As(err, &no) {
			return nil, no.Text
		}
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		return reply, ""
	}
	for verb, pillar := range map[string]string{"ask": "", "incident": "incident", "change": "change", "compliance": "compliance"} {
		if r, _ := run(verb, "", " why? "); r == nil || r.Ask == nil || *r.Ask != (chatsurfaces.Asked{Pillar: pillar, Text: "why?"}) {
			t.Errorf("%s asks %+v", verb, r)
		}
		if _, no := run(verb, "", " "); !strings.Contains(no, "/aiops "+verb) {
			t.Errorf("%s with no question: %q", verb, no)
		}
		if x, _ := rec.Command(verb); x.Permission != tenants.ChatAsk {
			t.Errorf("%s asks for %q", verb, x.Permission)
		}
	}
	if _, there := rec.Command("investigate"); there {
		t.Error("investigate is there without the incidents")
	}
	r, _ := run("help", "", "")
	if m := r.Message; !strings.Contains(m.Text, "/aiops ask <question>") || strings.Contains(m.Text, "investigate") || len(m.Only) != 1 {
		t.Errorf("help is %+v", m)
	}
	r, _ = run("status", "", "")
	if m := r.Message; !strings.Contains(m.Text, alice.Subject()) || m.Fields[0].Value != "acme" || !strings.Contains(m.Fields[1].Value, "/aiops link") || m.Fields[2].Value != "change" || m.Fields[4].Value != "i-7" {
		t.Errorf("status is %+v", m)
	}

	// With the incidents the verb is there. A click and a typed id start the same run.
	cases, in := incidentsfake.New()
	kerneltest.Mount(root, in)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	key, err := entity.New(entity.Service, "", "prod", "billing")
	if err != nil {
		t.Fatal(err)
	}
	id := cases.Apply("acme", signals.Placement{Key: key, Fingerprint: "f1", Priority: "P1", Policy: "on-demand"}).ID
	if x, _ := rec.Command("investigate"); x.Permission != tenants.IncidentsAct || x.Verified {
		t.Errorf("investigate asks for %q", x.Permission)
	}
	clicked, no := run("investigate", id, "")
	if clicked == nil || no != "" {
		t.Fatalf("a click on Investigate: %q", no)
	}
	typed, _ := run("investigate", "", " "+id+" ")
	if typed == nil || typed.Message.Fields[1].Value == "" || typed.Message.Fields[1] != clicked.Message.Fields[1] {
		t.Errorf("a click and the typed verb start %+v and %+v, want one run", clicked.Message, typed)
	}
	if kept := cases.Kept("acme")[0]; len(kept.Runs) != 1 || kept.Runs[0].By != alice.Subject() {
		t.Errorf("the incident has the runs %+v, want one by alice", kept.Runs)
	}
	for _, none := range []string{"", "i-of-nobody"} {
		if _, no := run("investigate", "", none); no == "" {
			t.Errorf("an investigation of %q is not refused", none)
		}
	}
	cases.Resolve("acme", id)
	if _, no := run("investigate", id, ""); !strings.Contains(no, "cannot be investigated now") {
		t.Errorf("an incident that has ended: %q", no)
	}
}
