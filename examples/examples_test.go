// SPDX-License-Identifier: Apache-2.0

package examples_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/examples"
	echoerremote "github.com/mutex-solutions/aiops-platform/examples/echoer-remote"
	blobfake "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/fake"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	compositionfake "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0/fake"
	kvfake "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	secretsfake "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// The toy plugins of the test release mount together, with fakes for what the release
// table provides, and each has an id of its own.
func TestPluginsMountTogether(t *testing.T) {
	root := kerneltest.New(t)
	l, lp := launchfake.New()
	l.Flags = map[string]string{"home": t.TempDir()}
	_, cp := clockfake.NewAt(time.Unix(0, 0))
	_, op := compositionfake.New()
	_, kp := kvfake.New()
	_, bp := blobfake.New()
	_, sp := secretsfake.New()
	kerneltest.Mount(root, append([]kernel.Plugin{lp, cp, op, kp, bp, sp, tenantsfake.Plugin}, examples.Plugins()...)...)
	var ids []string
	for _, p := range examples.Plugins() {
		ids = append(ids, p.ID)
	}
	slices.Sort(ids)
	if want := []string{"aiops/example-caller", "aiops/example-dispatch", "aiops/example-echoer", "aiops/example-scoped", "aiops/example-stamper"}; !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
}

// The remote Go example is in the embed of the manifests, which the test distribution
// and the definition lint read by directory, and in no table: Plugins holds no value of
// it, and its manifest is that of remote code with its entrypoint (G3-D15).
func TestTheRemoteExampleIsInNoTable(t *testing.T) {
	m, err := fs.ReadFile(examples.Manifests, "echoer-remote/plugin.yaml")
	if err != nil || !bytes.Equal(m, echoerremote.Manifest) || !bytes.Contains(m, []byte("\nruntimes: [remote]\nentrypoint: ./echoer-remote\n")) {
		t.Fatalf("the embedded manifest of the remote example: %v\n%s", err, m)
	}
	if slices.ContainsFunc(examples.Plugins(), func(p kernel.Plugin) bool { return p.ID == echoerremote.ID }) {
		t.Errorf("Plugins holds %s", echoerremote.ID)
	}
}

// The remote Python example is a plugin directory that holds plugin.toml, whose manifest
// aiops-sdk manifest writes, and no Go value: Plugins holds none of it, so the test
// distribution's module table holds none either, as none of the remote Go example's
// (G4-D23; ADR-061 decision 51). Its manifest is read from the plugin directory, not
// embedded in the Go test release (ADR-063 decision 31).
func TestTheRemotePythonExampleIsInNoTable(t *testing.T) {
	const id = "example/stamper-remote"
	if slices.ContainsFunc(examples.Plugins(), func(p kernel.Plugin) bool { return p.ID == id }) {
		t.Errorf("Plugins holds %s, which no Go package of the repository joins", id)
	}
	dir := filepath.Join("stamper-remote")
	if _, err := os.Stat(filepath.Join(dir, "plugin.toml")); err != nil {
		t.Errorf("%s is not a Python plugin directory: %v", dir, err)
	}
	m, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil || !bytes.Contains(m, []byte("\nid: \"example/stamper-remote\"\n")) ||
		!bytes.Contains(m, []byte("\nentrypoint: \"python -m example_stamper_remote\"\n")) ||
		!bytes.Contains(m, []byte("\nruntimes:\n  - \"remote\"\n")) {
		t.Errorf("the manifest of the remote Python example: %v\n%s", err, m)
	}
	if _, err := fs.Stat(examples.Manifests, "stamper-remote/plugin.yaml"); !os.IsNotExist(err) {
		t.Errorf("the Go test release must not embed the Python plugin manifest: %v", err)
	}
}
