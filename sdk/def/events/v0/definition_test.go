// SPDX-License-Identifier: Apache-2.0

package events_test

import (
	"testing"

	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{events.Key}, Durable: true})
}
