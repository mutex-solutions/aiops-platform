// SPDX-License-Identifier: Apache-2.0

package health_test

import (
	"testing"

	health "github.com/mutex-solutions/aiops-platform/sdk/def/health/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{health.Key}})
}
