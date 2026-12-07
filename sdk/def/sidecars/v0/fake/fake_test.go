// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"slices"
	"testing"

	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The generated cycle test calls New with no argument and reads Inventory
// (ADR-060 decision 12).
var (
	_ func() (*fake.Sidecars, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }      = (*fake.Sidecars)(nil)
)

// A report holds only against the attempt value that it names: a later report on another
// attempt value does not end a report that holds (ADR-041 decision 18).
func TestAReportOnAnotherAttemptKeepsTheHold(t *testing.T) {
	f, p := fake.New()
	f.Set("aiops-test/a", "a.invalid:7443", "0123456789abcdef0123456789abcdef")
	var sc sidecars.Sidecars
	root := kerneltest.New(t)
	consumer := kernel.Define(kernel.Plugin{ID: "aiops-test/consumer",
		Inject: []kernel.Dep{kernel.NeedWith(sidecars.Key, sidecars.Instances{"aiops-test/a"})},
		Apply:  func(c *kernel.Context, _ any) error { sc = sidecars.Key.Of(c); return nil }})
	kerneltest.Mount(root, p, consumer)
	sc.Report("aiops-test/a", "0123456789abcdef0123456789abcdef")
	sc.Report("aiops-test/a", "fedcba9876543210fedcba9876543210")
	if _, err := sc.Endpoint("aiops-test/a"); !errors.Is(err, sidecars.ErrNotReady) {
		t.Errorf("Endpoint after a report on the line's attempt and one on another = %v, want ErrNotReady", err)
	}
}

// A test reads the reports that the fake was given, in their order, whichever attempt
// value each names (ADR-047 decision 61). A report holds no registration, so Inventory
// stays empty.
func TestTheFakeKeepsTheReportsItWasGiven(t *testing.T) {
	f, p := fake.New()
	f.Set("aiops-test/a", "a.invalid:7443", "0123456789abcdef0123456789abcdef")
	var sc sidecars.Sidecars
	root := kerneltest.New(t)
	kerneltest.Mount(root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/consumer",
		Inject: []kernel.Dep{kernel.NeedWith(sidecars.Key, sidecars.Instances{"aiops-test/a"})},
		Apply:  func(c *kernel.Context, _ any) error { sc = sidecars.Key.Of(c); return nil }}))
	if sc == nil {
		t.Fatal("the consumer was not applied")
	}
	sc.Report("aiops-test/a", "fedcba9876543210fedcba9876543210")
	sc.Report("aiops-test/a", "0123456789abcdef0123456789abcdef")
	sc.Report("aiops-test/undeclared", "0123456789abcdef0123456789abcdef")
	want := []fake.Report{{Name: "aiops-test/a", Attempt: "fedcba9876543210fedcba9876543210"},
		{Name: "aiops-test/a", Attempt: "0123456789abcdef0123456789abcdef"}}
	if got := f.Reports(); !slices.Equal(got, want) {
		t.Errorf("Reports = %+v, want %+v", got, want)
	}
	if inv := f.Inventory(); len(inv) != 0 {
		t.Errorf("Inventory = %v, want none", inv)
	}
}
