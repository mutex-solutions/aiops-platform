// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
)

// TestLegB is leg B, own stores (docs/architecture/00-decisions.md section 7.1): the connector scenario on the
// profile aiops-only with the default pack, on what was recorded from stores that the project does not deploy.
// The script is that of cmd/aiopsctl/connector, which plugin check runs on every pack: the alert is one
// incident on the expected entity, the timeline says that no on-call provider is bound, the first message
// lists the bound signals, and the default harness makes a call on each tool.
func TestLegB(t *testing.T) {
	dsn := os.Getenv("AIOPS_TEST_DSN")
	if testing.Short() || dsn == "" {
		t.Skip("AIOPS_TEST_DSN is unset: the connector scenario boots the server on a database")
	}
	reg, signed, lim, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	r, err := connector.Run(t.Context(), connector.Request{Dir: filepath.Join(repo(), "test", "connector", "testdata", "default-pack"), DSN: dsn, Progress: t.Output(),
		Site: serve.Distribution{Registry: reg, Signed: signed, Limits: lim, Shipped: dist.Shipped()}})
	if err != nil || len(r.Failures) > 0 {
		t.Fatalf("the scenario fails: %v\n%s", err, strings.Join(r.Failures, "\n"))
	}
}

// TestTheDefaultMapOnOwnStores: the profile on which leg B runs has the row of each role of the default map
// that its script uses, and no bundle of the default stack. No row of it annotates, pages or carries a thread,
// so the leg asserts no annotation and needs no optional upstream plugin (leg F2).
func TestTheDefaultMapOnOwnStores(t *testing.T) {
	m, err := Read(filepath.Join("providers", "default.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	shipped := dist.Shipped()
	c, _, err := boot.Compose(boot.Sources{Profile: connector.Profile, Home: shipped, Bundles: shipped}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]bool{}
	for _, r := range c.Rows {
		rows[r.ID] = true
		b, err := fs.ReadFile(shipped, "bundles/aiops-stack/bundle.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "id: "+r.ID+",") {
			t.Errorf("%s has the row %s of the default stack", connector.Profile, r.ID)
		}
		uses := reg.Modules[r.Plugin].Registers
		for _, key := range []string{"oncallProviders", "annotations", "chatSurfaces"} {
			if slices.Contains(uses, key) || slices.Contains(reg.Modules[r.Plugin].Provides, key) && key == "annotations" {
				t.Errorf("%s has the row %s, which contributes to %s", connector.Profile, r.ID, key)
			}
		}
	}
	for _, role := range []Role{Alerts, Harness, Logs, Runbooks, Model} {
		if !rows[m.Rows[role]] {
			t.Errorf("%s has no row %s, which has the role %s", connector.Profile, m.Rows[role], role)
		}
	}
	for _, role := range []Role{OnCall, Chat} {
		if m.Rows[role] != "" {
			t.Errorf("the default map binds %s", m.Rows[role])
		}
	}
	if rows[m.Rows[Annotations]] {
		t.Errorf("%s has the row %s", connector.Profile, m.Rows[Annotations])
	}
}
