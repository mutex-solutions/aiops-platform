// SPDX-License-Identifier: Apache-2.0

package gateway_test

import (
	"testing"

	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{gateway.Key}, Signed: []string{gateway.Key.Name()}})
}
