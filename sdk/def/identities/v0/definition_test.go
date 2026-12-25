// SPDX-License-Identifier: Apache-2.0

package identities_test

import (
	"testing"

	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/deftest"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// definition.yaml and the Go declarations agree (ADR-060 decision 7): the key is
// provider-bound, since "verified" feeds the approval quorum, and signed.
func TestDefinitionFile(t *testing.T) {
	deftest.Agree(t, deftest.Decl{Keys: []kernel.AnyKey{identities.Key}, Signed: []string{"identities"}})
}

// The zero caller is nobody: a context that carries it carries no caller.
func TestFromContext(t *testing.T) {
	if c, ok := identities.FromContext(t.Context()); ok || c != (identities.Caller{}) {
		t.Errorf("FromContext of a context with no caller = %+v, %v", c, ok)
	}
	if _, ok := identities.FromContext(identities.With(t.Context(), identities.Caller{})); ok {
		t.Error("FromContext reported the zero caller")
	}
}
