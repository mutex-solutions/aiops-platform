// SPDX-License-Identifier: Apache-2.0

package metrics_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// using mounts a plugin whose Apply gets the handle of its fiber.
func using(root *kernel.Root, apply func(*metrics.Handle)) *kernel.Fiber {
	return root.Plugin(deftest.Plugin("test/user", []kernel.Dep{kernel.Want(metrics.Key)}, nil, nil, func(c *kernel.Context) error {
		apply(metrics.For(c))
		return nil
	}), nil)
}

// Every metric name of docs/architecture passes, and a name that lacks a part does not.
func TestNameRule(t *testing.T) {
	for name, ok := range map[string]bool{
		"aiops_ingest_alerts_total": true, "aiops_ingest_shed_total": true, "aiops_verify_checks_total": true, "aiops_remote_dropped_total": true,
		"aiops_ingest_ack_seconds": true, "aiops_correlate_incident_seconds": true, "aiops_notify_first_seconds": true,
		"aiops_investigation_run_seconds": true, "aiops_approval_wait_seconds": true, "aiops_change_apply_seconds": true,
		"aiops_investigation_seconds": false, "aiops_total": false, "ingest_alerts_total": false, "aiops_ingest__alerts_total": false,
		"aiops_ingest_alerts-total": false, "aiops_ingest_ack_seconds\n": false,
	} {
		d := metrics.Desc{Name: name, Kind: metrics.Gauge}
		if len(name) > 6 && name[len(name)-6:] == "_total" {
			d.Kind = metrics.Counter
		}
		if err := d.Check(); (err == nil) != ok || err != nil && !errors.Is(err, metrics.ErrDesc) {
			t.Errorf("Check of %q = %v; want it admitted: %t", name, err, ok)
		}
	}
}

// A declaration after the provider bound the handle records at once.
func TestForLateDeclaration(t *testing.T) {
	root := kerneltest.New(t)
	f, p := fake.New()
	deftest.Active(t, root.Plugin(p, nil))
	var h *metrics.Handle
	deftest.Active(t, using(root, func(got *metrics.Handle) { h = got }))
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	n := h.Counter("aiops_test_late_total", "Late.", "key")
	n.Record(t.Context(), 1, "v")
	h.Counter("aiops_test_late_total", "Late.", "key").Record(t.Context(), 1, "v")
	if got := f.Series(); len(got) != 1 || got[0].Value != 2 {
		t.Errorf("Series = %+v; want one of 2", got)
	}
}

// A malformed declaration, and one that differs from the first, fail the fiber.
func TestForRefusedDeclarationFailsTheFiber(t *testing.T) {
	for name, declare := range map[string]func(*metrics.Handle){
		"malformed": func(h *metrics.Handle) { h.Gauge("depth", "") },
		"different": func(h *metrics.Handle) {
			h.Gauge("aiops_test_depth_items", "")
			h.Gauge("aiops_test_depth_items", "", "key")
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := deftest.Failure(t, using(kerneltest.New(t), declare)); !errors.Is(err, metrics.ErrDesc) {
				t.Errorf("the fiber failed with %v; want ErrDesc", err)
			}
		})
	}
}

// Callers record and declare while providers come and go. The race detector judges.
func TestForConcurrentRecord(t *testing.T) {
	root := kerneltest.New(t)
	var h *metrics.Handle
	deftest.Active(t, using(root, func(got *metrics.Handle) { h = got }))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				h.Counter("aiops_test_"+string(rune('a'+i))+"_total", "").Record(t.Context(), 1)
				h.Counter("aiops_test_shared_total", "").Record(t.Context(), 1)
			}
		})
	}
	f, p := fake.New()
	for range 20 {
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		if err := root.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		deftest.Dispose(t, root, fiber)
	}
	deftest.Active(t, root.Plugin(p, nil))
	if err := root.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(stop)
	wg.Wait()
	h.Counter("aiops_test_shared_total", "").Record(t.Context(), 1)
	if got := f.Inventory(); len(got) != 5 {
		t.Errorf("Inventory = %q; want the five metrics", got)
	}
}
