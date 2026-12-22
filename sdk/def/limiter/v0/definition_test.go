// SPDX-License-Identifier: Apache-2.0

package limiter_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{limiter.Key}})
}
