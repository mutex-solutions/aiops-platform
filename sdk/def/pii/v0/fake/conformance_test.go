// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"errors"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	pii "github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/pii/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) *conformance.Env {
		root := kerneltest.New(t)
		f := root.Plugin(fake.Plugin, nil)
		deftest.Active(t, f)
		return &conformance.Env{Root: root, Provider: f}
	})
}

// A consumer's test adds an identifier of its own, makes the scrub fail and reads the calls.
func TestPutFailAndCalls(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	_, _, v := deftest.Consume(t, root, pii.Key)
	f.Put("case 4711", "case")
	ctx := tenantsfake.As(t.Context(), "acme")
	got, err := v.Scrub(ctx, "see case 4711")
	if want := f.Scrub("acme", "see case 4711"); err != nil || got != want || got == "see case 4711" {
		t.Errorf("Scrub = %q, %v; want %q", got, err, want)
	}
	down := errors.New("down")
	f.Fail(down)
	if got, err := v.Scrub(ctx, "x"); got != "" || !errors.Is(err, down) {
		t.Errorf("Scrub of a fake that fails = %q, %v; want its error alone", got, err)
	}
	f.Fail(nil)
	if got, err := v.Scrub(ctx, "x"); got != "x" || err != nil {
		t.Errorf("Scrub of a fake that is well again = %q, %v", got, err)
	}
	if calls := f.TenantCalls(); len(calls) != 3 || calls[0].Tenant != "acme" || calls[0].Method != "Scrub" {
		t.Errorf("TenantCalls = %+v, want three calls of Scrub for acme", calls)
	}
}
