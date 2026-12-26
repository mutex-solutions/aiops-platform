// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/signal-core has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, tp := tenantsfake.New()
		f, p := fake.New()
		kerneltest.Mount(root, tp)
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Do: f.Do, Work: f.Work, Busy: f.Busy, Secret: f.Secret, Disable: f.Disable,
			Shed: func(row string) int { return f.Shed()[row] }, Held: f.Held, Now: f.Now}), root
	})
}

// ticker is a sender of the shape {"v":1,"id":"a","ok":false,"more":0,"on":"host:ext/a"}.
type ticker struct{ c *kernel.Context }

func (ticker) Routes(context.Context) (*signals.RouteList, error) {
	return &signals.RouteList{Routes: []signals.Route{{Family: "ticks", Auth: signals.Bearer(), Busy: signals.Busy503, DefaultLabelMap: signals.LabelMap{{To: "service", From: []string{"svc"}}}},
		{Suffix: "changes", Family: "changes", Auth: signals.Bearer(), NoResolve: true}}}, nil
}

func (k ticker) Parse(ctx context.Context, raw *signals.RawGroup) (*signals.Parsed, error) {
	leave, ok := k.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var p struct {
		V    int
		ID   string
		OK   bool
		More int
		On   entity.Ref
	}
	if json.Unmarshal(raw.Body, &p) != nil || p.V != 1 || p.ID == "" {
		return nil, signals.ErrPayload
	}
	s := signals.Signal{Kind: signals.Alert, State: signals.Firing, SourceID: p.ID, IdempotencyKey: p.ID, Labels: map[string]string{"svc": p.ID}}
	if p.OK {
		s.State = signals.Resolved
	}
	if raw.Suffix != "" {
		s.Kind, s.Change, s.Targets = signals.Change, &signals.ChangeDetail{Outcome: signals.Synced}, []entity.Ref{p.On}
	}
	return &signals.Parsed{Signals: []signals.Signal{s}, Truncated: p.More}, nil
}

var plugin = kernel.Define(kernel.Plugin{ID: "test/ticker", Inject: []kernel.Dep{kernel.Need(signals.Key)}, Apply: func(c *kernel.Context, _ any) error {
	return signals.Key.Of(c).Register(c, "ticker", ticker{c})
}})

func TestObligations(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		return conformance.Contribution(root.Plugin(plugin, nil), conformance.Family{Firing: []byte(`{"v":1,"id":"a"}`), Resolved: []byte(`{"v":1,"id":"a","ok":true}`),
			Truncated: []byte(`{"v":1,"id":"a","more":3}`), Omitted: 3, Foreign: [][]byte{[]byte(`{"v":2,"id":"a"}`)}},
			conformance.Family{Suffix: "changes", Changes: []conformance.Landed{{Body: []byte(`{"v":1,"id":"a","on":"host:ext/b"}`), Outcome: signals.Synced, Targets: []string{"host:ext/b"}}}}), root
	})
}

// A test of a consumer reads what was stored, and one of a contribution delivers to it.
func TestDeliver(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, plugin)
	_, _, reg := deftest.Consume(t, root, signals.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	g, err := f.Deliver(ctx, "ticker", []byte(`{"v":1,"id":"cart"}`))
	if err != nil || len(g.Signals) != 1 || g.Signals[0].Placement.Key.String() != "service://cart" || g.Row != "ticker" {
		t.Fatalf("Deliver = %+v, %v", g, err)
	}
	if again, err := reg.Group(ctx, g.ID); err != nil || again.Signals[0].ID != g.Signals[0].ID {
		t.Errorf("Group = %+v, %v", again, err)
	}
	if _, err := f.Deliver(ctx, "ticker", []byte(`{}`)); !errors.Is(err, signals.ErrPayload) {
		t.Errorf("Deliver of another payload: %v", err)
	}
	if _, err := f.Deliver(ctx, "ticker/none", nil); err == nil {
		t.Error("a route that is not there reads a payload")
	}
	_, token, err := reg.CreateToken(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/v1/ingest/ticker", strings.NewReader(`{"v":1,"id":"b"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	if w := f.Do(r); w.Code != 200 {
		t.Fatalf("the answer is %d", w.Code)
	}
	if err := f.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, err := reg.Latest(ctx, "ticker", "b"); err != nil || s.State != signals.Firing {
		t.Errorf("Latest = %+v, %v", s, err)
	}
	if got := f.Inventory(); !slices.Equal(got, []string{"ticker"}) {
		t.Errorf("Inventory = %v", got)
	}
}

// A group that was read says what it said while the payload, which came again, waits to be read, and a
// payload that came by another route is a group of its own.
func TestAGroupThatWaitsAgain(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, plugin)
	_, _, reg := deftest.Consume(t, root, signals.Key)
	ctx := tenantsfake.As(t.Context(), "acme")
	body := []byte(`{"v":1,"id":"a","on":"host:ext/a"}`)
	first, err := f.Deliver(ctx, "ticker", body)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := f.Deliver(ctx, "ticker/changes", body); err != nil || other.ID == first.ID || other.Family != "changes" {
		t.Errorf("by the other route the group is %+v, %v", other, err)
	}
	_, token, err := reg.CreateToken(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	f.Advance(2 * time.Minute)
	r := httptest.NewRequest("POST", "/v1/ingest/ticker/"+token, strings.NewReader(string(body)))
	if w := f.Do(r); w.Code != 200 || !strings.Contains(w.Body.String(), `"duplicate":false`) {
		t.Fatalf("the payload that comes again is answered %d %s", w.Code, w.Body)
	}
	if g, err := reg.Group(ctx, first.ID); err != nil || len(g.Signals) != 1 {
		t.Errorf("the group that waits again is %+v, %v; want what it said", g, err)
	}
}
