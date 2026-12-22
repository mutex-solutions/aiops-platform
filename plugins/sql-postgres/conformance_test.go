// SPDX-License-Identifier: Apache-2.0

package sqlpostgres_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/sqlsite"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/conformance"
)

// The suite of the sql definition runs on this row and sql-platform together, on
// PostgreSQL. It fails, and does not skip, when AIOPS_TEST_DSN is unset.
func TestConformance(t *testing.T) { conformance.Run(t, MountSql) }

// MountSql is the mount that step 5 of plugin check runs the suite on.
func MountSql(t *testing.T) conformance.Site { return sqlsite.Mount(t) }
