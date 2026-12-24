// SPDX-License-Identifier: Apache-2.0

package commandplugin_test

import (
	"reflect"
	"slices"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// --accept-loss is written once for each definition, and reaches the library with each command that
// submits a generation (ADR-066 decision 17). A command that submits none does not know it.
func TestAcceptLossReachesTheLibrary(t *testing.T) {
	s := &stub{}
	rec := world(t, s)
	for _, argv := range [][]string{{"plugin", "install", "artifact"}, {"plugin", "enable", "x"}, {"plugin", "disable", "x"}, {"plugin", "remove", "acme/x"}} {
		if code, _, errOut := dispatch(t, rec, append(argv, "--accept-loss", "kv", "--accept-loss", "jobs")...); code != 0 {
			t.Fatalf("%q: exit %d, %s", argv, code, errOut)
		}
		if got := reflect.ValueOf(s.last()).FieldByName("Caller").Interface().(operations.Caller).AcceptLoss; !slices.Equal(got, []string{"kv", "jobs"}) {
			t.Errorf("%q: the library was handed the losses %q", argv, got)
		}
	}
	if code, _, _ := dispatch(t, rec, "plugin", "purge", "acme/x", "--confirm", "--accept-loss", "kv"); code != 2 {
		t.Errorf("plugin purge --accept-loss exits with %d, want a usage error", code)
	}
}
