// SPDX-License-Identifier: Apache-2.0

package fake_test

import (
	"slices"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The generated cycle test calls New with no argument and reads Inventory (ADR-060 decision 12).
var (
	_ func() (*fake.Registry, kernel.Plugin) = fake.New
	_ interface{ Inventory() []string }      = (*fake.Registry)(nil)
)

// The fake passes the guard half, as the real dispatcher does.
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T) (conformance.Subject, *kernel.Root) {
		root := kerneltest.New(t)
		_, p := fake.New()
		return conformance.Dispatcher(root.Plugin(p, nil)), root
	})
}

// Scan keeps what is no string and no comment, and refuses what does not end.
func TestScan(t *testing.T) {
	code, values, err := fake.Scan("a \"}\\\"\" { // }\n\tb = [`]`] /* { */\n}")
	if err != nil || code != "a \"\" { \n\tb = [\"\"] \n}" || !slices.Equal(values, []string{"}\"", "]"}) {
		t.Errorf("Scan = %q, %q, %v", code, values, err)
	}
	for _, bad := range []string{"}", "{", "(]", `"a`, "/* a", `"\q"`, "\"a\nb\""} {
		if _, _, err := fake.Scan(bad); err == nil {
			t.Errorf("Scan(%q) passed", bad)
		}
	}
}
