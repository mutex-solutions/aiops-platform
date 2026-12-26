// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The fake passes the guard half of the suite, which aiops/tools has to pass.
func TestGuard(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		tf, tp := tenantsfake.New()
		f, p := fake.NewWithTenants()
		kerneltest.Mount(root, tp)
		return conformance.Dispatcher(root.Plugin(p, nil), conformance.Site{Tenants: tf, ScrubFails: f.FailScrub,
			Records: func(_ *testing.T, tenant string) []audit.Record { return f.Records(tenant) }}), root
	})
}

// shelf is a plugin with two tools over one far end, which a test can break and stall: books reads,
// by one of two operations, and lend writes.
type shelf struct {
	c *kernel.Context

	mu         sync.Mutex
	all, wrote int
	down       bool
	hang       chan struct{}
	lacks      map[string]bool
}

const books = `{"type":"object","additionalProperties":false,"required":["operation"],"properties":{"operation":{"type":"string","enum":["find","count"]},"title":{"type":"string"},"limit":{"type":"integer","minimum":1}}}`

func (s *shelf) far(ctx context.Context, write bool) error {
	s.mu.Lock()
	s.all++
	if write {
		s.wrote++
	}
	down, hang := s.down, s.hang
	s.mu.Unlock()
	if hang != nil {
		select {
		case <-hang:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if down {
		return fmt.Errorf("the shelf: %w", tools.ErrUnavailable)
	}
	return ctx.Err()
}

type book struct {
	*shelf
	lend bool
}

func (b book) Describe(ctx context.Context) (*tools.ToolSpec, error) {
	if b.lend {
		return &tools.ToolSpec{Name: "lend", Description: "Lends a book.", Params: json.RawMessage(`{"type":"object"}`), Effects: tools.Write}, nil
	}
	h, _ := tenants.FromContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lacks[h.Tenant()] {
		return nil, tools.ErrPrerequisite
	}
	return &tools.ToolSpec{Name: "books", Description: "Reads the shelf.", Params: json.RawMessage(books), Effects: tools.Read, Prerequisites: []string{"The tenant has a shelf"},
		Operations: []tools.Operation{{Name: "find", Needs: []string{"title"}}, {Name: "count"}}, Signal: tools.Logs}, nil
}

func (b book) Invoke(ctx context.Context, req *tools.InvokeRequest) (*tools.InvokeResult, error) {
	leave, ok := b.c.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if strings.Contains(string(req.Args), `"limit":99`) {
		return &tools.InvokeResult{Status: tools.Refused, Body: "at most 50 books"}, nil
	}
	if err := b.far(ctx, b.lend); err != nil {
		return nil, err
	}
	return &tools.InvokeResult{Body: "2 books", Reference: &tools.Reference{Query: "all"}}, nil
}

func (s *shelf) plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "test/shelf", Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		s.c = c
		reg := tools.Key.Of(c)
		return errors.Join(reg.Register(c, "books", tools.Options{}, book{s, false}), reg.Register(c, "lend", tools.Options{}, book{s, true}))
	}})
}

func (s *shelf) world() conformance.World {
	call := func(name, args string) tools.InvokeRequest {
		return tools.InvokeRequest{Name: name, Args: json.RawMessage(args)}
	}
	return conformance.World{Calls: []tools.InvokeRequest{call("books", `{"operation":"find","title":"Go"}`), call("books", `{"operation":"count"}`), call("lend", `{}`)},
		Refused: []tools.InvokeRequest{call("books", `{"operation":"count","limit":99}`)},
		Traffic: func() (int, int) { s.mu.Lock(); defer s.mu.Unlock(); return s.all, s.wrote },
		Break:   func() { s.mu.Lock(); defer s.mu.Unlock(); s.down = true },
		Stall: func() func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.hang = make(chan struct{})
			return func() { close(s.hang) }
		},
		Lack: func(tenant string) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.lacks = map[string]bool{tenant: true}
		}}
}

// A plugin of two tools passes the obligations half under the fake, with a world and with none.
func TestObligations(t *testing.T) {
	for _, bare := range []bool{false, true} {
		t.Run(fmt.Sprint("bare ", bare), func(t *testing.T) {
			conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
				s, root := &shelf{}, kerneltest.New(t)
				if bare {
					return conformance.Contribution(root.Plugin(s.plugin(), nil)), root
				}
				return conformance.Contribution(root.Plugin(s.plugin(), nil), s.world()), root
			})
		})
	}
}

// What the generated two-tenant test reads: a call of each operation, with the tenant in its text.
func TestDrive(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	kerneltest.Mount(root, p, (&shelf{}).plugin())
	for _, tenant := range []string{"acme", "globex"} {
		if err := f.Drive(tenantsfake.As(t.Context(), tenant)); err != nil {
			t.Error(err)
		}
	}
	if got := f.Inventory(); len(got) != 2 {
		t.Errorf("Inventory = %v", got)
	}
}
