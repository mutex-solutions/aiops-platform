// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"fmt"
	"strings"
)

// CheckRemoteGoMod holds the generated remote Go module before go mod tidy
// to the five SDK modules it requires directly at version, with no replace
// (ADR-063 decisions 27 and 60).
func CheckRemoteGoMod(mod, version string) error {
	if strings.Contains(mod, "replace") {
		return fmt.Errorf("the remote module has a replace line")
	}
	for _, sub := range []string{"", "/kernel", "/remote", "/remotehost", "/testkit"} {
		want := "github.com/mutex-solutions/aiops-platform/sdk" + sub + " " + version + "\n"
		if !strings.Contains(mod, want) {
			return fmt.Errorf("the remote module requires no github.com/mutex-solutions/aiops-platform/sdk%s %s", sub, version)
		}
	}
	return nil
}
