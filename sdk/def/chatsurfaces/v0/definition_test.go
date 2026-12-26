// SPDX-License-Identifier: Apache-2.0

package chatsurfaces_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	chatsurfaces "github.com/mutex-solutions/aiops-platform/sdk/def/chatsurfaces/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{chatsurfaces.Key, chatsurfaces.CommandsKey}})
}

func TestEnvelope(t *testing.T) {
	at := chatsurfaces.Place{Installation: "i", Channel: "c"}
	click := chatsurfaces.InboundEnvelope{Key: "k", Kind: chatsurfaces.Click, At: at, Person: chatsurfaces.Person{ID: "p"}, Verb: "approve", Ref: "a-1"}
	question := chatsurfaces.InboundEnvelope{Key: "k", Kind: chatsurfaces.Question, At: at, Person: chatsurfaces.Person{ID: "p"}, Text: "why?"}
	for _, in := range []chatsurfaces.InboundEnvelope{click, question} {
		if err := in.Check(); err != nil {
			t.Error(err)
		}
	}
	for what, change := range map[string]func(q, c *chatsurfaces.InboundEnvelope){
		"no kind":              func(q, _ *chatsurfaces.InboundEnvelope) { q.Kind = "" },
		"no key":               func(q, _ *chatsurfaces.InboundEnvelope) { q.Key = "" },
		"a key of two lines":   func(q, _ *chatsurfaces.InboundEnvelope) { q.Key = "a\nb" },
		"no installation":      func(q, _ *chatsurfaces.InboundEnvelope) { q.At.Installation = "" },
		"no person":            func(q, _ *chatsurfaces.InboundEnvelope) { q.Person.ID = "" },
		"no question":          func(q, _ *chatsurfaces.InboundEnvelope) { q.Text = "\n" },
		"a book":               func(q, _ *chatsurfaces.InboundEnvelope) { q.Text = strings.Repeat("a", chatsurfaces.MaxText+1) },
		"bytes":                func(q, _ *chatsurfaces.InboundEnvelope) { q.Text = "a\x00" },
		"a question of a verb": func(q, _ *chatsurfaces.InboundEnvelope) { q.Verb = "approve" },
		"a click on nothing":   func(_, c *chatsurfaces.InboundEnvelope) { c.Verb = "" },
		"a verb of two words":  func(_, c *chatsurfaces.InboundEnvelope) { c.Verb = "approve it" },
	} {
		q, c := question, click
		if change(&q, &c); q.Check() == nil && c.Check() == nil {
			t.Errorf("an envelope with %s is taken", what)
		}
		for _, in := range []chatsurfaces.InboundEnvelope{q, c} {
			if err := in.Check(); err != nil && !errors.Is(err, chatsurfaces.ErrEnvelope) {
				t.Errorf("%s: %v, want ErrEnvelope", what, err)
			}
		}
	}
	if err := (*chatsurfaces.InboundEnvelope)(nil).Check(); !errors.Is(err, chatsurfaces.ErrEnvelope) {
		t.Errorf("no envelope: %v", err)
	}
}

func TestMessage(t *testing.T) {
	good := chatsurfaces.OutboundMessage{Key: "k", At: chatsurfaces.Place{Installation: "i", Channel: "c"}, Look: chatsurfaces.Notice, Title: "a", Text: "b", Fields: []chatsurfaces.Field{{Name: "n", Value: "c"}},
		Actions: []chatsurfaces.Action{{Verb: "ack", Ref: "i-1", Label: "Ack"}}}
	if err := good.Check(); err != nil {
		t.Error(err)
	}
	placed := good
	if placed.At, placed.Pillar = (chatsurfaces.Place{}), "incident"; placed.Check() != nil {
		t.Errorf("a message to the place of a pillar: %v", placed.Check())
	}
	for what, change := range map[string]func(*chatsurfaces.OutboundMessage){
		"no key":            func(m *chatsurfaces.OutboundMessage) { m.Key = "" },
		"no look":           func(m *chatsurfaces.OutboundMessage) { m.Look = "" },
		"no place":          func(m *chatsurfaces.OutboundMessage) { m.At = chatsurfaces.Place{} },
		"half a place":      func(m *chatsurfaces.OutboundMessage) { m.At.Channel = "" },
		"nothing to say":    func(m *chatsurfaces.OutboundMessage) { m.Title, m.Text = "", "" },
		"an unnamed action": func(m *chatsurfaces.OutboundMessage) { m.Actions = []chatsurfaces.Action{{Verb: "ack", Ref: "i-1"}} },
		"a step to http": func(m *chatsurfaces.OutboundMessage) {
			m.Actions = []chatsurfaces.Action{{URL: "http://a.example", Label: "Go"}}
		},
		"a step of both": func(m *chatsurfaces.OutboundMessage) {
			m.Actions = []chatsurfaces.Action{{URL: "https://a.example", Verb: "ack", Label: "Go"}}
		},
		"a form of nothing": func(m *chatsurfaces.OutboundMessage) {
			m.Actions = []chatsurfaces.Action{{Verb: "ack", Ref: "i-1", Label: "Ack", Form: []chatsurfaces.Input{{Name: "n"}}}}
		},
	} {
		m := good.Clone()
		if change(m); !errors.Is(m.Check(), chatsurfaces.ErrMessage) {
			t.Errorf("a message with %s: %v, want ErrMessage", what, m.Check())
		}
	}
	for _, a := range []chatsurfaces.Action{{URL: "https://a.example/x?y=z", Label: "Go"}, {Verb: "ack", Ref: "i-1", Label: "Ack", Form: []chatsurfaces.Input{{Name: "n", Label: "N"}}}} {
		m := good.Clone()
		if m.Actions = []chatsurfaces.Action{a}; m.Check() != nil {
			t.Errorf("%+v: %v", a, m.Check())
		}
	}
	c := good.Clone()
	for i, s := range c.Texts() {
		*s = strings.Repeat("x", i+1)
	}
	if c.Title != "x" || c.Text != "xx" || c.Fields[0].Value != "xxx" || good.Fields[0].Value != "c" {
		t.Errorf("Texts of a clone gives %+v and leaves %+v", c, good)
	}
}

func TestCommand(t *testing.T) {
	run := func(context.Context, *chatsurfaces.Invocation) (*chatsurfaces.Reply, error) { return nil, nil }
	for _, c := range []struct {
		x  chatsurfaces.Command
		ok bool
	}{{chatsurfaces.Command{Verb: "ack", Summary: "s", Run: run}, true}, {chatsurfaces.Command{Verb: "Ack", Summary: "s", Run: run}, false}, {chatsurfaces.Command{Verb: "ack", Run: run}, false}, {chatsurfaces.Command{Verb: "ack", Summary: "s"}, false},
		{chatsurfaces.Command{Verb: "approve", Summary: "s", Run: run, Permission: tenants.ApprovalsDecide}, false}, {chatsurfaces.Command{Verb: "approve", Summary: "s", Run: run, Permission: tenants.ApprovalsDecide, Verified: true}, true},
		{chatsurfaces.Command{Verb: "link", Summary: "s", Run: run, Unlinked: true}, true}, {chatsurfaces.Command{Verb: "link", Summary: "s", Run: run, Unlinked: true, Permission: tenants.ChatAsk}, false}, {chatsurfaces.Command{Verb: "link", Summary: "s", Run: run, Unlinked: true, Verified: true}, false}} {
		if err := c.x.Check(); (err == nil) != c.ok || err != nil && !errors.Is(err, chatsurfaces.ErrRegistration) {
			t.Errorf("%+v: %v", c.x, err)
		}
	}
}
