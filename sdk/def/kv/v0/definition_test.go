// SPDX-License-Identifier: Apache-2.0

package kv_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{kv.Key, kv.Bound}, Durable: true})
}
