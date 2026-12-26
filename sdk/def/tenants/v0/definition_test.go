// SPDX-License-Identifier: Apache-2.0

package tenants_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7); tenantMint is
// class PC (ADR-064 decision 7), and so is tenantRoots of the keys of the directory, which are
// class P (ADR-065 decisions 2 and 4).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{tenants.MintKey, tenants.Key, tenants.AuthzKey, tenants.RootsKey, tenants.Bound}})
}
