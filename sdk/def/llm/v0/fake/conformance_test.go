// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0/fake"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, unit llm.Unit) *conformance.Env {
		f, p := fake.New()
		f.Model(conformance.Model, unit)
		root := kerneltest.New(t)
		fiber := root.Plugin(p, nil)
		deftest.Active(t, fiber)
		return &conformance.Env{Root: root, Provider: fiber, Upstream: func(u conformance.Upstream) { f.Answer(fake.Answer(u)) }, Seed: fake.Seed, Word: fake.Word,
			Pause: f.Pause, Suspend: f.Suspend, Budget: f.Budget, Advance: f.Advance}
	})
}

func TestTheFakeListsTheRunsThatAreOpen(t *testing.T) {
	f, p := fake.New()
	root := kerneltest.New(t)
	kerneltest.Mount(root, p)
	_, c, g := deftest.Consume(t, root, llm.Key)
	ctx := tenantsfake.As(t.Context(), conformance.Tenant)
	v, err := g.Open(c, ctx, llm.Run{ID: "r-1", Pillar: "incident", Kind: "ask", Lowest: llm.Fast, Highest: llm.Fast, Caps: llm.Caps{Steps: 1, InputTokens: 9, OutputTokens: 9, Deadline: 1e9}})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Inventory(); !slices.Equal(got, []string{"run r-1 of acme"}) {
		t.Errorf("Inventory = %v", got)
	}
	if err := v.Stream(ctx, llm.Fast, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "x"}}}, &llmproviders.Collector{}); err == nil {
		t.Error("a request that no test answers passed")
	}
	if _, err := v.Close(ctx); err != nil || len(f.Inventory()) != 0 {
		t.Errorf("Close = %v, and the Inventory is %v", err, f.Inventory())
	}
}
