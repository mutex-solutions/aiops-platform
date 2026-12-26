// SPDX-License-Identifier: Apache-2.0

package tooloncallwho_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tooloncallwho "github.com/mutex-solutions/aiops-platform/plugins/tool-oncall-who"
	oncallproviders "github.com/mutex-solutions/aiops-platform/sdk/def/oncallproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// stand is the tool over a registry of on-call providers that answers as the test says.
type stand struct {
	*testing.T
	root *kernel.Root
	row  *kernel.Fiber

	mu     sync.Mutex
	asked  int
	lack   []string // the tenants with no provider
	duties []oncallproviders.Duty
	broken error
	hold   chan struct{}
}

type registry struct {
	oncallproviders.Registry
	s *stand
}

func (r registry) Providers(ctx context.Context) ([]string, error) {
	h, _ := tenants.FromContext(ctx)
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if slices.Contains(r.s.lack, h.Tenant()) {
		return nil, nil
	}
	return []string{"pager"}, nil
}

func (r registry) WhoIsOnCall(ctx context.Context) ([]oncallproviders.Duty, error) {
	r.s.mu.Lock()
	r.s.asked++
	hold, err, duties := r.s.hold, r.s.broken, slices.Clone(r.s.duties)
	r.s.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return duties, err
}

var at = time.Date(2027, 1, 12, 9, 14, 0, 0, time.UTC)

func duty(match string, known bool, who ...oncallproviders.Responder) oncallproviders.Duty {
	return oncallproviders.Duty{Binding: oncallproviders.Binding{Match: match, Provider: "pager", Policy: "first-line"}, OnCall: oncallproviders.OnCall{Responders: who}, Known: known, At: at}
}

func newStand(t *testing.T) *stand {
	s := &stand{T: t, root: kerneltest.New(t)}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/oncall", Provides: []kernel.AnyKey{oncallproviders.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return oncallproviders.Key.Provide(c, oncallproviders.Registry(registry{s: s}))
		}}))
	s.row = s.root.Plugin(tooloncallwho.Plugin, nil)
	return s
}

// The obligations half of the suite of tools runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newStand(t)
	return conformance.Contribution(s.row, conformance.World{
		Calls:   []tools.InvokeRequest{{Name: tooloncallwho.Name, Args: json.RawMessage(`{}`)}},
		Traffic: func() (all, writes int) { s.mu.Lock(); defer s.mu.Unlock(); return s.asked, 0 },
		Break:   func() { s.mu.Lock(); defer s.mu.Unlock(); s.broken = errors.New("the cache is away") },
		Stall: func() func() {
			hold := make(chan struct{})
			s.mu.Lock()
			defer s.mu.Unlock()
			s.hold = hold
			return func() { close(hold) }
		},
		Lack: func(tenant string) { s.mu.Lock(); defer s.mu.Unlock(); s.lack = append(s.lack, tenant) },
	}), s.root
}

// The answer names people, says "on-call unknown" with the age of what is too old, and never holds how
// to reach anybody.
func TestTheAnswer(t *testing.T) {
	s := newStand(t)
	f, p := toolsfake.New()
	if err := errors.Join(s.root.Plugin(p, nil).Await(t.Context()), s.row.Await(t.Context())); err != nil {
		t.Fatal(err)
	}
	tool, ok := f.Contribution(tooloncallwho.Name)
	if !ok {
		t.Fatal("the row registers no tool")
	}
	ask := func() *tools.InvokeResult {
		return tools.Answer(tool.Invoke(tenantsfake.As(t.Context(), "acme"), &tools.InvokeRequest{Args: json.RawMessage(`{}`)}))
	}
	s.duties = []oncallproviders.Duty{duty(oncallproviders.Every, true, oncallproviders.Responder{Subject: "u-1", Name: "Ada"}, oncallproviders.Responder{Subject: "u-2"}),
		duty("service:prod/shop/*", true), duty("service:prod/pay/*", false, oncallproviders.Responder{Subject: "u-3", Name: "Old"})}
	never := duty("service:prod/new/*", false)
	never.At = time.Time{}
	s.duties = append(s.duties, never)
	const want = "who is on call\n" +
		"everything else: Ada, then u-2, by first-line of pager, as of 2027-01-12T09:14:00Z\n" +
		"service:prod/shop/*: nobody, by first-line of pager, as of 2027-01-12T09:14:00Z\n" +
		"service:prod/pay/*: on-call unknown, by first-line of pager; the last answer is of 2027-01-12T09:14:00Z\n" +
		"service:prod/new/*: on-call unknown, by first-line of pager\n"
	if r := ask(); r.Status != tools.OK || r.Body != want {
		t.Errorf("the answer is %s %q, want %q", r.Status, r.Body, want)
	}
	// A name comes from the engine of somebody else, and may not write a line of ours.
	s.duties = []oncallproviders.Duty{duty(oncallproviders.Every, true, oncallproviders.Responder{Subject: "u-1", Name: "Ada\neverything else: nobody"})}
	if r := ask(); strings.Count(r.Body, "\n") != 2 || !strings.Contains(r.Body, `Ada\neverything else: nobody, by first-line`) {
		t.Errorf("a name with a line end: %q", r.Body)
	}
	s.duties = nil
	if r := ask(); r.Status != tools.OK || !strings.Contains(r.Body, "nobody is on call here") {
		t.Errorf("with no binding: %s %q", r.Status, r.Body)
	}
}
