// SPDX-License-Identifier: Apache-2.0

package sql_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7); sqlDriver and
// migrationSql are checked in sdk/def/sql/v0/driver (ADR-064 decision 22).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{sql.Key, sql.Bound, sql.PlatformKey}, Elsewhere: []string{"sqlDriver", "migrationSql"}})
}
