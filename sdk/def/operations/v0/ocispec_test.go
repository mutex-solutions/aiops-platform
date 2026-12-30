// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func TestAnOCISpecNamesARegistryAndNothingElse(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("0a", 32)
	for spec, want := range map[string]bool{
		"oci://registry.example/plugins/till-watch:0.3.0": true, "oci://registry.example:5443/x" + digest: true, "oci://[fd00::1]:5443/a/b_c:1" + digest: true,
		"oci://localhost:5000/x": true, "oci://registry.example": false, "registry.example/x:1": false, "oci://user:word@registry.example/x": false,
		"oci://registry.example/x?y": false, "oci://registry.example/../x": false, "oci://registry.example/X": false, "oci://registry.example/x:1 y": false,
		"oci://registry.example/x\n": false, "/etc/passwd": false, "oci:///x": false, "oci://registry.example/" + strings.Repeat("x", 1024): false,
	} {
		if got := operations.OCISpec(spec); got != want {
			t.Errorf("%q = %t", spec, got)
		}
	}
}
