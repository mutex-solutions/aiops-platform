// SPDX-License-Identifier: Apache-2.0

package loadersmoke

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// TestIdentityRows runs the dispatcher of identities and the verifier of service tokens in the
// built binary: the bindings of the signed manifest admit the first as the provider of the key
// and the second, which registers through it, as a consumer (00-decisions.md section 4.2). The
// verifier waits while the dispatcher is not there.
func TestIdentityRows(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the test binary")
	}
	const verifier = "- insert:\n    - {id: identity-service-token, plugin: aiops/identity-service-token, roles: [api]}\n"
	bin := build(t)
	for name, c := range map[string]struct{ rows, want string }{
		"with the dispatcher": {verifier + "    - {id: identity, plugin: aiops/identity, roles: [api]}\n", "ACTIVE"},
		"alone":               {verifier, "PENDING"},
	} {
		t.Run(name, func(t *testing.T) {
			rows := filepath.Join(t.TempDir(), "rows.yml")
			if err := os.WriteFile(rows, []byte(c.rows), 0o644); err != nil {
				t.Fatal(err)
			}
			start(t, bin, nil, rows).waitState(func(s teststate.State) bool { return rowState(s, "identity-service-token") == c.want })
		})
	}
}
