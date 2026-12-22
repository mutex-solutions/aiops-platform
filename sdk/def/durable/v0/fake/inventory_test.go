// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

var (
	_ func() (*fake.Fake, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }  = (*fake.Fake)(nil)
)

func TestInventoryIsEmpty(t *testing.T) {
	f, _ := fake.New()
	if got := f.Inventory(); len(got) != 0 {
		t.Fatalf("Inventory = %v", got)
	}
}
