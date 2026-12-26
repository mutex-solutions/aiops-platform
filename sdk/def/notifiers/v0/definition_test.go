// SPDX-License-Identifier: Apache-2.0

package notifiers_test

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{notifiers.Key},
		Hooks:   []deftest.Hook{deftest.Gate(notifiers.PreSend, "window", "policy")},
		Provide: func(c *kernel.Context) error { return notifiers.Key.Provide(c, nil) }})
}

func notice() notifiers.Notification {
	return notifiers.Notification{Class: notifiers.Incident, Kind: "incident.opened", Target: "email", Pillar: "incident", IncidentKey: "service:billing",
		Severity: "P1", DedupeKey: "k", Title: "SECRET", Body: "SECRET", Fields: []notifiers.Field{{Name: "region", Value: "SECRET"}},
		Actions: []notifiers.Action{{Kind: notifiers.Ack, Ref: "i-1"}, {Kind: notifiers.Catalogue, Name: "rollout-restart", Ref: "i-1"}}}
}

func page() notifiers.Notification {
	n := notice()
	n.Class, n.Kind, n.Recipient = notifiers.Page, "step-1", &notifiers.Recipient{Subject: "alice", Address: "SECRET"}
	return n
}

func TestCheck(t *testing.T) {
	bare := notice()
	bare.IncidentKey, bare.Class, bare.Fields, bare.Actions, bare.Body = "", notifiers.Approval, nil, nil, ""
	for name, n := range map[string]notifiers.Notification{"a notice": notice(), "a page": page(), "an approval with no incident": bare} {
		if err := n.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, change := range map[string]func(*notifiers.Notification){
		"no class":                        func(n *notifiers.Notification) { n.Class = "" },
		"the plural of a class":           func(n *notifiers.Notification) { n.Class = "pages" },
		"no kind":                         func(n *notifiers.Notification) { n.Kind = "" },
		"no target":                       func(n *notifiers.Notification) { n.Target = "" },
		"no dedupe key":                   func(n *notifiers.Notification) { n.DedupeKey = "" },
		"no title":                        func(n *notifiers.Notification) { n.Title = "" },
		"a replyTo of the caller":         func(n *notifiers.Notification) { n.ReplyTo = "m-1" },
		"kinds folded by the caller":      func(n *notifiers.Notification) { n.Folded = []string{"paging.acked"} },
		"a notice with a recipient":       func(n *notifiers.Notification) { n.Recipient = page().Recipient },
		"a page with no recipient":        func(n *notifiers.Notification) { n.Class = notifiers.Page },
		"a page with no address":          func(n *notifiers.Notification) { *n = page(); n.Recipient.Address = "" },
		"a page with no subject":          func(n *notifiers.Notification) { *n = page(); n.Recipient.Subject = "" },
		"a field with no name":            func(n *notifiers.Notification) { n.Fields[0].Name = "" },
		"an action of no kind":            func(n *notifiers.Notification) { n.Actions[0].Kind = "link" },
		"an action on nothing":            func(n *notifiers.Notification) { n.Actions[0].Ref = "" },
		"an ack with a name":              func(n *notifiers.Notification) { n.Actions[0].Name = "x" },
		"a catalogue action with no name": func(n *notifiers.Notification) { n.Actions[1].Name = "" },
	} {
		n := notice()
		change(&n)
		if err := n.Check(); !errors.Is(err, notifiers.ErrNotification) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: Check = %v, want ErrNotification with nothing that the notification says", name, err)
		}
	}
}

func TestClone(t *testing.T) {
	n := page()
	c := n.Clone()
	if !reflect.DeepEqual(c, n) {
		t.Fatalf("Clone = %+v, want %+v", c, n)
	}
	c.Recipient.Address, c.Fields[0].Value, c.Actions[0].Ref = "x", "x", "x"
	if !reflect.DeepEqual(n, page()) {
		t.Errorf("a change of the clone changes the notification: %+v", n)
	}
	if c := notice().Clone(); c.Recipient != nil {
		t.Error("the clone of a notice has a recipient")
	}
	digest := notifiers.Notification{Kind: "digest", Folded: []string{"paging.acked", "incident.resolved"}}
	clone := digest.Clone()
	if !slices.Equal(clone.Folded, digest.Folded) {
		t.Fatalf("the clone has the kinds %q, want %q", clone.Folded, digest.Folded)
	}
	clone.Folded[0] = "x"
	if digest.Folded[0] != "paging.acked" {
		t.Error("a change of the clone changes the kinds of the digest")
	}
}

func TestReceives(t *testing.T) {
	o, err := notifiers.Receives([]string{"pages", "incidents", "approvals", "digests"})
	if want := []notifiers.Class{notifiers.Page, notifiers.Incident, notifiers.Approval, notifiers.Digest}; err != nil || !slices.Equal(o.Receives, want) {
		t.Errorf("Receives = %v, %v; want %v", o.Receives, err, want)
	}
	if o, err := notifiers.Receives(nil); err != nil || o.Check() != nil || len(o.Receives) != 0 {
		t.Errorf("Receives of nothing = %v, %v", o, err)
	}
	for _, words := range [][]string{{"page"}, {"pages", "pages"}, {""}, {"incidents", "alerts"}} {
		if o, err := notifiers.Receives(words); !errors.Is(err, notifiers.ErrOptions) {
			t.Errorf("Receives(%q) = %v, %v; want ErrOptions", words, o, err)
		}
	}
	if err := (notifiers.Options{Receives: []notifiers.Class{"pages"}}).Check(); !errors.Is(err, notifiers.ErrOptions) {
		t.Errorf("Check of an unknown class = %v, want ErrOptions", err)
	}
}

// The proto carries every field of the Go types, under its name in snake case (ADR-066 decision
// 12). The class alone has another name, since class is a keyword of a language that it is generated for.
func TestTheProtoCarriesEveryField(t *testing.T) {
	src := read(t, "notifiers.proto")
	for _, x := range []any{notifiers.Notification{}, notifiers.Recipient{}, notifiers.Field{}, notifiers.Action{}, notifiers.Capabilities{}} {
		typ := reflect.TypeOf(x)
		_, body, ok := strings.Cut(src, "\nmessage "+typ.Name()+" {\n")
		if !ok {
			t.Errorf("the proto has no message %s", typ.Name())
			continue
		}
		body, _, _ = strings.Cut(body, "\n}")
		var want, got []string
		for i := range typ.NumField() {
			want = append(want, snake(typ.Field(i).Name))
		}
		for _, line := range strings.Split(body, "\n") {
			decl, _, _ := strings.Cut(line, " = ")
			got = append(got, decl[strings.LastIndex(decl, " ")+1:])
		}
		for i, w := range want {
			if w == "class" {
				want[i] = "notification_class"
			}
		}
		if slices.Sort(want); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
			t.Errorf("the message %s has the fields %v, and the Go type %v", typ.Name(), got, want)
		}
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func snake(name string) string {
	var b strings.Builder
	for i, r := range name {
		if i > 0 && 'A' <= r && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}
