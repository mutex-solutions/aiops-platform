// SPDX-License-Identifier: Apache-2.0

package kek_test

import (
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{kek.Key}, Durable: true})
}
