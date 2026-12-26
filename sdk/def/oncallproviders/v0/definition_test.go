// SPDX-License-Identifier: Apache-2.0

package oncallproviders_test

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7), and no hook is on the way of a
// page (00-decisions.md section 2.1 row 5).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{oncallproviders.Key}})
}

func ref(t *testing.T, s string) entity.Ref {
	t.Helper()
	r, err := entity.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBinding(t *testing.T) {
	got, err := oncallproviders.Binding{Provider: "p", Policy: "x"}.Check()
	if want := (oncallproviders.Binding{Match: "*", Provider: "p", Policy: "x", MinPriority: "P2"}); err != nil || got != want {
		t.Errorf("Check = %+v, %v; want %+v", got, err, want)
	}
	for name, b := range map[string]oncallproviders.Binding{
		"a host":               {Match: "host:ext/db01", Provider: "p", Policy: "x"},
		"no service":           {Match: "service:", Provider: "p", Policy: "x"},
		"a star in the middle": {Match: "service:prod/*/cart", Provider: "p", Policy: "x"},
		"no provider":          {Policy: "x"},
		"no policy":            {Provider: "p"},
		"a control character":  {Provider: "p", Policy: "x\n"},
		"P0":                   {Provider: "p", Policy: "x", MinPriority: "P0"},
		"P5":                   {Provider: "p", Policy: "x", MinPriority: "P5"},
		"P10":                  {Provider: "p", Policy: "x", MinPriority: "P10"},
	} {
		if got, err := b.Check(); !errors.Is(err, oncallproviders.ErrBinding) {
			t.Errorf("%s: Check = %+v, %v; want ErrBinding", name, got, err)
		}
	}
	every, shop, cart := oncallproviders.Binding{Match: "*"}, oncallproviders.Binding{Match: "service:prod/shop/*"}, oncallproviders.Binding{Match: "service:prod/shop/cart"}
	list := []oncallproviders.Binding{shop, cart, every}
	for key, want := range map[string]string{"service:prod/shop/cart": cart.Match, "service:prod/shop/search": shop.Match, "service:prod/pay/billing": "*", "host:ext/db01": "*", "storm:unmapped": "*"} {
		if got, ok := oncallproviders.For(list, ref(t, key)); !ok || got.Match != want {
			t.Errorf("the binding of %s is %+v, want %s", key, got, want)
		}
	}
	if got, ok := oncallproviders.For(list[:2], ref(t, "host:ext/db01")); ok {
		t.Errorf("a host has the binding %+v of a service", got)
	}
}

func TestWants(t *testing.T) {
	for _, c := range []struct {
		topic, key, priority, was string
		want                      bool
	}{
		{incidents.TopicOpened, "service:prod/shop/a", "P2", "", true}, {incidents.TopicOpened, "service:prod/shop/a", "P1", "", true}, {incidents.TopicOpened, "service:prod/shop/a", "P3", "", false},
		{incidents.TopicOpened, "service:prod/shop/a", "", "", false}, {incidents.TopicJoined, "service:prod/shop/a", "P2", "P2", false}, {incidents.TopicJoined, "service:prod/shop/a", "P2", "P3", true},
		{incidents.TopicJoined, "service:prod/shop/a", "P1", "P2", true}, {incidents.TopicJoined, "service:prod/shop/a", "P3", "P4", false}, {incidents.TopicResolved, "service:prod/shop/a", "P1", "P3", false},
		{incidents.TopicOpened, "unmapped:x", "P2", "", true}, {incidents.TopicOpened, "storm:now", "P3", "", false}, {incidents.TopicOpened, "storm:unmapped", "P4", "", true},
		{incidents.TopicJoined, "storm:unmapped", "P4", "P4", false},
	} {
		if got := oncallproviders.Wants(c.topic, incidents.Event{Key: ref(t, c.key), Priority: c.priority, Was: c.was}, "P2"); got != c.want {
			t.Errorf("%s on %s at %s from %q wants a page: %v, want %v", c.topic, c.key, c.priority, c.was, got, c.want)
		}
	}
}

func TestWhatAProviderAnswers(t *testing.T) {
	long := strings.Repeat("x", 2000)
	for name, err := range map[string]error{
		"no list":              (*oncallproviders.OnCall)(nil).Check(),
		"nobody's name":        (&oncallproviders.OnCall{Responders: []oncallproviders.Responder{{Name: "x"}}}).Check(),
		"a long name":          (&oncallproviders.OnCall{Responders: []oncallproviders.Responder{{Subject: "a", Name: long}}}).Check(),
		"a crowd":              (&oncallproviders.OnCall{Responders: slices.Repeat([]oncallproviders.Responder{{Subject: "a"}}, 101)}).Check(),
		"no reference":         (&oncallproviders.PageRef{IncidentID: "i"}).Check("i"),
		"another incident":     (&oncallproviders.PageRef{IncidentID: "j", Ref: "r"}).Check("i"),
		"no page":              (*oncallproviders.PageRef)(nil).Check("i"),
		"no state":             (&oncallproviders.PageStatus{}).Check(),
		"acked and unanswered": (&oncallproviders.PageStatus{State: oncallproviders.PageAcked, Unanswered: true}).Check(),
		"a plain target":       (&oncallproviders.HeartbeatTarget{URL: "http://monitor.example/x"}).Check(),
		"a target of no host":  (&oncallproviders.HeartbeatTarget{URL: "https:///x"}).Check(),
	} {
		if !errors.Is(err, oncallproviders.ErrProvider) {
			t.Errorf("%s: Check = %v, want ErrProvider", name, err)
		}
	}
	for name, err := range map[string]error{"nobody on call": (&oncallproviders.OnCall{}).Check(), "no target": (&oncallproviders.HeartbeatTarget{}).Check(), "none at all": (*oncallproviders.HeartbeatTarget)(nil).Check(),
		"a target": (&oncallproviders.HeartbeatTarget{URL: "https://monitor.example/a?b=c"}).Check(), "unanswered": (&oncallproviders.PageStatus{State: oncallproviders.PageOpen, Unanswered: true}).Check()} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The wire form carries every field of the Go types, under its name in snake case.
func TestTheProtoCarriesEveryField(t *testing.T) {
	b, err := os.ReadFile("testdata/oncallproviders.proto")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []any{oncallproviders.WhoRequest{}, oncallproviders.OnCall{}, oncallproviders.Responder{}, oncallproviders.PageRequest{}, oncallproviders.PageRef{}, oncallproviders.PageAction{},
		oncallproviders.PageStatus{}, oncallproviders.HeartbeatTarget{}} {
		typ := reflect.TypeOf(x)
		_, body, ok := strings.Cut(string(b), "\nmessage "+typ.Name()+" {\n")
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
		if slices.Sort(want); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
			t.Errorf("the message %s has the fields %v, and the Go type %v", typ.Name(), got, want)
		}
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[oncallproviders.Provider](), reflect.TypeFor[oncallproviders.Heartbeater]()} {
		for i := range typ.NumMethod() {
			if !strings.Contains(string(b), "  rpc "+typ.Method(i).Name+"(") {
				t.Errorf("the proto has no call %s", typ.Method(i).Name)
			}
		}
	}
}

func snake(name string) string {
	name = strings.NewReplacer("URL", "Url", "ID", "Id").Replace(name)
	var b strings.Builder
	for i, r := range name {
		if i > 0 && 'A' <= r && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}
