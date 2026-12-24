// SPDX-License-Identifier: Apache-2.0

package logsquery_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	logsquery "github.com/mutex-solutions/aiops-platform/sdk/def/logsquery/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{logsquery.Key}})
}
