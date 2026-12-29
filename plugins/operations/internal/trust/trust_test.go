// SPDX-License-Identifier: Apache-2.0

package trust

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// prepare.sh of the Compose site finds its line of confirmers by the comment at its end, so trust add has to leave
// the line as it is, wherever it puts the entry.
func TestAppendKeepsTheLineOfTheInstaller(t *testing.T) {
	_, pub, err := signing.GenerateKeyPair(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	key, file := filepath.Join(dir, "acme.pub"), filepath.Join(dir, "trust.yaml")
	const line = `confirmers: ["https://login.example.org#ann", "https://login.example.org#bob"] # prepare.sh writes this line` + "\n"
	for name, before := range map[string]string{"alone": line, "between": "additions: one-person\n" + line + "allowUnsigned: [acme/echo]\n"} {
		if err := os.WriteFile(key, pub, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
		e, err := SignerEntry(def.TrustRequest{KeyFile: key, IDs: []string{"acme/*"}})
		if err != nil {
			t.Fatal(err)
		}
		b, err := Append(file, e)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains("\n"+string(b), "\n"+line) {
			t.Errorf("%s: the line is another one:\n%s", name, b)
		}
		if f, err := Parse(file, b); err != nil || len(f.Signers) != 1 || len(f.Confirmers) != 2 {
			t.Errorf("%s: %+v, %v", name, f, err)
		}
	}
}
