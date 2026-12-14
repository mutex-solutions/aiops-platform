// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// A command can print a key on either stream, even if it fails. Capture
// the verbose test process itself so a check after Logf cannot pass.
// The canary is a sentence in PEM framing, never a real key.
func TestExitRefusesPrivateOutputBeforeLogging(t *testing.T) {
	const child = "AIOPS_TEST_OUTPUT_CANARY"
	canary := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("an exit test, not a key")})
	if mode := os.Getenv(child); mode != "" {
		dir := t.TempDir()
		t.Setenv("PATH", dir)
		t.Setenv("CANARY", string(canary))
		const script = `#!/bin/sh
case "$1 $2" in
  'run --rm')
    if [ "$AIOPS_TEST_OUTPUT_CANARY" = out ]; then printf '%s' "$CANARY"; exit 0; fi
    printf '%s' "$CANARY" >&2; exit 1 ;;
  'container ls'|'network ls'|'volume ls'|'image ls') exit 0 ;;
  *) exit 2 ;;
esac
`
		if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		m := NewExit(t, dir, "").NewMachine("clean", "ctl", "net", "/bin", nil)
		m.With().Offline("", "aiopsctl", "plugin", "inspect", "fixture")
		return
	}
	expectfail.Run(t, "exitenv: private command output reaches the verbose log", func(t testing.TB) {
		for _, mode := range []string{"out", "err"} {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.count=1", "-test.v", "-test.run=^"+t.Name()+"$")
			cmd.Env = append(os.Environ(), child+"="+mode)
			out, err := cmd.CombinedOutput()
			if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "private key in command output") {
				t.Errorf("%s: the exit did not reject private command output", mode)
			}
			for line := range strings.Lines(string(canary)) {
				if strings.Contains(string(out), strings.TrimSpace(line)) {
					t.Errorf("%s: command output reached the test log", mode)
					break
				}
			}
		}
	})
}
