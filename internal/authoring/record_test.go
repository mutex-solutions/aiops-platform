// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// AIOPS_SNAPSHOT has two values, and a recording names its server: nothing else asks a live system. Without
// it plugin check --write writes no fixture.
func TestAPackIsRecordedOnlyWhereItIsAskedFor(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"plugin.yaml": "manifestVersion: \"1.0\"\nid: acme/connector-x\nruntimes: []\n", "bundle.yaml": "[]\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write := func(vars map[string]string) ([]launch.Diagnostic, error) {
		for _, name := range []string{snapshotVar, recordVar, recordSecretsVar} {
			t.Setenv(name, vars[name])
		}
		return Tools{}.Generate(t.Context(), launch.GenerateRequest{Dir: dir, Write: true})
	}
	for _, mode := range []string{"", "replay"} {
		if ds, err := write(map[string]string{snapshotVar: mode, recordVar: "http://127.0.0.1:9/mcp"}); err != nil || len(ds) > 0 {
			t.Errorf("with the mode %q: %+v, %v; want nothing", mode, ds, err)
		}
	}
	if _, err := write(map[string]string{snapshotVar: "live"}); err == nil || !strings.Contains(err.Error(), `replay or record, not "live"`) {
		t.Errorf("a mode that is none: %v", err)
	}
	if _, err := write(map[string]string{snapshotVar: "record"}); err == nil || !strings.Contains(err.Error(), recordVar) {
		t.Errorf("a recording of no server: %v", err)
	}
	if ds, err := write(map[string]string{snapshotVar: "record", recordVar: "http://127.0.0.1:9/mcp"}); err != nil || len(ds) != 1 || !strings.Contains(ds[0].Text, "a recording needs") {
		t.Errorf("a recording of a pack that offers no tool: %+v, %v", ds, err)
	}
}

// A toolbox with no server, as a test makes one, does not carry the connector scenario and says so.
func TestTheConnectorScenarioNeedsAServer(t *testing.T) {
	if _, err := (Tools{}).Scenario(t.Context(), launch.ScenarioRequest{Dir: t.TempDir(), Name: "connector"}); !errors.Is(err, launch.ErrNotCarried) {
		t.Errorf("Scenario = %v, want ErrNotCarried", err)
	}
}
