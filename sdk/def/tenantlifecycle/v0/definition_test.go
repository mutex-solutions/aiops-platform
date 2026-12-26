// SPDX-License-Identifier: Apache-2.0

package tenantlifecycle_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenantlifecycle "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{
		Keys:    []kernel.AnyKey{tenantlifecycle.Key},
		Hooks:   []deftest.Hook{deftest.Event(tenantlifecycle.Create), deftest.Event(tenantlifecycle.Purge)},
		Signed:  []string{"tenant/create", "tenant/purge"},
		Provide: func(c *kernel.Context) error { return tenantlifecycle.Key.Provide(c, nil) },
	})
}

// TestReservedIds: a tenant is made with an id that is a DNS label behind "t-" and that no
// backend, no prefix of the platform and no tenant of a self-host has (00-decisions.md 5.1).
func TestReservedIds(t *testing.T) {
	for _, id := range []string{"a", "0", "acme", "acme-2", "a--b", "kube", "my-aiops", "fakes", strings.Repeat("a", 61)} {
		if err := tenantlifecycle.CheckID(id); err != nil {
			t.Errorf("CheckID(%q) = %v", id, err)
		}
	}
	for _, id := range []string{"", "Acme", "acme_2", "-acme", "acme-", "acme ", "acme\n", "a.b", "a/b", "é", strings.Repeat("a", 62),
		"default", "anonymous", "fake", "admin", "platform", "aiops", "aiops-x", "aiopsx", "kube-system", "kube-", "system", "system-1", "systems"} {
		if err := tenantlifecycle.CheckID(id); !errors.Is(err, tenantlifecycle.ErrID) {
			t.Errorf("CheckID(%q) = %v; want ErrID", id, err)
		}
	}
}
