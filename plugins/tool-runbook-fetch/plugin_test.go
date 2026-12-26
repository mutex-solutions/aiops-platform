// SPDX-License-Identifier: Apache-2.0

package toolrunbookfetch_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	toolrunbookfetch "github.com/mutex-solutions/aiops-platform/plugins/tool-runbook-fetch"
	content "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0"
	contentfake "github.com/mutex-solutions/aiops-platform/sdk/def/content/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/conformance"
	toolsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// stand is the tool over the files of the fake of content, and between the two what breaks and stalls.
type stand struct {
	*testing.T
	root  *kernel.Root
	row   *kernel.Fiber
	files *contentfake.Fake
	tools *toolsfake.Fake

	asked  atomic.Int32
	broken atomic.Bool
	hold   atomic.Pointer[chan struct{}]
}

type between struct {
	s    *stand
	next content.Content
}

func (b between) comes(ctx context.Context) error {
	b.s.asked.Add(1)
	if hold := b.s.hold.Load(); hold != nil {
		select {
		case <-*hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if b.s.broken.Load() {
		return fmt.Errorf("%w: the disk is away", content.ErrUnavailable)
	}
	return nil
}

func (b between) Read(ctx context.Context, name string) (*content.File, error) {
	if err := b.comes(ctx); err != nil {
		return nil, err
	}
	return b.next.Read(ctx, name)
}

func (b between) Runbooks(ctx context.Context, alerts []map[string]string) (*content.Runbooks, error) {
	if err := b.comes(ctx); err != nil {
		return nil, err
	}
	return b.next.Runbooks(ctx, alerts)
}

const page = "https://git.example.com/docs/disk.md"

func newStand(t *testing.T) *stand {
	s := &stand{T: t, root: kerneltest.New(t)}
	var p kernel.Plugin
	s.files, p = contentfake.New()
	s.files.Carry("", "base", "runbooks/cart.md", "# The cart\n\nLook at the queue.\n\n", &content.Runbook{Title: "The cart", Match: map[string][]string{"service": {"cart", "basket"}, "cluster": {"prod"}}})
	s.files.Carry("", "base", "runbooks/host.md", "# A host", &content.Runbook{Title: "A host\nwith a line"})
	s.files.Carry("", "base", "personas/incident.md", "You are the agent.", nil)
	s.files.Carry("acme", "docs", "disk.md", "# A disk", &content.Runbook{Title: "A disk", Match: map[string][]string{"service": {"cart"}}})
	// The fake provides content on a root of its own, since one root has one provider.
	inner := kerneltest.New(t)
	kerneltest.Mount(inner, p)
	var next content.Content
	kerneltest.Mount(inner, kernel.Define(kernel.Plugin{ID: "test/inner", Inject: []kernel.Dep{kernel.Need(content.Key)}, Apply: func(c *kernel.Context, _ any) error { next = content.Key.Of(c); return nil }}))
	if err := inner.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	kerneltest.Mount(s.root, kernel.Define(kernel.Plugin{ID: "test/content", Provides: []kernel.AnyKey{content.Key},
		Apply: func(c *kernel.Context, _ any) error { return content.Key.Provide(c, content.Content(between{s, next})) }}))
	s.row = s.root.Plugin(toolrunbookfetch.Plugin, nil)
	return s
}

func req(args string) tools.InvokeRequest {
	return tools.InvokeRequest{Name: toolrunbookfetch.Name, Args: json.RawMessage(args)}
}

// The obligations half of the suite of tools runs on the row.
func TestConformance(t *testing.T) { conformance.Run(t, MountTools) }

// MountTools is the mount that step 5 of plugin check looks up by its name.
func MountTools(t *testing.T) (conformance.Subject, *kernel.Root) {
	s := newStand(t)
	return conformance.Contribution(s.row, conformance.World{
		Calls:   []tools.InvokeRequest{req(`{"operation":"match","labels":{"service":"cart"}}`), req(`{"operation":"match"}`), req(`{"operation":"read","name":"runbooks/host.md"}`)},
		Refused: []tools.InvokeRequest{req(`{"operation":"read","name":"none.md"}`), req(`{"operation":"read","name":"base/personas/incident.md"}`), req(`{"operation":"read","name":"https://elsewhere.example.com/x.md"}`)},
		Traffic: func() (all, writes int) { return int(s.asked.Load()), 0 },
		Break:   func() { s.broken.Store(true) },
		Stall: func() func() {
			hold := make(chan struct{})
			s.hold.Store(&hold)
			return func() { close(hold) }
		},
	}), s.root
}

func (s *stand) invoke(args string) *tools.InvokeResult {
	s.Helper()
	if s.tools == nil {
		var p kernel.Plugin
		s.tools, p = toolsfake.New()
		if err := errors.Join(s.root.Plugin(p, nil).Await(s.Context()), s.row.Await(s.Context())); err != nil {
			s.Fatal(err)
		}
	}
	t, ok := s.tools.Contribution(toolrunbookfetch.Name)
	if !ok {
		s.Fatal("the row registers no tool")
	}
	r := req(args)
	return tools.Answer(t.Invoke(tenantsfake.As(s.Context(), "acme"), &r))
}

// match gives the names that read takes, each on one line with what it is for, and says what was not
// looked at.
func TestMatch(t *testing.T) {
	s := newStand(t)
	r := s.invoke(`{"operation":"match","labels":{"service":"cart","cluster":"prod"}}`)
	const want = "match: {cluster=\"prod\", service=\"cart\"}\nbase/runbooks/cart.md: The cart (for cluster=prod, service=cart|basket)\nsource:docs/disk.md: A disk (for service=cart)\n"
	if r.Status != tools.OK || r.Body != want || len(r.Notes) != 0 {
		t.Errorf("the answer is %+v, want %q", r, want)
	}
	s.files.Down("docs", true)
	r = s.invoke(`{"operation":"match"}`)
	if r.Status != tools.OK || !strings.Contains(r.Body, "base/runbooks/host.md: A host\\nwith a line\n") || strings.Contains(r.Body, "docs") || len(r.Notes) != 1 || !strings.HasPrefix(r.Notes[0], "Not looked at: ") {
		t.Errorf("with a source down the answer is %+v", r)
	}
	for i := range 120 {
		s.files.Carry("", "many", fmt.Sprintf("runbooks/%03d.md", i), "x", &content.Runbook{Title: "x"})
	}
	if r := s.invoke(`{"operation":"match"}`); strings.Count(r.Body, "\n") != 101 || !strings.Contains(strings.Join(r.Notes, "\n"), "There are 22 more") {
		t.Errorf("of 122 runbooks the answer has %d lines and says %q", strings.Count(r.Body, "\n"), r.Notes)
	}
}

// read gives the text of a runbook, with its revision and its page, and no other file and no address
// outside the sources.
func TestRead(t *testing.T) {
	s := newStand(t)
	r := s.invoke(`{"operation":"read","name":"runbooks/cart.md"}`)
	if r.Status != tools.OK || !strings.HasPrefix(r.Body, "read, the revision sha256:") || !strings.HasSuffix(r.Body, ": base/runbooks/cart.md\n# The cart\n\nLook at the queue.\n") || r.Reference.Query != "base/runbooks/cart.md" || r.Reference.Link != "" {
		t.Errorf("the answer is %+v with the reference %+v", r, r.Reference)
	}
	for _, name := range []string{page, "source:docs/disk.md"} {
		if r := s.invoke(`{"operation":"read","name":"` + name + `"}`); r.Status != tools.OK || r.Reference.Query != "source:docs/disk.md" || r.Reference.Link != page {
			t.Errorf("%s is %+v with the reference %+v", name, r, r.Reference)
		}
	}
	for name, says := range map[string]string{"personas/incident.md": "no runbook", "runbooks/none.md": "no runbook", "https://elsewhere.example.com/x.md": "nothing was fetched"} {
		if r := s.invoke(`{"operation":"read","name":"` + name + `"}`); r.Status != tools.Refused || !strings.Contains(r.Body, says) {
			t.Errorf("%s is %s %q, want it refused with %q", name, r.Status, r.Body, says)
		}
	}
	s.files.Down("docs", true)
	if r := s.invoke(`{"operation":"read","name":"source:docs/disk.md"}`); r.Status != tools.Unavailable {
		t.Errorf("of a source that is down: %s %q", r.Status, r.Body)
	}
}
