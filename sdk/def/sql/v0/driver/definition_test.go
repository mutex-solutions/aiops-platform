// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml of sdk/def/sql/v0 and the sqlDriver and migrationSql declarations
// agree; both are class PC (ADR-064 decisions 8 and 22).
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{driver.DriverKey, driver.MigrationKey}})
}
