// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// remoteToy is a locked remote plugin that declares the durable kinds of its own version.
// Nothing runs behind it: what a row declares is made while the row waits.
func remoteToy(t *testing.T, home, version string, kinds ...string) {
	t.Helper()
	entries := ""
	for _, k := range kinds {
		entries += "  - {kind: " + k + "}\n"
	}
	err := trusted.RemoteRow(t, home, "smoke", trusted.Artifact{
		Manifest: []byte(`manifestVersion: "1.0"
id: aiops-test/remote-toy
version: ` + version + `
title: A remote plugin with state
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./remote-toy
uses: []
provides: []
registers: []
hooks: []
configSchema: {}
durable:
` + entries + `requires: {remoteProtocol: [0], definitions: {}}
`),
		Bundle: []byte("- insert:\n    - {id: row, plugin: aiops-test/remote-toy, roles: [api], enabled: false}\n"), Definitions: "{}"})
	if err != nil {
		t.Fatal(err)
	}
}

// The kv and blob prefixes and the secret scope of a remote plugin reach the registry of
// durable from the manifest that install kept, under the id of its artifact and not under
// that of the proxy (ADR-064 decisions 3 and 26): at boot, and at a generation that brings
// an artifact with more kinds to a process that runs: only remote code changes its
// declaration with no restart.
func TestRemoteDurableOnDSN(t *testing.T) {
	s := newLedgerSite(t)
	home := t.TempDir()
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	trusted.Write(t, home, d.Signed)
	if err := os.MkdirAll(filepath.Join(home, "profiles", "smoke"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "profiles", "smoke", "profile.yaml"), []byte("bundles: [smoke, aiops-test/remote-toy]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	enable := func(on bool) {
		t.Helper()
		s.write("")
		live, err := os.ReadFile(s.live)
		if err == nil {
			err = os.WriteFile(s.live, fmt.Appendf(live, "- {id: remote-toy:row, enabled: %t}\n", on), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	holds := func(what, want string) {
		t.Helper()
		var last error
		defer func() {
			if t.Failed() {
				t.Logf("the last answer: %v", last)
			}
		}()
		poll(t, what, func() bool {
			last = smokeboot.Exec(t.Context(), s.db, fmt.Sprintf(`DO $$ DECLARE got text; BEGIN
				SELECT string_agg(concat_ws(' ', scope, plugin_id, tenant, kind, name, state), E'\n' ORDER BY kind) INTO got
				FROM durable.durable_namespace WHERE plugin_id LIKE '%%remote%%' OR scope LIKE '%%remote%%';
				IF got IS DISTINCT FROM '%s' THEN RAISE EXCEPTION 'the registry holds %%', got; END IF; END $$`, want))
			return last == nil
		})
	}
	row := func(kind string) string {
		const id = "aiops-test/remote-toy"
		return strings.Join([]string{id, id, "default", kind, id, "active"}, " ")
	}

	remoteToy(t, home, "0.1.0", "kv")
	enable(true)
	p := startHome(t, d, home, s.env, "smoke", s.live)
	p.ready()
	holds("the registry at boot", row("kv"))
	if got := p.rowStatus("remote-toy:row"); got.State != "PENDING" {
		t.Errorf("the remote row is %s, waiting for %q; want PENDING, since nothing provides sidecars", got.State, got.WaitsFor)
	}

	enable(false)
	if op := p.submit(1); op.Reload.Status != "passed" {
		t.Fatalf("the generation that disables the row: %+v", op.Reload)
	}
	remoteToy(t, home, "0.2.0", "kv", "blob", "secretScope")
	enable(true)
	op := p.submit(2)
	holds(fmt.Sprintf("the registry after the second artifact, whose operation %s", op.Reload.Status), row("blob")+"\n"+row("kv")+"\n"+row("secrets"))
	if code := p.stop(); code != boot.ExitOK {
		t.Errorf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}
