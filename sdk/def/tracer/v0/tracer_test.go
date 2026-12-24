// SPDX-License-Identifier: Apache-2.0

package tracer_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The children of one span start on other goroutines, while it ends and while providers
// come and go. Each keeps its trace and its parent, and each span is recorded once.
func TestStartAcrossGoroutines(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	var h *tracer.Handle
	deftest.Active(t, root.Plugin(deftest.Plugin("test/user", []kernel.Dep{kernel.Want(tracer.Key)}, nil, nil, func(c *kernel.Context) error {
		h = tracer.For(c)
		return nil
	}), nil))
	fiber := root.Plugin(p, nil)
	deftest.Active(t, fiber)
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	const children = 32
	run := func() {
		ctx, up := h.Start(t.Context(), "parent")
		var wg sync.WaitGroup
		for range children {
			wg.Go(func() {
				_, s := h.Start(ctx, "child")
				for range 2 {
					wg.Go(func() { s.End(errors.New("failed")) })
				}
				up.End(nil)
			})
		}
		wg.Wait()
	}
	run()
	spans := f.Spans()
	if len(spans) != children+1 {
		t.Fatalf("%d spans; want %d", len(spans), children+1)
	}
	var up tracer.SpanData
	for _, s := range spans {
		if s.Name == "parent" {
			up = s
		}
	}
	for _, s := range spans {
		if s.Name == "child" && (s.Trace != up.Trace || s.Parent != up.Span || s.Error != "failed") {
			t.Errorf("the child %+v is not one of %+v", s, up)
		}
	}
	var wg sync.WaitGroup
	wg.Go(run)
	deftest.Dispose(t, root, fiber)
	wg.Wait()
}
