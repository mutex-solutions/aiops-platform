// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The generated cycle test calls New with no argument and reads Inventory
// (ADR-060 decision 12).
var (
	_ func() (*fake.Fake, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }  = (*fake.Fake)(nil)
)

// The fake serves the four keys of the definition and leaves no registration behind.
// TestConformanceOnDSN and TestConformanceOnEmbedded of sdk/testkit/sqlfake, which finds the
// engine, run the suite of the definition on it.
func TestTheFakeServesFourKeysAndKeepsNothing(t *testing.T) {
	f, p := fake.New()
	if got := f.Inventory(); len(got) != 0 || len(p.Provides) != 4 {
		t.Fatalf("Inventory = %v, Provides = %v", got, p.Provides)
	}
}
