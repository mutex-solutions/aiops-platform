// SPDX-License-Identifier: Apache-2.0

package logs_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	logs "github.com/mutex-solutions/aiops-platform/sdk/def/logs/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{logs.Key}})
}
