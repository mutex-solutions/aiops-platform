// SPDX-License-Identifier: Apache-2.0

package tokens_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{tokens.Key}})
}
